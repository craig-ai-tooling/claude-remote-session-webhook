# Feature Specification: `crswd setup`

**Feature Branch**: `022-setup-command`

**Created**: 2026-12-14

**Status**: Draft

**Input**: User description: "`crswd setup`, an interactive subcommand that takes a freshly installed host to a dashboard the operator can open, replacing the three manual steps the installer leaves."

## Context

The installer is one command. It then leaves the operator three steps done by hand: edit the configuration file to
give the dashboard a door, run `loginctl enable-linger`, and run `systemctl --user enable --now crswd`. The first of
those means reading a long section of the README to learn which keys a door needs, and the second is easy to skip and
fails minutes later with a symptom that looks nothing like its cause.

The installer starts nothing on purpose: it runs from a pipe, and whether to run a daemon that spawns shells with the
permission prompt off is not a decision to take from inside one. That rule stays. `crswd setup` is a command the
operator types at a terminal, so every step it takes is one they chose and confirmed.

A request that passes the browser door causes unsandboxed code execution on the host. This feature adds no door and no
new way to reach one. It writes the same keys an operator writes by hand, through the same validation the daemon
applies at startup.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - From a fresh install to an open dashboard with a password (Priority: P1)

An operator has just run the installer on a machine on their own network. They run `crswd setup`, choose the dashboard
password door, type a passphrase twice, accept the listen address, and say yes to keeping the daemon running after
logout and to starting it. The command prints the address of the sign-in page. They open it and sign in.

**Why this priority**: It is the shortest path from install to a working dashboard, and it needs nothing outside the
host.

**Independent Test**: On a host holding only what the installer wrote, run the command, answer its questions, and
confirm the configuration holds the password door, the service is running, and the printed address serves the sign-in
form.

**Acceptance Scenarios**:

1. **Given** a configuration with no door, **When** the operator chooses the password door and enters a passphrase of
   16 or more characters twice, **Then** the configuration gains the password and the listen address, keeps every
   other line as it was, and stays readable only by its owner.
2. **Given** the operator enters a passphrase under 16 characters, or two that differ, **When** they submit it,
   **Then** it is refused with the reason and asked for again, and nothing is written.
3. **Given** the configuration has been written, **When** the operator agrees to start the service, **Then** the
   service is enabled and started, the command confirms it is running, and it prints the sign-in address.
4. **Given** the service fails to come up, **When** the command checks it, **Then** it says so, prints the command
   that shows the daemon's own refusal, and exits with a failure status.
5. **Given** any run, **When** the operator types the passphrase, **Then** it is not shown on screen and appears in
   nothing the command prints.

---

### User Story 2 - Choose Cloudflare Access instead (Priority: P2)

An operator who reaches the host through a Cloudflare Tunnel runs `crswd setup`, chooses Cloudflare Access, and enters
the team domain, the application audience tag and the allowed email addresses. The daemon keeps listening on loopback.
The command says what it cannot do for them: the tunnel and the Access application are set up at Cloudflare.

**Why this priority**: It is the other documented deployment. It is second because most of its work is outside the
host and stays manual.

**Independent Test**: Run the command, choose Access, enter the three values, and confirm the configuration holds an
enabled Access door and no password.

**Acceptance Scenarios**:

1. **Given** a configuration with no door, **When** the operator chooses Access and enters the three values, **Then**
   the configuration gains the Access keys with Access enabled, and the listen address is left alone.
2. **Given** a value the daemon would refuse at startup, **When** the command validates the result, **Then** it
   prints the daemon's reason, writes nothing, and asks again.

---

### User Story 3 - Run it again on a configured host (Priority: P2)

An operator runs `crswd setup` on a host that already has a door. The command says which door is set and asks whether
to replace it. Answering no changes nothing in the configuration and moves on to the remaining steps, so the command
is also the way to finish a setup that stopped half way.

**Why this priority**: A setup command that damages a working host on a second run would be worse than none.

**Independent Test**: Run the command twice. On the second run decline every change and confirm the configuration
file is byte for byte the same.

**Acceptance Scenarios**:

1. **Given** a door is already configured, **When** the operator declines to replace it, **Then** the configuration is
   not written.
2. **Given** the password door is configured, **When** the operator chooses to replace it with Access, **Then** the
   password is removed from the configuration in the same write that adds Access, so the file never names two doors.
3. **Given** the service is already running and the configuration changed, **When** the command reaches the start
   step, **Then** it asks whether to restart the service to apply the change.
4. **Given** lingering is already enabled, **When** the command reaches that step, **Then** it says so and does not
   ask.

### Edge Cases

- Standard input is not a terminal (a pipe, a script, CI): the command refuses and changes nothing.
- There is no configuration file: the command refuses and names the installer, because the shared secret and the
  allowed roots are the installer's to write.
- The daemon is configured for Kubernetes execution: the command refuses, as `crswd unit` does.
- The OpenID Connect door is configured: the command reports it and offers no replacement, since that door's values
  are not ones it collects.
- The operator interrupts the command while typing a passphrase: the terminal echoes again afterwards.
- The operator declines the write at the final confirmation: nothing is written.
- `loginctl` or `systemctl` is missing or fails: the command reports the failure and the command it ran, and the
  configuration it already wrote stays.
- The terminal cannot be put into no-echo mode: the command refuses to read a passphrase.

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: The daemon binary MUST offer a `setup` subcommand that runs instead of the daemon and never beside it.
- **FR-002**: The command MUST refuse to run when standard input is not a terminal, and MUST change nothing when it
  refuses.
- **FR-003**: The command MUST refuse in Kubernetes execution mode.
- **FR-004**: The command MUST refuse when no configuration file exists, and name the installer.
- **FR-005**: The command MUST report which browser door the configuration already names, if any, before asking
  anything.
- **FR-006**: The command MUST offer exactly two doors to configure: the dashboard password and Cloudflare Access.
- **FR-007**: For the password door the command MUST read the passphrase twice without echo, refuse one shorter than
  the daemon's minimum or one whose two entries differ, and ask for a listen address with the documented default.
- **FR-008**: Before the password door's listen address is asked for, the command MUST state that without TLS in
  front of the daemon the passphrase crosses the network in clear.
- **FR-009**: For the Access door the command MUST collect the team domain, the audience tag and the allowed email
  addresses, and MUST enable Access.
- **FR-010**: The command MUST validate the candidate configuration with the same check the daemon applies at
  startup before writing, and MUST write nothing that fails it.
- **FR-011**: The command MUST show which keys it is about to set and remove, never a secret value, and write only
  after the operator confirms.
- **FR-012**: A write MUST keep a copy of the previous file as the backup the daemon already knows, MUST be atomic,
  and MUST leave the file readable only by its owner.
- **FR-013**: A write MUST leave every line it was not asked about as it was, comments included.
- **FR-014**: Replacing one door with the other MUST remove the first door's keys in the same write. The file MUST
  never name two doors as a result of this command.
- **FR-015**: The command MUST never print, log or place in an error message a passphrase, the shared secret, or any
  other secret value.
- **FR-016**: The command MUST report whether lingering is enabled for the operator, and offer to enable it when it
  is not.
- **FR-017**: The command MUST offer to enable and start the service, or to restart it when it is already running
  and the configuration changed. Each is done only on an affirmative answer.
- **FR-018**: After starting or restarting, the command MUST check that the service is running, and on failure MUST
  print the command that shows the daemon's refusal and exit with a failure status.
- **FR-019**: The command MUST end by printing the address to open: the sign-in page for the password door, and for
  Access a statement that the address is the hostname configured at Cloudflare.
- **FR-020**: Every external program the command runs MUST be run with a fixed argument list. No shell string is
  built, and nothing the operator typed becomes an argument.
- **FR-021**: The installer's closing message and the README's install section MUST name `crswd setup` as the next
  step, and keep the manual steps documented.

### Key Entities

- **Configuration file**: the file the daemon reads at startup. The command adds or removes door keys and the listen
  address in it and touches nothing else.
- **Browser door**: the one way a browser is admitted. Password, Cloudflare Access or OpenID Connect; at most one.
- **Backup**: the previous configuration file, kept beside it under the name the daemon falls back to.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: An operator on a freshly installed host reaches the sign-in page in under two minutes using one command
  after the installer, without opening the configuration file or the README.
- **SC-002**: A second run in which the operator declines every change leaves the configuration file byte for byte
  unchanged.
- **SC-003**: In every run, including every failure, no secret value appears on screen or in the command's output.
- **SC-004**: No run leaves a configuration the daemon refuses to start from.
- **SC-005**: Run without a terminal, the command changes nothing and starts nothing.

## Assumptions

- The OpenID Connect door stays configured by hand. Its values include a client secret and a redirect address agreed
  with a provider, and collecting them is out of scope.
- The command does not install or configure `cloudflared`, create the tunnel, or create the Access application.
- The command validates against the operator's own shell environment. A unit that sets configuration through
  `Environment=` lines still overrides the file, as documented, and the check after start is what catches a daemon
  that did not come up.
- The default listen address offered for the password door is `0.0.0.0:8765`, the one the README documents for that
  path. The operator may type another.
- The installer keeps its rule of enabling and starting nothing. Only its closing message changes.
- Host mode on Linux with a systemd user session, which is everything the installer supports.
