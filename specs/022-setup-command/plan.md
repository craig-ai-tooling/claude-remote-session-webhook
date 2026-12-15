# Implementation Plan: `crswd setup`

**Branch**: `022-setup-command` | **Date**: 2026-12-14 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/022-setup-command/spec.md`

## Summary

Add a `setup` subcommand to the daemon binary. Run at a terminal, it asks which browser door the dashboard gets,
collects that door's values, validates the candidate configuration with `config.Validate`, writes it with
`config.WriteFile` after keeping a backup, then offers to enable lingering and to enable and start the systemd user
unit, and prints the address to open. The installer's closing message and the README point at it.

## Technical Context

**Language/Version**: Go, `go 1.23.0` in `go.mod`

**Primary Dependencies**: standard library only. The module has no third-party dependency and this feature adds none.

**Storage**: the configuration file at `config.DefaultPath`, and its backup at `config.BackupPath`

**Testing**: `go test ./...`, table-driven, no network, no real `systemctl`, no real terminal

**Target Platform**: Linux with a systemd user session, host execution mode

**Project Type**: CLI subcommand of an existing daemon

**Performance Goals**: none; an interactive command

**Constraints**: no secret in any output or error; no shell string; nothing written without confirmation

**Scale/Scope**: one new file in `cmd/crswd` with its test, one small addition to `internal/config`, three doc edits

## Constitution Check

| Principle | Verdict | Why |
|---|---|---|
| I. Security is a gate | Pass | No handler, route or auth check changes. The command writes keys the operator already writes by hand, and `config.Validate` refuses what startup refuses. Secrets are read without echo and never printed (FR-015). External programs get fixed argv (FR-020). |
| II. Unknowns surfaced | Pass | No open clarification. Three defaults are recorded as assumptions in the spec. |
| III. Verifiable | Pass | Every FR has a test that drives the command through injected input, output and a fake command runner. |
| IV. Smallest correct change | Pass | One new command. `config.Set`, `Validate`, `WriteFile` and `BackupPath` are reused; one `config.Unset` is added because replacing a door needs it. |
| V. Standards enforced | Pass | No hook or workflow changes. |
| VI. Blast radius bounded | Pass, with a note | The password door on a LAN address already exists and is documented. The command does not widen what the configuration permits. It makes that door quicker to reach, so it prints the cleartext warning before asking for the address (FR-008) and the daemon's own startup bounds still apply through `Validate`. Nothing new becomes reachable. |
| VII. Design system | N/A | No template or CSS. |

Re-checked after design: unchanged.

## Project Structure

### Documentation (this feature)

```text
specs/022-setup-command/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/setup-cli.md
└── tasks.md
```

### Source Code (repository root)

```text
cmd/crswd/
├── main.go            # dispatch `setup`, usage line
├── config_cmd.go      # usage text gains the setup line
├── setup_cmd.go       # the command
└── setup_cmd_test.go
internal/config/
├── write.go           # Unset
└── write_test.go
install.sh             # closing message
README.md              # install section
deploy/README.md       # only if it repeats the three manual steps
internal/release/      # existing tests that pin install.sh and README wording
```

**Structure Decision**: the command lives in `cmd/crswd` beside `config_cmd.go` and `unit_cmd.go`, which are the
existing subcommands and the same shape. No new package.

## Complexity Tracking

No violations.
