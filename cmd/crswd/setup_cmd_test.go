package main

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
)

// A passphrase no test output may ever contain, long enough for the daemon.
const testPassphrase = "correct horse battery staple"

// setupFixture is one run of the command against a scratch configuration, with
// the operator's typing scripted and every external program faked.
type setupFixture struct {
	s    *setup
	out  *bytes.Buffer
	path string

	// ran is every program the command executed, as one line each.
	ran []string
	// fail names the command lines that exit non-zero.
	fail map[string]bool
	// linger is what loginctl reports.
	linger string
	// active is what `is-active` answers, in order; the last answer repeats.
	active []bool
	// sessions is what tmux lists on the daemon's server, one name a line.
	sessions string
	// unitEnv is the Environment property systemd reports for the unit.
	unitEnv string
}

func newSetupFixture(t *testing.T, extra, typed string) *setupFixture {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	contents := "# the operator's own comment\nversion = 2\nshared_secret = " + strings.Repeat("ab", 32) +
		"\nallowed_roots = " + dir + "\n" + extra
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write the scratch configuration: %v", err)
	}

	f := &setupFixture{out: &bytes.Buffer{}, path: path, fail: map[string]bool{}, linger: "no", active: []bool{false, true}}
	f.s = &setup{
		in:         bufio.NewReader(strings.NewReader(typed)),
		out:        f.out,
		errOut:     f.out,
		path:       path,
		isTerminal: func() bool { return true },
		getenv:     func(string) string { return "" },
		username:   func() (string, error) { return "operator", nil },
		lanAddress: func() string { return "192.0.2.10" },
		sleep:      func(time.Duration) {},
		run: func(name string, args ...string) (string, error) {
			line := strings.Join(append([]string{name}, args...), " ")
			f.ran = append(f.ran, line)
			if f.fail[line] {
				return "", errors.New("exit status 1")
			}
			switch {
			case name == "loginctl" && args[0] == "show-user":
				return f.linger + "\n", nil
			case name == "tmux":
				if f.sessions == "" {
					return "", errors.New("no server running")
				}
				return f.sessions, nil
			case name == "systemctl" && args[1] == "show":
				return f.unitEnv + "\n", nil
			case name == "systemctl" && args[1] == "is-active":
				answer := f.active[0]
				if len(f.active) > 1 {
					f.active = f.active[1:]
				}
				if !answer {
					return "", errors.New("exit status 3")
				}
			}
			return "", nil
		},
	}
	return f
}

func (f *setupFixture) file(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatalf("read the configuration back: %v", err)
	}
	return string(data)
}

func (f *setupFixture) didRun(line string) bool {
	for _, got := range f.ran {
		if got == line {
			return true
		}
	}
	return false
}

// passwordAnswers is a whole successful password run: door 1, the passphrase
// twice, the default listen address, yes to the write, to lingering and to the
// start.
const passwordAnswers = "1\n" + testPassphrase + "\n" + testPassphrase + "\n\ny\ny\ny\n"

// US1: a fresh install to an open password door, started.
func TestSetupWritesThePasswordDoorAndStartsTheService(t *testing.T) {
	t.Parallel()

	f := newSetupFixture(t, "", passwordAnswers)
	if err := f.s.do(); err != nil {
		t.Fatalf("setup = %v\n%s", err, f.out)
	}

	got := f.file(t)
	for _, want := range []string{
		"dashboard_password = " + testPassphrase,
		"listen = 0.0.0.0:8765",
		"# the operator's own comment",
		"shared_secret = " + strings.Repeat("ab", 32),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the configuration lacks %q after setup:\n%s", want, got)
		}
	}
	if info, err := os.Stat(f.path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the configuration is mode %v (err %v), want 0600", info.Mode().Perm(), err)
	}
	backup, err := os.ReadFile(config.BackupPath(f.path))
	if err != nil || strings.Contains(string(backup), "dashboard_password") {
		t.Errorf("the backup is not the file setup replaced (err %v):\n%s", err, backup)
	}

	for _, want := range []string{"stty -echo", "stty echo", "loginctl enable-linger operator", "systemctl --user enable --now crswd"} {
		if !f.didRun(want) {
			t.Errorf("setup never ran %q; it ran %v", want, f.ran)
		}
	}
	if want := "http://192.0.2.10:8765/login"; !strings.Contains(f.out.String(), want) {
		t.Errorf("setup never printed %q:\n%s", want, f.out)
	}
	if !strings.Contains(f.out.String(), "crosses the network in clear") {
		t.Errorf("setup asked for a LAN listen address without saying what a password on a network costs:\n%s", f.out)
	}
}

// FR-015: the passphrase is in the file and in nothing the command says.
func TestSetupNeverPrintsThePassphrase(t *testing.T) {
	t.Parallel()

	for name, typed := range map[string]string{
		"a run that succeeds":             passwordAnswers,
		"a run the daemon refuses":        "1\n" + testPassphrase + "\n" + testPassphrase + "\nnot-an-address\n",
		"a run the operator backs out of": "1\n" + testPassphrase + "\n" + testPassphrase + "\n\nn\nn\nn\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSetupFixture(t, "", typed)
			err := f.s.do()
			said := f.out.String()
			if err != nil {
				said += err.Error()
			}
			if strings.Contains(said, testPassphrase) {
				t.Errorf("the passphrase is in what setup said:\n%s", said)
			}
		})
	}
}

// US1 scenario 2: a passphrase the daemon would refuse is asked for again, and
// so is a pair that differs.
func TestSetupAsksAgainForAPassphraseItCannotUse(t *testing.T) {
	t.Parallel()

	typed := "1\ntoo short\n" + // under 16
		testPassphrase + "\nnot the same thing at all\n" + // mismatch
		testPassphrase + "\n" + testPassphrase + "\n\ny\nn\nn\n"
	f := newSetupFixture(t, "", typed)
	if err := f.s.do(); err != nil {
		t.Fatalf("setup = %v\n%s", err, f.out)
	}
	said := f.out.String()
	for _, want := range []string{"shorter than 16", "did not match"} {
		if !strings.Contains(said, want) {
			t.Errorf("setup never said %q:\n%s", want, said)
		}
	}
	if !strings.Contains(f.file(t), "dashboard_password = "+testPassphrase) {
		t.Error("the passphrase that was finally accepted is not the one written")
	}
}

// The refusals: each changes nothing and runs nothing.
func TestSetupRefusesAndChangesNothing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		arrange func(*setupFixture)
		typed   string
		want    string
	}{
		{"without a terminal", func(f *setupFixture) { f.s.isTerminal = func() bool { return false } }, passwordAnswers, "needs a terminal"},
		{"without a configuration file", func(f *setupFixture) { f.s.path += ".absent" }, passwordAnswers, "run the installer first"},
		{"when the input ends under a question", func(*setupFixture) {}, "1\n", "input ended"},
		{"when echo cannot be switched off", func(f *setupFixture) { f.fail["stty -echo"] = true }, passwordAnswers, "no passphrase was read"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newSetupFixture(t, "", tt.typed)
			before := f.file(t)
			tt.arrange(f)

			err := f.s.do()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("setup = %v, want a refusal saying %q", err, tt.want)
			}
			if got := f.file(t); got != before {
				t.Errorf("a refused setup changed the configuration:\n%s", got)
			}
			for _, line := range f.ran {
				if strings.HasPrefix(line, "systemctl --user enable") || strings.HasPrefix(line, "loginctl enable-linger") {
					t.Errorf("a refused setup ran %q", line)
				}
			}
		})
	}
}

// US1 scenario 4: a daemon that starts and exits is a failure with the journal
// named, never "running".
func TestSetupSaysWhenTheServiceDidNotStayUp(t *testing.T) {
	t.Parallel()

	f := newSetupFixture(t, "", passwordAnswers)
	f.active = []bool{false, true, false}

	err := f.s.do()
	if err == nil || !strings.Contains(err.Error(), journalCommandLine) {
		t.Fatalf("setup = %v, want a failure naming %q", err, journalCommandLine)
	}
	if strings.Contains(f.out.String(), "Sign in at") {
		t.Errorf("setup printed a sign-in address for a daemon that is not running:\n%s", f.out)
	}
}

func TestSetupReportsACommandThatFailed(t *testing.T) {
	t.Parallel()

	f := newSetupFixture(t, "", passwordAnswers)
	f.fail["systemctl --user enable --now crswd"] = true

	err := f.s.do()
	if err == nil || !strings.Contains(err.Error(), "systemctl --user enable --now crswd failed") {
		t.Fatalf("setup = %v, want the failed command named", err)
	}
	if !strings.Contains(f.file(t), "dashboard_password") {
		t.Error("the configuration setup had already written was lost when a later step failed")
	}
}

// Declining to start is not a failure, and the command to run later is printed.
func TestSetupLeavesTheServiceAloneWhenAskedTo(t *testing.T) {
	t.Parallel()

	f := newSetupFixture(t, "", "1\n"+testPassphrase+"\n"+testPassphrase+"\n\ny\nn\nn\n")
	if err := f.s.do(); err != nil {
		t.Fatalf("setup = %v", err)
	}
	if f.didRun("systemctl --user enable --now crswd") || f.didRun("loginctl enable-linger operator") {
		t.Errorf("setup changed the host after being told not to: %v", f.ran)
	}
	if !strings.Contains(f.out.String(), "systemctl --user enable --now crswd") {
		t.Errorf("setup declined to start and never said how to:\n%s", f.out)
	}
}

// US2: the Access door, with the listener left alone.
func TestSetupWritesTheAccessDoor(t *testing.T) {
	t.Parallel()

	typed := "2\nhttps://team.cloudflareaccess.com\n" + strings.Repeat("a1", 32) + "\n\nme@example.com\ny\nn\nn\n"
	f := newSetupFixture(t, "", typed)
	if err := f.s.do(); err != nil {
		t.Fatalf("setup = %v\n%s", err, f.out)
	}
	got := f.file(t)
	for _, want := range []string{
		"access_enabled = true",
		"access_team_domain = https://team.cloudflareaccess.com",
		"access_aud = " + strings.Repeat("a1", 32),
		"access_allowed_emails = me@example.com",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the configuration lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "listen") || strings.Contains(got, "dashboard_password") {
		t.Errorf("the Access door wrote a key it was not asked about:\n%s", got)
	}
	if !strings.Contains(f.out.String(), "That one is needed") {
		t.Errorf("an empty answer to a required value was accepted:\n%s", f.out)
	}
}

// US2 scenario 2: what the daemon would refuse at startup is refused here, with
// nothing written, and asked for again.
func TestSetupWritesNothingTheDaemonWouldRefuse(t *testing.T) {
	t.Parallel()

	typed := "1\n" + testPassphrase + "\n" + testPassphrase + "\nnot-an-address\n" + passwordAnswers
	f := newSetupFixture(t, "", typed)
	if err := f.s.do(); err != nil {
		t.Fatalf("setup = %v\n%s", err, f.out)
	}
	if !strings.Contains(f.out.String(), "The daemon would not start on that") {
		t.Errorf("setup never reported the daemon's refusal:\n%s", f.out)
	}
	if got := f.file(t); strings.Contains(got, "not-an-address") || !strings.Contains(got, "listen = 0.0.0.0:8765") {
		t.Errorf("the refused value reached the file, or the retry did not:\n%s", got)
	}
}

// US3 scenario 1 and SC-002: declining everything leaves the file byte for byte.
func TestSetupLeavesAConfiguredHostAloneWhenAskedTo(t *testing.T) {
	t.Parallel()

	f := newSetupFixture(t, "dashboard_password = "+testPassphrase+"\nlisten = 0.0.0.0:8765\n", "n\nn\nn\n")
	before := f.file(t)
	if err := f.s.do(); err != nil {
		t.Fatalf("setup = %v", err)
	}
	if got := f.file(t); got != before {
		t.Errorf("setup changed a configuration it was told to keep:\n%s", got)
	}
	if _, err := os.Stat(config.BackupPath(f.path)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("setup wrote a backup of a file it did not change (stat err %v)", err)
	}
	if !strings.Contains(f.out.String(), "door is the dashboard password") {
		t.Errorf("setup never said which door is set:\n%s", f.out)
	}
}

// US3 scenario 2 and FR-014: one door replaces the other in a single write.
func TestSetupReplacingADoorRemovesTheOtherOnesKeys(t *testing.T) {
	t.Parallel()

	access := "access_enabled = true\naccess_team_domain = https://team.cloudflareaccess.com\naccess_aud = " +
		strings.Repeat("a1", 32) + "\naccess_allowed_emails = me@example.com\n"

	t.Run("password to Access", func(t *testing.T) {
		t.Parallel()
		typed := "y\n2\nhttps://team.cloudflareaccess.com\n" + strings.Repeat("a1", 32) + "\nme@example.com\ny\nn\nn\n"
		f := newSetupFixture(t, "dashboard_password = "+testPassphrase+"\n", typed)
		if err := f.s.do(); err != nil {
			t.Fatalf("setup = %v\n%s", err, f.out)
		}
		if got := f.file(t); strings.Contains(got, "dashboard_password") || !strings.Contains(got, "access_enabled = true") {
			t.Errorf("the file names two doors, or not the new one:\n%s", got)
		}
		if !strings.Contains(f.out.String(), "remove  dashboard_password") {
			t.Errorf("setup removed a credential without saying so first:\n%s", f.out)
		}
	})

	t.Run("Access to password", func(t *testing.T) {
		t.Parallel()
		f := newSetupFixture(t, access, "y\n"+passwordAnswers)
		if err := f.s.do(); err != nil {
			t.Fatalf("setup = %v\n%s", err, f.out)
		}
		got := f.file(t)
		if strings.Contains(got, "access_") || !strings.Contains(got, "dashboard_password = "+testPassphrase) {
			t.Errorf("the file names two doors, or not the new one:\n%s", got)
		}
	})
}

// A door this command does not collect is reported and left exactly as it is.
func TestSetupDoesNotReplaceADoorItCannotConfigure(t *testing.T) {
	t.Parallel()

	for name, extra := range map[string]string{
		"OpenID Connect": "oidc_issuer = https://id.example.com\n",
		"two doors":      "dashboard_password = " + testPassphrase + "\naccess_team_domain = https://team.cloudflareaccess.com\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSetupFixture(t, extra, "n\nn\n")
			before := f.file(t)
			if err := f.s.do(); err != nil {
				t.Fatalf("setup = %v", err)
			}
			if got := f.file(t); got != before {
				t.Errorf("setup changed a door it does not configure:\n%s", got)
			}
			if !strings.Contains(f.out.String(), "Setup leaves that as it is") {
				t.Errorf("setup never said it was leaving the door alone:\n%s", f.out)
			}
		})
	}
}

// US3 scenarios 3 and 4: a running service is restarted only when the
// configuration changed, and lingering that is on is not asked about.
func TestSetupOnARunningHost(t *testing.T) {
	t.Parallel()

	t.Run("restarts after a change", func(t *testing.T) {
		t.Parallel()
		f := newSetupFixture(t, "", "1\n"+testPassphrase+"\n"+testPassphrase+"\n\ny\ny\n")
		f.linger, f.active = "yes", []bool{true}
		if err := f.s.do(); err != nil {
			t.Fatalf("setup = %v\n%s", err, f.out)
		}
		if !f.didRun("systemctl --user restart crswd") || f.didRun("loginctl enable-linger operator") {
			t.Errorf("ran %v; want a restart and no linger change", f.ran)
		}
	})

	t.Run("leaves it alone with no change", func(t *testing.T) {
		t.Parallel()
		f := newSetupFixture(t, "dashboard_password = "+testPassphrase+"\n", "n\n\n")
		f.linger, f.active = "yes", []bool{true}
		if err := f.s.do(); err != nil {
			t.Fatalf("setup = %v\n%s", err, f.out)
		}
		for _, line := range f.ran {
			if strings.Contains(line, "restart") || strings.Contains(line, "enable") {
				t.Errorf("setup ran %q on a host where nothing changed and enter was pressed", line)
			}
		}
	})

	// A door written by an earlier run whose restart was declined is still not
	// the one the daemon is serving. A later run has to be able to apply it.
	t.Run("can apply a change an earlier run left waiting", func(t *testing.T) {
		t.Parallel()
		f := newSetupFixture(t, "dashboard_password = "+testPassphrase+"\n", "n\ny\n")
		f.linger, f.active = "yes", []bool{true}
		if err := f.s.do(); err != nil {
			t.Fatalf("setup = %v\n%s", err, f.out)
		}
		if !f.didRun("systemctl --user restart crswd") {
			t.Errorf("setup could not restart a daemon on a stale configuration; it ran %v", f.ran)
		}
	})
}

// Moving the listener moves the daemon to a new tmux server. Sessions on the old
// one would be unsandboxed shells nothing lists or reaps, so the address is kept
// unless the operator insists.
func TestSetupWillNotMoveTheListenerFromUnderLiveSessions(t *testing.T) {
	t.Parallel()

	t.Run("enter keeps the current address", func(t *testing.T) {
		t.Parallel()
		f := newSetupFixture(t, "", "1\n"+testPassphrase+"\n"+testPassphrase+"\n\n\ny\nn\nn\n")
		f.sessions = "crswd-aaaa\ncrswd-bbbb\n"
		if err := f.s.do(); err != nil {
			t.Fatalf("setup = %v\n%s", err, f.out)
		}
		if got := f.file(t); !strings.Contains(got, "listen = "+config.DefaultListen) {
			t.Errorf("the listener moved with two sessions running under it:\n%s", got)
		}
		for _, want := range []string{"2 session(s) are running", "tmux -L crswd-127-0-0-1-8765 kill-server"} {
			if !strings.Contains(f.out.String(), want) {
				t.Errorf("setup never said %q:\n%s", want, f.out)
			}
		}
	})

	t.Run("an explicit no moves it", func(t *testing.T) {
		t.Parallel()
		f := newSetupFixture(t, "", "1\n"+testPassphrase+"\n"+testPassphrase+"\n\nn\ny\nn\nn\n")
		f.sessions = "crswd-aaaa\n"
		if err := f.s.do(); err != nil {
			t.Fatalf("setup = %v\n%s", err, f.out)
		}
		if got := f.file(t); !strings.Contains(got, "listen = 0.0.0.0:8765") {
			t.Errorf("the operator's own choice of address was not written:\n%s", got)
		}
	})
}

// The environment beats the file. A unit that pins the listener is not argued
// with: no `listen` is written, and the address printed is the one it serves.
func TestSetupDefersToAListenerTheUnitPins(t *testing.T) {
	t.Parallel()

	f := newSetupFixture(t, "", "1\n"+testPassphrase+"\n"+testPassphrase+"\ny\nn\nn\n")
	f.unitEnv = "PATH=/usr/bin CRSW_LISTEN=127.0.0.1:9000"
	if err := f.s.do(); err != nil {
		t.Fatalf("setup = %v\n%s", err, f.out)
	}
	if got := f.file(t); strings.Contains(got, "listen") {
		t.Errorf("setup wrote a listen address the unit overrides:\n%s", got)
	}
	if want := "http://127.0.0.1:9000/login"; !strings.Contains(f.out.String(), want) {
		t.Errorf("setup never printed %q, the address the daemon serves:\n%s", want, f.out)
	}
}

// `access_enabled = false` beside a password is one door to the daemon, so it
// is one door here and the password can be replaced.
func TestSetupReadsDoorsTheWayTheDaemonDoes(t *testing.T) {
	t.Parallel()

	f := newSetupFixture(t, "access_enabled = false\ndashboard_password = "+testPassphrase+"\n", "n\nn\nn\n")
	if err := f.s.do(); err != nil {
		t.Fatalf("setup = %v\n%s", err, f.out)
	}
	if !strings.Contains(f.out.String(), "door is the dashboard password") {
		t.Errorf("a switched-off Access key was counted as a second door:\n%s", f.out)
	}
}

// The dispatch: arguments are a usage error and kubernetes mode is a refusal,
// both before anything is read.
func TestSetupCommandRefusesArgumentsAndKubernetesMode(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runSetupCommand(&out, &errOut, []string{"setup", "now"}); code != 2 || !strings.Contains(errOut.String(), "takes no arguments") {
		t.Errorf("setup with an argument exited %d saying %q; want 2 and a usage error", code, errOut.String())
	}

	t.Setenv(config.EnvExecutionMode, "kubernetes")
	errOut.Reset()
	if code := runSetupCommand(&out, &errOut, []string{"setup"}); code != 1 || !strings.Contains(errOut.String(), "kubernetes mode") {
		t.Errorf("setup in kubernetes mode exited %d saying %q; want 1 and the refusal", code, errOut.String())
	}
	if out.Len() != 0 {
		t.Errorf("a refused setup wrote to stdout: %q", out.String())
	}
}

// A restart onto a file the daemon refuses takes a working daemon offline. The
// file is checked before the service is touched, whoever last edited it.
func TestSetupWillNotRestartOntoAConfigurationTheDaemonRefuses(t *testing.T) {
	t.Parallel()

	f := newSetupFixture(t, "dashboard_password = "+testPassphrase+"\nlisten = not-an-address\n", "n\ny\n\n")
	f.linger, f.active = "yes", []bool{true}

	if err := f.s.do(); err != nil {
		t.Fatalf("setup = %v\n%s", err, f.out)
	}
	if f.didRun("systemctl --user restart crswd") {
		t.Error("setup restarted a running daemon onto a configuration it cannot start from, on a bare enter")
	}
	if !strings.Contains(f.out.String(), "The service was left as it is") {
		t.Errorf("setup never said it left the service alone:\n%s", f.out)
	}
}

// A unit may hand the daemon its shared secret through an EnvironmentFile, so
// the file alone fails validation in every shell. Setup has to stay usable
// there: the door is written, and the restart is offered with the reason shown.
func TestSetupWorksWhereTheUnitSuppliesTheSecret(t *testing.T) {
	t.Parallel()

	f := newSetupFixture(t, "", "1\n"+testPassphrase+"\n"+testPassphrase+"\n\ny\ny\ny\n")
	stripped := strings.Replace(f.file(t), "shared_secret = "+strings.Repeat("ab", 32)+"\n", "", 1)
	if err := os.WriteFile(f.path, []byte(stripped), 0o600); err != nil {
		t.Fatalf("rewrite the scratch configuration: %v", err)
	}
	f.linger, f.active = "yes", []bool{true}

	if err := f.s.do(); err != nil {
		t.Fatalf("setup = %v\n%s", err, f.out)
	}
	if !strings.Contains(f.file(t), "dashboard_password = "+testPassphrase) {
		t.Errorf("setup refused every door on a host whose unit supplies the secret:\n%s", f.out)
	}
	if !f.didRun("systemctl --user restart crswd") {
		t.Errorf("a yes did not restart the service; it ran %v", f.ran)
	}
	if strings.Contains(f.file(t), "0123456789abcdef") {
		t.Errorf("the stand-in secret used for the check reached the file:\n%s", f.file(t))
	}
}

// The secret being elsewhere must not hide anything else: a malformed address is
// still refused on such a host.
func TestSetupStillRefusesABadValueWhereTheUnitSuppliesTheSecret(t *testing.T) {
	t.Parallel()

	f := newSetupFixture(t, "", "1\n"+testPassphrase+"\n"+testPassphrase+"\nnot-an-address\n")
	stripped := strings.Replace(f.file(t), "shared_secret = "+strings.Repeat("ab", 32)+"\n", "", 1)
	if err := os.WriteFile(f.path, []byte(stripped), 0o600); err != nil {
		t.Fatalf("rewrite the scratch configuration: %v", err)
	}

	_ = f.s.do() //nolint:errcheck // the script ends under the retry prompt; what matters is what was written.
	if got := f.file(t); got != stripped {
		t.Errorf("a value the daemon refuses was written because the secret was not in reach:\n%s", got)
	}
	if !strings.Contains(f.out.String(), "The daemon would not start on that") {
		t.Errorf("setup never reported the refusal:\n%s", f.out)
	}
}

// The backup is what the daemon falls back to. A broken original must not
// replace a working one.
func TestSetupKeepsAWorkingBackupWhenTheOriginalIsBroken(t *testing.T) {
	t.Parallel()

	f := newSetupFixture(t, "listen = not-an-address\n", "1\n"+testPassphrase+"\n"+testPassphrase+"\n0.0.0.0:8765\ny\ny\ny\n")
	const working = "the last known-good file"
	if err := os.WriteFile(config.BackupPath(f.path), []byte(working), 0o600); err != nil {
		t.Fatalf("plant a backup: %v", err)
	}
	f.active = []bool{false, true}

	if err := f.s.do(); err != nil {
		t.Fatalf("setup = %v\n%s", err, f.out)
	}
	if got, err := os.ReadFile(config.BackupPath(f.path)); err != nil || string(got) != working {
		t.Errorf("the working backup was replaced by a file the daemon cannot start from (err %v):\n%s", err, got)
	}
	if !strings.Contains(f.file(t), "listen = 0.0.0.0:8765") {
		t.Errorf("the repaired configuration was not written:\n%s", f.file(t))
	}
}

// The daemon's tmux socket lives under the unit's TMUX_TMPDIR, which need not be
// the shell's. The session count has to look where the daemon does.
func TestSetupCountsSessionsOnTheDaemonsOwnTmuxServer(t *testing.T) {
	t.Parallel()

	f := newSetupFixture(t, "", "1\n"+testPassphrase+"\n"+testPassphrase+"\n\n\ny\nn\nn\n")
	f.sessions = "crswd-aaaa\n"
	f.unitEnv = "TMUX_TMPDIR=/run/user/1000/crswd"
	if err := f.s.do(); err != nil {
		t.Fatalf("setup = %v\n%s", err, f.out)
	}
	if want := "tmux -S /run/user/1000/crswd/tmux-"; !strings.Contains(f.out.String(), want) {
		t.Errorf("the command printed to end those sessions does not name the socket they are on:\n%s", f.out)
	}
	probed := false
	for _, line := range f.ran {
		if strings.HasPrefix(line, "tmux -S /run/user/1000/crswd/tmux-") && strings.Contains(line, "/crswd-127-0-0-1-8765 list-sessions") {
			probed = true
		}
	}
	if !probed {
		t.Errorf("the session count did not look under the unit's TMUX_TMPDIR; it ran %v", f.ran)
	}
}
