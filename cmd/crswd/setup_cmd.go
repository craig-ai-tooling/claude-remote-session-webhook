package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nctiggy/claude-remote-session-webhook/internal/config"
	"github.com/nctiggy/claude-remote-session-webhook/internal/tmuxctl"
)

// setupCommand is the argument main dispatches on, spelled once.
const setupCommand = "setup"

const setupUsage = "usage: crswd setup    choose the dashboard's door, then enable and start the service\n"

// serviceName is the systemd user unit the installer writes.
const serviceName = "crswd"

// defaultPasswordListen is the address README path 2 documents for the password
// door. It is offered, never assumed: the operator presses enter on it after
// reading what a password on a network costs.
const defaultPasswordListen = "0.0.0.0:8765"

// journalCommandLine is where a daemon that did not come up has already said
// why. Every configuration bound is a startup failure with its reason there.
const journalCommandLine = "journalctl --user -u crswd -e"

// errInputEnded is standard input closing under a prompt. It is a refusal and
// never a default: a command that read end-of-file as "yes" would enable a
// daemon that spawns unsandboxed shells on behalf of nobody.
var errInputEnded = errors.New("the input ended before the question was answered; nothing further was done")

// door is which browser door a configuration file names.
type door int

const (
	doorNone door = iota
	doorPassword
	doorAccess
	doorOIDC
	doorSeveral
)

func (d door) String() string {
	switch d {
	case doorPassword:
		return "the dashboard password"
	case doorAccess:
		return "Cloudflare Access"
	case doorOIDC:
		return "OpenID Connect"
	case doorSeveral:
		return "more than one door"
	default:
		return "none"
	}
}

// accessKeys are the Access door's own settings, in the order they are asked
// for and removed in. access_enabled is first because it is the switch.
func accessKeys() []string {
	return []string{
		config.KeyForVar(config.EnvAccessEnabled),
		config.KeyForVar(config.EnvAccessTeamDomain),
		config.KeyForVar(config.EnvAccessAUD),
		config.KeyForVar(config.EnvAccessAllowedEmails),
	}
}

// setup is one run of `crswd setup`, with everything it touches outside its own
// arithmetic held as a field.
//
// The fields are the seams. A command whose whole job is to ask a person
// questions, switch their terminal's echo off, and start a service cannot be
// tested through the real versions of any of those, and a test that skipped
// them would cover the prompts and none of the decisions.
type setup struct {
	in          *bufio.Reader
	out, errOut io.Writer
	path        string

	// run executes one external program with a fixed argument list and returns
	// its standard output. Nothing an operator typed is ever an argument.
	run func(name string, args ...string) (string, error)

	isTerminal func() bool
	getenv     func(string) string
	username   func() (string, error)
	lanAddress func() string
	sleep      func(time.Duration)
}

// runSetupCommand answers `crswd setup` and returns the process's exit code.
func runSetupCommand(out, errOut io.Writer, args []string) int {
	mode, err := executionMode()
	if err != nil {
		say(errOut, "crswd: %v\n", err)
		return 1
	}
	if mode.Kubernetes() {
		say(errOut, "crswd: `setup` is disabled in kubernetes mode: the door, the listener and the service are the chart's values there\n")
		return 1
	}
	if len(args) > 1 {
		say(errOut, "crswd: setup takes no arguments\n%s", setupUsage)
		return 2
	}

	path := config.DefaultPath(os.Getenv)
	if path == "" {
		say(errOut, "crswd: there is no default configuration file on this host: neither CRSW_CONFIG_FILE, XDG_CONFIG_HOME nor HOME names one\n")
		return 1
	}

	s := &setup{
		in:         bufio.NewReader(os.Stdin),
		out:        out,
		errOut:     errOut,
		path:       path,
		run:        runProgram,
		isTerminal: stdinIsTerminal,
		getenv:     os.Getenv,
		username:   currentUsername,
		lanAddress: firstLANAddress,
		sleep:      time.Sleep,
	}

	// An interrupt while a passphrase is being typed would leave the terminal
	// with echo off, which reads as a broken shell. Echo is put back before the
	// process goes.
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-interrupted
		_, _ = runProgram("stty", "echo") //nolint:errcheck // leaving anyway; there is nobody to report a failed restore to.
		os.Exit(130)
	}()

	if err := s.do(); err != nil {
		say(errOut, "crswd: %v\n", err)
		return 1
	}
	return 0
}

// do is the whole command: the door, then lingering, then the service.
func (s *setup) do() error {
	if !s.isTerminal() {
		return errors.New("setup asks questions and needs a terminal; standard input is not one, so nothing was changed")
	}

	current, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("there is no configuration file at %s; run the installer first, which writes one with a shared secret and the directory sessions may run in, or name the file the daemon reads with CRSW_CONFIG_FILE", s.path)
	}
	if err != nil {
		return fmt.Errorf("read the configuration file: %w", err)
	}
	file, err := config.ParseFile(s.path, current, io.Discard)
	if err != nil {
		return err
	}

	wrote, chosen, err := s.chooseDoor(current, doorOf(file))
	if err != nil {
		return err
	}
	if err := s.offerLinger(); err != nil {
		return err
	}
	if err := s.offerService(wrote); err != nil {
		return err
	}
	return s.sayWhereToGo(chosen)
}

// doorOf reads which door a parsed file names, from the keys the daemon's own
// door selection reads.
func doorOf(file *config.File) door {
	var found []door
	if v, _ := file.Lookup(config.EnvDashboardPassword); v != "" {
		found = append(found, doorPassword)
	}
	// The daemon's own reading (validateDoors): Access is configured when it is
	// switched on or a team domain is named. `access_enabled = false` beside a
	// password is one door, and counting it as two would refuse to replace a
	// password the daemon is happily serving. A value that is not a boolean is
	// counted, since the daemon refuses to start on it either way.
	domain, _ := file.Lookup(config.EnvAccessTeamDomain)
	if enabled, _ := file.Lookup(config.EnvAccessEnabled); accessSwitchedOn(enabled) || domain != "" {
		found = append(found, doorAccess)
	}
	if v, _ := file.Lookup(config.EnvOIDCIssuer); v != "" {
		found = append(found, doorOIDC)
	}
	switch len(found) {
	case 0:
		return doorNone
	case 1:
		return found[0]
	default:
		return doorSeveral
	}
}

func accessSwitchedOn(value string) bool {
	if value == "" {
		return false
	}
	on, err := strconv.ParseBool(value)
	return err != nil || on
}

// validate is config.Validate from where this command stands: an operator's
// shell, which may not hold the shared secret.
//
// A unit may hand the daemon its secret through an EnvironmentFile, and then no
// file on that host validates from a shell: the check stops at the missing
// secret and says nothing about the rest. Waving such a file through would hide
// a malformed address behind the secret's absence. So where neither this shell
// nor the file names a secret, a stand-in is supplied for the length of the
// check and every other setting is judged for real. The stand-in is never
// written anywhere; whether the unit really supplies one is the daemon's own
// start to say, which is why the service is checked after it.
func (s *setup) validate(contents []byte) error {
	getenv := s.getenv
	if file, err := config.ParseFile(s.path, contents, io.Discard); err == nil {
		if _, inFile := file.Lookup(config.EnvSharedSecret); !inFile && s.getenv(config.EnvSharedSecret) == "" {
			getenv = func(name string) string {
				if name == config.EnvSharedSecret {
					return strings.Repeat("0123456789abcdef", 4)
				}
				return s.getenv(name)
			}
		}
	}
	return config.Validate(contents, getenv)
}

// chooseDoor reports the door the file has, and writes a new one if asked. It
// returns whether the file was written and which door it now names.
func (s *setup) chooseDoor(current []byte, existing door) (bool, door, error) {
	switch existing {
	case doorNone:
		sayln(s.out, "This configuration gives the dashboard no door, so it admits nobody.")
	case doorOIDC, doorSeveral:
		// Neither is replaced here. An OpenID Connect door carries a client
		// secret and a redirect agreed with a provider, which this command does
		// not collect; and a file naming two doors needs a person to decide which
		// one was meant, since removing either is removing a credential.
		say(s.out, "The dashboard's door is %s, set in %s. Setup leaves that as it is; edit the file to change it.\n", existing, s.path)
		return false, existing, nil
	default:
		say(s.out, "The dashboard's door is %s.\n", existing)
		replace, err := s.confirm("Replace it?", false)
		if err != nil {
			return false, existing, err
		}
		if !replace {
			return false, existing, nil
		}
	}

	for {
		sayln(s.out, "")
		sayln(s.out, "  1  dashboard password   for a host on a network you control")
		sayln(s.out, "  2  Cloudflare Access    for a host reached through a Cloudflare Tunnel")
		answer, err := s.ask("Which door? [1/2]: ")
		if err != nil {
			return false, existing, err
		}

		var chosen door
		var candidate []byte
		switch answer {
		case "1":
			chosen = doorPassword
			candidate, err = s.passwordDoor(current)
		case "2":
			chosen = doorAccess
			candidate, err = s.accessDoor(current)
		default:
			sayln(s.out, "Answer 1 or 2.")
			continue
		}
		if err != nil {
			return false, existing, err
		}

		if err := s.validate(candidate); err != nil {
			// The daemon's own refusal, which names a setting and never a value.
			say(s.out, "The daemon would not start on that: %v\nNothing was written. Try again.\n", err)
			continue
		}

		wrote, err := s.write(current, candidate, existing, chosen)
		return wrote, doorAfter(wrote, existing, chosen), err
	}
}

func doorAfter(wrote bool, existing, chosen door) door {
	if wrote {
		return chosen
	}
	return existing
}

// passwordDoor collects the password door's two values and returns the file
// with them set and the Access door's keys gone.
func (s *setup) passwordDoor(current []byte) ([]byte, error) {
	sayln(s.out, "")
	sayln(s.out, "Without TLS in front of the daemon, the passphrase crosses the network in clear,")
	sayln(s.out, "and anyone who can watch that network gets an unsandboxed shell on this host.")
	sayln(s.out, "Use this only on a network you control, or put a reverse proxy with a certificate in front.")

	passphrase, err := s.newPassphrase()
	if err != nil {
		return nil, err
	}
	candidate := current
	for _, key := range accessKeys() {
		candidate = config.Unset(candidate, key)
	}
	candidate = config.Set(candidate, config.KeyForVar(config.EnvDashboardPassword), passphrase)

	// The environment beats the file, so a unit that pins the listener makes a
	// `listen` written here a line that means nothing. It is said and left.
	if pinned := s.unitListen(); pinned != "" {
		say(s.out, "The service unit sets %s=%s, which overrides the file, so the listen address is left to it.\n", config.EnvListen, pinned)
		return candidate, nil
	}

	listen, err := s.newListen(current)
	if err != nil {
		return nil, err
	}
	return config.Set(candidate, config.KeyForVar(config.EnvListen), listen), nil
}

// newListen asks where the daemon should listen, and stops an operator moving
// the listener out from under sessions that are running.
//
// A daemon's tmux server and its session journal are both named after the
// address it listens on. One restarted on a new address therefore starts on an
// empty server: the sessions on the old one keep running, appear on no
// dashboard, and are reaped by nothing. Those are unsandboxed shells with no
// owner, the state Principle VI ranks above every inconvenience.
func (s *setup) newListen(current []byte) (string, error) {
	now := config.DefaultListen
	if file, err := config.ParseFile(s.path, current, io.Discard); err == nil {
		if v, _ := file.Lookup(config.EnvListen); v != "" {
			now = v
		}
	}
	offered := defaultPasswordListen
	if now != config.DefaultListen {
		offered = now
	}

	listen, err := s.askDefault("Listen address", offered)
	if err != nil {
		return "", err
	}
	if tmuxctl.SocketFor(listen) == tmuxctl.SocketFor(now) {
		return listen, nil
	}
	live := s.sessionsOn(now)
	if live == 0 {
		return listen, nil
	}

	say(s.out, "%d session(s) are running under the current address, %s.\n", live, now)
	sayln(s.out, "A daemon moved to a new address starts on a new tmux server: it would not list them,")
	sayln(s.out, "could not destroy them, and would never reap them. Destroy them from the dashboard first,")
	say(s.out, "or end them all with: tmux %s kill-server\n", strings.Join(s.tmuxServer(now), " "))
	keep, err := s.confirm(fmt.Sprintf("Keep listening on %s for now?", now), true)
	if err != nil {
		return "", err
	}
	if keep {
		return now, nil
	}
	return listen, nil
}

// sessionsOn counts the tmux sessions on the server a daemon listening on
// listen owns. No server is no sessions.
//
// tmux keeps a named socket under $TMUX_TMPDIR, and the daemon's is the unit's,
// which need not be this shell's. Where the unit sets one the socket is named
// by path, so the count is of the server the daemon is using and an empty
// answer is not just a look in the wrong directory.
func (s *setup) sessionsOn(listen string) int {
	out, err := s.run("tmux", append(s.tmuxServer(listen), "list-sessions", "-F", "#{session_name}")...)
	if err != nil {
		return 0
	}
	return len(strings.Fields(out))
}

// tmuxServer is how to address the tmux server of a daemon listening on listen:
// by name, or by path where the unit keeps its sockets somewhere of its own. The
// count and the command printed for the operator both use it, so the sessions
// reported are the ones the printed command ends.
func (s *setup) tmuxServer(listen string) []string {
	if dir := s.unitEnvironment("TMUX_TMPDIR"); dir != "" {
		return []string{"-S", filepath.Join(dir, "tmux-"+strconv.Itoa(os.Getuid()), tmuxctl.SocketFor(listen))}
	}
	return []string{"-L", tmuxctl.SocketFor(listen)}
}

// unitListen is the listen address the service unit pins through its own
// environment, or "" when it pins none. An EnvironmentFile is not seen here;
// the check after a start is what catches a daemon that came up elsewhere.
func (s *setup) unitListen() string { return s.unitEnvironment(config.EnvListen) }

// unitEnvironment is the value the service unit's own Environment= lines give
// one variable, or "" when they give none.
func (s *setup) unitEnvironment(name string) string {
	out, err := s.run("systemctl", "--user", "show", serviceName, "--property=Environment", "--value")
	if err != nil {
		return ""
	}
	for _, assignment := range strings.Fields(out) {
		if value, ok := strings.CutPrefix(assignment, name+"="); ok {
			return value
		}
	}
	return ""
}

// newPassphrase reads a passphrase twice without echo, and asks again until the
// two agree and the daemon would accept them.
func (s *setup) newPassphrase() (string, error) {
	for {
		first, err := s.secret("Passphrase (at least 16 characters): ")
		if err != nil {
			return "", err
		}
		switch {
		case len(first) < config.MinDashboardPasswordLen:
			say(s.out, "That is shorter than %d characters. Try again.\n", config.MinDashboardPasswordLen)
			continue
		case first != strings.TrimSpace(first):
			// The file's grammar trims a value's ends, so the daemon would
			// compare against something other than what was typed.
			sayln(s.out, "A passphrase cannot begin or end with a space. Try again.")
			continue
		}
		second, err := s.secret("Again: ")
		if err != nil {
			return "", err
		}
		if first != second {
			sayln(s.out, "Those two did not match. Try again.")
			continue
		}
		return first, nil
	}
}

// accessDoor collects the Access door's three values and returns the file with
// them set, Access enabled, and the password gone. The listen address is left
// alone: Access is reached through a tunnel to loopback, and an operator who
// moved the listener did so on purpose.
func (s *setup) accessDoor(current []byte) ([]byte, error) {
	sayln(s.out, "")
	sayln(s.out, "The tunnel and the Access application are set up at Cloudflare; this records what the daemon checks.")

	keys := accessKeys()
	prompts := []string{
		"Team domain (https://<team>.cloudflareaccess.com): ",
		"Application audience (AUD) tag: ",
		"Allowed emails (comma separated): ",
	}

	candidate := config.Unset(current, config.KeyForVar(config.EnvDashboardPassword))
	candidate = config.Set(candidate, keys[0], "true")
	for i, prompt := range prompts {
		value, err := s.askRequired(prompt)
		if err != nil {
			return nil, err
		}
		candidate = config.Set(candidate, keys[i+1], value)
	}
	return candidate, nil
}

// write shows what is about to change, by key and never by value, and replaces
// the file once the operator agrees. The file it replaces is kept as the backup
// the daemon already falls back to.
func (s *setup) write(current, candidate []byte, existing, chosen door) (bool, error) {
	sayln(s.out, "")
	say(s.out, "This sets the door to %s in %s:\n", chosen, s.path)
	for _, key := range changedKeys(chosen) {
		say(s.out, "  set     %s\n", key)
	}
	if existing != doorNone && existing != chosen {
		for _, key := range removedKeys(chosen) {
			say(s.out, "  remove  %s\n", key)
		}
	}
	agreed, err := s.confirm("Write it?", false)
	if err != nil {
		return false, err
	}
	if !agreed {
		sayln(s.out, "Nothing was written.")
		return false, nil
	}

	// The backup is the file the daemon falls back to when the live one stops
	// loading, so only a file the daemon could start from is allowed to become
	// it. Replacing a working backup with a broken original would leave a host
	// with no known-good copy at all.
	backup := config.BackupPath(s.path)
	kept := s.validate(current) == nil
	if kept {
		if err := config.WriteFile(backup, current, 0o600); err != nil {
			return false, fmt.Errorf("keep a copy of the configuration before changing it: %w", err)
		}
	}
	if err := config.WriteFile(s.path, candidate, 0o600); err != nil {
		return false, err
	}
	if kept {
		say(s.out, "Wrote %s. The file it replaced is %s.\n", s.path, backup)
	} else {
		say(s.out, "Wrote %s. The file it replaced would not have started the daemon, so %s was left as it was.\n", s.path, backup)
	}
	return true, nil
}

func changedKeys(chosen door) []string {
	if chosen == doorPassword {
		return []string{config.KeyForVar(config.EnvDashboardPassword), config.KeyForVar(config.EnvListen)}
	}
	return accessKeys()
}

func removedKeys(chosen door) []string {
	if chosen == doorPassword {
		return accessKeys()
	}
	return []string{config.KeyForVar(config.EnvDashboardPassword)}
}

// offerLinger enables lingering if the operator wants it. Without it a
// `systemctl --user` unit stops when the session that enabled it ends, and the
// symptom arrives minutes later looking nothing like its cause.
func (s *setup) offerLinger() error {
	name, err := s.username()
	if err != nil {
		return fmt.Errorf("work out which user this is: %w", err)
	}

	sayln(s.out, "")
	// An unreadable answer is treated as "not enabled": asking a question whose
	// answer was already yes costs a keypress, and skipping it costs the service.
	if state, err := s.run("loginctl", "show-user", name, "--property=Linger", "--value"); err == nil && strings.TrimSpace(state) == "yes" {
		sayln(s.out, "Lingering is already enabled, so the service keeps running after you log out.")
		return nil
	}

	sayln(s.out, "Lingering is off: the service would stop when you log out.")
	enable, err := s.confirm("Keep crswd running after you log out (loginctl enable-linger)?", true)
	if err != nil {
		return err
	}
	if !enable {
		return nil
	}
	if _, err := s.run("loginctl", "enable-linger", name); err != nil {
		return fmt.Errorf("loginctl enable-linger failed: %w", err)
	}
	sayln(s.out, "Lingering enabled.")
	return nil
}

// offerService starts the service, or restarts it when it is already running on
// a configuration that has just changed, and checks that it came up.
func (s *setup) offerService(configChanged bool) error {
	sayln(s.out, "")
	running := s.serviceActive()

	// The default answer follows what is known. A change made in this run needs
	// a restart to mean anything. With none made, the daemon may still be on a
	// configuration an earlier run wrote and whose restart was declined, which
	// this command cannot tell from here, so it asks and defaults to leaving a
	// running daemon alone.
	question, def := "Enable and start crswd now?", true
	argv := []string{"--user", "enable", "--now", serviceName}
	switch {
	case running && configChanged:
		question = "crswd is running on the previous configuration. Restart it to apply the change?"
		argv = []string{"--user", "restart", serviceName}
	case running:
		question, def = "crswd is running. Restart it, to apply a configuration changed earlier?", false
		argv = []string{"--user", "restart", serviceName}
	}

	agreed, err := s.confirm(question, def)
	if err != nil {
		return err
	}
	if !agreed {
		if running && !configChanged {
			return nil
		}
		say(s.out, "Left as it is. When you are ready: systemctl %s\n", strings.Join(argv, " "))
		return nil
	}
	// Checked again here, whatever this run did or did not write. The file may
	// have been edited by hand since the daemon last read it, and a restart onto
	// a configuration the daemon refuses takes a working one offline.
	onDisk, err := os.ReadFile(s.path)
	if err != nil {
		return fmt.Errorf("read the configuration file: %w", err)
	}
	if err := s.validate(onDisk); err != nil {
		// A question and never a refusal: this shell may lack something the
		// unit's environment supplies. The default is the answer that changes
		// nothing.
		say(s.out, "Checked from this shell, the configuration on disk would not start the daemon: %v\n", err)
		sayln(s.out, "If the service unit supplies what is missing, it will start; if not, it will stop and stay stopped.")
		anyway, err := s.confirm("Go ahead anyway?", false)
		if err != nil {
			return err
		}
		if !anyway {
			sayln(s.out, "The service was left as it is.")
			return nil
		}
	}

	if _, err := s.run("systemctl", argv...); err != nil {
		return fmt.Errorf("systemctl %s failed: %w; the daemon's own reason is in `%s`", strings.Join(argv, " "), err, journalCommandLine)
	}

	// A unit that fails its configuration exits within a moment of starting, so
	// "active" straight after the command returns proves little. It has to still
	// be active a few seconds on.
	for range 5 {
		s.sleep(time.Second)
		if !s.serviceActive() {
			return fmt.Errorf("crswd started and did not stay up; it has said why in `%s`", journalCommandLine)
		}
	}
	sayln(s.out, "crswd is running.")
	return nil
}

func (s *setup) serviceActive() bool {
	_, err := s.run("systemctl", "--user", "is-active", "--quiet", serviceName)
	return err == nil
}

// sayWhereToGo ends the run with the address to open.
func (s *setup) sayWhereToGo(d door) error {
	sayln(s.out, "")
	switch d {
	case doorPassword:
		current, err := os.ReadFile(s.path)
		if err != nil {
			return fmt.Errorf("read the configuration file: %w", err)
		}
		file, err := config.ParseFile(s.path, current, io.Discard)
		if err != nil {
			return err
		}
		listen, _ := file.Lookup(config.EnvListen)
		if pinned := s.unitListen(); pinned != "" {
			listen = pinned
		}
		say(s.out, "Sign in at http://%s/login\n", s.browsable(listen))
	case doorAccess:
		sayln(s.out, "Open the hostname your Cloudflare Tunnel routes to this daemon. Access decides who reaches it.")
	case doorNone:
		sayln(s.out, "The dashboard still has no door. Run `crswd setup` again to give it one.")
	default:
	}
	return nil
}

// browsable turns a listen address into one a browser can be pointed at: an
// unspecified host is replaced by this machine's own address on the network.
func (s *setup) browsable(listen string) string {
	if listen == "" {
		listen = config.DefaultListen
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = s.lanAddress()
	}
	return net.JoinHostPort(host, port)
}

// ask prints a prompt and reads one line.
func (s *setup) ask(prompt string) (string, error) {
	say(s.out, "%s", prompt)
	line, err := s.in.ReadString('\n')
	if err != nil && (!errors.Is(err, io.EOF) || line == "") {
		if errors.Is(err, io.EOF) {
			return "", errInputEnded
		}
		return "", fmt.Errorf("read the answer: %w", err)
	}
	return strings.TrimSpace(line), nil
}

func (s *setup) askDefault(prompt, def string) (string, error) {
	answer, err := s.ask(fmt.Sprintf("%s [%s]: ", prompt, def))
	if err != nil {
		return "", err
	}
	if answer == "" {
		return def, nil
	}
	return answer, nil
}

func (s *setup) askRequired(prompt string) (string, error) {
	for {
		answer, err := s.ask(prompt)
		if err != nil {
			return "", err
		}
		if answer != "" {
			return answer, nil
		}
		sayln(s.out, "That one is needed.")
	}
}

// confirm asks a yes-or-no question. Enter takes the default, which is "no" for
// anything that writes a credential or replaces one.
func (s *setup) confirm(question string, def bool) (bool, error) {
	hint := "[y/N]"
	if def {
		hint = "[Y/n]"
	}
	for {
		answer, err := s.ask(fmt.Sprintf("%s %s: ", question, hint))
		if err != nil {
			return false, err
		}
		switch strings.ToLower(answer) {
		case "":
			return def, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		default:
			sayln(s.out, "Answer y or n.")
		}
	}
}

// secret reads one line with the terminal's echo off.
//
// A terminal that cannot be switched is a refusal: reading a passphrase with
// echo on puts it on the screen and in the scrollback, which is the thing the
// settings page spent a milestone never doing.
func (s *setup) secret(prompt string) (string, error) {
	if _, err := s.run("stty", "-echo"); err != nil {
		return "", fmt.Errorf("could not switch the terminal's echo off, so no passphrase was read: %w", err)
	}
	defer func() {
		_, _ = s.run("stty", "echo") //nolint:errcheck // the read is over either way; a failed restore is the operator's `stty echo` to type.
		sayln(s.out, "")
	}()

	say(s.out, "%s", prompt)
	line, err := s.in.ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) {
			return "", errInputEnded
		}
		return "", fmt.Errorf("read the passphrase: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// runProgram runs one program with the terminal attached, which is what lets
// stty reach it, and returns what the program printed.
func runProgram(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...) //nolint:gosec,noctx // G204: every caller passes literals and this process's own user name; an interactive command with no deadline to carry.
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	return string(out), err
}

// stdinIsTerminal reports whether a person can be typing into this process.
//
// A character device is necessary and not sufficient: /dev/null is one, and it
// is what CI and a detached run hand a command. `stty -g` only succeeds against
// a real terminal, and it is the program the passphrase prompt depends on
// anyway, so a host where it is missing is refused here rather than half way.
func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	_, err = runProgram("stty", "-g")
	return err == nil
}

func currentUsername() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

// firstLANAddress is this machine's first non-loopback IPv4 address, or a
// placeholder the operator fills in. It asks the kernel for its interfaces and
// sends nothing.
func firstLANAddress() string {
	addrs, err := net.InterfaceAddrs()
	if err == nil {
		for _, addr := range addrs {
			if ipnet, ok := addr.(*net.IPNet); ok && !ipnet.IP.IsLoopback() && ipnet.IP.To4() != nil {
				return ipnet.IP.String()
			}
		}
	}
	return "<this host's address>"
}
