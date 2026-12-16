package connector

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testSecret = "0123456789abcdef0123456789abcdef-the-shared-secret"

const goodState = `{"name":"crswd-mcp","kill":false,"sign_ins":1,"open_sessions":3,"settings":[
{"key":"max_sessions","label":"Open sessions at once","value":16,"min":1,"max":200},
{"key":"starts_per_hour","label":"Starts an hour","value":60,"min":1,"max":10000}]}`

// recomputes is the connector's side of the contract, written out again rather
// than calling auth.Sign, so the test fails if the client and the scheme drift.
func recomputes(method, path string, ts int64, body []byte) string {
	payload := method + "\n" + path + "\n" + strconv.FormatInt(ts, 10) + "." + string(body)
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write([]byte(payload))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func newClient(t *testing.T, url string) *Client {
	t.Helper()
	c, err := New(url, []byte(testSecret))
	if err != nil {
		t.Fatalf("New(%q): %v", url, err)
	}
	return c
}

// say writes a response body, and fails the test where the write fails.
func say(t *testing.T, w io.Writer, body string) {
	t.Helper()
	if _, err := io.WriteString(w, body); err != nil {
		t.Errorf("write the response: %v", err)
	}
}

type seen struct {
	method, path, actor, contentType string
	body                             []byte
	sigOK, tsOK                      bool
}

func verifyingServer(t *testing.T, answer string, got *atomic.Pointer[seen]) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read the request body: %v", err)
		}
		ts, tsErr := strconv.ParseInt(r.Header.Get("X-CRSW-Timestamp"), 10, 64)
		s := &seen{
			method: r.Method, path: r.URL.EscapedPath(), actor: r.Header.Get("X-CRSW-Actor"),
			contentType: r.Header.Get("Content-Type"), body: body,
			tsOK: tsErr == nil && time.Since(time.Unix(ts, 0)) < 5*time.Second,
		}
		s.sigOK = tsErr == nil && hmac.Equal([]byte(recomputes(r.Method, r.URL.EscapedPath(), ts, body)), []byte(r.Header.Get("X-CRSW-Signature")))
		got.Store(s)
		if !s.sigOK {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		say(t, w, answer)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRequestsAreSignedAsTheContractSays(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tests := []struct {
		name       string
		call       func(*Client) (State, error)
		wantMethod string
		wantBody   string
		wantActor  string
	}{
		{"get", func(c *Client) (State, error) { return c.State(ctx) }, "GET", "", ""},
		{"kill on", func(c *Client) (State, error) { return c.SetKill(ctx, true, "craig@example.com") }, "POST", `{"action":"kill_on"}`, "craig@example.com"},
		{"kill off", func(c *Client) (State, error) { return c.SetKill(ctx, false, "") }, "POST", `{"action":"kill_off"}`, ""},
		{"values", func(c *Client) (State, error) {
			return c.SetValues(ctx, map[string]int64{"starts_per_hour": 60, "max_sessions": 16}, "craig@example.com")
		}, "POST", `{"action":"set","values":{"max_sessions":16,"starts_per_hour":60}}`, "craig@example.com"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var got atomic.Pointer[seen]
			srv := verifyingServer(t, goodState, &got)
			st, err := tc.call(newClient(t, srv.URL))
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			s := got.Load()
			if s == nil {
				t.Fatal("the server saw no request")
			}
			if !s.sigOK || !s.tsOK {
				t.Errorf("signature ok=%t timestamp ok=%t; the MAC the connector recomputes did not match", s.sigOK, s.tsOK)
			}
			if s.method != tc.wantMethod || s.path != "/local/admin" || string(s.body) != tc.wantBody || s.actor != tc.wantActor {
				t.Errorf("saw %s %s body %q actor %q", s.method, s.path, s.body, s.actor)
			}
			if tc.wantBody != "" && s.contentType != "application/json" {
				t.Errorf("content type %q", s.contentType)
			}
			if st.Name != "crswd-mcp" || len(st.Settings) != 2 || st.OpenSessions != 3 {
				t.Errorf("state %+v", st)
			}
		})
	}
}

func TestTheTimestampNeverRepeats(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var sigs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sigs = append(sigs, r.Header.Get("X-CRSW-Signature"))
		mu.Unlock()
		say(t, w, goodState)
	}))
	t.Cleanup(srv.Close)

	c := newClient(t, srv.URL)
	frozen := time.Unix(1_700_000_000, 0)
	c.now = func() time.Time { return frozen }
	for range 3 {
		if _, err := c.State(context.Background()); err != nil {
			t.Fatalf("State: %v", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if sigs[0] == sigs[1] || sigs[1] == sigs[2] || sigs[0] == sigs[2] {
		t.Errorf("two requests in one second signed identically, which the connector refuses as a replay: %v", sigs)
	}
}

func TestAnswersTheClientWillNotAccept(t *testing.T) {
	t.Parallel()

	many := func(n int) string {
		var parts []string
		for i := range n {
			parts = append(parts, fmt.Sprintf(`{"key":"k%d","label":"L","value":1,"min":1,"max":2}`, i))
		}
		return `{"name":"c","kill":false,"sign_ins":0,"open_sessions":0,"settings":[` + strings.Join(parts, ",") + `]}`
	}
	one := func(setting string) string {
		return `{"name":"c","kill":false,"sign_ins":0,"open_sessions":0,"settings":[` + setting + `]}`
	}

	tests := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"oversized body", 200, `{"name":"c","pad":"` + strings.Repeat("x", MaxBody) + `"}`, ErrBadResponse},
		{"not json", 200, `<html>`, ErrBadResponse},
		{"empty", 200, ``, ErrBadResponse},
		{"unknown field", 200, `{"name":"c","kill":false,"sign_ins":0,"open_sessions":0,"settings":[],"extra":1}`, ErrBadResponse},
		{"trailing document", 200, goodState + goodState, ErrBadResponse},
		{"wrong type", 200, `{"name":"c","kill":"no","sign_ins":0,"open_sessions":0,"settings":[]}`, ErrBadResponse},
		{"fractional value", 200, one(`{"key":"a","label":"L","value":1.5,"min":1,"max":2}`), ErrBadResponse},
		{"seventeen settings", 200, many(17), ErrBadResponse},
		{"missing name", 200, `{"kill":false,"sign_ins":0,"open_sessions":0,"settings":[]}`, ErrBadResponse},
		{"negative count", 200, `{"name":"c","kill":false,"sign_ins":-1,"open_sessions":0,"settings":[]}`, ErrBadResponse},
		{"key starts with digit", 200, one(`{"key":"1a","label":"L","value":1,"min":1,"max":2}`), ErrBadResponse},
		{"key upper case", 200, one(`{"key":"Abc","label":"L","value":1,"min":1,"max":2}`), ErrBadResponse},
		{"key with a dash", 200, one(`{"key":"a-b","label":"L","value":1,"min":1,"max":2}`), ErrBadResponse},
		{"key forty one long", 200, one(`{"key":"a` + strings.Repeat("b", 40) + `","label":"L","value":1,"min":1,"max":2}`), ErrBadResponse},
		{"duplicate key", 200, one(`{"key":"a","label":"L","value":1,"min":1,"max":2},{"key":"a","label":"M","value":1,"min":1,"max":2}`), ErrBadResponse},
		{"label too long", 200, one(`{"key":"a","label":"` + strings.Repeat("l", 61) + `","value":1,"min":1,"max":2}`), ErrBadResponse},
		{"label empty", 200, one(`{"key":"a","label":"","value":1,"min":1,"max":2}`), ErrBadResponse},
		{"label with a newline", 200, one(`{"key":"a","label":"a\nb","value":1,"min":1,"max":2}`), ErrBadResponse},
		{"value below min", 200, one(`{"key":"a","label":"L","value":0,"min":1,"max":2}`), ErrBadResponse},
		{"value above max", 200, one(`{"key":"a","label":"L","value":3,"min":1,"max":2}`), ErrBadResponse},
		{"min above max", 200, one(`{"key":"a","label":"L","value":2,"min":3,"max":1}`), ErrBadResponse},
		{"unauthorized", 401, `{"error":"unauthorized"}`, ErrRejected},
		{"bad request", 400, `{"error":"a sentence"}`, ErrRejected},
		{"server error", 500, `boom`, ErrRejected},
		{"sixteen settings is allowed", 200, many(16), nil},
		{"label of sixty is allowed", 200, one(`{"key":"a","label":"` + strings.Repeat("l", 60) + `","value":2,"min":1,"max":2}`), nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				say(t, w, tc.body)
			}))
			t.Cleanup(srv.Close)

			_, err := newClient(t, srv.URL).State(context.Background())
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	t.Parallel()

	var hit atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit.Store(true)
		say(t, w, goodState)
	}))
	t.Cleanup(elsewhere.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/local/admin", http.StatusFound)
	}))
	t.Cleanup(srv.Close)

	_, err := newClient(t, srv.URL).State(context.Background())
	if !errors.Is(err, ErrRejected) {
		t.Errorf("got %v, want a refusal", err)
	}
	if hit.Load() {
		t.Error("the redirect was followed, carrying a signed request to a host nobody chose")
	}
}

func TestADownConnectorIsUnreachableAndSaysNothingElse(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()

	_, err := newClient(t, url).State(context.Background())
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("the error carries the address: %v", err)
	}
}

func TestASlowConnectorIsCutOff(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(func() { close(release); srv.Close() })

	c := newClient(t, srv.URL)
	c.http.Timeout = 50 * time.Millisecond
	if _, err := c.State(context.Background()); !errors.Is(err, ErrUnreachable) {
		t.Errorf("got %v", err)
	}
	if Timeout != 3*time.Second {
		t.Errorf("the cap is 3s, got %s", Timeout)
	}
}

func TestNoErrorCarriesTheSecretOrASignature(t *testing.T) {
	t.Parallel()

	var sig atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sig.Store(r.Header.Get("X-CRSW-Signature"))
		w.WriteHeader(http.StatusBadRequest)
		say(t, w, `{"error":"`+testSecret+`"}`)
	}))
	t.Cleanup(srv.Close)

	ctx := context.Background()
	c := newClient(t, srv.URL)
	calls := map[string]func() error{
		"state":  func() error { _, err := c.State(ctx); return err },
		"kill":   func() error { _, err := c.SetKill(ctx, true, "a"); return err },
		"values": func() error { _, err := c.SetValues(ctx, map[string]int64{"a": 1}, "a"); return err },
	}
	for name, call := range calls {
		err := call()
		if err == nil {
			t.Fatalf("%s: no error", name)
		}
		s, ok := sig.Load().(string)
		if !ok {
			t.Fatalf("%s: the server saw no request", name)
		}
		if strings.Contains(err.Error(), testSecret) || (s != "" && strings.Contains(err.Error(), s)) {
			t.Errorf("%s: error leaks: %v", name, err)
		}
	}
}

func TestNewHoldsTheLoopbackRuleAndNeedsASecret(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, url string
		secret    string
		ok        bool
	}{
		{"loopback v4", "http://127.0.0.1:8770", testSecret, true},
		{"localhost", "http://localhost:8770", testSecret, true},
		{"loopback v6", "http://[::1]:8770", testSecret, true},
		{"off host", "http://192.168.1.5:8770", testSecret, false},
		{"https", "https://127.0.0.1:8770", testSecret, false},
		{"no secret", "http://127.0.0.1:8770", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := New(tc.url, []byte(tc.secret))
			if (err == nil) != tc.ok {
				t.Errorf("err %v, want ok=%t", err, tc.ok)
			}
		})
	}
}

func TestActorsAreCleanedNotRepaired(t *testing.T) {
	t.Parallel()

	tests := []struct{ name, in, want string }{
		{"plain", "craig@example.com", "craig@example.com"},
		{"empty", "", ""},
		{"too long", strings.Repeat("a", MaxActor+1), ""},
		{"at the limit", strings.Repeat("a", MaxActor), strings.Repeat("a", MaxActor)},
		{"control", "a\r\nX-Evil: 1", ""},
		{"non ascii", "crãïg", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := cleanActor(tc.in); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValuesRefuseAKeyOutsideTheContract(t *testing.T) {
	t.Parallel()

	c := newClient(t, "http://127.0.0.1:1")
	if _, err := c.SetValues(context.Background(), map[string]int64{"Bad Key": 1}, ""); err == nil || errors.Is(err, ErrUnreachable) {
		t.Errorf("got %v, want a refusal before any request is made", err)
	}
}
