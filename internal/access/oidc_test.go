package access

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	oidcTestClientID = "crswd-client"
	oidcTestRedirect = "http://127.0.0.1:8765/login/oidc/callback"
)

// discoveryDoc is a well-formed metadata document for an issuer at base.
func discoveryDoc(base string) map[string]string {
	return map[string]string{
		"issuer":                 base,
		"authorization_endpoint": base + "/authorize",
		"token_endpoint":         base + "/token",
		"jwks_uri":               base + "/jwks",
	}
}

func newTestOIDC(t *testing.T, issuer string) *OIDCVerifier {
	t.Helper()

	v, err := NewOIDC(OIDCConfig{Issuer: issuer, ClientID: oidcTestClientID, RedirectURL: oidcTestRedirect})
	if err != nil {
		t.Fatalf("NewOIDC: %v", err)
	}
	return v
}

// newDiscoveryServer serves what handler says and counts every request.
func newDiscoveryServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, base string)) (*httptest.Server, *atomic.Int32) {
	t.Helper()

	var count atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		handler(w, r, srv.URL)
	}))
	t.Cleanup(srv.Close)
	return srv, &count
}

func serveDoc(t *testing.T, w io.Writer, doc map[string]string) {
	t.Helper()

	pairs := make([]string, 0, len(doc))
	for k, v := range doc {
		pairs = append(pairs, `"`+k+`":"`+v+`"`)
	}
	if _, err := io.WriteString(w, "{"+strings.Join(pairs, ",")+"}"); err != nil {
		t.Errorf("write the metadata: %v", err)
	}
}

func TestOIDCDiscovery(t *testing.T) {
	t.Parallel()

	// with answers a good document altered in one member.
	with := func(key, value string) func(*testing.T, http.ResponseWriter, *http.Request, string) {
		return func(t *testing.T, w http.ResponseWriter, _ *http.Request, base string) {
			doc := discoveryDoc(base)
			doc[key] = value
			serveDoc(t, w, doc)
		}
	}

	tests := []struct {
		name    string
		serve   func(*testing.T, http.ResponseWriter, *http.Request, string)
		wantErr bool
	}{
		{name: "good metadata", serve: with("unrecognised", "ignored")},
		{name: "issuer mismatch", serve: with("issuer", "https://other.example"), wantErr: true},
		{name: "authorization endpoint not https", serve: with("authorization_endpoint", "http://provider.example/authorize"), wantErr: true},
		{name: "token endpoint not https", serve: with("token_endpoint", "http://provider.example/token"), wantErr: true},
		{name: "key set not https", serve: with("jwks_uri", "http://provider.example/jwks"), wantErr: true},
		{name: "http on the name localhost", serve: with("token_endpoint", "http://localhost/token"), wantErr: true},
		{name: "endpoint missing", serve: with("jwks_uri", ""), wantErr: true},
		{name: "not JSON", serve: func(t *testing.T, w http.ResponseWriter, _ *http.Request, _ string) {
			if _, err := io.WriteString(w, "<html>"); err != nil {
				t.Errorf("write the page: %v", err)
			}
		}, wantErr: true},
		{name: "not 200", serve: func(t *testing.T, w http.ResponseWriter, _ *http.Request, base string) {
			w.WriteHeader(http.StatusInternalServerError)
			serveDoc(t, w, discoveryDoc(base))
		}, wantErr: true},
		{name: "3xx refused", serve: func(t *testing.T, w http.ResponseWriter, r *http.Request, base string) {
			// The target holds a good document, so only the refusal to follow
			// can be what fails this row.
			if r.URL.Path == discoveryPath {
				http.Redirect(w, r, base+"/moved", http.StatusFound)
				return
			}
			serveDoc(t, w, discoveryDoc(base))
		}, wantErr: true},
		{name: "body over 64 KiB", serve: with("padding", strings.Repeat("a", int(maxKeySetBytes))), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv, count := newDiscoveryServer(t, func(w http.ResponseWriter, r *http.Request, base string) {
				tt.serve(t, w, r, base)
			})
			v := newTestOIDC(t, srv.URL)

			got, err := v.AuthorizeURL("s", "n", "c")
			if tt.wantErr {
				if !errors.Is(err, ErrOIDCDiscovery) {
					t.Fatalf("AuthorizeURL: %v, want %v", err, ErrOIDCDiscovery)
				}
				if got != "" {
					t.Fatalf("a refusal returned the URL %q", got)
				}
				if strings.Contains(err.Error(), srv.URL) || strings.Contains(err.Error(), "example") {
					t.Fatalf("the error carries an address: %v", err)
				}
			} else if err != nil {
				t.Fatalf("AuthorizeURL: %v", err)
			}
			if n := count.Load(); n != 1 {
				t.Fatalf("the provider was asked %d times, want 1", n)
			}
		})
	}

	t.Run("a failure is not retried inside the floor", func(t *testing.T) {
		t.Parallel()

		var healthy atomic.Bool
		srv, count := newDiscoveryServer(t, func(w http.ResponseWriter, _ *http.Request, base string) {
			if !healthy.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			serveDoc(t, w, discoveryDoc(base))
		})
		v := newTestOIDC(t, srv.URL)
		clk := newStepClock()
		v.clock = clk

		refused := func(step string) {
			t.Helper()
			if _, err := v.AuthorizeURL("s", "n", "c"); !errors.Is(err, ErrOIDCDiscovery) {
				t.Fatalf("%s: %v, want %v", step, err, ErrOIDCDiscovery)
			}
		}
		refused("first call")
		healthy.Store(true)
		clk.Advance(refetchFloor - time.Second)
		refused("inside the floor")
		if n := count.Load(); n != 1 {
			t.Fatalf("asked %d times inside the floor, want 1", n)
		}

		clk.Advance(time.Second)
		for range 2 {
			if _, err := v.AuthorizeURL("s", "n", "c"); err != nil {
				t.Fatalf("after the floor: %v", err)
			}
		}
		// Two: the failure and the one success, which is then cached.
		if n := count.Load(); n != 2 {
			t.Fatalf("asked %d times, want 2", n)
		}
	})
}

func TestOIDCAuthorizeURL(t *testing.T) {
	t.Parallel()

	srv, _ := newDiscoveryServer(t, func(w http.ResponseWriter, _ *http.Request, base string) {
		doc := discoveryDoc(base)
		doc["authorization_endpoint"] = base + "/authorize?tenant=a"
		serveDoc(t, w, doc)
	})

	got, err := newTestOIDC(t, srv.URL).AuthorizeURL("st&ate", "non ce", "chal")
	if err != nil {
		t.Fatalf("AuthorizeURL: %v", err)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parse %q: %v", got, err)
	}
	if base := u.Scheme + "://" + u.Host + u.Path; base != srv.URL+"/authorize" {
		t.Fatalf("authorization endpoint %q, want %q", base, srv.URL+"/authorize")
	}

	want := url.Values{
		"tenant":                {"a"},
		"response_type":         {"code"},
		"client_id":             {oidcTestClientID},
		"redirect_uri":          {oidcTestRedirect},
		"scope":                 {"openid email"},
		"state":                 {"st&ate"},
		"nonce":                 {"non ce"},
		"code_challenge":        {"chal"},
		"code_challenge_method": {"S256"},
	}
	if enc := u.Query().Encode(); enc != want.Encode() {
		t.Fatalf("query %q, want %q", enc, want.Encode())
	}
}

func TestNewOIDCRefusesAnUnusableConfiguration(t *testing.T) {
	t.Parallel()

	good := OIDCConfig{Issuer: "https://id.example.com", ClientID: oidcTestClientID, RedirectURL: oidcTestRedirect}
	tests := []struct {
		name string
		edit func(*OIDCConfig)
	}{
		{name: "no issuer", edit: func(c *OIDCConfig) { c.Issuer = "" }},
		{name: "issuer not https", edit: func(c *OIDCConfig) { c.Issuer = "http://id.example.com" }},
		{name: "issuer with a query", edit: func(c *OIDCConfig) { c.Issuer += "?a=b" }},
		{name: "no client ID", edit: func(c *OIDCConfig) { c.ClientID = "" }},
		{name: "no redirect URL", edit: func(c *OIDCConfig) { c.RedirectURL = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := good
			tt.edit(&cfg)
			if _, err := NewOIDC(cfg); err == nil {
				t.Fatal("NewOIDC accepted it")
			}
		})
	}

	v, err := NewOIDC(good)
	if err != nil {
		t.Fatalf("NewOIDC(good): %v", err)
	}
	if v.client.Timeout != fetchTimeout {
		t.Fatalf("outbound timeout %s, want %s", v.client.Timeout, fetchTimeout)
	}
}

// tokenRequest is what the fake token endpoint was sent.
type tokenRequest struct {
	method      string
	contentType string
	user        string
	password    string
	basic       bool
	form        url.Values
}

func TestOIDCExchange(t *testing.T) {
	t.Parallel()

	// Both carry characters RFC 6749 §2.3.1 requires be form-encoded before
	// they go into a Basic header.
	const secret = "s3cret+with:reserved/characters&=0123"

	answer := func(status int, body string) func(http.ResponseWriter, *http.Request, string) {
		return func(w http.ResponseWriter, _ *http.Request, _ string) {
			w.WriteHeader(status)
			if _, err := io.WriteString(w, body); err != nil {
				t.Errorf("write the token response: %v", err)
			}
		}
	}
	const good = `{"access_token":"discarded","token_type":"Bearer","id_token":"the.id.token"}`

	tests := []struct {
		name    string
		secret  string
		serve   func(http.ResponseWriter, *http.Request, string)
		wantErr bool
	}{
		{name: "confidential client uses Basic", secret: secret, serve: answer(http.StatusOK, good)},
		{name: "public client sends no secret", serve: answer(http.StatusOK, good)},
		{name: "non-200", serve: answer(http.StatusBadRequest, `{"error":"provider-authored-text","id_token":"the.id.token"}`), wantErr: true},
		{name: "no id_token", serve: answer(http.StatusOK, `{"access_token":"provider-authored-text"}`), wantErr: true},
		{name: "not JSON", serve: answer(http.StatusOK, "provider-authored-text"), wantErr: true},
		{name: "body over 64 KiB", serve: answer(http.StatusOK, `{"id_token":"`+strings.Repeat("a", int(maxKeySetBytes))+`"}`), wantErr: true},
		{name: "3xx refused", serve: func(w http.ResponseWriter, r *http.Request, base string) {
			// The target answers well, so only the refusal to follow can fail this.
			if r.URL.Path == "/token" {
				http.Redirect(w, r, base+"/moved", http.StatusTemporaryRedirect)
				return
			}
			answer(http.StatusOK, good)(w, r, base)
		}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var sent atomic.Pointer[tokenRequest]
			srv, _ := newDiscoveryServer(t, func(w http.ResponseWriter, r *http.Request, base string) {
				if r.URL.Path == discoveryPath {
					serveDoc(t, w, discoveryDoc(base))
					return
				}
				if r.URL.Path == "/token" {
					if err := r.ParseForm(); err != nil {
						t.Errorf("parse the token request: %v", err)
					}
					got := &tokenRequest{method: r.Method, contentType: r.Header.Get("Content-Type"), form: r.PostForm}
					got.user, got.password, got.basic = r.BasicAuth()
					sent.Store(got)
				}
				tt.serve(w, r, base)
			})
			v, err := NewOIDC(OIDCConfig{
				Issuer:       srv.URL,
				ClientID:     oidcTestClientID,
				ClientSecret: []byte(tt.secret),
				RedirectURL:  oidcTestRedirect,
			})
			if err != nil {
				t.Fatalf("NewOIDC: %v", err)
			}

			raw, err := v.Exchange(context.Background(), "the-code", "the-verifier")
			if tt.wantErr {
				if !errors.Is(err, ErrOIDCExchange) || raw != "" {
					t.Fatalf("Exchange = %q, %v; want no token and %v", raw, err, ErrOIDCExchange)
				}
				for _, forbidden := range []string{"provider-authored-text", "the-code", "the-verifier", "the.id.token", srv.URL} {
					if strings.Contains(err.Error(), forbidden) {
						t.Fatalf("the error carries %q: %v", forbidden, err)
					}
				}
				return
			}
			if err != nil || raw != "the.id.token" {
				t.Fatalf("Exchange = %q, %v", raw, err)
			}

			got := sent.Load()
			if got == nil {
				t.Fatal("the token endpoint was not called")
			}
			if got.method != http.MethodPost || got.contentType != "application/x-www-form-urlencoded" {
				t.Fatalf("sent %s %q", got.method, got.contentType)
			}
			want := url.Values{
				"grant_type":    {"authorization_code"},
				"code":          {"the-code"},
				"redirect_uri":  {oidcTestRedirect},
				"code_verifier": {"the-verifier"},
				"client_id":     {oidcTestClientID},
			}
			if got.form.Encode() != want.Encode() {
				t.Fatalf("form %q, want %q", got.form.Encode(), want.Encode())
			}
			if tt.secret == "" {
				if got.basic {
					t.Fatal("a public client sent Basic credentials")
				}
				return
			}
			if !got.basic || got.user != url.QueryEscape(oidcTestClientID) || got.password != url.QueryEscape(tt.secret) {
				t.Fatalf("Basic credentials are not the form-encoded client ID and secret (present: %t)", got.basic)
			}
		})
	}
}

func TestOIDCVerifyIDToken(t *testing.T) {
	t.Parallel()

	key := signingKey(t, 0)
	other := signingKey(t, 1)
	clk := newStepClock()
	now := clk.Now().Unix()

	srv, _ := newDiscoveryServer(t, func(w http.ResponseWriter, r *http.Request, base string) {
		if r.URL.Path == discoveryPath {
			serveDoc(t, w, discoveryDoc(base))
			return
		}
		if _, err := io.WriteString(w, keySetJSON(jwkFor(t, "k1", &key.PublicKey))); err != nil {
			t.Errorf("serve the key set: %v", err)
		}
	})

	const nonce = "the-attempt-nonce"
	// claims is a good token's payload with edits applied; nil removes a member.
	claims := func(edits map[string]any) string {
		set := map[string]any{
			"iss":            srv.URL,
			"aud":            oidcTestClientID,
			"exp":            now + 300,
			"iat":            now,
			"nonce":          nonce,
			"sub":            "subject-1",
			"email":          "Operator@Example.com",
			"email_verified": true,
			"amr":            []string{"pwd", "passkey"},
			"session_expiry": now + 3600,
		}
		for k, val := range edits {
			if val == nil {
				delete(set, k)
				continue
			}
			set[k] = val
		}
		b, err := json.Marshal(set)
		if err != nil {
			t.Fatalf("marshal the claims: %v", err)
		}
		return string(b)
	}
	signed := func(edits map[string]any) string { return mint(t, key, joseRS256, claims(edits)) }

	full := OIDCIdentity{
		Subject:       "subject-1",
		Email:         "operator@example.com",
		AMR:           []string{"pwd", "passkey"},
		SessionExpiry: time.Unix(now+3600, 0),
	}
	noEmail := full
	noEmail.Email = ""
	noSessionExpiry := full
	noSessionExpiry.SessionExpiry = time.Time{}

	tests := []struct {
		name    string
		token   string
		nonce   string
		want    OIDCIdentity
		wantErr error
	}{
		{name: "good token", token: signed(nil), want: full},
		{name: "several audiences with azp", token: signed(map[string]any{"aud": []string{"x", oidcTestClientID}, "azp": oidcTestClientID}), want: full},
		{name: "expired inside the leeway", token: signed(map[string]any{"exp": now - 30}), want: full},
		{name: "email_verified false", token: signed(map[string]any{"email_verified": false}), want: noEmail},
		{name: "email_verified absent", token: signed(map[string]any{"email_verified": nil}), want: noEmail},
		{name: "email_verified as a string", token: signed(map[string]any{"email_verified": "true"}), want: noEmail},
		{name: "no session_expiry", token: signed(map[string]any{"session_expiry": nil}), want: noSessionExpiry},

		{name: "wrong iss", token: signed(map[string]any{"iss": "https://other.example"}), wantErr: ErrOIDCToken},
		{name: "wrong aud", token: signed(map[string]any{"aud": "someone-else"}), wantErr: ErrOIDCToken},
		{name: "several audiences without azp", token: signed(map[string]any{"aud": []string{"x", oidcTestClientID}}), wantErr: ErrOIDCToken},
		{name: "several audiences with another azp", token: signed(map[string]any{"aud": []string{"x", oidcTestClientID}, "azp": "x"}), wantErr: ErrOIDCToken},
		{name: "expired", token: signed(map[string]any{"exp": now - 61}), wantErr: ErrOIDCToken},
		{name: "no exp", token: signed(map[string]any{"exp": nil}), wantErr: ErrOIDCToken},
		{name: "iat in the future", token: signed(map[string]any{"iat": now + 61}), wantErr: ErrOIDCToken},
		{name: "wrong nonce", token: signed(map[string]any{"nonce": "another"}), wantErr: ErrOIDCToken},
		{name: "no nonce", token: signed(map[string]any{"nonce": nil}), wantErr: ErrOIDCToken},
		{name: "no nonce expected or sent", token: signed(map[string]any{"nonce": nil}), nonce: "none", wantErr: ErrOIDCToken},
		{name: "no sub", token: signed(map[string]any{"sub": nil}), wantErr: ErrOIDCToken},
		{name: "session_expiry not an integer", token: signed(map[string]any{"session_expiry": "soon"}), wantErr: ErrOIDCToken},
		{name: "amr missing a required value", token: signed(map[string]any{"amr": []string{"pwd"}}), wantErr: ErrOIDCMethod},
		{name: "no amr", token: signed(map[string]any{"amr": nil}), wantErr: ErrOIDCMethod},
		{name: "alg none", token: mint(t, key, `{"alg":"none","kid":"k1"}`, claims(nil)), wantErr: ErrOIDCToken},
		{name: "HS256 with the public key", token: mintHS256(t, &key.PublicKey, `{"alg":"HS256","kid":"k1"}`, claims(nil)), wantErr: ErrOIDCToken},
		{name: "unknown kid", token: mint(t, key, `{"alg":"RS256","kid":"k9"}`, claims(nil)), wantErr: ErrOIDCToken},
		{name: "signed by another key", token: mint(t, other, joseRS256, claims(nil)), wantErr: ErrOIDCToken},
		{name: "not a JWS", token: "nonsense", wantErr: ErrOIDCToken},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// A verifier per row, so one row's unknown kid cannot spend the
			// refetch floor another row needs.
			v, err := NewOIDC(OIDCConfig{
				Issuer:      srv.URL,
				ClientID:    oidcTestClientID,
				RedirectURL: oidcTestRedirect,
				RequiredAMR: []string{"passkey"},
			})
			if err != nil {
				t.Fatalf("NewOIDC: %v", err)
			}
			v.clock = clk

			expected := nonce
			if tt.nonce == "none" {
				expected = ""
			}
			got, err := v.VerifyIDToken(tt.token, expected)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("VerifyIDToken: %v, want %v", err, tt.wantErr)
				}
				if !reflect.DeepEqual(got, OIDCIdentity{}) {
					t.Fatalf("a refusal returned the identity %+v", got)
				}
				for _, forbidden := range []string{"subject-1", "example.com", nonce, srv.URL, tt.token} {
					if strings.Contains(err.Error(), forbidden) {
						t.Fatalf("the error carries %q: %v", forbidden, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("VerifyIDToken: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("identity %+v, want %+v", got, tt.want)
			}
		})
	}
}
