package config_test

// CRSW_CONNECTOR_URL (spec 023): empty is off, and anything that is not an
// origin on this machine's loopback is a startup failure.

import (
	"io"
	"strings"
	"testing"

	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
)

func TestConnectorURL(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		value string
		want  string
		bad   bool
	}{
		{name: "unset is off", value: "", want: ""},
		{name: "blank is off", value: "   ", want: ""},
		{name: "loopback v4", value: "http://127.0.0.1:8770", want: "http://127.0.0.1:8770"},
		{name: "localhost", value: "http://localhost:8770", want: "http://localhost:8770"},
		{name: "loopback v6", value: "http://[::1]:8770", want: "http://[::1]:8770"},
		{name: "surrounding space is trimmed", value: " http://127.0.0.1:8770 ", want: "http://127.0.0.1:8770"},
		{name: "highest port", value: "http://127.0.0.1:65535", want: "http://127.0.0.1:65535"},
		{name: "another host", value: "http://192.168.1.10:8770", bad: true},
		{name: "a name that resolves elsewhere", value: "http://connector.example.test:8770", bad: true},
		{name: "a lookalike prefix", value: "http://127.0.0.1.example.test:8770", bad: true},
		{name: "userinfo naming loopback", value: "http://127.0.0.1:8770@evil.test:80", bad: true}, //nolint:gosec // G101: a URL under test, not a credential
		{name: "any address", value: "http://0.0.0.0:8770", bad: true},
		{name: "other loopback address", value: "http://127.0.0.2:8770", bad: true},
		{name: "upper case host", value: "http://LOCALHOST:8770", bad: true},
		{name: "https", value: "https://127.0.0.1:8770", bad: true},
		{name: "no scheme", value: "127.0.0.1:8770", bad: true},
		{name: "no port", value: "http://127.0.0.1", bad: true},
		{name: "empty port", value: "http://127.0.0.1:", bad: true},
		{name: "port zero", value: "http://127.0.0.1:0", bad: true},
		{name: "port too large", value: "http://127.0.0.1:65536", bad: true},
		{name: "port with a sign", value: "http://127.0.0.1:+80", bad: true},
		{name: "path", value: "http://127.0.0.1:8770/local/admin", bad: true},
		{name: "trailing slash", value: "http://127.0.0.1:8770/", bad: true},
		{name: "query", value: "http://127.0.0.1:8770?a=b", bad: true},
		{name: "bare question mark", value: "http://127.0.0.1:8770?", bad: true},
		{name: "fragment", value: "http://127.0.0.1:8770#a", bad: true},
		{name: "userinfo", value: "http://user:pw@127.0.0.1:8770", bad: true}, //nolint:gosec // G101: a URL under test, not a credential
		{name: "unparseable", value: "http://[::1:8770", bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			pairs, _ := baseEnv(t)
			pairs[config.EnvConnectorURL] = tc.value
			cfg, err := config.LoadFrom(env(pairs), io.Discard)
			if tc.bad {
				if err == nil {
					t.Fatalf("%q loaded", tc.value)
				}
				if !strings.Contains(err.Error(), config.EnvConnectorURL) {
					t.Errorf("the refusal does not name the variable: %v", err)
				}
				for _, leak := range []string{"user:pw", "evil", "192.168", "example.test", "/local/admin"} {
					if strings.Contains(tc.value, leak) && strings.Contains(err.Error(), leak) {
						t.Errorf("the refusal repeats the value: %v", err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("%q refused: %v", tc.value, err)
			}
			if cfg.ConnectorURL != tc.want {
				t.Errorf("ConnectorURL %q, want %q", cfg.ConnectorURL, tc.want)
			}
		})
	}
}

func TestConnectorURLIsEditableAndNotSecret(t *testing.T) {
	t.Parallel()

	if !config.Editable("connector_url") || config.IsSecret("connector_url") {
		t.Error("connector_url should be a plain editable key")
	}
	if config.KeyForVar(config.EnvConnectorURL) != "connector_url" {
		t.Errorf("key %q", config.KeyForVar(config.EnvConnectorURL))
	}
}

// TestAFileKeyIsReadAndChecked is the file path and the edit path in one: the
// key an operator writes in their file reaches the loader, and Validate (which
// is what `config check` and the settings page's Save both run) turns a bad one
// away before it can be written.
func TestAFileKeyIsReadAndChecked(t *testing.T) {
	t.Parallel()

	pairs, _ := baseEnv(t)
	getenv := env(pairs)

	good := []byte("connector_url = http://127.0.0.1:8770\n")
	if err := config.Validate(good, getenv); err != nil {
		t.Errorf("a loopback connector_url was refused: %v", err)
	}
	for _, bad := range []string{
		"connector_url = http://example.com:8770\n",
		"connector_url = https://127.0.0.1:8770\n",
		"connector_url = http://127.0.0.1\n",
		"connector_url = http://127.0.0.1:8770/admin\n",
	} {
		if err := config.Validate([]byte(bad), getenv); err == nil {
			t.Errorf("%q was accepted", strings.TrimSpace(bad))
		}
	}
}
