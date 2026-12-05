package access

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
