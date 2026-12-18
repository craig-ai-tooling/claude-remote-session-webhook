package httpapi

// status.go is GET /status on the signed API door: one host-wide, read-only answer
// to "is this daemon healthy enough to hand work to".
//
// # What it must never carry
//
// Counts and words, nothing else. No session id, token, name, work directory or
// prompt, and no account, path or CLI output in a login's detail. It is host-wide
// where GET /sessions is scoped to the caller, which is safe only because a count
// names nobody.
//
// # What it must never do
//
// Change anything. It does not call ClaimPending (listing does, and that mints
// credentials), captures no pane, and asks about a login only through
// authStateCached, which shares the header pill's 60 second cache, so a poller
// costs at most one `auth status` exec a minute per harness.

import (
	"net/http"

	"github.com/nctiggy/claude-remote-session-webhook/internal/buildinfo"
	"github.com/nctiggy/claude-remote-session-webhook/internal/harness"
	"github.com/nctiggy/claude-remote-session-webhook/internal/session"
)

const (
	statusOK        = "ok"
	statusAttention = "attention"
	statusUnknown   = "unknown"
)

// statusSessions counts the host's sessions by display state, from the records
// alone (Manager.DisplayCounts). Idle is always 0: the idle state was withdrawn
// in milestone 15 and the key stays so a client's shape does not change if it
// returns. NeedsAuth is likewise record-derived and so 0 today: it is detected
// from pane text, which this route does not capture.
type statusSessions struct {
	Running   int `json:"running"`
	Idle      int `json:"idle"`
	NeedsAuth int `json:"needs_auth"`
	Total     int `json:"total"`
}

type statusLogin struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

type statusResponse struct {
	Sessions statusSessions `json:"sessions"`
	Logins   []statusLogin  `json:"logins"`
	Overall  string         `json:"overall"`
	Version  string         `json:"version"`
}

// loginStatus maps authState onto the route's vocabulary. The details are fixed
// strings authored here, never text the CLI produced.
func loginStatus(name string, st authState) statusLogin {
	switch st {
	case authOK:
		return statusLogin{Name: name, Status: statusOK, Detail: "signed in"}
	case authBad:
		return statusLogin{Name: name, Status: statusAttention, Detail: "signed out"}
	default:
		return statusLogin{Name: name, Status: statusUnknown, Detail: "could not check"}
	}
}

// statusLogins lists the logins this daemon depends on: Claude always, Codex only
// when the daemon was set up to offer it (an auth cache exists for it). It execs
// no gh or op, so neither is listed.
func (s *Server) statusLogins(r *http.Request) []statusLogin {
	logins := []statusLogin{loginStatus("claude", s.authStateCached(r.Context(), harness.Claude))}
	if s.authCaches[harness.Codex] != nil {
		logins = append(logins, loginStatus("codex", s.authStateCached(r.Context(), harness.Codex)))
	}
	return logins
}

// hostStatus serves GET /status.
func (s *Server) hostStatus(w http.ResponseWriter, r *http.Request) {
	counts := s.sessions.DisplayCounts(s.clock.Now())
	total := 0
	for _, n := range counts {
		total += n
	}

	logins := s.statusLogins(r)
	overall := statusOK
	for _, l := range logins {
		if l.Status != statusOK {
			overall = statusAttention
		}
	}

	s.writeJSON(w, r, http.StatusOK, statusResponse{
		Sessions: statusSessions{
			Running:   counts[session.DisplayRunning],
			Idle:      0,
			NeedsAuth: counts[session.DisplayNeedsAuth],
			Total:     total,
		},
		Logins:  logins,
		Overall: overall,
		Version: buildinfo.Version,
	})
}
