package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// loadConnectorURL reads EnvConnectorURL (spec 023).
//
// Empty is the feature off, and it is the default: a daemon with no connector
// behaves exactly as one built before the variable existed.
//
// A value is refused unless it is an origin on this machine's loopback and
// nothing else. The shared secret signs every request this daemon sends to the
// address (as a MAC, never in the clear), but a connector URL that could name
// another host would still be a way to make this daemon talk to whatever an
// edited configuration file said, so the target is held to three literal hosts,
// an explicit port, and no path, query, fragment or credentials. The host is
// compared as written: `LOCALHOST` is refused rather than folded, because a
// rule that accepts spellings is one more place for a lookalike to hide.
func loadConnectorURL(getenv func(string) string) (string, error) {
	raw := strings.TrimSpace(getenv(EnvConnectorURL))
	if raw == "" {
		return "", nil
	}
	canonical, err := ParseConnectorURL(raw)
	if err != nil {
		return "", fmt.Errorf("%s must be http://127.0.0.1:PORT, http://localhost:PORT or http://[::1]:PORT with no path, query or credentials; refusing to start", EnvConnectorURL)
	}
	return canonical, nil
}

// ErrConnectorURL is the one refusal ParseConnectorURL gives. It carries no part
// of the value, so it is safe wherever an error is.
var ErrConnectorURL = errors.New("not a loopback connector address")

// ParseConnectorURL is the rule itself, exported so the connector client holds
// the same line the loader does: a client handed an address by anything other
// than the loader is one more place the rule could be missed.
func ParseConnectorURL(raw string) (string, error) {
	fail := func() (string, error) { return "", ErrConnectorURL }

	u, err := url.Parse(raw)
	if err != nil {
		return fail()
	}
	if u.Scheme != "http" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" || u.RawPath != "" {
		return fail()
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost", "::1":
	default:
		return fail()
	}
	port := u.Port()
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return fail()
	}
	// Rebuilt from the parts that were checked rather than returned as typed, so
	// what the rest of the daemon holds is exactly what this function approved.
	return "http://" + net.JoinHostPort(u.Hostname(), port), nil
}
