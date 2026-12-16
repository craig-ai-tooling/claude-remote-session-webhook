package httpapi

// connector.go is the settings page's Connector section and the two routes that
// act on it (spec 023, contracts/connector-admin.md).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/nctiggy/claude-remote-session-webhook/internal/access"
	"github.com/nctiggy/claude-remote-session-webhook/internal/audit"
	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
	"github.com/nctiggy/claude-remote-session-webhook/internal/connector"
)

// The two routes, spelled like their neighbours: the method inside the pattern,
// and both under /settings/ beside the one other route on this page that writes.
// Neither is under /dashboard/, because crswd.js intercepts forms aimed at that
// prefix and answers in a toast, and these answer with a redirect back to the
// section they were pressed on.
const (
	patternConnectorKill = "POST /settings/connector/kill"
	patternConnectorSave = "POST /settings/connector/save"
)

// sectionConnector is the section's name, and the value of ?section= that shows
// it. Like Updates it is not a group of configuration keys, so it is named here
// and not derived.
const sectionConnector = "Connector"

// The form's fields. The settings edit's `value.` and `was.` convention is
// reused so one reading of "what did the operator change" serves both pages.
const (
	fieldConnectorState = "state"
	connectorOn         = "on"
	connectorOff        = "off"
)

// connectorAPI is what the page and the two routes need of the connector, so a
// test can stand in front of it without a socket.
type connectorAPI interface {
	State(ctx context.Context) (connector.State, error)
	SetKill(ctx context.Context, on bool, actor string) (connector.State, error)
	SetValues(ctx context.Context, values map[string]int64, actor string) (connector.State, error)
}

// The refusals the two routes author, sentinels so no record carries a byte the
// caller or the connector chose.
var (
	errConnectorNotOffered = errors.New("a browser reached the connector routes on a daemon with no connector configured")
	errConnectorUnwired    = errors.New("the connector routes were reached on a daemon with no connector client behind them")
	errConnectorBadRequest = errors.New("a browser sent the connector routes a form they do not accept")
	errConnectorOutOfRange = errors.New("a browser sent a connector setting outside what the connector reported")
	errConnectorUnreached  = errors.New("the connector did not answer")
	errConnectorRefused    = errors.New("the connector refused the change")
)

// connectorPanel is the Connector section.
//
// Reachable is false until a state was read, and everything below it is the zero
// value until then. The panel is non-nil whenever the section is offered, so the
// menu can name it, and only filled in when the section is the one being shown:
// opening the page on any other section must not cost a connector round trip.
type connectorPanel struct {
	Token     string
	Reachable bool

	Name         string
	Kill         bool
	SignIns      int64
	OpenSessions int64
	Settings     []connector.Setting
}

// connectorOffered is whether this daemon has a Connector section at all. An
// empty URL is the feature off, and kubernetes mode has no host-local companion
// to talk to.
func (s *Server) connectorOffered() bool {
	return s.cfg.ConnectorURL != "" && !s.cfg.ExecutionMode.Kubernetes()
}

// connectorPanelFor composes the section. It returns nil when the section is not
// offered or no token could be minted (a form certain to be refused is not
// drawn, as with Updates), and an empty panel when the connector is down.
func (s *Server) connectorPanelFor(r *http.Request, operator *access.VerifiedOperator, shown bool) *connectorPanel {
	if !s.connectorOffered() {
		return nil
	}
	token, minted := s.mintPageToken(r, operator)
	if !minted {
		return nil
	}
	panel := &connectorPanel{Token: token}
	if !shown || s.connector == nil {
		return panel
	}

	// The client carries its own 3 s cap; this bound is the same number held on
	// the request, so a client built another way cannot hold the page longer.
	ctx, cancel := context.WithTimeout(r.Context(), connector.Timeout)
	defer cancel()
	state, err := s.connector.State(ctx)
	if err != nil {
		// Said on the page as one sentence, and not reported: a connector that is
		// not running is an ordinary state, not a fault in this daemon.
		return panel
	}
	panel.Reachable = true
	panel.Name = state.Name
	panel.Kill = state.Kill
	panel.SignIns = state.SignIns
	panel.OpenSessions = state.OpenSessions
	panel.Settings = state.Settings
	return panel
}

// redirectSettings answers an action on this section with a 303 back to it,
// carrying one code from the closed vocabulary. The settings page already
// renders an outcome banner from the same query parameter.
func (s *Server) redirectSettings(w http.ResponseWriter, r *http.Request, code outcome) {
	to := url.URL{Path: "/settings", RawQuery: url.Values{
		querySection: []string{sectionConnector},
		queryOutcome: []string{string(code)},
	}.Encode()}
	http.Redirect(w, r, to.String(), http.StatusSeeOther)
}

// connectorGuard is what both routes check before they read the form: an
// operator the gate put in the context, a section this daemon offers, and a
// client behind it. It reports whether the route may go on, having answered if
// it may not.
func (s *Server) connectorGuard(w http.ResponseWriter, r *http.Request) (*access.VerifiedOperator, bool) {
	operator, ok := OperatorFrom(r.Context())
	if !ok {
		AuditFrom(r.Context()).Deny(errDashboardNoOperator.Error())
		s.refuseBrowser(w)
		return nil, false
	}
	if !s.connectorOffered() {
		AuditFrom(r.Context()).Deny(errConnectorNotOffered.Error())
		s.redirectSettings(w, r, outcomeConnectorRefused)
		return nil, false
	}
	if s.connector == nil {
		AuditFrom(r.Context()).Deny(errConnectorUnwired.Error())
		s.redirectSettings(w, r, outcomeConnectorRefused)
		return nil, false
	}
	return operator, true
}

// refuseConnector maps a failed call onto the answer the page gives and the
// reason the trail keeps. The cause goes to stderr and never to the trail.
func (s *Server) refuseConnector(w http.ResponseWriter, r *http.Request, err error) {
	s.report(fmt.Errorf("the connector call failed: %w", err))
	if errors.Is(err, connector.ErrUnreachable) {
		AuditFrom(r.Context()).Deny(errConnectorUnreached.Error())
		s.redirectSettings(w, r, outcomeConnectorUnreachable)
		return
	}
	AuditFrom(r.Context()).Deny(errConnectorRefused.Error())
	s.redirectSettings(w, r, outcomeConnectorRefused)
}

// connectorKill is POST /settings/connector/kill.
func (s *Server) connectorKill(w http.ResponseWriter, r *http.Request) {
	operator, ok := s.connectorGuard(w, r)
	if !ok {
		return
	}

	// PostForm and never Form, for the reason the gate reads its token that way:
	// a kill switch that a link could press is not one anybody should leave on.
	var on bool
	asked := r.PostForm[fieldConnectorState]
	switch {
	case len(asked) == 1 && asked[0] == connectorOn:
		on = true
	case len(asked) == 1 && asked[0] == connectorOff:
	default:
		AuditFrom(r.Context()).Deny(errConnectorBadRequest.Error())
		s.redirectSettings(w, r, outcomeConnectorRefused)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), connector.Timeout)
	defer cancel()
	state, err := s.connector.SetKill(ctx, on, operator.Email)
	if err != nil {
		s.refuseConnector(w, r, err)
		return
	}

	// A constant word naming what was asked, never anything the connector said.
	if on {
		AuditFrom(r.Context()).SetSessionID("kill_on")
	} else {
		AuditFrom(r.Context()).SetSessionID("kill_off")
	}
	// The banner reports what the connector says it now is, which is the fact
	// observed, and not what was asked.
	if state.Kill {
		s.redirectSettings(w, r, outcomeConnectorKilled)
		return
	}
	s.redirectSettings(w, r, outcomeConnectorResumed)
}

// connectorSave is POST /settings/connector/save.
//
// The values are validated here against a state read for this request, never
// against what the form says the bounds were: the form is the caller's, and the
// bounds are the connector's. Every submitted value is checked, the unchanged
// ones included, and one that fails refuses the whole save before the connector
// is asked to change anything. Only values that differ from what the page
// rendered are sent.
func (s *Server) connectorSave(w http.ResponseWriter, r *http.Request) {
	operator, ok := s.connectorGuard(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), connector.Timeout)
	defer cancel()
	state, err := s.connector.State(ctx)
	if err != nil {
		s.refuseConnector(w, r, err)
		return
	}

	known := make(map[string]connector.Setting, len(state.Settings))
	for _, setting := range state.Settings {
		known[setting.Key] = setting
	}

	// A field naming a key the connector did not report is refused rather than
	// ignored: the form is certain to have been rendered from a list, so one that
	// names something else was not.
	for field := range r.PostForm {
		key, isValue := strings.CutPrefix(field, fieldSettingValuePrefix)
		if !isValue {
			continue
		}
		if _, listed := known[key]; !listed {
			AuditFrom(r.Context()).Deny(errConnectorBadRequest.Error())
			s.redirectSettings(w, r, outcomeConnectorRefused)
			return
		}
	}

	changed := make(map[string]int64)
	for _, setting := range state.Settings {
		submitted, present := r.PostForm[fieldSettingValuePrefix+setting.Key]
		if !present {
			continue
		}
		if len(submitted) != 1 {
			AuditFrom(r.Context()).Deny(errConnectorBadRequest.Error())
			s.redirectSettings(w, r, outcomeConnectorRefused)
			return
		}
		// Base ten and nothing else: no plus sign, no space, no separator, no
		// exponent, no leading zero. The number must print back as the text that
		// was sent, so a value that is not already a plain whole number is refused
		// and never rounded or repaired.
		n, err := strconv.ParseInt(submitted[0], 10, 64)
		if err != nil || strconv.FormatInt(n, 10) != submitted[0] {
			AuditFrom(r.Context()).Deny(errConnectorBadRequest.Error())
			s.redirectSettings(w, r, outcomeConnectorRefused)
			return
		}
		if n < setting.Min || n > setting.Max {
			AuditFrom(r.Context()).Deny(errConnectorOutOfRange.Error())
			s.redirectSettings(w, r, outcomeConnectorRefused)
			return
		}
		rendered := r.PostForm.Get(fieldRenderedPrefix + setting.Key)
		if rendered == "" {
			rendered = strconv.FormatInt(setting.Value, 10)
		}
		if submitted[0] != rendered {
			changed[setting.Key] = n
		}
	}

	if len(changed) == 0 {
		s.redirectSettings(w, r, outcomeConnectorUnchanged)
		return
	}

	if _, err := s.connector.SetValues(ctx, changed, operator.Email); err != nil {
		s.refuseConnector(w, r, err)
		return
	}

	// The keys and the numbers they were set to, sorted so two records compare.
	// Every key passed connector.ValidKey and every number is an int64 this
	// handler parsed, so nothing the caller wrote reaches the trail as text.
	keys := make([]string, 0, len(changed))
	for key := range changed {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	pairs := make([]string, 0, len(keys))
	for _, key := range keys {
		pairs = append(pairs, key+"="+strconv.FormatInt(changed[key], 10))
	}
	AuditFrom(r.Context()).SetSessionID(strings.Join(pairs, ","))
	s.redirectSettings(w, r, outcomeConnectorSaved)
}

// registerConnectorRoutes puts both routes behind the same gate every other
// settings write uses. They are registered on every daemon and refuse where the
// section is not offered, the way the update route refuses in kubernetes mode:
// a route that exists only sometimes is one a refactor can forget the gate on.
func (s *Server) registerConnectorRoutes() {
	s.handleAction(patternConnectorKill, audit.ActionConnectorKill, s.connectorKill)
	s.handleAction(patternConnectorSave, audit.ActionConnectorSettings, s.connectorSave)
}

// connectorFromConfig builds the live client for a daemon whose configuration
// names a connector. It returns nil for none, and a refusal for a configuration
// that could not have loaded.
func connectorFromConfig(cfg *config.Config) (connectorAPI, error) {
	if cfg.ConnectorURL == "" {
		return nil, nil
	}
	c, err := connector.New(cfg.ConnectorURL, cfg.SharedSecret)
	if err != nil {
		return nil, fmt.Errorf("httpapi: build the connector client: %w", err)
	}
	return c, nil
}
