package config_test

import (
	"strings"
	"testing"

	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
)

func TestStatusSecret(t *testing.T) {
	t.Parallel()

	shared := strings.Repeat("k", 32)
	reader := strings.Repeat("r", 32)
	load := func(extra map[string]string) (*config.Config, error) {
		base := map[string]string{
			"CRSW_SHARED_SECRET": shared,
			"CRSW_ALLOWED_ROOTS": t.TempDir(),
			"CRSW_LISTEN":        "127.0.0.1:8765",
		}
		for k, v := range extra {
			base[k] = v
		}
		return config.LoadFrom(func(k string) string { return base[k] }, &strings.Builder{})
	}

	t.Run("absent means no reader", func(t *testing.T) {
		t.Parallel()
		cfg, err := load(nil)
		if err != nil || len(cfg.StatusSecret) != 0 {
			t.Fatalf("LoadFrom() = %v, %d bytes; want none and no error", err, len(cfg.StatusSecret))
		}
	})
	t.Run("a good one loads", func(t *testing.T) {
		t.Parallel()
		cfg, err := load(map[string]string{"CRSW_STATUS_SECRET": reader})
		if err != nil || string(cfg.StatusSecret) != reader {
			t.Fatalf("LoadFrom() = %v; want the reader secret", err)
		}
		if strings.Contains(cfg.String(), reader) {
			t.Error("Config.String() prints the status secret")
		}
	})
	for name, tc := range map[string]struct {
		env  map[string]string
		note string
	}{
		"short":            {map[string]string{"CRSW_STATUS_SECRET": "short"}, "shorter"},
		"31 bytes":         {map[string]string{"CRSW_STATUS_SECRET": strings.Repeat("r", 31)}, "shorter"},
		"same as shared":   {map[string]string{"CRSW_STATUS_SECRET": shared}, "must differ"},
		"same as password": {map[string]string{"CRSW_STATUS_SECRET": strings.Repeat("p", 32), "CRSW_DASHBOARD_PASSWORD": strings.Repeat("p", 32)}, "must differ"},
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			t.Parallel()
			_, err := load(tc.env)
			if err == nil {
				t.Fatal("LoadFrom() = nil error; want a startup failure")
			}
			if !strings.Contains(err.Error(), tc.note) {
				t.Errorf("error %q lacks %q", err, tc.note)
			}
			for _, v := range tc.env {
				if len(v) >= 16 && strings.Contains(err.Error(), v) {
					t.Errorf("error leaks a secret value: %q", err)
				}
			}
		})
	}
	t.Run("is classified secret", func(t *testing.T) {
		t.Parallel()
		if !config.IsSecret("status_secret") || config.Editable("status_secret") {
			t.Error("status_secret must be secret and not editable from the settings page")
		}
	})
}
