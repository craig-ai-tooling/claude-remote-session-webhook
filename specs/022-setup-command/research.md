# Research: `crswd setup`

## R1. Reading a passphrase without echo, with no dependency

- **Decision**: run `stty -echo` and `stty echo` with standard input attached, through the command runner, and
  restore echo in a deferred call and on SIGINT. If `stty` is missing or fails, refuse to read a passphrase.
- **Rationale**: the module has no third-party dependency, and `golang.org/x/term` would be the first. `stty` is in
  coreutils on every host the installer supports. The argv is fixed.
- **Alternatives considered**: `golang.org/x/term` (a first dependency for one call); a raw `ioctl` through `syscall`
  and `unsafe` (more code to review than the feature it serves); reading with echo (rejected by FR-007).

## R2. Detecting a terminal

- **Decision**: `os.Stdin.Stat()` reports a character device and `stty -g` succeeds, behind a field on the command
  so tests can set it.
- **Rationale**: the character-device check alone passes for `/dev/null`, which is what CI and a detached run hand
  a command. `stty -g` fails there and succeeds on a terminal, and R1 already depends on `stty`.
- **Alternatives considered**: the character-device check alone (found wrong in the hand run of quickstart.md).

## R3. Which door is configured

- **Decision**: parse the file with `config.ReadFile` and look up three keys: `dashboard_password` means password,
  `access_team_domain` or `access_enabled` means Access, `oidc_issuer` means OpenID Connect. More than one is
  reported as "more than one door", which the daemon already refuses at startup.
- **Rationale**: these are the keys `browserDoorAdmits` and `validateDoors` read. The file is the only layer the
  command edits, so it is the only layer it reports.
- **Alternatives considered**: a full `config.Load` (needs the daemon's environment and fails on a doorless
  non-loopback listen, which is one of the states this command exists to fix).

## R4. Writing

- **Decision**: build the candidate with `config.Set` and a new `config.Unset`, check it with
  `config.Validate(candidate, os.Getenv)`, copy the current bytes to `config.BackupPath(path)` with
  `config.WriteFile(..., 0600)`, then `config.WriteFile(path, candidate, 0600)`.
- **Rationale**: the same three functions the settings page's edit uses, so the two writers cannot disagree about
  what a valid file is. `Set` keeps comments and ordering (FR-013).
- **Alternatives considered**: regenerating the file (loses the operator's comments); writing through
  `config.MigrateFile` (it is for schema changes and would rewrite more than was asked).

## R5. Removing a door's keys

- **Decision**: `config.Unset(contents, key)` deletes the first uncommented assignment of that key and returns the
  rest unchanged. Replacing password with Access unsets `dashboard_password`; replacing Access with password unsets
  `access_enabled`, `access_team_domain`, `access_aud` and `access_allowed_emails`.
- **Rationale**: FR-014. A commented-out line is the operator's note and is left.
- **Alternatives considered**: commenting the line out (leaves a secret in the file under a `#`).

## R6. systemd and lingering

- **Decision**: fixed argv through one runner interface.
  `loginctl show-user <name> --property=Linger --value` reads it, `loginctl enable-linger <name>` sets it,
  `systemctl --user is-active --quiet crswd` reads the state, `systemctl --user enable --now crswd` and
  `systemctl --user restart crswd` change it. `<name>` comes from `os/user.Current()`, never from input.
- **Rationale**: these are the commands the README documents. An unreadable linger state is treated as "not
  enabled" and the offer is made.
- **Alternatives considered**: D-Bus (a dependency); writing `/var/lib/systemd/linger` (root only).

## R7. After starting

- **Decision**: poll `is-active` for up to five seconds. On failure print
  `journalctl --user -u crswd -e` and exit 1.
- **Rationale**: every configuration bound is a startup failure with a reason in the journal. The unit's
  `Environment=` lines can override the file, which the command's own validation cannot see.

## R8. Existing tests that pin the installer and README wording

- **Decision**: read `internal/release/install_test.go`, `internal/release/readme_test.go` and
  `internal/config/docs_test.go` before editing `install.sh` and `README.md`, and update what they pin.
- **Rationale**: those tests hold the docs to the code. An edit that breaks one is a docs change the tests must
  learn in the same PR.

## R9. Moving the listener under live sessions (found in review)

- **Decision**: before writing a `listen` whose `tmuxctl.SocketFor` differs from the current one, count sessions on
  the current server with `tmux -L <socket> list-sessions`. With any running, say so, print the command that ends
  them, and default to keeping the current address.
- **Rationale**: the tmux server and the session journal are both named after the listen address. A daemon restarted
  on a new address sees none of the old sessions, so they become unsandboxed shells nothing lists or reaps
  (Principle VI).
- **Alternatives considered**: refusing the move outright (an operator with sessions they mean to abandon has no
  way through); migrating sessions between servers (a feature of its own).

## R10. A listener pinned by the unit (found in review)

- **Decision**: read `systemctl --user show crswd --property=Environment --value`. When it carries `CRSW_LISTEN`,
  write no `listen`, say why, and print that address at the end.
- **Rationale**: the environment beats the file, so a `listen` written under a pinned unit means nothing and the
  printed address would be wrong. An `EnvironmentFile` is not visible this way; the check after start still applies.
