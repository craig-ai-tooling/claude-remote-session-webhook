package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"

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
		if w := d.start(t, ""); w.Code != http.StatusSeeOther {
			t.Errorf("POST %s = %d; want %d", pathOIDCStart, w.Code, http.StatusSeeOther)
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
			if w := d.start(t, secFetchSiteSameOrigin); w.Code != http.StatusSeeOther {
				t.Errorf("the operator's own start = %d; want %d", w.Code, http.StatusSeeOther)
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
		if w.Code != http.StatusSeeOther {
			t.Fatalf("POST %s = %d (%s); want %d", pathOIDCStart, w.Code, w.Body.String(), http.StatusSeeOther)
		}
		to, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatal("the Location is not a URL")
		}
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
