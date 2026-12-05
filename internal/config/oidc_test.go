package config_test

// The OpenID Connect door's configuration (spec 021), one row per line of
// contracts/oidc-config.md "Startup refusals". Access+OIDC and password+OIDC are
// in door_test.go beside the other door selections.

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
)

const (
	goodOIDCIssuer   = "https://id.example.test"
	goodOIDCClientID = "crswd-test-client"
	goodOIDCRedirect = "https://crswd.example.test/login/oidc/callback" //nolint:gosec // G101: a URL, not a credential
	goodOIDCSubject  = "test-only-subject-0001"
	goodOIDCEmail    = "oidc-operator@example.test"
	// goodOIDCSecret is a fixture the tests sweep for, not a credential.
	goodOIDCSecret = "test-only-oidc-client-secret-32-bytes" //nolint:gosec // G101: see above
)

// withOIDC adds a complete group with a subject allowlist.
func withOIDC(pairs map[string]string) map[string]string {
	pairs[config.EnvOIDCIssuer] = goodOIDCIssuer
	pairs[config.EnvOIDCClientID] = goodOIDCClientID
	pairs[config.EnvOIDCRedirectURL] = goodOIDCRedirect
	pairs[config.EnvOIDCAllowedSubjects] = goodOIDCSubject
	return pairs
}

func TestOIDCStartupRefusals(t *testing.T) {
	t.Parallel()

	set := func(name, value string) func(map[string]string) {
		return func(p map[string]string) { withOIDC(p)[name] = value }
	}
	unset := func(names ...string) func(map[string]string) {
		return func(p map[string]string) {
			withOIDC(p)
			for _, n := range names {
				delete(p, n)
			}
		}
	}

	for _, tc := range []struct {
		name string
		with func(map[string]string)
		// wantErr empty means the row loads.
		wantErr []string
	}{
		{name: "no oidc keys", with: func(map[string]string) {}},
		{name: "complete group", with: func(p map[string]string) { withOIDC(p) }},
		{
			name:    "issuer alone",
			with:    unset(config.EnvOIDCClientID, config.EnvOIDCRedirectURL),
			wantErr: []string{config.EnvOIDCClientID, config.EnvOIDCRedirectURL},
		},
		{name: "no client id", with: unset(config.EnvOIDCClientID), wantErr: []string{config.EnvOIDCClientID}},
		{name: "no redirect url", with: unset(config.EnvOIDCRedirectURL), wantErr: []string{config.EnvOIDCRedirectURL}},
		{name: "no issuer", with: unset(config.EnvOIDCIssuer), wantErr: []string{config.EnvOIDCIssuer}},
		{
			name:    "both allowlists empty",
			with:    unset(config.EnvOIDCAllowedSubjects),
			wantErr: []string{config.EnvOIDCAllowedSubjects, config.EnvOIDCAllowedEmails},
		},
		{
			name: "emails alone are an allowlist",
			with: func(p map[string]string) {
				withOIDC(p)
				delete(p, config.EnvOIDCAllowedSubjects)
				p[config.EnvOIDCAllowedEmails] = goodOIDCEmail
			},
		},
		{name: "empty subject entry", with: set(config.EnvOIDCAllowedSubjects, "a,,b"), wantErr: []string{config.EnvOIDCAllowedSubjects}},
		{name: "empty email entry", with: set(config.EnvOIDCAllowedEmails, goodOIDCEmail+","), wantErr: []string{config.EnvOIDCAllowedEmails}},
		{name: "email with a space", with: set(config.EnvOIDCAllowedEmails, "a@example.test b@example.test"), wantErr: []string{config.EnvOIDCAllowedEmails}},
		{name: "http issuer", with: set(config.EnvOIDCIssuer, "http://id.example.test"), wantErr: []string{config.EnvOIDCIssuer}},
		{name: "http issuer on a name", with: set(config.EnvOIDCIssuer, "http://localhost:9000"), wantErr: []string{config.EnvOIDCIssuer}},
		{name: "http issuer on loopback", with: set(config.EnvOIDCIssuer, "http://127.0.0.1:9000")},
		{name: "issuer without a scheme", with: set(config.EnvOIDCIssuer, "id.example.test"), wantErr: []string{config.EnvOIDCIssuer}},
		{name: "issuer with userinfo", with: set(config.EnvOIDCIssuer, "https://u@id.example.test"), wantErr: []string{config.EnvOIDCIssuer}},
		{name: "issuer with query", with: set(config.EnvOIDCIssuer, "https://id.example.test?a=b"), wantErr: []string{config.EnvOIDCIssuer}},
		{name: "issuer with fragment", with: set(config.EnvOIDCIssuer, "https://id.example.test#a"), wantErr: []string{config.EnvOIDCIssuer}},
		{name: "redirect with another path", with: set(config.EnvOIDCRedirectURL, "https://crswd.example.test/callback"), wantErr: []string{config.EnvOIDCRedirectURL, "/login/oidc/callback"}},
		{name: "relative redirect", with: set(config.EnvOIDCRedirectURL, "/login/oidc/callback"), wantErr: []string{config.EnvOIDCRedirectURL}},
		{name: "short client secret", with: set(config.EnvOIDCClientSecret, goodOIDCSecret[:31]), wantErr: []string{config.EnvOIDCClientSecret, "32"}},
		{name: "client secret at the bound", with: set(config.EnvOIDCClientSecret, goodOIDCSecret[:32])},
		{name: "session max under 5m", with: set(config.EnvOIDCSessionMax, "4m59s"), wantErr: []string{config.EnvOIDCSessionMax}},
		{name: "session max over 24h", with: set(config.EnvOIDCSessionMax, "24h1s"), wantErr: []string{config.EnvOIDCSessionMax}},
		{name: "session max unparseable", with: set(config.EnvOIDCSessionMax, "a day"), wantErr: []string{config.EnvOIDCSessionMax}},
		{name: "session max at 5m", with: set(config.EnvOIDCSessionMax, "5m")},
		{name: "session max at 24h", with: set(config.EnvOIDCSessionMax, "24h")},
		{name: "amr token outside the alphabet", with: set(config.EnvOIDCRequiredAMR, "passkey,Face ID"), wantErr: []string{config.EnvOIDCRequiredAMR}},
		{name: "name over 40 characters", with: set(config.EnvOIDCName, strings.Repeat("n", 41)), wantErr: []string{config.EnvOIDCName}},
		{name: "name with a control character", with: set(config.EnvOIDCName, "Home\x07Login"), wantErr: []string{config.EnvOIDCName}},
		{
			name: "oidc only, off loopback",
			with: func(p map[string]string) { withOIDC(p)[config.EnvListen] = "0.0.0.0:8765" },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			pairs := doorEnv(t)
			tc.with(pairs)

			var warn strings.Builder
			_, err := config.LoadFrom(env(pairs), &warn, config.WithoutConfigFile())

			if len(tc.wantErr) == 0 {
				if err != nil {
					t.Fatalf("LoadFrom() refused: %v", err)
				}
				if pairs[config.EnvOIDCIssuer] != "" && strings.Contains(warn.String(), "admits nobody") {
					t.Errorf("an OIDC door warned that the dashboard admits nobody: %q", warn.String())
				}
				return
			}
			if err == nil {
				t.Fatal("LoadFrom() started")
			}
			for _, want := range append(tc.wantErr, "refusing to start") {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want it to name %q", err, want)
				}
			}
			for _, secret := range []string{goodOIDCSecret[:31], goodOIDCSubject, goodOIDCEmail} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the refusal spells a secret value: %q", err)
				}
			}
		})
	}
}

func TestOIDCConfigFields(t *testing.T) {
	t.Parallel()

	pairs := withOIDC(doorEnv(t))
	cfg, err := config.LoadFrom(env(pairs), io.Discard, config.WithoutConfigFile())
	if err != nil {
		t.Fatalf("LoadFrom() refused: %v", err)
	}
	if cfg.OIDCName != "id.example.test" || cfg.OIDCSessionMax != 12*time.Hour || len(cfg.OIDCClientSecret) != 0 {
		t.Errorf("defaults: name %q, session max %s, secret set %t", cfg.OIDCName, cfg.OIDCSessionMax, len(cfg.OIDCClientSecret) != 0)
	}
	if got := fmt.Sprintf("%v", cfg); !strings.Contains(got, "oidc_client_secret:unset") {
		t.Errorf("String() = %q, want the absent client secret said", got)
	}

	pairs[config.EnvOIDCClientSecret] = goodOIDCSecret
	pairs[config.EnvOIDCName] = "Home Login"
	pairs[config.EnvOIDCAllowedSubjects] = " " + goodOIDCSubject + " , Second-Subject "
	pairs[config.EnvOIDCAllowedEmails] = "OIDC-Operator@Example.test"
	pairs[config.EnvOIDCRequiredAMR] = "passkey, hwk"
	pairs[config.EnvOIDCSessionMax] = "1h"
	cfg, err = config.LoadFrom(env(pairs), io.Discard, config.WithoutConfigFile())
	if err != nil {
		t.Fatalf("LoadFrom() refused: %v", err)
	}
	if cfg.OIDCIssuer != goodOIDCIssuer || cfg.OIDCClientID != goodOIDCClientID || cfg.OIDCRedirectURL != goodOIDCRedirect ||
		string(cfg.OIDCClientSecret) != goodOIDCSecret || cfg.OIDCName != "Home Login" || cfg.OIDCSessionMax != time.Hour {
		t.Error("a scalar OIDC field did not load as written")
	}
	if want := []string{goodOIDCSubject, "Second-Subject"}; !slices.Equal(cfg.OIDCAllowedSubjects, want) {
		t.Errorf("subjects = %d entries, want them trimmed and case kept", len(cfg.OIDCAllowedSubjects))
	}
	if want := []string{goodOIDCEmail}; !slices.Equal(cfg.OIDCAllowedEmails, want) {
		t.Error("emails are not lower-cased")
	}
	if want := []string{"passkey", "hwk"}; !slices.Equal(cfg.OIDCRequiredAMR, want) {
		t.Errorf("required amr = %v, want %v", cfg.OIDCRequiredAMR, want)
	}

	for _, got := range []string{fmt.Sprintf("%v", cfg), fmt.Sprintf("%+v", *cfg), fmt.Sprintf("%#v", cfg)} {
		for _, secret := range []string{goodOIDCSecret, goodOIDCSubject, "Second-Subject", goodOIDCEmail} {
			if strings.Contains(got, secret) {
				t.Errorf("a formatted Config spells an OIDC secret: %q", got)
			}
		}
		for _, want := range []string{goodOIDCIssuer, goodOIDCClientID, goodOIDCRedirect, "Home Login", "oidc_client_secret:<redacted>", "oidc_allowed_subjects:2", "oidc_allowed_emails:1"} {
			if !strings.Contains(got, want) {
				t.Errorf("a formatted Config = %q, want %q", got, want)
			}
		}
	}
}
