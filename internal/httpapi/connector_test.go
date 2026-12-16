package httpapi

// The Connector section and its two routes (spec 023).

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nctiggy/claude-remote-session-webhook/internal/audit"
	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
	"github.com/nctiggy/claude-remote-session-webhook/internal/connector"
)

const testConnectorURL = "http://127.0.0.1:8770"

// fakeConnector stands in for the connector's client and records what it was
// asked, which is the half of "forwards the right body" that does not need a
// socket. The signed wire itself is asserted in internal/connector.
type fakeConnector struct {
	mu sync.Mutex

	state    connector.State
	stateErr error
	killErr  error
	setErr   error
	// block makes State wait for its context, which is a connector that accepts
	// the connection and never answers.
	block bool

	states, kills, sets int
	lastKill            bool
	lastValues          map[string]int64
	lastActor           string
}

func newFakeConnector() *fakeConnector {
	return &fakeConnector{state: connector.State{
		Name: "crswd-mcp", SignIns: 2, OpenSessions: 3,
		Settings: []connector.Setting{
			{Key: "max_sessions", Label: "Open sessions at once", Value: 16, Min: 1, Max: 200},
			{Key: "starts_per_hour", Label: "Starts an hour", Value: 60, Min: 1, Max: 10000},
		},
	}}
}

func (f *fakeConnector) State(ctx context.Context) (connector.State, error) {
	f.mu.Lock()
	f.states++
	st, err, block := f.state, f.stateErr, f.block
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return connector.State{}, connector.ErrUnreachable
	}
	return st, err
}

func (f *fakeConnector) SetKill(_ context.Context, on bool, actor string) (connector.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kills++
	f.lastKill, f.lastActor = on, actor
	if f.killErr != nil {
		return connector.State{}, f.killErr
	}
	f.state.Kill = on
	return f.state, nil
}

func (f *fakeConnector) SetValues(_ context.Context, values map[string]int64, actor string) (connector.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets++
	f.lastValues, f.lastActor = values, actor
	if f.setErr != nil {
		return connector.State{}, f.setErr
	}
	return f.state, nil
}

func (f *fakeConnector) calls() (states, kills, sets int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.states, f.kills, f.sets
}

// connectorFleet is a settings fleet whose configuration names a connector and
// whose client is the fake.
func connectorFleet(t *testing.T, fake *fakeConnector) *fleet {
	t.Helper()
	return settingsOn(t, func(cfg *config.Config) { cfg.ConnectorURL = testConnectorURL }).withConnector(fake)
}

func (f *fleet) withConnector(c connectorAPI) *fleet {
	f.connector = c
	return f
}

// connectorPage is the Connector section as an operator opens it.
func connectorPage(t *testing.T, f *fleet) string {
	t.Helper()
	return settingsSectionBody(t, f, sectionConnector)
}

// connectorPost submits as the page's forms do: a genuine assertion, a
// same-origin initiator, and the token the page carried. The token is read out
// of the rendered section, which asserts on the way past that the section
// carried one.
func connectorPost(t *testing.T, f *fleet, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()

	found := tokenIn.FindStringSubmatch(connectorPage(t, f))
	if found == nil {
		t.Fatal("the Connector section rendered no page token, so its forms could never be submitted")
	}
	form.Set(fieldPageToken, found[1])
	return rawConnectorPost(t, f, path, form, f.keys.mint(t, f.keys.claims()), secFetchSiteSameOrigin)
}

func rawConnectorPost(t *testing.T, f *fleet, path string, form url.Values, assertion, site string) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	r.Header.Set(headerContentType, contentTypeForm)
	if assertion != absent {
		r.Header.Set(headerAccessAssertion, assertion)
	}
	if site != "" {
		r.Header.Set(headerSecFetchSite, site)
	}
	w := httptest.NewRecorder()
	f.ServeHTTP(w, r)
	return w
}

// lastRecord is the record the press itself wrote. The section was opened first
// to read its token, and that open is a record of its own.
func lastRecord(t *testing.T, f *fleet) map[string]any {
	t.Helper()

	all := f.records(t)
	if len(all) < 2 {
		t.Fatalf("want the open and the press on the trail, got %v", all)
	}
	return all[len(all)-1]
}

func connectorLocation(code outcome) string {
	return "/settings?" + url.Values{querySection: {sectionConnector}, queryOutcome: {string(code)}}.Encode()
}

func TestTheConnectorSectionIsOnlyThereWhenTheKeyIs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		url     string
		kube    bool
		offered bool
	}{
		{"key empty", "", false, false},
		{"key set", testConnectorURL, false, true},
		{"key set in kubernetes mode", testConnectorURL, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeConnector()
			f := settingsOn(t, func(cfg *config.Config) {
				cfg.ConnectorURL = tc.url
				if tc.kube {
					cfg.ExecutionMode = config.ExecutionModeKubernetes
				}
			}).withConnector(fake)

			page := connectorPage(t, f)
			menu := strings.Contains(page, `href="/settings?section=Connector"`)
			section := strings.Contains(page, `<h2 class="settings-title">Connector</h2>`)
			forms := strings.Contains(page, "/settings/connector/")
			if menu != tc.offered || section != tc.offered || forms != tc.offered {
				t.Errorf("menu %t, section %t, forms %t; want all %t", menu, section, forms, tc.offered)
			}
			if !tc.offered {
				if states, _, _ := fake.calls(); states != 0 {
					t.Errorf("the connector was asked %d times on a daemon that offers no section", states)
				}
			}
		})
	}
}

func TestTheConnectorSectionShowsWhatTheConnectorReports(t *testing.T) {
	t.Parallel()

	fake := newFakeConnector()
	fake.state.Kill = true
	f := connectorFleet(t, fake)

	page := connectorPage(t, f)
	for _, want := range []string{
		`<dd>crswd-mcp</dd>`,
		`<dt>Kill switch</dt><dd>on, starts and messages are refused</dd>`,
		`<dt>Live sign-ins</dt><dd>2</dd>`,
		`<dt>Open sessions</dt><dd>3</dd>`,
		`action="/settings/connector/kill"`,
		`name="state" value="off"`,
		`action="/settings/connector/save"`,
		`<label class="field-label" for="connector-max_sessions">Open sessions at once</label>`,
		`<input class="field-input" id="connector-max_sessions" type="number" name="value.max_sessions" value="16" min="1" max="200"`,
		`name="was.starts_per_hour" value="60"`,
		`min="1" max="10000"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the section does not carry %q:\n%s", want, page)
		}
	}
	// One switch, offering the opposite of what the connector reported: a button
	// that would change nothing is not drawn.
	if strings.Contains(page, `name="state" value="on"`) {
		t.Errorf("the kill switch is on and the page still offers to turn it on:\n%s", page)
	}
	if strings.Count(page, `name="`+fieldPageToken+`"`) != 2 {
		t.Errorf("want a page token in each of the two forms:\n%s", page)
	}
	if strings.Contains(page, "button-primary") || strings.Contains(page, "button-danger") {
		t.Error("the section borrowed a variant it has no claim to")
	}
}

func TestTheDefaultPageNeverAsksTheConnector(t *testing.T) {
	t.Parallel()

	fake := newFakeConnector()
	f := connectorFleet(t, fake)

	_ = settingsDefaultBody(t, f)
	_ = settingsSectionBody(t, f, sectionUpdates)
	if states, _, _ := fake.calls(); states != 0 {
		t.Errorf("opening another section asked the connector %d times; a slow connector must cost only its own section", states)
	}
}

func TestADownConnectorLeavesTheRestOfThePageWorking(t *testing.T) {
	t.Parallel()

	fake := newFakeConnector()
	fake.stateErr = connector.ErrUnreachable
	f := connectorFleet(t, fake)

	page := connectorPage(t, f)
	if !strings.Contains(page, "The connector is not answering, so there is nothing to show or change here.") {
		t.Errorf("the one sentence is missing:\n%s", page)
	}
	if strings.Contains(page, "/settings/connector/") || strings.Contains(page, `<dl class="version-facts">`) {
		t.Errorf("a down connector still has controls or facts:\n%s", page)
	}
	if !strings.Contains(page, `href="/settings?section=General"`) {
		t.Error("the menu is gone with the connector")
	}
	// And the other sections are untouched.
	if general := settingsSectionBody(t, f, sectionGeneral); !strings.Contains(general, "max_sessions") {
		t.Error("the General section did not render")
	}
}

func TestAHangingConnectorCostsOnlyTheCap(t *testing.T) {
	t.Parallel()

	fake := newFakeConnector()
	fake.block = true
	f := connectorFleet(t, fake)

	start := time.Now()
	page := connectorPage(t, f)
	if took := time.Since(start); took > connector.Timeout+2*time.Second {
		t.Errorf("the page waited %s on a connector that never answers", took)
	}
	if !strings.Contains(page, "The connector is not answering") {
		t.Errorf("no sentence for a connector that never answers:\n%s", page)
	}
}

func TestWhatTheConnectorSaysIsEscaped(t *testing.T) {
	t.Parallel()

	fake := newFakeConnector()
	fake.state.Name = `<script>alert(1)</script>`
	fake.state.Settings[0].Label = `"><img src=x onerror=alert(1)>`
	f := connectorFleet(t, fake)

	page := connectorPage(t, f)
	if strings.Contains(page, "<script>alert") || strings.Contains(page, "<img src=x") {
		t.Errorf("the connector's words reached the page as markup:\n%s", page)
	}
}

func TestConnectorURLIsAnEditableRowOnTheGeneralSection(t *testing.T) {
	t.Parallel()

	f := connectorFleet(t, newFakeConnector())
	row := settingsRowFor(t, settingsSectionBody(t, f, sectionGeneral), "connector_url")
	if !strings.Contains(row, `name="value.connector_url"`) || !strings.Contains(row, testConnectorURL) {
		t.Errorf("the key is not an editable row carrying its value:\n%s", row)
	}
}

func TestConnectorKillForwardsTheAsk(t *testing.T) {
	t.Parallel()

	tests := []struct {
		state    string
		wantOn   bool
		wantCode outcome
		wantID   string
	}{
		{connectorOn, true, outcomeConnectorKilled, "kill_on"},
		{connectorOff, false, outcomeConnectorResumed, "kill_off"},
	}
	for _, tc := range tests {
		t.Run(tc.state, func(t *testing.T) {
			t.Parallel()
			fake := newFakeConnector()
			f := connectorFleet(t, fake)

			w := connectorPost(t, f, "/settings/connector/kill", url.Values{fieldConnectorState: {tc.state}})

			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != connectorLocation(tc.wantCode) {
				t.Fatalf("answered %d to %q; want 303 to %q", w.Code, w.Header().Get("Location"), connectorLocation(tc.wantCode))
			}
			if _, kills, _ := fake.calls(); kills != 1 || fake.lastKill != tc.wantOn || fake.lastActor != testOperatorEmail {
				t.Errorf("kills %d, on %t, actor %q", kills, fake.lastKill, fake.lastActor)
			}
			rec := lastRecord(t, f)
			if rec["action"] != string(audit.ActionConnectorKill) || rec["decision"] != string(audit.Allow) || rec["session_id"] != tc.wantID {
				t.Errorf("record %v", rec)
			}
		})
	}
}

func TestConnectorKillRefusesWhatItDoesNotUnderstand(t *testing.T) {
	t.Parallel()

	for name, form := range map[string]url.Values{
		"no state":      {},
		"another word":  {fieldConnectorState: {"maybe"}},
		"upper case":    {fieldConnectorState: {"ON"}},
		"two of them":   {fieldConnectorState: {"on", "off"}},
		"set by action": {"action": {"kill_on"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeConnector()
			f := connectorFleet(t, fake)

			w := connectorPost(t, f, "/settings/connector/kill", form)
			if w.Header().Get("Location") != connectorLocation(outcomeConnectorRefused) {
				t.Errorf("answered %d to %q", w.Code, w.Header().Get("Location"))
			}
			if _, kills, _ := fake.calls(); kills != 0 {
				t.Error("the connector was asked to change something on a form nobody understood")
			}
		})
	}
}

func TestConnectorSaveForwardsOnlyWhatChanged(t *testing.T) {
	t.Parallel()

	fake := newFakeConnector()
	f := connectorFleet(t, fake)

	w := connectorPost(t, f, "/settings/connector/save", url.Values{
		"was.max_sessions":      {"16"},
		"value.max_sessions":    {"16"},
		"was.starts_per_hour":   {"60"},
		"value.starts_per_hour": {"90"},
	})

	if w.Header().Get("Location") != connectorLocation(outcomeConnectorSaved) {
		t.Fatalf("answered %d to %q", w.Code, w.Header().Get("Location"))
	}
	states, _, sets := fake.calls()
	if states < 2 || sets != 1 {
		t.Errorf("states %d, sets %d; the route must read a fresh state before it writes", states, sets)
	}
	if len(fake.lastValues) != 1 || fake.lastValues["starts_per_hour"] != 90 || fake.lastActor != testOperatorEmail {
		t.Errorf("sent %v as %q", fake.lastValues, fake.lastActor)
	}
	rec := lastRecord(t, f)
	if rec["action"] != string(audit.ActionConnectorSettings) || rec["session_id"] != "starts_per_hour=90" || rec["decision"] != string(audit.Allow) {
		t.Errorf("record %v", rec)
	}
}

func TestConnectorSaveSendsEveryChangedKeyInOrder(t *testing.T) {
	t.Parallel()

	fake := newFakeConnector()
	f := connectorFleet(t, fake)

	connectorPost(t, f, "/settings/connector/save", url.Values{
		"was.max_sessions": {"16"}, "value.max_sessions": {"20"},
		"was.starts_per_hour": {"60"}, "value.starts_per_hour": {"90"},
	})
	if len(fake.lastValues) != 2 {
		t.Fatalf("sent %v", fake.lastValues)
	}
	if got := lastRecord(t, f)["session_id"]; got != "max_sessions=20,starts_per_hour=90" {
		t.Errorf("session_id %v", got)
	}
}

func TestConnectorSaveRefusesBeforeTheConnectorIsAsked(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		form url.Values
	}{
		{"above the max the connector reported", url.Values{"value.max_sessions": {"201"}}},
		{"below the min", url.Values{"value.max_sessions": {"0"}}},
		{"negative", url.Values{"value.max_sessions": {"-1"}}},
		{"huge", url.Values{"value.max_sessions": {"99999999999999999999"}}},
		{"fractional", url.Values{"value.max_sessions": {"1.5"}}},
		{"exponent", url.Values{"value.max_sessions": {"1e2"}}},
		{"with a plus", url.Values{"value.max_sessions": {"+5"}}},
		{"with a leading zero", url.Values{"value.max_sessions": {"05"}}},
		{"with a space", url.Values{"value.max_sessions": {" 5"}}},
		{"empty", url.Values{"value.max_sessions": {""}}},
		{"words", url.Values{"value.max_sessions": {"many"}}},
		{"a key the connector never listed", url.Values{"value.not_a_setting": {"5"}}},
		{"a good value beside a bad one", url.Values{"value.max_sessions": {"20"}, "value.starts_per_hour": {"10001"}}},
		{"the same field twice", url.Values{"value.max_sessions": {"20", "30"}}},
		{"an unchanged value that is itself out of range", url.Values{"was.max_sessions": {"500"}, "value.max_sessions": {"500"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeConnector()
			f := connectorFleet(t, fake)

			w := connectorPost(t, f, "/settings/connector/save", tc.form)
			if w.Header().Get("Location") != connectorLocation(outcomeConnectorRefused) {
				t.Errorf("answered %d to %q", w.Code, w.Header().Get("Location"))
			}
			if _, _, sets := fake.calls(); sets != 0 {
				t.Error("the connector's POST was called with a value it had said it would not take")
			}
			rec := lastRecord(t, f)
			if rec["decision"] != string(audit.Deny) || rec["action"] != string(audit.ActionConnectorSettings) {
				t.Errorf("record %v", rec)
			}
		})
	}
}

func TestConnectorSaveWithNothingChangedSendsNothing(t *testing.T) {
	t.Parallel()

	fake := newFakeConnector()
	f := connectorFleet(t, fake)

	w := connectorPost(t, f, "/settings/connector/save", url.Values{
		"was.max_sessions": {"16"}, "value.max_sessions": {"16"},
	})
	if w.Header().Get("Location") != connectorLocation(outcomeConnectorUnchanged) {
		t.Errorf("answered %d to %q", w.Code, w.Header().Get("Location"))
	}
	if _, _, sets := fake.calls(); sets != 0 {
		t.Error("an unchanged form was sent to the connector")
	}
}

func TestConnectorFailuresAreReportedPlainly(t *testing.T) {
	t.Parallel()

	changed := url.Values{"was.max_sessions": {"16"}, "value.max_sessions": {"17"}}
	tests := []struct {
		name  string
		arm   func(*fakeConnector)
		path  string
		form  url.Values
		want  outcome
		sets  bool
		leaks string
	}{
		{"kill, unreachable", func(f *fakeConnector) { f.killErr = connector.ErrUnreachable }, "/settings/connector/kill", url.Values{fieldConnectorState: {"on"}}, outcomeConnectorUnreachable, false, ""},
		{"kill, refused", func(f *fakeConnector) { f.killErr = connector.ErrRejected }, "/settings/connector/kill", url.Values{fieldConnectorState: {"on"}}, outcomeConnectorRefused, false, ""},
		{"save, down before the write", func(f *fakeConnector) { f.stateErr = connector.ErrUnreachable }, "/settings/connector/save", changed, outcomeConnectorUnreachable, false, ""},
		{"save, connector refuses the write", func(f *fakeConnector) { f.setErr = connector.ErrRejected }, "/settings/connector/save", changed, outcomeConnectorRefused, true, ""},
		{"save, connector answers nonsense", func(f *fakeConnector) { f.setErr = connector.ErrBadResponse }, "/settings/connector/save", changed, outcomeConnectorRefused, true, ""},
		{"save, connector dies mid write", func(f *fakeConnector) { f.setErr = connector.ErrUnreachable }, "/settings/connector/save", changed, outcomeConnectorUnreachable, true, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeConnector()
			f := connectorFleet(t, fake)
			// The page is read before the fault is armed: the form is rendered by a
			// connector that was up, and what is being tested is the press.
			found := tokenIn.FindStringSubmatch(connectorPage(t, f))
			if found == nil {
				t.Fatal("no token")
			}
			tc.arm(fake)
			form := url.Values{fieldPageToken: {found[1]}}
			for k, v := range tc.form {
				form[k] = v
			}

			w := rawConnectorPost(t, f, tc.path, form, f.keys.mint(t, f.keys.claims()), secFetchSiteSameOrigin)
			if w.Header().Get("Location") != connectorLocation(tc.want) {
				t.Fatalf("answered %d to %q; want %q", w.Code, w.Header().Get("Location"), connectorLocation(tc.want))
			}
			rec := lastRecord(t, f)
			if rec["decision"] != string(audit.Deny) {
				t.Errorf("record %v", rec)
			}
			if len(f.failed) != 1 || !errors.Is(f.failed[0], fake.killErrOr(fake.setErrOr(fake.stateErr))) {
				t.Errorf("the cause was not reported to stderr: %v", f.failed)
			}
		})
	}
}

func (f *fakeConnector) killErrOr(err error) error {
	if f.killErr != nil {
		return f.killErr
	}
	return err
}

func (f *fakeConnector) setErrOr(err error) error {
	if f.setErr != nil {
		return f.setErr
	}
	return err
}

// TestConnectorRoutesRunBehindTheActionGate holds both halves of the gate and
// layer 1 to these two routes, each with the others satisfied.
func TestConnectorRoutesRunBehindTheActionGate(t *testing.T) {
	t.Parallel()

	routes := map[string]url.Values{
		"/settings/connector/kill": {fieldConnectorState: {"on"}},
		"/settings/connector/save": {"was.max_sessions": {"16"}, "value.max_sessions": {"17"}},
	}
	cases := []struct {
		name       string
		arrange    func(t *testing.T, f *fleet, form url.Values) (assertion, site string, r func(*http.Request))
		wantStatus int
		wantBody   string
		wantAction audit.Action
	}{
		{
			name: "no page token",
			arrange: func(t *testing.T, f *fleet, form url.Values) (string, string, func(*http.Request)) {
				return f.keys.mint(t, f.keys.claims()), secFetchSiteSameOrigin, nil
			},
			wantStatus: wantActionStatus, wantBody: wantActionBody, wantAction: audit.ActionDashboardReject,
		},
		{
			name: "a token minted for somebody else",
			arrange: func(t *testing.T, f *fleet, form url.Values) (string, string, func(*http.Request)) {
				form.Set(fieldPageToken, mustMint(t, f.pageKey, "someone-else@example.com", testTime))
				return f.keys.mint(t, f.keys.claims()), secFetchSiteSameOrigin, nil
			},
			wantStatus: wantActionStatus, wantBody: wantActionBody, wantAction: audit.ActionDashboardReject,
		},
		{
			name: "the browser said cross-site",
			arrange: func(t *testing.T, f *fleet, form url.Values) (string, string, func(*http.Request)) {
				form.Set(fieldPageToken, mustMint(t, f.pageKey, testOperatorEmail, testTime))
				return f.keys.mint(t, f.keys.claims()), "cross-site", nil
			},
			wantStatus: wantActionStatus, wantBody: wantActionBody, wantAction: audit.ActionDashboardReject,
		},
		{
			name: "no fetch metadata and an origin that is not this host",
			arrange: func(t *testing.T, f *fleet, form url.Values) (string, string, func(*http.Request)) {
				form.Set(fieldPageToken, mustMint(t, f.pageKey, testOperatorEmail, testTime))
				return f.keys.mint(t, f.keys.claims()), "", func(r *http.Request) { r.Header.Set(headerOrigin, "https://evil.example") }
			},
			wantStatus: wantActionStatus, wantBody: wantActionBody, wantAction: audit.ActionDashboardReject,
		},
		{
			name: "no fetch metadata and no origin",
			arrange: func(t *testing.T, f *fleet, form url.Values) (string, string, func(*http.Request)) {
				form.Set(fieldPageToken, mustMint(t, f.pageKey, testOperatorEmail, testTime))
				return f.keys.mint(t, f.keys.claims()), "", nil
			},
			wantStatus: wantActionStatus, wantBody: wantActionBody, wantAction: audit.ActionDashboardReject,
		},
		{
			name: "no sign-in at all",
			arrange: func(t *testing.T, f *fleet, form url.Values) (string, string, func(*http.Request)) {
				form.Set(fieldPageToken, mustMint(t, f.pageKey, testOperatorEmail, testTime))
				return absent, secFetchSiteSameOrigin, nil
			},
			wantStatus: http.StatusUnauthorized, wantBody: string(bodyBrowserRefused), wantAction: audit.ActionAccessReject,
		},
		{
			name: "a body past the cap",
			arrange: func(t *testing.T, f *fleet, form url.Values) (string, string, func(*http.Request)) {
				form.Set(fieldPageToken, mustMint(t, f.pageKey, testOperatorEmail, testTime))
				form.Set("padding", strings.Repeat("x", int(f.cfg.MaxBodyBytes)+1))
				return f.keys.mint(t, f.keys.claims()), secFetchSiteSameOrigin, nil
			},
			wantStatus: wantActionStatus, wantBody: wantActionBody, wantAction: audit.ActionDashboardReject,
		},
	}

	for path, base := range routes {
		for _, tc := range cases {
			t.Run(path+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				fake := newFakeConnector()
				f := connectorFleet(t, fake)
				form := url.Values{}
				for k, v := range base {
					form[k] = v
				}
				assertion, site, tweak := tc.arrange(t, f, form)

				r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
				r.Header.Set(headerContentType, contentTypeForm)
				if assertion != absent {
					r.Header.Set(headerAccessAssertion, assertion)
				}
				if site != "" {
					r.Header.Set(headerSecFetchSite, site)
				}
				if tweak != nil {
					tweak(r)
				}
				w := httptest.NewRecorder()
				f.ServeHTTP(w, r)

				if w.Code != tc.wantStatus || w.Body.String() != tc.wantBody {
					t.Errorf("answered %d %q; want %d %q", w.Code, w.Body.String(), tc.wantStatus, tc.wantBody)
				}
				if states, kills, sets := fake.calls(); states+kills+sets != 0 {
					t.Errorf("the connector was reached (%d, %d, %d) by a request the gate refuses", states, kills, sets)
				}
				if got := f.only(t)["action"]; got != string(tc.wantAction) {
					t.Errorf("action %v; want %v", got, tc.wantAction)
				}
			})
		}
	}
}

func TestConnectorRoutesAreNotOfferedWhereThereIsNoConnector(t *testing.T) {
	t.Parallel()

	for name, adjust := range map[string]func(*config.Config){
		"no key": func(*config.Config) {},
		"kubernetes": func(cfg *config.Config) {
			cfg.ConnectorURL = testConnectorURL
			cfg.ExecutionMode = config.ExecutionModeKubernetes
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeConnector()
			f := settingsOn(t, adjust).withConnector(fake)

			// A token minted by the settings page itself, which is what a browser holds.
			found := tokenIn.FindStringSubmatch(settingsSectionBody(t, f, sectionUpdates))
			if found == nil {
				t.Fatal("no token on the Updates section")
			}
			form := url.Values{fieldPageToken: {found[1]}, fieldConnectorState: {"on"}}
			w := rawConnectorPost(t, f, "/settings/connector/kill", form, f.keys.mint(t, f.keys.claims()), secFetchSiteSameOrigin)

			if w.Header().Get("Location") != connectorLocation(outcomeConnectorRefused) {
				t.Errorf("answered %d to %q", w.Code, w.Header().Get("Location"))
			}
			if states, kills, sets := fake.calls(); states+kills+sets != 0 {
				t.Error("the connector was reached on a daemon that offers no section")
			}
		})
	}
}

func TestConnectorRoutesAnswerNothingToAGet(t *testing.T) {
	t.Parallel()

	fake := newFakeConnector()
	f := connectorFleet(t, fake)
	for _, path := range []string{"/settings/connector/kill", "/settings/connector/save"} {
		w := f.open(t, path)
		if w.Code == http.StatusOK || w.Code == http.StatusSeeOther {
			t.Errorf("GET %s answered %d", path, w.Code)
		}
	}
	if states, kills, sets := fake.calls(); states+kills+sets != 0 {
		t.Error("a GET reached the connector")
	}
}

func TestNothingOnTheConnectorSectionIsASecret(t *testing.T) {
	t.Parallel()

	f := connectorFleet(t, newFakeConnector())
	page := connectorPage(t, f)
	for _, secret := range []string{string(f.cfg.SharedSecret), "X-CRSW-Signature", "sha256="} {
		if secret != "" && strings.Contains(page, secret) {
			t.Errorf("the section carries %q", secret)
		}
	}
}

// TestTheShippingBuildWiresTheConnectorClient is the other half of leaving the
// client nil in every server a test builds: a seam that could be left unwired in
// production is a section that quietly says the connector is down.
func TestTheShippingBuildWiresTheConnectorClient(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		adjust func(*config.Config)
		want   bool
	}{
		{"a connector is configured", func(cfg *config.Config) { cfg.ConnectorURL = testConnectorURL }, true},
		{"none is configured", func(*config.Config) {}, false},
		{"kubernetes mode", func(cfg *config.Config) {
			cfg.ConnectorURL = testConnectorURL
			cfg.ExecutionMode = config.ExecutionModeKubernetes
		}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg := testConfig(loopbackListen)
			tc.adjust(cfg)
			srv, err := NewWith(cfg, newSessionFixture(t).tmux, audit.NewTo(&syncSink{}, func() time.Time { return testTime }))
			if err != nil {
				t.Fatalf("NewWith = _, %v; want a server", err)
			}
			_, wired := srv.connector.(*connector.Client)
			if wired != tc.want {
				t.Errorf("connector client wired = %t, want %t (%T)", wired, tc.want, srv.connector)
			}
		})
	}
}
