package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nctiggy/claude-remote-session-webhook/internal/auth"
	"github.com/nctiggy/claude-remote-session-webhook/internal/session"
)

var statusSessionsRoute = Route{http.MethodGet, "/status/sessions"}

func readSessionEntries(t *testing.T, rec *httptest.ResponseRecorder) []map[string]string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /status/sessions = %d (%s); want 200", rec.Code, rec.Body.String())
	}
	var body map[string][]map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if len(body) != 1 || body["sessions"] == nil {
		t.Fatalf("body = %s; want exactly a sessions array", rec.Body.String())
	}
	return body["sessions"]
}

func TestStatusSessionsGivesTheReaderTheOperatorsSessionsAndFiveFields(t *testing.T) {
	t.Parallel()
	s := newReaderServer(t)
	s.fixture.plant(t, session.Session{State: session.StateRunning, Name: "alpha", WorkDir: s.fixture.root})
	s.fixture.plant(t, session.Session{State: session.StateFailed, Name: "beta", WorkDir: s.fixture.root})

	rec := readerCall(t, s, http.MethodGet, "/status/sessions", nil, testTime)
	entries := readSessionEntries(t, rec)

	owned := s.fixture.mgr.List(auth.CallerOperator)
	if len(entries) != 2 || len(owned) != 2 {
		t.Fatalf("entries = %d, owned = %d; want 2 and 2", len(entries), len(owned))
	}
	want := []string{"created_at", "harness", "id", "name", "state"}
	for _, e := range entries {
		var keys []string
		for k := range e {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if !slices.Equal(keys, want) {
			t.Errorf("fields = %v; want exactly %v", keys, want)
		}
	}
	for _, o := range owned {
		if o.WorkDir != "" && strings.Contains(rec.Body.String(), o.WorkDir) {
			t.Errorf("the response carries a work directory: %s", rec.Body.String())
		}
	}
	trail := s.sink.String()
	if !strings.Contains(trail, `"host.sessions"`) || !strings.Contains(trail, `"caller":"status-reader"`) {
		t.Errorf("trail = %s; want host.sessions by status-reader", trail)
	}
}

// An adopted session's token is handed out once. Reading this list, with either
// key, must leave it there to be claimed.
func TestStatusSessionsLeavesAPendingTokenPending(t *testing.T) {
	t.Parallel()
	s := newReaderServer(t)
	s.fixture.plant(t, session.Session{State: session.StateRunning, CredentialPending: true})

	if got := len(readSessionEntries(t, readerCall(t, s, http.MethodGet, "/status/sessions", nil, testTime))); got != 1 {
		t.Fatalf("entries = %d; want 1", got)
	}
	req := httptest.NewRequest(http.MethodGet, "/status/sessions", nil)
	signRequest(t, req, nil, testTime.Add(time.Second))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	readSessionEntries(t, rec)

	owned := s.fixture.mgr.List(auth.CallerOperator)
	if len(owned) != 1 || !owned[0].CredentialPending {
		t.Fatalf("after listing, the adopted session is no longer pending: %d sessions", len(owned))
	}
	claimed, err := s.fixture.mgr.ClaimPending(auth.CallerOperator)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("ClaimPending = %d tokens, %v; want the one still waiting", len(claimed), err)
	}
}

func TestStatusSessionsIsAnEmptyArrayWithNone(t *testing.T) {
	t.Parallel()
	s := newReaderServer(t)
	rec := readerCall(t, s, http.MethodGet, "/status/sessions", nil, testTime)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"sessions":[]}` {
		t.Errorf("body = %s; want an empty array", got)
	}
}

func TestStatusSessionsRefusesWhatIsNotASignedGET(t *testing.T) {
	t.Parallel()
	s := newReaderServer(t)
	s.fixture.plant(t, session.Session{State: session.StateRunning, Name: "alpha", WorkDir: s.fixture.root})

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/status/sessions", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("unsigned = %d; want 401", rec.Code)
	}
	for i, m := range []string{http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		rec := readerCall(t, s, m, "/status/sessions", nil, testTime.Add(time.Duration(i)*time.Second))
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), `"sessions"`) {
			t.Errorf("%s = %d %s; want a refusal", m, rec.Code, rec.Body.String())
		}
	}
}
