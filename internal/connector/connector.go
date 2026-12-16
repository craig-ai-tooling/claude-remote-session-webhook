// Package connector is the dashboard's client for a local companion service,
// in practice crswd-mcp, that serves an admin surface on loopback (spec 023,
// contracts/connector-admin.md).
//
// Everything that comes back is treated as untrusted. The connector is another
// process on this host, and a misbehaving one must not be able to bloat the
// settings page, break its markup, or make it hang: the body is capped, decoded
// strictly into typed structs, and every field is checked against the contract's
// bounds before a caller sees it. A response that fails any check is an error,
// never a partial result.
//
// No error this package returns carries the shared secret, a signature, the
// connector's own error text, or any byte of a response body. Errors travel to
// logs, and docs/security.md section 3 makes the first two secret.
package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nctiggy/claude-remote-session-webhook/internal/auth"
	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
)

// The contract's fixed numbers.
const (
	// AdminPath is the one path the connector serves, and the one the MAC names.
	AdminPath = "/local/admin"

	// Timeout bounds one whole request, connect to last byte. The settings page
	// waits on this and nothing longer.
	Timeout = 3 * time.Second

	// MaxBody caps a response. The largest legitimate one is sixteen short
	// settings, which is a few kilobytes.
	MaxBody = 64 << 10

	// MaxSettings, MaxLabel and MaxKey are the contract's bounds on what the page
	// is willing to render.
	MaxSettings = 16
	MaxLabel    = 60
	MaxActor    = 120

	// maxName bounds the connector's own name, which the page prints.
	maxName = 60
)

// Actions the connector accepts.
const (
	actionKillOn  = "kill_on"
	actionKillOff = "kill_off"
	actionSet     = "set"
)

// HeaderActor names who pressed the button in the dashboard. It is written to
// the connector's audit log and nowhere else.
const HeaderActor = "X-CRSW-Actor"

// The refusals. Each is a sentinel authored here.
var (
	// ErrUnreachable is no answer: refused, timed out, or cut off.
	ErrUnreachable = errors.New("the connector did not answer")

	// ErrRejected is the connector answering with a status other than 200. The
	// connector's own sentence is deliberately not carried.
	ErrRejected = errors.New("the connector refused the request")

	// ErrBadResponse is a 200 whose body is not the contract's: too large, not
	// JSON, unknown fields, or a value outside its bounds.
	ErrBadResponse = errors.New("the connector's answer was not what the contract allows")
)

// Setting is one integer knob the connector lets the dashboard edit.
type Setting struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value int64  `json:"value"`
	Min   int64  `json:"min"`
	Max   int64  `json:"max"`
}

// State is what GET and every successful POST answer with.
type State struct {
	Name         string    `json:"name"`
	Kill         bool      `json:"kill"`
	SignIns      int64     `json:"sign_ins"`
	OpenSessions int64     `json:"open_sessions"`
	Settings     []Setting `json:"settings"`
}

// Client talks to one connector. It is safe for concurrent use.
type Client struct {
	base   string
	secret []byte
	http   *http.Client
	now    func() time.Time

	// mu guards last. The connector refuses a signature it has already seen in
	// the last ten minutes, and the MAC of two bodiless GETs signed in the same
	// second is the same MAC, so the timestamp only ever moves forward: a page
	// reloaded twice in one second must not make the second load look like a
	// replay and the connector look down.
	mu   sync.Mutex
	last int64
}

// keyPattern is the contract's key shape.
var keyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// ValidKey reports whether key has the contract's shape.
func ValidKey(key string) bool { return keyPattern.MatchString(key) }

// New builds a client for baseURL, which must pass the same loopback rule the
// configuration loader holds. An empty secret is refused: a request signed with
// nothing is a request anyone could forge.
func New(baseURL string, secret []byte) (*Client, error) {
	base, err := config.ParseConnectorURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("connector: %w", err)
	}
	if len(secret) == 0 {
		return nil, errors.New("connector: no shared secret to sign with")
	}
	key := make([]byte, len(secret))
	copy(key, secret)
	return &Client{
		base:   base,
		secret: key,
		now:    time.Now,
		http: &http.Client{
			Timeout: Timeout,
			// A redirect is an answer from somewhere this daemon did not pick, and
			// the request would carry its signature there.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				// Never the environment's proxy: loopback traffic sent through
				// HTTP_PROXY leaves the host.
				Proxy:             nil,
				DisableKeepAlives: true,
			},
		},
	}, nil
}

// State asks the connector how it is.
func (c *Client) State(ctx context.Context) (State, error) {
	return c.do(ctx, http.MethodGet, nil, "")
}

// SetKill turns the connector's kill switch on or off.
func (c *Client) SetKill(ctx context.Context, on bool, actor string) (State, error) {
	action := actionKillOff
	if on {
		action = actionKillOn
	}
	body, err := json.Marshal(struct {
		Action string `json:"action"`
	}{action})
	if err != nil {
		return State{}, fmt.Errorf("connector: encode the request: %w", ErrBadResponse)
	}
	return c.do(ctx, http.MethodPost, body, actor)
}

// SetValues writes integer settings, all or nothing.
func (c *Client) SetValues(ctx context.Context, values map[string]int64, actor string) (State, error) {
	for key := range values {
		if !ValidKey(key) {
			return State{}, errors.New("connector: a setting key is not the contract's shape")
		}
	}
	body, err := json.Marshal(struct {
		Action string           `json:"action"`
		Values map[string]int64 `json:"values"`
	}{actionSet, values})
	if err != nil {
		return State{}, fmt.Errorf("connector: encode the request: %w", ErrBadResponse)
	}
	return c.do(ctx, http.MethodPost, body, actor)
}

// timestamp is the current unix second, forced past the last one used.
func (c *Client) timestamp() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	ts := c.now().Unix()
	if ts <= c.last {
		ts = c.last + 1
	}
	c.last = ts
	return ts
}

func (c *Client) do(ctx context.Context, method string, body []byte, actor string) (State, error) {
	ts := c.timestamp()
	sig, err := auth.Sign(c.secret, method, AdminPath, ts, body)
	if err != nil {
		return State{}, errors.New("connector: could not sign the request")
	}

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+AdminPath, reader)
	if err != nil {
		return State{}, errors.New("connector: could not build the request")
	}
	req.Header.Set(auth.HeaderTimestamp, strconv.FormatInt(ts, 10))
	req.Header.Set(auth.HeaderSignature, sig)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a := cleanActor(actor); a != "" {
		req.Header.Set(HeaderActor, a)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		// Not %w of err: a url.Error carries the URL and the transport's text.
		return State{}, ErrUnreachable
	}
	defer resp.Body.Close() //nolint:errcheck // The body is read to a bound or abandoned; a close failure says nothing about the bytes.

	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return State{}, ErrUnreachable
	}
	if resp.StatusCode != http.StatusOK {
		return State{}, ErrRejected
	}
	if len(raw) > MaxBody {
		return State{}, ErrBadResponse
	}
	return decode(raw)
}

// decode reads and validates one response body.
func decode(raw []byte) (State, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var st State
	if err := dec.Decode(&st); err != nil {
		return State{}, ErrBadResponse
	}
	// One document and nothing after it.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return State{}, ErrBadResponse
	}
	if err := st.validate(); err != nil {
		return State{}, err
	}
	return st, nil
}

func (st State) validate() error {
	if st.Name == "" || !printable(st.Name, maxName) {
		return ErrBadResponse
	}
	if st.SignIns < 0 || st.OpenSessions < 0 {
		return ErrBadResponse
	}
	if len(st.Settings) > MaxSettings {
		return ErrBadResponse
	}
	seen := make(map[string]bool, len(st.Settings))
	for _, s := range st.Settings {
		if !ValidKey(s.Key) || seen[s.Key] {
			return ErrBadResponse
		}
		seen[s.Key] = true
		if s.Label == "" || !printable(s.Label, MaxLabel) {
			return ErrBadResponse
		}
		if s.Min > s.Max || s.Value < s.Min || s.Value > s.Max {
			return ErrBadResponse
		}
	}
	return nil
}

// printable reports whether s fits in limit runes and holds no control
// character, which is what keeps a label from carrying a line break into the
// page.
func printable(s string, limit int) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > limit {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// cleanActor is the identity as the header may carry it: printable, and no
// longer than the contract allows. One that is not is dropped rather than
// repaired, because the header is audit text and a guess at what was meant is
// not a record.
func cleanActor(actor string) string {
	if actor == "" || !printable(actor, MaxActor) {
		return ""
	}
	for _, r := range actor {
		if r > unicode.MaxASCII {
			return ""
		}
	}
	return actor
}
