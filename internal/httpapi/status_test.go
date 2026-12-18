package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nctiggy/claude-remote-session-webhook/internal/audit"
	"github.com/nctiggy/claude-remote-session-webhook/internal/buildinfo"
	"github.com/nctiggy/claude-remote-session-webhook/internal/harness"
	"github.com/nctiggy/claude-remote-session-webhook/internal/session"
)

var statusRoute = Route{http.MethodGet, "/status"}

// getStatus drives one signed GET /status. Each call needs its own timestamp,
// because the signature covers the timestamp and the body and not the path, so
// two identical empty-bodied requests at one instant are a replay.
func getStatus(t *testing.T, s *testServer, at time.Time) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, requestFor(t, s, statusRoute, at))
	return rec
}

func decodeStatus(t *testing.T, rec *httptest.ResponseRecorder) statusResponse {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /status = %d (%s); want %d", rec.Code, rec.Body.String(), http.StatusOK)
	}
	dec := json.NewDecoder(bytes.NewReader(rec.Body.Bytes()))
	dec.DisallowUnknownFields()
	var got statusResponse
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("decode %q: %v; want the documented object and nothing else", rec.Body.String(), err)
	}
	return got
}

func TestStatusRefusesWhatIsNotASignedGET(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		method string
		signed bool
	}{
		{name: "unsigned GET", method: http.MethodGet, signed: false},
		{name: "unsigned POST", method: http.MethodPost, signed: false},
		{name: "signed POST", method: http.MethodPost, signed: true},
		{name: "signed PUT", method: http.MethodPut, signed: true},
		{name: "signed DELETE", method: http.MethodDelete, signed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := newAuditedServer(t)
			req := httptest.NewRequest(tc.method, "/status", nil)
			if tc.signed {
				signRequest(t, req, nil, testTime)
			}
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s /status = %d; want %d", tc.method, rec.Code, http.StatusUnauthorized)
			}
			if strings.Contains(rec.Body.String(), "sessions") {
				t.Errorf("a refused request was answered with the status body: %q", rec.Body.String())
			}
		})
	}
}

func TestStatusReports(t *testing.T) {
	t.Parallel()

	signedIn := &fakeRelay{signedIn: true}
	signedOut := &fakeRelay{signedIn: false}
	broken := &fakeRelay{err: errors.New("exec failed")}

	for _, tc := range []struct {
		name    string
		claude  signInRelay
		codex   signInRelay
		planted []session.State
		want    statusResponse
	}{
		{
			name:    "claude ok, no codex",
			claude:  signedIn,
			planted: []session.State{session.StateRunning, session.StateStarting},
			want: statusResponse{
				Sessions: statusSessions{Running: 2, Total: 2},
				Logins:   []statusLogin{{"claude", "ok", "signed in"}},
				Overall:  "ok",
			},
		},
		{
			name:    "failed sessions count in the total only",
			claude:  signedIn,
			planted: []session.State{session.StateRunning, session.StateFailed},
			want: statusResponse{
				Sessions: statusSessions{Running: 1, Total: 2},
				Logins:   []statusLogin{{"claude", "ok", "signed in"}},
				Overall:  "ok",
			},
		},
		{
			name:   "claude signed out",
			claude: signedOut,
			want: statusResponse{
				Logins:  []statusLogin{{"claude", "attention", "signed out"}},
				Overall: "attention",
			},
		},
		{
			name:   "claude cannot be asked",
			claude: broken,
			want: statusResponse{
				Logins:  []statusLogin{{"claude", "unknown", "could not check"}},
				Overall: "attention",
			},
		},
		{
			name:   "no relay at all",
			claude: nil,
			want: statusResponse{
				Logins:  []statusLogin{{"claude", "unknown", "could not check"}},
				Overall: "attention",
			},
		},
		{
			name:   "both ok",
			claude: signedIn,
			codex:  signedIn,
			want: statusResponse{
				Logins:  []statusLogin{{"claude", "ok", "signed in"}, {"codex", "ok", "signed in"}},
				Overall: "ok",
			},
		},
		{
			name:   "codex signed out spoils overall",
			claude: signedIn,
			codex:  signedOut,
			want: statusResponse{
				Logins:  []statusLogin{{"claude", "ok", "signed in"}, {"codex", "attention", "signed out"}},
				Overall: "attention",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := newAuditedServer(t)
			if tc.claude != nil {
				s.signins[harness.Claude] = tc.claude
			}
			if tc.codex != nil {
				s.signins[harness.Codex] = tc.codex
				s.authCaches[harness.Codex] = &authCache{}
			}
			for _, st := range tc.planted {
				s.fixture.plant(t, session.Session{State: st})
			}

			got := decodeStatus(t, getStatus(t, s, testTime))
			tc.want.Version = buildinfo.Version
			if !jsonEqual(t, got, tc.want) {
				t.Errorf("GET /status = %+v; want %+v", got, tc.want)
			}
		})
	}
}

func jsonEqual(t *testing.T, a, b any) bool {
	t.Helper()
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		t.Fatalf("marshal: %v, %v", errA, errB)
	}
	return bytes.Equal(x, y)
}

// TestStatusIsHostWide plants sessions under two owners: the count is the host's,
// where GET /sessions is the caller's.
func TestStatusIsHostWide(t *testing.T) {
	t.Parallel()

	s := newAuditedServer(t)
	s.fixture.plant(t, session.Session{State: session.StateRunning})
	s.fixture.plant(t, session.Session{State: session.StateRunning, Owner: "someone-else"})

	if got := decodeStatus(t, getStatus(t, s, testTime)).Sessions; got.Total != 2 || got.Running != 2 {
		t.Errorf("sessions = %+v; want 2 running of 2 across both owners", got)
	}
}

// TestStatusNamesNoSession is the leak check: the body carries counts and fixed
// words, and none of what identifies or describes a session.
func TestStatusNamesNoSession(t *testing.T) {
	t.Parallel()

	s := newAuditedServer(t)
	s.signins[harness.Claude] = &fakeRelay{signedIn: true}
	const name = "secret-project-name"
	planted, token := s.fixture.plant(t, session.Session{State: session.StateRunning, Name: name})
	s.fixture.tmux.SetPane(planted.TmuxName(), "PROMPT-TEXT-DO-NOT-LEAK")

	body := getStatus(t, s, testTime).Body.String()
	for label, needle := range map[string]string{
		"id":       planted.ID,
		"token":    token,
		"name":     name,
		"work dir": s.fixture.repo,
		"tmux":     planted.TmuxName(),
		"pane":     "PROMPT-TEXT-DO-NOT-LEAK",
		"root":     s.fixture.root,
	} {
		if needle != "" && strings.Contains(body, needle) {
			t.Errorf("the body carries the session %s %q: %s", label, needle, body)
		}
	}
}

// TestStatusClaimsNothing is the side-effect check. GET /sessions mints a
// credential for an adopted session; this route must leave it pending.
func TestStatusClaimsNothing(t *testing.T) {
	t.Parallel()

	s := newAuditedServer(t)
	planted, _ := s.fixture.plant(t, session.Session{State: session.StateRunning, CredentialPending: true})

	getStatus(t, s, testTime)

	claimed, err := s.sessions.ClaimPending(planted.Owner)
	if err != nil {
		t.Fatalf("ClaimPending: %v", err)
	}
	if _, still := claimed[planted.ID]; !still {
		t.Errorf("GET /status claimed the adopted session's credential; it must be left for GET /sessions")
	}
}

func TestStatusAuditsUnderItsOwnAction(t *testing.T) {
	t.Parallel()

	s := newAuditedServer(t)
	getStatus(t, s, testTime)

	if !strings.Contains(s.sink.String(), `"action":"`+string(audit.ActionHostStatus)+`"`) {
		t.Errorf("trail = %q; want a %s record", s.sink.String(), audit.ActionHostStatus)
	}
}

// TestStatusSharesTheLoginCache pins the cost: repeated polls inside the TTL run
// one `auth status`, shared with the header pill, and a poll after it runs one more.
func TestStatusSharesTheLoginCache(t *testing.T) {
	t.Parallel()

	s := newAuditedServer(t)
	relay := &fakeRelay{signedIn: true}
	s.signins[harness.Claude] = relay

	getStatus(t, s, testTime)
	getStatus(t, s, testTime.Add(-1*time.Second))
	s.authStateCached(context.Background(), harness.Claude)
	if got := relay.callCount(); got != 1 {
		t.Errorf("three asks inside the TTL ran SignedIn %d times; want 1", got)
	}

	s.clock = fixedClock{at: testTime.Add(authCacheTTL + time.Second)}
	getStatus(t, s, testTime.Add(-2*time.Second))
	if got := relay.callCount(); got != 2 {
		t.Errorf("an ask after the TTL ran SignedIn %d times in all; want 2", got)
	}
}
