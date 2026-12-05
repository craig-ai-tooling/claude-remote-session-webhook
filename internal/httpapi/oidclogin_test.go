package httpapi

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nctiggy/claude-remote-session-webhook/internal/audit"
	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
)

// oidcProvider is a provider on loopback that publishes its metadata and counts
// every request it receives.
type oidcProvider struct {
	*httptest.Server
	requests atomic.Int64
}

func newOIDCProvider(t *testing.T) *oidcProvider {
	t.Helper()

	p := &oidcProvider{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.requests.Add(1)
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 p.URL,
			"authorization_endpoint": p.URL + "/authorize",
			"token_endpoint":         p.URL + "/token",
			"jwks_uri":               p.URL + "/keys",
		}); err != nil {
			t.Errorf("encode the provider's metadata: %v", err)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

// oidcDaemon is a whole daemon whose door the real verifiedLayer1 built from an
// OIDC Config, for loginDaemon's reason.
type oidcDaemon struct {
	*testServer
	door *oidcDoor
}

func newOIDCDaemon(t *testing.T, issuer string) *oidcDaemon {
	t.Helper()

	cfg := oidcDoorConfig()
	cfg.OIDCIssuer = issuer
	return newOIDCDaemonOn(t, cfg)
}

func newOIDCDaemonOn(t *testing.T, cfg *config.Config) *oidcDaemon {
	t.Helper()

	built, err := verifiedLayer1(cfg)
	if err != nil {
		t.Fatalf("verifiedLayer1(an OIDC Config) = _, %v; want the OIDC door", err)
	}
	door, ok := built.(*oidcDoor)
	if !ok {
		t.Fatalf("verifiedLayer1(an OIDC Config) built %s; want the OIDC door", typeName(built))
	}
	s := newAuditedServerOn(t, cfg, door)
	door.clock = fixedClock{at: testTime}
	return &oidcDaemon{testServer: s, door: door}
}

// start presses the sign-in button, as the browser calls it when site is set.
func (d *oidcDaemon) start(t *testing.T, site string) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequest(http.MethodPost, pathOIDCStart, nil)
	if site != "" {
		r.Header.Set(headerSecFetchSite, site)
	}
	w := httptest.NewRecorder()
	d.ServeHTTP(w, r)
	return w
}

// startedTo answers where an admitted start sends the browser: the forwarding
// page's link, which its meta refresh names too.
func startedTo(t *testing.T, w *httptest.ResponseRecorder) *url.URL {
	t.Helper()

	if w.Code != http.StatusOK {
		t.Fatalf("POST %s = %d (%s); want %d and the forwarding page", pathOIDCStart, w.Code, w.Body.String(), http.StatusOK)
	}
	if got := w.Header().Get("Location"); got != "" {
		t.Fatalf("the start answered a Location (%q); form-action 'self' would stop that redirect", got)
	}
	body := w.Body.String()
	m := regexp.MustCompile(`<a class="button button-primary" href="([^"]+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("the forwarding page has no link: %s", body)
	}
	raw := html.UnescapeString(m[1])
	if !strings.Contains(body, `<meta http-equiv="refresh" content="0; url=`+m[1]+`">`) {
		t.Errorf("the forwarding page's meta refresh does not name its link")
	}
	to, err := url.Parse(raw)
	if err != nil {
		t.Fatal("the forwarding page's link is not a URL")
	}
	return to
}

// startRefused asserts the uniform refusal, no cookie, and the trail's reason.
func (d *oidcDaemon) startRefused(t *testing.T, w *httptest.ResponseRecorder, want error) {
	t.Helper()

	if w.Code != http.StatusUnauthorized || w.Body.String() != string(bodyBrowserRefused) {
		t.Fatalf("the start was answered %d (%s); want the uniform refusal", w.Code, w.Body.String())
	}
	if n := len(w.Result().Cookies()); n != 0 {
		t.Errorf("a refused start set %d cookie(s); want none", n)
	}
	if got := w.Header().Get("Location"); got != "" {
		t.Error("a refused start named somewhere to go")
	}
	records := d.records(t)
	if len(records) == 0 {
		t.Fatal("a refused start left no audit record")
	}
	last := records[len(records)-1]
	if last["action"] != string(audit.ActionLoginOIDCStart) || last["reason"] != want.Error() {
		t.Errorf("record = %v %v; want %v %v", last["action"], last["reason"], audit.ActionLoginOIDCStart, want)
	}
}

func TestOIDCRoutesExistOnlyWithAnOIDCDoor(t *testing.T) {
	t.Parallel()

	routes := []struct{ method, path string }{
		{http.MethodPost, pathOIDCStart},
		{http.MethodGet, config.OIDCCallbackPath},
	}

	t.Run("an OIDC daemon serves them", func(t *testing.T) {
		t.Parallel()

		d := newOIDCDaemon(t, newOIDCProvider(t).URL)
		if w := d.start(t, ""); w.Code != http.StatusOK {
			t.Errorf("POST %s = %d; want %d", pathOIDCStart, w.Code, http.StatusOK)
		}

		page := httptest.NewRecorder()
		d.ServeHTTP(page, httptest.NewRequest(http.MethodGet, pathLogin, nil))
		if page.Code != http.StatusOK {
			t.Errorf("GET %s = %d; want %d", pathLogin, page.Code, http.StatusOK)
		}

		before := len(d.records(t))
		w := httptest.NewRecorder()
		d.ServeHTTP(w, httptest.NewRequest(http.MethodGet, config.OIDCCallbackPath, nil))
		records := d.records(t)
		if w.Code != http.StatusUnauthorized || len(records) != before+1 ||
			records[before]["action"] != string(audit.ActionLoginOIDCCallback) {
			t.Errorf("GET %s with no attempt = %d, %v; want a refusal recorded as the callback",
				config.OIDCCallbackPath, w.Code, records[before:])
		}
	})

	t.Run("an Access daemon answers the uniform not-found", func(t *testing.T) {
		t.Parallel()

		f := newFleet(t)
		for _, route := range routes {
			if w := f.ask(t, route.method, route.path); w.Code != http.StatusNotFound {
				t.Errorf("%s %s = %d; want %d", route.method, route.path, w.Code, http.StatusNotFound)
			}
		}
	})

	t.Run("a password daemon serves neither", func(t *testing.T) {
		t.Parallel()

		d := newLoginDaemon(t)
		for _, route := range routes {
			w := httptest.NewRecorder()
			d.ServeHTTP(w, httptest.NewRequest(route.method, route.path, nil))
			if w.Code != http.StatusUnauthorized || w.Header().Get("Location") != "" {
				t.Errorf("%s %s = %d; want the door's refusal", route.method, route.path, w.Code)
			}
		}
	})

	t.Run("a daemon with no door serves neither", func(t *testing.T) {
		t.Parallel()

		cfg := noDoorConfig(loopbackListen)
		door, err := verifiedLayer1(cfg)
		if err != nil {
			t.Fatalf("verifiedLayer1(no door) = _, %v", err)
		}
		s := newAuditedServerOn(t, cfg, door)
		for _, route := range routes {
			w := httptest.NewRecorder()
			s.ServeHTTP(w, httptest.NewRequest(route.method, route.path, nil))
			if w.Code != http.StatusUnauthorized || w.Header().Get("Location") != "" {
				t.Errorf("%s %s = %d; want the door's refusal", route.method, route.path, w.Code)
			}
		}
	})
}

func TestOIDCDoorMayBindOffLoopback(t *testing.T) {
	t.Parallel()

	cfg := oidcDoorConfig()
	door, err := verifiedLayer1(cfg)
	if err != nil {
		t.Fatalf("verifiedLayer1(an OIDC Config) = _, %v", err)
	}
	if !mayBindOffLoopback(cfg, door) {
		t.Error("mayBindOffLoopback(an OIDC door) = false; want true")
	}
}

func TestOIDCStartRefusesCrossSite(t *testing.T) {
	t.Parallel()

	for _, site := range []string{"cross-site", "same-site", "none"} {
		t.Run(site, func(t *testing.T) {
			t.Parallel()

			p := newOIDCProvider(t)
			d := newOIDCDaemon(t, p.URL)
			d.logins = testLoginLimiter(t, newTestClock(testTime))

			// More than a burst of them, so that any one spending the budget
			// would show in the operator's own start below.
			for range burstFor(loginRatePerMin) + 1 {
				d.startRefused(t, d.start(t, site), errOIDCStartCrossSite)
			}
			if n := p.requests.Load(); n != 0 {
				t.Errorf("a refused start reached the provider %d time(s)", n)
			}
			if w := d.start(t, secFetchSiteSameOrigin); w.Code != http.StatusOK {
				t.Errorf("the operator's own start = %d; want %d", w.Code, http.StatusOK)
			}
		})
	}
}

func TestOIDCStartRefuses(t *testing.T) {
	t.Parallel()

	t.Run("a spent budget", func(t *testing.T) {
		t.Parallel()

		d := newOIDCDaemon(t, newOIDCProvider(t).URL)
		d.logins = testLoginLimiter(t, newTestClock(testTime))
		for range burstFor(loginRatePerMin) {
			d.start(t, "")
		}
		d.startRefused(t, d.start(t, ""), errLoginRateExceeded)
	})

	t.Run("a provider that cannot be reached", func(t *testing.T) {
		t.Parallel()

		p := newOIDCProvider(t)
		p.Close()
		d := newOIDCDaemon(t, p.URL)
		d.startRefused(t, d.start(t, ""), errOIDCProviderUnavailable)
	})

	t.Run("no room to remember another attempt", func(t *testing.T) {
		t.Parallel()

		d := newOIDCDaemon(t, newOIDCProvider(t).URL)
		for i := range maxConsumedStates {
			if err := d.door.consume(strconv.Itoa(i), testTime.Add(oidcAttemptLifetime)); err != nil {
				t.Fatalf("consume = %v", err)
			}
		}
		d.startRefused(t, d.start(t, ""), errOIDCStatesFull)
	})
}

func TestOIDCStartSendsPKCEStateNonce(t *testing.T) {
	t.Parallel()

	p := newOIDCProvider(t)
	d := newOIDCDaemon(t, p.URL)

	seen := map[string]bool{}
	for range 2 {
		w := d.start(t, secFetchSiteSameOrigin)
		to := startedTo(t, w)
		if got := to.Scheme + "://" + to.Host + to.Path; got != p.URL+"/authorize" {
			t.Errorf("redirected to %s; want the provider's authorization endpoint", got)
		}

		a, err := d.door.readAttempt(returning(onlyCookie(t, w)))
		if err != nil {
			t.Fatalf("readAttempt(the cookie the start set) = %v", err)
		}
		q := to.Query()
		for name, want := range map[string]string{
			"response_type":         "code",
			"client_id":             "crswd-test",
			"redirect_uri":          "https://crswd.example.com/login/oidc/callback",
			"scope":                 "openid email",
			"state":                 a.state,
			"nonce":                 a.nonce,
			"code_challenge":        a.challenge(),
			"code_challenge_method": "S256",
		} {
			if q.Get(name) != want {
				t.Errorf("the %s parameter is not what the attempt cookie and config say", name)
			}
		}
		if q.Has("code_verifier") {
			t.Error("the verifier was sent to the authorization endpoint")
		}
		for _, value := range []string{a.state, a.nonce, a.verifier} {
			if value == "" || seen[value] {
				t.Error("a state, nonce or verifier was empty or used twice")
			}
			seen[value] = true
		}

		records := d.records(t)
		last := records[len(records)-1]
		if last["action"] != string(audit.ActionLoginOIDCStart) || last["decision"] != string(audit.Allow) {
			t.Errorf("record = %v %v; want an allowed %v", last["action"], last["decision"], audit.ActionLoginOIDCStart)
		}
	}
}

// The values a provider handles that must never come back out of the daemon.
const (
	testOIDCCode         = "the-authorization-code"
	testOIDCAccessToken  = "the-access-token"
	testOIDCClientSecret = "the-client-secret-of-at-least-32-characters"
	testOIDCErrorText    = "provider-authored-error-text"
)

// testRSAKeys is the provider's key and one it never published.
var testRSAKeys = sync.OnceValues(func() ([2]*rsa.PrivateKey, error) {
	var keys [2]*rsa.PrivateKey
	for i := range keys {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return keys, fmt.Errorf("generate a test key: %w", err)
		}
		keys[i] = k
	}
	return keys, nil
})

func jwsSegment(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// mintIDToken signs claims as the named algorithm would, including the two this
// daemon must refuse.
func mintIDToken(t *testing.T, key *rsa.PrivateKey, alg string, claims map[string]any) string {
	t.Helper()

	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal the claims: %v", err)
	}
	signed := jwsSegment([]byte(`{"alg":"`+alg+`","kid":"k1"}`)) + "." + jwsSegment(payload)
	switch alg {
	case "none":
		return signed + "." + jwsSegment([]byte("unsigned"))
	case "HS256":
		mac := hmac.New(sha256.New, key.N.Bytes())
		_, _ = mac.Write([]byte(signed))
		return signed + "." + jwsSegment(mac.Sum(nil))
	}
	digest := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign the token: %v", err)
	}
	return signed + "." + jwsSegment(sig)
}

// oidcIDP is a whole provider on loopback: metadata, keys and token endpoint.
type oidcIDP struct {
	*httptest.Server
	key, otherKey *rsa.PrivateKey

	// redirect names the one path answered with a redirect; followed counts the
	// requests that went where it pointed.
	redirect string
	followed atomic.Int64

	mu          sync.Mutex
	idToken     string
	tokenStatus int
	verifier    string
}

func newOIDCIDP(t *testing.T, redirect string) *oidcIDP {
	t.Helper()

	keys, err := testRSAKeys()
	if err != nil {
		t.Fatal(err)
	}
	p := &oidcIDP{key: keys[0], otherKey: keys[1], redirect: redirect, tokenStatus: http.StatusOK}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var answer any
		switch r.URL.Path {
		case p.redirect:
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
			return
		case "/.well-known/openid-configuration":
			answer = map[string]string{
				"issuer":                 p.URL,
				"authorization_endpoint": p.URL + "/authorize",
				"token_endpoint":         p.URL + "/token",
				"jwks_uri":               p.URL + "/keys",
			}
		case "/keys":
			answer = map[string]any{"keys": []map[string]string{{
				"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
				"n": jwsSegment(p.key.N.Bytes()),
				"e": jwsSegment(big.NewInt(int64(p.key.E)).Bytes()),
			}}}
		case "/token":
			p.mu.Lock()
			defer p.mu.Unlock()
			p.verifier = r.PostFormValue("code_verifier")
			if p.tokenStatus != http.StatusOK {
				w.WriteHeader(p.tokenStatus)
				answer = map[string]string{"error": testOIDCErrorText}
				break
			}
			body := map[string]string{"access_token": testOIDCAccessToken}
			if p.idToken != "" {
				body["id_token"] = p.idToken
			}
			answer = body
		default:
			p.followed.Add(1)
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(answer); err != nil {
			t.Errorf("answer as the provider: %v", err)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *oidcIDP) answer(status int, idToken string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tokenStatus, p.idToken = status, idToken
}

func (p *oidcIDP) sentVerifier() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.verifier
}

// claims is a good token's payload with edits applied; nil removes a member.
// The times are the host's, which is the clock the verifier reads.
func (p *oidcIDP) claims(nonce string, edits map[string]any) map[string]any {
	now := time.Now().Unix()
	set := map[string]any{
		"iss":            p.URL,
		"aud":            "crswd-test",
		"exp":            now + 300,
		"iat":            now,
		"nonce":          nonce,
		"sub":            testOIDCSubject,
		"email":          "Operator@Example.com",
		"email_verified": true,
		"amr":            []string{"passkey"},
	}
	maps.Copy(set, edits)
	maps.DeleteFunc(set, func(_ string, v any) bool { return v == nil })
	return set
}

// signInAttempt is what the browser and the provider hold after a start.
type signInAttempt struct {
	cookie       *http.Cookie
	state, nonce string
	challenge    string
}

func newSignInDaemon(t *testing.T, p *oidcIDP) *oidcDaemon {
	t.Helper()

	cfg := oidcDoorConfig()
	cfg.OIDCIssuer = p.URL
	cfg.OIDCClientSecret = []byte(testOIDCClientSecret)
	return newOIDCDaemonOn(t, cfg)
}

func (d *oidcDaemon) begin(t *testing.T) signInAttempt {
	t.Helper()

	w := d.start(t, secFetchSiteSameOrigin)
	q := startedTo(t, w).Query()
	return signInAttempt{
		cookie:    onlyCookie(t, w),
		state:     q.Get("state"),
		nonce:     q.Get("nonce"),
		challenge: q.Get("code_challenge"),
	}
}

// callback is the provider's redirect arriving, a cross-site navigation.
func (d *oidcDaemon) callback(query url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, config.OIDCCallbackPath+"?"+query.Encode(), nil)
	r.Header.Set(headerSecFetchSite, "cross-site")
	for _, c := range cookies {
		r.AddCookie(requestCookie(c.Name, c.Value))
	}
	w := httptest.NewRecorder()
	d.ServeHTTP(w, r)
	return w
}

func callbackQuery(state string) url.Values {
	return url.Values{"code": {testOIDCCode}, "state": {state}}
}

func cookieNamed(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func (d *oidcDaemon) lastRecord(t *testing.T) map[string]any {
	t.Helper()

	records := d.records(t)
	if len(records) == 0 {
		t.Fatal("no audit record")
	}
	return records[len(records)-1]
}

// callbackRefused asserts the uniform refusal, no sign-in, and the reason.
func (d *oidcDaemon) callbackRefused(t *testing.T, w *httptest.ResponseRecorder, want error) {
	t.Helper()

	if w.Code != http.StatusUnauthorized || w.Body.String() != string(bodyBrowserRefused) {
		t.Fatalf("the callback was answered %d; want the uniform refusal", w.Code)
	}
	if cookieNamed(w, cookieOIDCSignIn) != nil {
		t.Error("a refused callback set a sign-in cookie")
	}
	if w.Header().Get("Location") != "" {
		t.Error("a refused callback named somewhere to go")
	}
	last := d.lastRecord(t)
	if last["action"] != string(audit.ActionLoginOIDCCallback) ||
		last["decision"] != string(audit.Deny) || last["reason"] != want.Error() {
		t.Errorf("record = %v %v %v; want a denied %v: %v",
			last["action"], last["decision"], last["reason"], audit.ActionLoginOIDCCallback, want)
	}
}

func TestOIDCCallbackRefuses(t *testing.T) {
	t.Parallel()

	// token answers the exchange with a good token edited one way.
	token := func(alg string, edits map[string]any) func(*testing.T, *oidcIDP, string) {
		return func(t *testing.T, p *oidcIDP, nonce string) {
			t.Helper()
			p.answer(http.StatusOK, mintIDToken(t, p.key, alg, p.claims(nonce, edits)))
		}
	}
	signed := func(edits map[string]any) func(*testing.T, *oidcIDP, string) { return token("RS256", edits) }
	good := signed(nil)

	// before changes the browser's side; spent says the refusal came after the
	// attempt was used, so its cookie must be cleared.
	tests := []struct {
		name     string
		provider func(*testing.T, *oidcIDP, string)
		before   func(*testing.T, *oidcDaemon, *signInAttempt, url.Values)
		want     error
		spent    bool
	}{
		{name: "a spent budget", before: func(t *testing.T, d *oidcDaemon, _ *signInAttempt, _ url.Values) {
			t.Helper()
			d.logins = testLoginLimiter(t, newTestClock(testTime))
			for range burstFor(loginRatePerMin) {
				d.callback(url.Values{})
			}
		}, want: errLoginRateExceeded},
		{name: "the provider's error", before: func(_ *testing.T, _ *oidcDaemon, _ *signInAttempt, q url.Values) {
			q.Set("error", testOIDCErrorText)
		}, want: errOIDCProviderRefused},
		{name: "no attempt cookie", before: func(_ *testing.T, _ *oidcDaemon, a *signInAttempt, _ url.Values) {
			a.cookie = nil
		}, want: errOIDCAttemptMissing},
		{name: "a forged attempt cookie", before: func(_ *testing.T, _ *oidcDaemon, a *signInAttempt, _ url.Values) {
			a.cookie = requestCookie(cookieOIDCAttempt, flipLast(a.cookie.Value))
		}, want: errOIDCAttemptMismatch},
		{name: "an expired attempt", before: func(_ *testing.T, d *oidcDaemon, _ *signInAttempt, _ url.Values) {
			d.door.clock = fixedClock{at: testTime.Add(oidcAttemptLifetime)}
		}, want: errOIDCAttemptExpired},
		{name: "another state", before: func(_ *testing.T, _ *oidcDaemon, _ *signInAttempt, q url.Values) {
			q.Set("state", "another-state")
		}, want: errOIDCStateMismatch},
		{name: "no state", before: func(_ *testing.T, _ *oidcDaemon, _ *signInAttempt, q url.Values) {
			q.Del("state")
		}, want: errOIDCStateMismatch},
		{name: "a replayed callback", before: func(_ *testing.T, d *oidcDaemon, a *signInAttempt, q url.Values) {
			d.callback(q, a.cookie)
		}, want: errOIDCStateReplayed},
		{name: "no room to remember the attempt", before: func(t *testing.T, d *oidcDaemon, _ *signInAttempt, _ url.Values) {
			t.Helper()
			for i := range maxConsumedStates {
				if err := d.door.consume(strconv.Itoa(i), testTime.Add(oidcAttemptLifetime)); err != nil {
					t.Fatalf("consume = %v", err)
				}
			}
		}, want: errOIDCStatesFull},
		{name: "the exchange refused", provider: func(_ *testing.T, p *oidcIDP, _ string) {
			p.answer(http.StatusBadRequest, "")
		}, want: errOIDCExchangeFailed, spent: true},
		{name: "no ID token", provider: func(_ *testing.T, p *oidcIDP, _ string) {
			p.answer(http.StatusOK, "")
		}, want: errOIDCExchangeFailed, spent: true},
		{name: "a bad signature", provider: func(t *testing.T, p *oidcIDP, nonce string) {
			t.Helper()
			p.answer(http.StatusOK, mintIDToken(t, p.otherKey, "RS256", p.claims(nonce, nil)))
		}, want: errOIDCTokenRefused, spent: true},
		{name: "alg none", provider: token("none", nil), want: errOIDCTokenRefused, spent: true},
		{name: "alg HS256", provider: token("HS256", nil), want: errOIDCTokenRefused, spent: true},
		{name: "wrong iss", provider: signed(map[string]any{"iss": "https://other.example"}), want: errOIDCTokenRefused, spent: true},
		{name: "wrong aud", provider: signed(map[string]any{"aud": "someone-else"}), want: errOIDCTokenRefused, spent: true},
		{name: "several audiences without azp", provider: signed(map[string]any{"aud": []string{"x", "crswd-test"}}), want: errOIDCTokenRefused, spent: true},
		{name: "an expired token", provider: signed(map[string]any{"exp": 1}), want: errOIDCTokenRefused, spent: true},
		{name: "wrong nonce", provider: signed(map[string]any{"nonce": "another"}), want: errOIDCTokenRefused, spent: true},
		{name: "a missing amr", provider: signed(map[string]any{"amr": []string{"pwd"}}), want: errOIDCMethodMissing, spent: true},
		{name: "an unverified email and an unlisted subject", provider: signed(map[string]any{"sub": "stranger", "email_verified": false}), want: errOIDCNotAllowlisted, spent: true},
		{name: "nobody on either list", provider: signed(map[string]any{"sub": "stranger", "email": "stranger@example.com"}), want: errOIDCNotAllowlisted, spent: true},
		{name: "a provider session already over", provider: signed(map[string]any{"session_expiry": testTime.Unix()}), want: errOIDCSignInExpired, spent: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p := newOIDCIDP(t, "")
			d := newSignInDaemon(t, p)
			a := d.begin(t)
			provider := tt.provider
			if provider == nil {
				provider = good
			}
			provider(t, p, a.nonce)
			q := callbackQuery(a.state)
			if tt.before != nil {
				tt.before(t, d, &a, q)
			}

			var cookies []*http.Cookie
			if a.cookie != nil {
				cookies = append(cookies, a.cookie)
			}
			w := d.callback(q, cookies...)
			d.callbackRefused(t, w, tt.want)

			cleared := cookieNamed(w, cookieOIDCAttempt)
			if got := cleared != nil && cleared.MaxAge < 0; got != tt.spent {
				t.Errorf("attempt cookie cleared = %t; want %t", got, tt.spent)
			}
		})
	}
}

func TestOIDCCallbackAdmitsBySubjectAndByEmail(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		edits  map[string]any
		reason string
		maxAge int
	}{
		{name: "by subject", edits: map[string]any{"email": nil}, reason: "admitted by subject", maxAge: 3600},
		{name: "by verified email", edits: map[string]any{"sub": "unlisted"}, reason: "admitted by email", maxAge: 3600},
		{
			name:   "until the provider's session ends",
			edits:  map[string]any{"session_expiry": testTime.Add(30 * time.Minute).Unix()},
			reason: "admitted by subject",
			maxAge: 1800,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p := newOIDCIDP(t, "")
			d := newSignInDaemon(t, p)
			a := d.begin(t)
			p.answer(http.StatusOK, mintIDToken(t, p.key, "RS256", p.claims(a.nonce, tt.edits)))

			w := d.callback(callbackQuery(a.state), a.cookie)
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != pathFleet {
				t.Fatalf("callback = %d to %q; want %d to the fleet (record %v)",
					w.Code, w.Header().Get("Location"), http.StatusSeeOther, d.lastRecord(t)["reason"])
			}
			signIn := cookieNamed(w, cookieOIDCSignIn)
			if signIn == nil || signIn.MaxAge != tt.maxAge {
				t.Fatalf("no sign-in cookie lasting %d seconds", tt.maxAge)
			}
			if gone := cookieNamed(w, cookieOIDCAttempt); gone == nil || gone.MaxAge >= 0 {
				t.Error("the attempt cookie was not cleared")
			}
			if _, err := d.door.Verify(returning(signIn)); err != nil {
				t.Errorf("the door refuses the cookie it issued: %v", err)
			}
			sum := sha256.Sum256([]byte(p.sentVerifier()))
			if jwsSegment(sum[:]) != a.challenge {
				t.Error("the exchange did not send the verifier behind the challenge")
			}
			last := d.lastRecord(t)
			if last["action"] != string(audit.ActionLoginOIDCCallback) ||
				last["decision"] != string(audit.Allow) || last["reason"] != tt.reason {
				t.Errorf("record = %v %v %v; want an allow: %s", last["action"], last["decision"], last["reason"], tt.reason)
			}
		})
	}
}

func TestOIDCLeaksNothing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status int
		edits  map[string]any
		query  url.Values
		code   int
	}{
		{name: "admitted", status: http.StatusOK, code: http.StatusSeeOther},
		{name: "the provider's error", status: http.StatusOK, query: url.Values{"error": {testOIDCErrorText}, "error_description": {testOIDCErrorText}}, code: http.StatusUnauthorized},
		{name: "the exchange refused", status: http.StatusBadRequest, code: http.StatusUnauthorized},
		{name: "the token refused", status: http.StatusOK, edits: map[string]any{"iss": testOIDCErrorText}, code: http.StatusUnauthorized},
		{name: "not allowlisted", status: http.StatusOK, edits: map[string]any{"sub": "stranger", "email": "stranger@example.com"}, code: http.StatusUnauthorized},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p := newOIDCIDP(t, "")
			d := newSignInDaemon(t, p)
			a := d.begin(t)
			attempt, err := d.door.readAttempt(returning(a.cookie))
			if err != nil {
				t.Fatalf("readAttempt = %v", err)
			}
			token := mintIDToken(t, p.key, "RS256", p.claims(a.nonce, tt.edits))
			p.answer(tt.status, token)
			q := callbackQuery(a.state)
			maps.Copy(q, tt.query)

			w := d.callback(q, a.cookie)
			if w.Code != tt.code {
				t.Fatalf("callback = %d; want %d", w.Code, tt.code)
			}

			// The trail, the failures reported to the operator and everything
			// sent back to the browser.
			seen := fmt.Sprintf("%s\n%v\n%v\n%s", d.sink.String(), d.failed, w.Header(), w.Body.String())
			for what, secret := range map[string]string{
				"code":             testOIDCCode,
				"state":            attempt.state,
				"nonce":            attempt.nonce,
				"verifier":         attempt.verifier,
				"ID token":         token,
				"token signature":  token[strings.LastIndex(token, ".")+1:],
				"access token":     testOIDCAccessToken,
				"client secret":    testOIDCClientSecret,
				"provider's words": testOIDCErrorText,
				"subject":          testOIDCSubject,
				"unlisted subject": "stranger",
				"email address":    "perator@",
			} {
				if strings.Contains(seen, secret) {
					t.Errorf("the %s reached the record, a header or the page", what)
				}
			}
		})
	}
}

func TestOIDCOutboundRefusesRedirects(t *testing.T) {
	t.Parallel()

	t.Run("discovery", func(t *testing.T) {
		t.Parallel()

		p := newOIDCIDP(t, "/.well-known/openid-configuration")
		d := newSignInDaemon(t, p)
		d.startRefused(t, d.start(t, secFetchSiteSameOrigin), errOIDCProviderUnavailable)
		if n := p.followed.Load(); n != 0 {
			t.Errorf("the redirect was followed %d time(s)", n)
		}
	})

	for path, want := range map[string]error{"/token": errOIDCExchangeFailed, "/keys": errOIDCTokenRefused} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			p := newOIDCIDP(t, path)
			d := newSignInDaemon(t, p)
			a := d.begin(t)
			p.answer(http.StatusOK, mintIDToken(t, p.key, "RS256", p.claims(a.nonce, nil)))
			d.callbackRefused(t, d.callback(callbackQuery(a.state), a.cookie), want)
			if n := p.followed.Load(); n != 0 {
				t.Errorf("the redirect was followed %d time(s)", n)
			}
		})
	}
}

const testOIDCName = "Home Login"

// newNamedOIDCDaemon is an OIDC-only daemon whose provider has a name to render.
// Nothing the pages below ask for calls the provider.
func newNamedOIDCDaemon(t *testing.T) *oidcDaemon {
	t.Helper()

	cfg := oidcDoorConfig()
	cfg.OIDCName = testOIDCName
	return newOIDCDaemonOn(t, cfg)
}

// signedIn is the cookie a successful callback would have left.
func (d *oidcDaemon) signedIn(t *testing.T) *http.Cookie {
	t.Helper()

	w := httptest.NewRecorder()
	if err := d.door.issue(w, httptest.NewRequest(http.MethodGet, pathFleet, nil), testOIDCSubject, time.Time{}); err != nil {
		t.Fatalf("issue = %v; want a sign-in cookie", err)
	}
	return onlyCookie(t, w)
}

func (d *oidcDaemon) doorSection(t *testing.T, cookie *http.Cookie) string {
	t.Helper()

	r := httptest.NewRequest(http.MethodGet, settingsPath+"?"+querySection+"="+url.QueryEscape(sectionWhoMayReachIt), nil)
	r.AddCookie(requestCookie(cookie.Name, cookie.Value))
	w := httptest.NewRecorder()
	d.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET the door section = %d (%s); want %d", w.Code, w.Body.String(), http.StatusOK)
	}
	return w.Body.String()
}

func TestOIDCLoginPageOffersTheProvider(t *testing.T) {
	t.Parallel()

	oidcOnly := httptest.NewRecorder()
	newNamedOIDCDaemon(t).ServeHTTP(oidcOnly, httptest.NewRequest(http.MethodGet, pathLogin, nil))

	for _, c := range []struct {
		name         string
		page         string
		want, absent []string
	}{
		{
			name: "OIDC alone",
			page: oidcOnly.Body.String(),
			want: []string{
				`method="post" action="` + pathOIDCStart + `"`,
				`<button class="button button-primary" type="submit">Sign in with ` + testOIDCName + `</button>`,
			},
			absent: []string{`type="password"`, `name="` + fieldPassword + `"`, `action="` + pathLogin + `"`},
		},
		{
			name:   "password alone",
			page:   newLoginDaemon(t).get(t, pathLogin).Body.String(),
			want:   []string{`action="` + pathLogin + `"`, `type="password"`},
			absent: []string{pathOIDCStart, "Sign in with"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			if got := strings.Count(c.page, "<form"); got != 1 {
				t.Errorf("the page has %d forms; want 1:\n%s", got, c.page)
			}
			for _, want := range c.want {
				if !strings.Contains(c.page, want) {
					t.Errorf("the page lacks %s:\n%s", want, c.page)
				}
			}
			for _, absent := range c.absent {
				if strings.Contains(c.page, absent) {
					t.Errorf("the page carries %s:\n%s", absent, c.page)
				}
			}
		})
	}
}

func TestOIDCSettingsNamesTheDoorAndOffersSignOut(t *testing.T) {
	t.Parallel()

	d := newNamedOIDCDaemon(t)
	section := d.doorSection(t, d.signedIn(t))

	assertNamesTheDoor(t, section, "This dashboard signs in through "+testOIDCName+".")
	for _, want := range []string{`action="` + pathLogout + `"`, `name="` + fieldPageToken + `"`} {
		if !strings.Contains(section, want) {
			t.Errorf("the door section lacks %s:\n%s", want, section)
		}
	}
}

func TestOIDCSignOutClearsTheProviderCookie(t *testing.T) {
	t.Parallel()

	d := newNamedOIDCDaemon(t)
	cookie := d.signedIn(t)
	// The token is minted here rather than read off the settings page, so that
	// this test is about the route and not about what draws it.
	token := regexp.MustCompile(`name="` + fieldPageToken + `" value="([^"]+)"`).
		FindStringSubmatch(d.doorSection(t, cookie))
	if token == nil {
		t.Fatal("the door section carries no page token to sign out with")
	}

	form := url.Values{fieldPageToken: {html.UnescapeString(token[1])}}
	r := httptest.NewRequest(http.MethodPost, pathLogout, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set(headerSecFetchSite, secFetchSiteSameOrigin)
	r.AddCookie(requestCookie(cookie.Name, cookie.Value))
	w := httptest.NewRecorder()
	d.ServeHTTP(w, r)

	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != pathLogin {
		t.Fatalf("POST %s = %d to %q (%s); want %d to %s",
			pathLogout, w.Code, w.Header().Get("Location"), w.Body.String(), http.StatusSeeOther, pathLogin)
	}
	cleared := onlyCookie(t, w)
	if cleared.Name != cookie.Name || cleared.Path != cookie.Path || cleared.SameSite != cookie.SameSite ||
		cleared.HttpOnly != cookie.HttpOnly || cleared.Secure != cookie.Secure {
		t.Errorf("the deletion %+v does not describe the issued cookie %+v", cleared, cookie)
	}
	if cleared.Value != "" || cleared.MaxAge >= 0 {
		t.Errorf("the cookie is left with value %q and Max-Age %d; want it deleted", cleared.Value, cleared.MaxAge)
	}
}

// TestNoOIDCSettingsNoOIDCRoutesNoFetch is US2: a daemon configured with nothing
// new answers the two provider routes as it answers a path nothing claims, to a
// stranger and to its own operator, response and record alike. The provider's
// address rides on every request, so a daemon that acted on one a caller named
// would be counted.
func TestNoOIDCSettingsNoOIDCRoutesNoFetch(t *testing.T) {
	t.Parallel()

	const unknown = "/nothing-claims-this"

	daemons := []struct {
		name string
		// build hands back the daemon and each way of asking it: a function that
		// puts a credential, or none, on a request.
		build func(*testing.T) (*testServer, []func(*http.Request))
	}{
		{name: "Access", build: func(t *testing.T) (*testServer, []func(*http.Request)) {
			f := newFleet(t)
			assertion := f.keys.mint(t, f.keys.claims())
			return f.testServer, []func(*http.Request){
				func(*http.Request) {},
				func(r *http.Request) { r.Header.Set(headerAccessAssertion, assertion) },
			}
		}},
		{name: "password", build: func(t *testing.T) (*testServer, []func(*http.Request)) {
			d := newLoginDaemon(t)
			cookie := d.signIn(t)
			return d.testServer, []func(*http.Request){
				func(*http.Request) {},
				func(r *http.Request) { r.AddCookie(requestCookie(cookie.Name, cookie.Value)) },
			}
		}},
		{name: "closed", build: func(t *testing.T) (*testServer, []func(*http.Request)) {
			cfg := noDoorConfig(loopbackListen)
			door, err := verifiedLayer1(cfg)
			if err != nil {
				t.Fatalf("verifiedLayer1(no door) = _, %v", err)
			}
			return newAuditedServerOn(t, cfg, door), []func(*http.Request){func(*http.Request) {}}
		}},
	}

	routes := []struct{ method, path string }{
		{http.MethodPost, pathOIDCStart},
		{http.MethodGet, config.OIDCCallbackPath},
	}

	for _, c := range daemons {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			p := newOIDCProvider(t)
			s, credentials := c.build(t)
			query := "?" + url.Values{"iss": {p.URL}}.Encode()

			ask := func(method, path string, present func(*http.Request)) (*httptest.ResponseRecorder, map[string]any) {
				r := httptest.NewRequest(method, path+query, nil)
				r.Header.Set(headerSecFetchSite, secFetchSiteSameOrigin)
				present(r)
				before := len(s.records(t))
				w := httptest.NewRecorder()
				s.ServeHTTP(w, r)
				records := s.records(t)
				if len(records) != before+1 {
					t.Fatalf("%s %s left %d records; want 1", method, path, len(records)-before)
				}
				return w, records[before]
			}

			for i, present := range credentials {
				for _, route := range routes {
					got, gotRecord := ask(route.method, route.path, present)
					want, wantRecord := ask(route.method, unknown, present)

					if got.Code != want.Code || got.Body.String() != want.Body.String() ||
						!maps.EqualFunc(got.Header(), want.Header(), slices.Equal[[]string]) {
						t.Errorf("credential %d: %s %s = %d %v; want an unknown route's %d %v",
							i, route.method, route.path, got.Code, got.Header(), want.Code, want.Header())
					}
					for _, field := range []string{"action", "decision", "reason"} {
						if gotRecord[field] != wantRecord[field] {
							t.Errorf("credential %d: %s %s recorded %s %v; want an unknown route's %v",
								i, route.method, route.path, field, gotRecord[field], wantRecord[field])
						}
					}
				}
			}
			if n := p.requests.Load(); n != 0 {
				t.Errorf("the provider received %d request(s); want none", n)
			}
		})
	}
}

// newBothDoorsDaemon is a whole daemon configured with a password and a
// provider, its door built by the real verifiedLayer1.
func newBothDoorsDaemon(t *testing.T) (*loginDaemon, *oidcDaemon) {
	t.Helper()

	cfg := oidcDoorConfig()
	cfg.OIDCName = testOIDCName
	cfg.DashboardPassword = []byte(testDashboardPassword)
	built, err := verifiedLayer1(cfg)
	if err != nil {
		t.Fatalf("verifiedLayer1(password and OIDC) = _, %v", err)
	}
	password, hasPassword := passwordDoorOf(built)
	provider, hasOIDC := oidcDoorOf(built)
	if !hasPassword || !hasOIDC {
		t.Fatalf("verifiedLayer1(password and OIDC) built %s: password %t, provider %t; want both",
			typeName(built), hasPassword, hasOIDC)
	}
	s := newAuditedServerOn(t, cfg, built)
	password.clock = fixedClock{at: testTime}
	provider.clock = fixedClock{at: testTime}
	return &loginDaemon{testServer: s, door: password}, &oidcDaemon{testServer: s, door: provider}
}

func TestBothDoorsEachSignIn(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name   string
		signIn func(*testing.T, *loginDaemon, *oidcDaemon) *http.Cookie
	}{
		{"by password", func(t *testing.T, p *loginDaemon, _ *oidcDaemon) *http.Cookie { return p.signIn(t) }},
		{"through the provider", func(t *testing.T, _ *loginDaemon, o *oidcDaemon) *http.Cookie { return o.signedIn(t) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			password, provider := newBothDoorsDaemon(t)
			cookie := c.signIn(t, password, provider)

			// doorSection fails unless the cookie is admitted.
			section := provider.doorSection(t, cookie)
			assertNamesTheDoor(t, section, "This dashboard signs in with a password or through "+testOIDCName+".")
			token := regexp.MustCompile(`name="` + fieldPageToken + `" value="([^"]+)"`).FindStringSubmatch(section)
			if token == nil {
				t.Fatal("the door section carries no page token to sign out with")
			}

			form := url.Values{fieldPageToken: {html.UnescapeString(token[1])}}
			r := httptest.NewRequest(http.MethodPost, pathLogout, strings.NewReader(form.Encode()))
			r.Header.Set(headerContentType, contentTypeForm)
			r.Header.Set(headerSecFetchSite, secFetchSiteSameOrigin)
			r.AddCookie(requestCookie(cookie.Name, cookie.Value))
			w := httptest.NewRecorder()
			provider.ServeHTTP(w, r)

			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != pathLogin {
				t.Fatalf("POST %s = %d to %q; want %d to %s",
					pathLogout, w.Code, w.Header().Get("Location"), http.StatusSeeOther, pathLogin)
			}
			for _, name := range []string{cookieDashboardSession, cookieOIDCSignIn} {
				cleared := cookieNamed(w, name)
				if cleared == nil || cleared.Value != "" || cleared.MaxAge >= 0 || cleared.Path != "/" {
					t.Errorf("sign-out left %s as %+v; want it deleted", name, cleared)
				}
			}
		})
	}

	t.Run("by neither", func(t *testing.T) {
		t.Parallel()

		password, _ := newBothDoorsDaemon(t)
		for _, name := range []string{"unrelated", cookieDashboardSession, cookieOIDCSignIn} {
			w := password.openAs(t, pathFleet, requestCookie(name, "forged"))
			if w.Code != http.StatusUnauthorized || w.Body.String() != string(bodyBrowserRefused) {
				t.Errorf("cookie %q: GET %s = %d; want the uniform refusal", name, pathFleet, w.Code)
			}
		}
	})
}

func TestBothDoorsLoginPageShowsBothForms(t *testing.T) {
	t.Parallel()

	password, _ := newBothDoorsDaemon(t)
	page := password.get(t, pathLogin).Body.String()

	if got := strings.Count(page, "<form"); got != 2 {
		t.Fatalf("the page has %d forms; want 2:\n%s", got, page)
	}
	own := strings.Index(page, `action="`+pathLogin+`"`)
	provider := strings.Index(page, `action="`+pathOIDCStart+`"`)
	if own < 0 || provider < own {
		t.Errorf("want the password form and then the provider form:\n%s", page)
	}
	if want := `<button class="button" type="submit">Sign in with ` + testOIDCName; !strings.Contains(page, want) {
		t.Errorf("the page lacks %s:\n%s", want, page)
	}
}
