package httpapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nctiggy/claude-remote-session-webhook/internal/auth"
	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
)

const (
	testOIDCIssuer  = "https://id.example.com"
	testOIDCSubject = "test-only-subject"
)

func oidcDoorConfig() *config.Config {
	cfg := noDoorConfig("127.0.0.1:8765")
	cfg.OIDCIssuer = testOIDCIssuer
	cfg.OIDCClientID = "crswd-test"
	cfg.OIDCRedirectURL = "https://crswd.example.com/login/oidc/callback"
	cfg.OIDCAllowedSubjects = []string{testOIDCSubject, "second-subject"}
	cfg.OIDCAllowedEmails = []string{"operator@example.com"}
	cfg.OIDCRequiredAMR = []string{"passkey"}
	cfg.OIDCSessionMax = time.Hour
	return cfg
}

func oidcDoorFor(t *testing.T, secret []byte, cfg *config.Config, at time.Time) *oidcDoor {
	t.Helper()

	d, err := newOIDCDoor(secret, cfg)
	if err != nil {
		t.Fatalf("newOIDCDoor = _, %v; want a door", err)
	}
	d.clock = fixedClock{at: at}
	return d
}

func testOIDCDoor(t *testing.T) *oidcDoor {
	t.Helper()
	return oidcDoorFor(t, testSecret(), oidcDoorConfig(), testTime)
}

// requestCookie is a cookie on the way in, which has a name and a value only.
func requestCookie(name, value string) *http.Cookie {
	//nolint:gosec // G124: a request-side cookie has no attributes to set.
	return &http.Cookie{Name: name, Value: value}
}

// returning is the request a browser makes after it was handed these cookies.
func returning(cookies ...*http.Cookie) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, c := range cookies {
		//nolint:gosec // G124: a request-side cookie has no attributes to set.
		r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
	}
	return r
}

func onlyCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()

	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("response set %d cookies; want 1", len(cookies))
	}
	return cookies[0]
}

func issuedAttempt(t *testing.T, d *oidcDoor) (oidcAttempt, *http.Cookie) {
	t.Helper()

	a, err := d.newAttempt()
	if err != nil {
		t.Fatalf("newAttempt = _, %v; want an attempt", err)
	}
	w := httptest.NewRecorder()
	if err := d.issueAttempt(w, httptest.NewRequest(http.MethodPost, "/login/oidc", nil), a); err != nil {
		t.Fatalf("issueAttempt = %v; want nil", err)
	}
	return a, onlyCookie(t, w)
}

func issuedSignIn(t *testing.T, d *oidcDoor, sessionExpiry time.Time) *http.Cookie {
	t.Helper()

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/login/oidc/callback", nil)
	if err := d.issue(w, r, testOIDCSubject, sessionExpiry); err != nil {
		t.Fatalf("issue = %v; want nil", err)
	}
	return onlyCookie(t, w)
}

// flipLast changes the last hex digit, which is always inside the MAC.
func flipLast(value string) string {
	last := "0"
	if strings.HasSuffix(value, "0") {
		last = "1"
	}
	return value[:len(value)-1] + last
}

func TestNewOIDCDoorRefusesAnUnusableConfiguration(t *testing.T) {
	t.Parallel()

	noIssuer := oidcDoorConfig()
	noIssuer.OIDCIssuer = ""
	noMax := oidcDoorConfig()
	noMax.OIDCSessionMax = 0

	for name, c := range map[string]struct {
		secret []byte
		cfg    *config.Config
	}{
		"no key":         {nil, oidcDoorConfig()},
		"no config":      {testSecret(), nil},
		"no issuer":      {testSecret(), noIssuer},
		"no session max": {testSecret(), noMax},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if d, err := newOIDCDoor(c.secret, c.cfg); err == nil || d != nil {
				t.Fatalf("newOIDCDoor = %v, %v; want a refusal", d, err)
			}
		})
	}
}

func TestOIDCAttemptCookie(t *testing.T) {
	t.Parallel()

	d := testOIDCDoor(t)
	a, c := issuedAttempt(t, d)

	if c.Name != "crsw_oidc_attempt" || c.Path != "/login/oidc" || c.MaxAge != 600 ||
		!c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Secure {
		t.Fatalf("attempt cookie attributes = %q path %q max-age %d httponly %t samesite %d secure %t",
			c.Name, c.Path, c.MaxAge, c.HttpOnly, c.SameSite, c.Secure)
	}
	got, err := d.readAttempt(returning(c))
	if err != nil || got != a {
		t.Fatalf("readAttempt did not round trip: err %v, equal %t", err, got == a)
	}
	if a.state == a.nonce || a.state == a.verifier || a.nonce == a.verifier ||
		len(a.state) != 43 || len(a.nonce) != 43 || len(a.verifier) != 43 {
		t.Fatal("state, nonce and verifier must be three distinct 32 byte values")
	}
	if other, _ := issuedAttempt(t, d); other.state == a.state || other.nonce == a.nonce || other.verifier == a.verifier {
		t.Fatal("two attempts shared a value")
	}

	later := oidcDoorFor(t, testSecret(), oidcDoorConfig(), testTime.Add(10*time.Minute))
	otherSecret := oidcDoorFor(t, []byte(strings.Repeat("other-test-secret-", 3)), oidcDoorConfig(), testTime)
	changed := oidcDoorConfig()
	changed.OIDCClientID = "another-client"
	otherConfig := oidcDoorFor(t, testSecret(), changed, testTime)

	forged := requestCookie(cookieOIDCAttempt, flipLast(c.Value))
	first := "A"
	if strings.HasPrefix(c.Value, first) {
		first = "B"
	}
	edited := requestCookie(cookieOIDCAttempt, first+c.Value[1:])
	renamed := requestCookie(cookieOIDCSignIn, c.Value)

	for name, tc := range map[string]struct {
		door *oidcDoor
		req  *http.Request
		want error
	}{
		"no cookie":      {d, returning(), errOIDCAttemptMissing},
		"another name":   {d, returning(renamed), errOIDCAttemptMissing},
		"not two parts":  {d, returning(requestCookie(cookieOIDCAttempt, "x")), errOIDCAttemptMalformed},
		"forged MAC":     {d, returning(forged), errOIDCAttemptMismatch},
		"edited payload": {d, returning(edited), errOIDCAttemptMismatch},
		"expired":        {later, returning(c), errOIDCAttemptExpired},
		"another secret": {otherSecret, returning(c), errOIDCAttemptMismatch},
		"another config": {otherConfig, returning(c), errOIDCAttemptMismatch},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := tc.door.readAttempt(tc.req); !errors.Is(err, tc.want) {
				t.Fatalf("readAttempt = _, %v; want %v", err, tc.want)
			}
		})
	}

	w := httptest.NewRecorder()
	d.clearAttempt(w, httptest.NewRequest(http.MethodGet, "/login/oidc/callback", nil))
	gone := onlyCookie(t, w)
	if gone.Name != c.Name || gone.Path != c.Path || gone.MaxAge >= 0 || gone.Value != "" ||
		!gone.HttpOnly || gone.SameSite != c.SameSite {
		t.Fatalf("clearAttempt does not delete the cookie issueAttempt set: %q path %q max-age %d", gone.Name, gone.Path, gone.MaxAge)
	}
}

func TestOIDCConsumedStates(t *testing.T) {
	t.Parallel()

	d := testOIDCDoor(t)
	expiry := testTime.Add(oidcAttemptLifetime)

	if err := d.consume("first", expiry); err != nil {
		t.Fatalf("consume = %v; want nil", err)
	}
	if err := d.consume("first", expiry); !errors.Is(err, errOIDCStateReplayed) {
		t.Fatalf("second consume = %v; want %v", err, errOIDCStateReplayed)
	}
	for i := 1; i < maxConsumedStates; i++ {
		if d.consumedFull() {
			t.Fatalf("set reported full at %d entries", i)
		}
		if err := d.consume(strconv.Itoa(i), expiry); err != nil {
			t.Fatalf("consume %d = %v; want nil", i, err)
		}
	}
	if !d.consumedFull() {
		t.Fatal("a set at the cap did not report full")
	}
	if err := d.consume("one-too-many", expiry); !errors.Is(err, errOIDCStatesFull) {
		t.Fatalf("consume past the cap = %v; want %v", err, errOIDCStatesFull)
	}
	// A full set must still know what it holds.
	if err := d.consume("first", expiry); !errors.Is(err, errOIDCStateReplayed) {
		t.Fatalf("replay into a full set = %v; want %v", err, errOIDCStateReplayed)
	}

	d.clock = fixedClock{at: expiry}
	if d.consumedFull() {
		t.Fatal("expired entries were not swept")
	}
	if err := d.consume("after-the-sweep", expiry.Add(oidcAttemptLifetime)); err != nil {
		t.Fatalf("consume after expiry = %v; want nil", err)
	}
	if n := len(d.consumed); n != 1 {
		t.Fatalf("set holds %d entries after the sweep; want 1", n)
	}
}

func TestOIDCSignInCookie(t *testing.T) {
	t.Parallel()

	d := testOIDCDoor(t)
	c := issuedSignIn(t, d, time.Time{})

	if c.Name != "crsw_dashboard_oidc" || c.Path != "/" || c.MaxAge != 3600 ||
		!c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Secure {
		t.Fatalf("sign-in cookie attributes = %q path %q max-age %d httponly %t samesite %d secure %t",
			c.Name, c.Path, c.MaxAge, c.HttpOnly, c.SameSite, c.Secure)
	}
	if strings.Contains(c.Value, testOIDCSubject) {
		t.Fatal("the cookie carries the provider's subject")
	}

	op, err := d.Verify(returning(c))
	if err != nil {
		t.Fatalf("Verify = _, %v; want the operator", err)
	}
	if op.Email != "operator (oidc)" || op.Owner != auth.CallerOperator {
		t.Fatalf("Verify = %q owned by %q; want the constant OIDC operator", op.Email, op.Owner)
	}

	// A stale cookie ahead of the good one must not jam the door.
	stale := requestCookie(cookieOIDCSignIn, "stale")
	if _, err := d.Verify(returning(stale, c)); err != nil {
		t.Fatalf("Verify with a stale cookie first = _, %v; want the operator", err)
	}

	parts := strings.Split(c.Value, ".")
	if len(parts) != 3 {
		t.Fatalf("cookie has %d parts; want 3", len(parts))
	}
	value := func(v string) *http.Cookie { return requestCookie(cookieOIDCSignIn, v) }
	extended := strconv.FormatInt(testTime.Add(2*time.Hour).Unix(), 10)

	for name, tc := range map[string]struct {
		req  *http.Request
		want error
	}{
		"no cookie":       {returning(), errOIDCSignInMissing},
		"empty":           {returning(value("")), errOIDCSignInMissing},
		"two parts":       {returning(value(parts[0] + "." + parts[2])), errOIDCSignInMalformed},
		"respelled":       {returning(value("+" + c.Value)), errOIDCSignInMalformed},
		"short subject":   {returning(value(parts[0] + ".ab." + parts[2])), errOIDCSignInMalformed},
		"forged MAC":      {returning(value(flipLast(c.Value))), errOIDCSignInMismatch},
		"extended expiry": {returning(value(extended + "." + parts[1] + "." + parts[2])), errOIDCSignInMismatch},
		"swapped subject": {returning(value(parts[0] + "." + strings.Repeat("a", 64) + "." + parts[2])), errOIDCSignInMismatch},
		"as password cookie": {
			returning(requestCookie(cookieDashboardSession, c.Value)), errOIDCSignInMissing,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			op, err := d.Verify(tc.req)
			if op != nil || !errors.Is(err, tc.want) {
				t.Fatalf("Verify = %v, %v; want nil, %v", op, err, tc.want)
			}
		})
	}

	w := httptest.NewRecorder()
	d.clear(w, httptest.NewRequest(http.MethodPost, "/logout", nil))
	gone := onlyCookie(t, w)
	if gone.Name != c.Name || gone.Path != c.Path || gone.MaxAge >= 0 || gone.Value != "" ||
		!gone.HttpOnly || gone.SameSite != c.SameSite {
		t.Fatalf("clear does not delete the cookie issue set: %q path %q max-age %d", gone.Name, gone.Path, gone.MaxAge)
	}
}

func TestOIDCSignInEndsAtSessionExpiry(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		max           time.Duration
		sessionExpiry time.Time
		want          time.Duration
	}{
		"the configured maximum":       {time.Hour, time.Time{}, time.Hour},
		"an earlier session_expiry":    {time.Hour, testTime.Add(10 * time.Minute), 10 * time.Minute},
		"a later session_expiry":       {time.Hour, testTime.Add(3 * time.Hour), time.Hour},
		"the 24 hour ceiling":          {48 * time.Hour, testTime.Add(72 * time.Hour), 24 * time.Hour},
		"the ceiling, no expiry named": {48 * time.Hour, time.Time{}, 24 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := oidcDoorConfig()
			cfg.OIDCSessionMax = tc.max
			d := oidcDoorFor(t, testSecret(), cfg, testTime)
			c := issuedSignIn(t, d, tc.sessionExpiry)

			if c.MaxAge != int(tc.want/time.Second) {
				t.Fatalf("max-age = %d; want %d", c.MaxAge, int(tc.want/time.Second))
			}
			d.clock = fixedClock{at: testTime.Add(tc.want - time.Second)}
			if _, err := d.Verify(returning(c)); err != nil {
				t.Fatalf("Verify a second before the end = _, %v; want the operator", err)
			}
			d.clock = fixedClock{at: testTime.Add(tc.want)}
			if _, err := d.Verify(returning(c)); !errors.Is(err, errOIDCSignInExpired) {
				t.Fatalf("Verify at the end = _, %v; want %v", err, errOIDCSignInExpired)
			}
		})
	}

	t.Run("a session_expiry already past issues nothing", func(t *testing.T) {
		t.Parallel()
		d := testOIDCDoor(t)
		w := httptest.NewRecorder()
		err := d.issue(w, httptest.NewRequest(http.MethodGet, "/", nil), testOIDCSubject, testTime)
		if !errors.Is(err, errOIDCSignInExpired) || len(w.Result().Cookies()) != 0 {
			t.Fatalf("issue = %v with %d cookies; want %v and none", err, len(w.Result().Cookies()), errOIDCSignInExpired)
		}
	})
}

func TestOIDCSignInEndsWhenConfigChanges(t *testing.T) {
	t.Parallel()

	c := issuedSignIn(t, testOIDCDoor(t), time.Time{})

	for name, change := range map[string]func(*config.Config){
		"issuer":          func(cfg *config.Config) { cfg.OIDCIssuer = "https://other.example.com" },
		"client ID":       func(cfg *config.Config) { cfg.OIDCClientID = "other" },
		"redirect URL":    func(cfg *config.Config) { cfg.OIDCRedirectURL = "https://o.example.com/login/oidc/callback" },
		"subject removed": func(cfg *config.Config) { cfg.OIDCAllowedSubjects = []string{testOIDCSubject} },
		"email added":     func(cfg *config.Config) { cfg.OIDCAllowedEmails = append(cfg.OIDCAllowedEmails, "b@example.com") },
		"list moved": func(cfg *config.Config) {
			cfg.OIDCAllowedSubjects, cfg.OIDCAllowedEmails = cfg.OIDCAllowedEmails, cfg.OIDCAllowedSubjects
		},
		"required amr":    func(cfg *config.Config) { cfg.OIDCRequiredAMR = nil },
		"session maximum": func(cfg *config.Config) { cfg.OIDCSessionMax = 2 * time.Hour },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := oidcDoorConfig()
			change(cfg)
			d := oidcDoorFor(t, testSecret(), cfg, testTime)
			if _, err := d.Verify(returning(c)); !errors.Is(err, errOIDCSignInMismatch) {
				t.Fatalf("Verify after a change = _, %v; want %v", err, errOIDCSignInMismatch)
			}
		})
	}

	t.Run("shared secret", func(t *testing.T) {
		t.Parallel()
		d := oidcDoorFor(t, []byte(strings.Repeat("other-test-secret-", 3)), oidcDoorConfig(), testTime)
		if _, err := d.Verify(returning(c)); !errors.Is(err, errOIDCSignInMismatch) {
			t.Fatalf("Verify under another secret = _, %v; want %v", err, errOIDCSignInMismatch)
		}
	})

	t.Run("reordered allowlist keeps the sign-in", func(t *testing.T) {
		t.Parallel()
		cfg := oidcDoorConfig()
		cfg.OIDCAllowedSubjects = []string{"second-subject", testOIDCSubject}
		d := oidcDoorFor(t, testSecret(), cfg, testTime)
		if _, err := d.Verify(returning(c)); err != nil {
			t.Fatalf("Verify = _, %v; want the operator", err)
		}
	})
}

// The expected value was computed outside Go, so this does not restate the code.
func TestOIDCAttemptChallengeIsS256(t *testing.T) {
	t.Parallel()

	a := oidcAttempt{verifier: "test-only-verifier-spelled-in-words"}
	if got, want := a.challenge(), "NlJgMOFoRnnRfO6OT-njN1b4briQCZlx8W5f6x-L7eM"; got != want {
		t.Fatalf("challenge = %q; want %q", got, want)
	}
}

func TestOIDCCookiesAreSecureOverTLS(t *testing.T) {
	t.Parallel()

	d := testOIDCDoor(t)
	// httptest fills r.TLS for an https target.
	r := httptest.NewRequest(http.MethodGet, "https://crswd.example.com/", nil)
	a, err := d.newAttempt()
	if err != nil {
		t.Fatalf("newAttempt = _, %v; want an attempt", err)
	}

	w := httptest.NewRecorder()
	if err := d.issueAttempt(w, r, a); err != nil {
		t.Fatalf("issueAttempt = %v; want nil", err)
	}
	if err := d.issue(w, r, testOIDCSubject, time.Time{}); err != nil {
		t.Fatalf("issue = %v; want nil", err)
	}
	d.clearAttempt(w, r)
	d.clear(w, r)

	cookies := w.Result().Cookies()
	if len(cookies) != 4 {
		t.Fatalf("response set %d cookies; want 4", len(cookies))
	}
	for _, c := range cookies {
		if !c.Secure {
			t.Errorf("cookie %q set over TLS is not Secure", c.Name)
		}
	}
}
