package httpapi

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nctiggy/claude-remote-session-webhook/internal/audit"
	"github.com/nctiggy/claude-remote-session-webhook/internal/auth"
)

const testReaderSecret = "test-only-reader-secret-32-bytes!"

// newReaderServer is a server with both keys configured.
func newReaderServer(t *testing.T) *testServer {
	t.Helper()
	cfg := testConfig(loopbackListen)
	cfg.StatusSecret = []byte(testReaderSecret)
	authn, err := testAuth(t).WithStatusSecret(cfg.StatusSecret)
	if err != nil {
		t.Fatalf("WithStatusSecret: %v", err)
	}
	buf := &syncSink{}
	fixture := newSessionFixture(t)
	s, err := newServer(cfg, net.Listen, authn, testBrowser(),
		audit.NewTo(buf, func() time.Time { return testTime }), fixture.mgr,
		testLimiter(t, cfg.CreateRatePerMin, fixedClock{at: testTime}))
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	pinClock(s)
	ts := &testServer{Server: s, sink: buf, fixture: fixture}
	s.report = func(err error) { ts.failed = append(ts.failed, err) }
	return ts
}

func signWith(t *testing.T, secret []byte, r *http.Request, body []byte, at time.Time) {
	t.Helper()
	ts := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(r.Method + "\n" + r.URL.EscapedPath() + "\n" + ts + "." + string(body)))
	r.Header.Set(auth.HeaderTimestamp, ts)
	r.Header.Set(auth.HeaderSignature, "sha256="+hex.EncodeToString(mac.Sum(nil)))
}

func readerCall(t *testing.T, s *testServer, method, path string, body []byte, at time.Time) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	signWith(t, []byte(testReaderSecret), req, body, at)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestStatusReaderMayReadStatus(t *testing.T) {
	t.Parallel()
	s := newReaderServer(t)
	rec := readerCall(t, s, http.MethodGet, "/status", nil, testTime)
	decodeStatus(t, rec)
	if !strings.Contains(s.sink.String(), `"caller":"status-reader"`) {
		t.Errorf("trail does not name the reader: %s", s.sink.String())
	}
}

// TestStatusReaderIsForbiddenEverywhereElse sweeps the real router: every route
// but the two status reads is a 403 for the reader key, with a valid signature, and the
// handler behind it never runs.
func TestStatusReaderIsForbiddenEverywhereElse(t *testing.T) {
	t.Parallel()
	s := newReaderServer(t)
	for i, route := range s.Routes() {
		if route == statusRoute || route == statusSessionsRoute {
			continue
		}
		path := pathFor(route)
		body := bodyFor(s.fixture, route)
		rec := readerCall(t, s, route.Method, path, body, testTime.Add(time.Duration(i)*time.Second))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s as reader = %d (%s); want 403", route, rec.Code, rec.Body.String())
		}
		if rec.Body.String() != string(bodyForbidden) {
			t.Errorf("%s as reader body = %q; want the uniform forbidden body", route, rec.Body.String())
		}
	}
	if got := len(s.fixture.mgr.List(auth.CallerOperator)); got != 0 {
		t.Errorf("reader's refused requests left %d sessions behind; want 0", got)
	}
	trail := s.sink.String()
	if !strings.Contains(trail, reasonScopeStatusOnly) || strings.Contains(trail, testReaderSecret) {
		t.Errorf("trail must record the scope refusal and never the secret: %s", trail)
	}
}

func TestStatusReaderOtherMethodsOnStatus(t *testing.T) {
	t.Parallel()
	s := newReaderServer(t)
	for i, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := readerCall(t, s, m, "/status", nil, testTime.Add(time.Duration(i)*time.Second))
		if rec.Code == http.StatusOK {
			t.Errorf("%s /status as reader = 200; want a refusal", m)
		}
	}
}

func TestStatusReaderBadCredentialsAre401(t *testing.T) {
	t.Parallel()
	s := newReaderServer(t)

	// Unsigned.
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("unsigned = %d; want 401", rec.Code)
	}
	// Wrong key on a route the reader may not use is 401, not 403.
	req := httptest.NewRequest(http.MethodGet, "/sessions", nil)
	signWith(t, []byte("a-third-key-that-is-32-bytes-long!"), req, nil, testTime)
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("unknown key = %d; want 401", rec.Code)
	}
	// Stale.
	rec = readerCall(t, s, http.MethodGet, "/status", nil, testTime.Add(-time.Hour))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("stale = %d; want 401", rec.Code)
	}
	// Replay.
	at := testTime.Add(5 * time.Second)
	if rec = readerCall(t, s, http.MethodGet, "/status", nil, at); rec.Code != http.StatusOK {
		t.Fatalf("first use = %d; want 200", rec.Code)
	}
	if rec = readerCall(t, s, http.MethodGet, "/status", nil, at); rec.Code != http.StatusUnauthorized {
		t.Errorf("replay = %d; want 401", rec.Code)
	}
}

// The main key is unaffected by the reader key's existence.
func TestMainKeyStillOperatesWithAReaderKeyConfigured(t *testing.T) {
	t.Parallel()
	s := newReaderServer(t)
	req := httptest.NewRequest(http.MethodGet, "/sessions", nil)
	signRequest(t, req, nil, testTime)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("operator GET /sessions = %d; want 200", rec.Code)
	}
}
