---

description: "Task list for crswd setup"
---

# Tasks: `crswd setup`

**Input**: Design documents from `/specs/022-setup-command/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/setup-cli.md

**Tests**: Required. AGENTS.md demands a test that fails without each change.

**Rules for every task**: standard library only; read `docs/security.md` and `docs/conventions.md` before the first
Go task; no secret in any output or error; `go build ./... && go test ./... && golangci-lint run` green before each
commit.

## Format: `[ID] [P?] [Story] Description`

## Phase 1: Foundation

- [x] T001 Baseline: `go build ./... && go test ./... && golangci-lint run` on the branch before any change.
  Known pre-existing: `go vet -tags quickstart` fails at cmd/crswd/quickstart_test.go on `main`.
- [x] T002 [P] `config.Unset` in internal/config/write.go with tests in internal/config/write_test.go: removes the
  one uncommented assignment, leaves comments and every other line, is a no-op for an absent key.
- [x] T003 Dispatch `setup` in cmd/crswd/main.go, add its line to `configUsage`, refuse arguments, refuse Kubernetes
  mode, refuse without a terminal (FR-001 to FR-003).

## Phase 2: US1, password door (P1)

- [x] T004 [US1] Tests in cmd/crswd/setup_cmd_test.go driving the command through scripted input and a fake runner:
  short passphrase refused, mismatch refused, valid run writes `dashboard_password` and `listen`, keeps other lines,
  mode 0600, backup written, passphrase absent from all output, decline at the write prompt writes nothing.
- [x] T005 [US1] Implement the password flow in cmd/crswd/setup_cmd.go: no-echo read through `stty`, the cleartext
  warning, listen address default, `config.Validate`, backup, `config.WriteFile` (FR-007, FR-008, FR-010 to FR-013,
  FR-015).
- [x] T006 [US1] Lingering and service steps with the check after start and the printed address (FR-016 to FR-020),
  with tests for: linger already on, start accepted, start declined, service fails to come up, a command missing.

## Phase 3: US2, Access door (P2)

- [x] T007 [US2] Tests and implementation for the Access flow: three values collected, `access_enabled = true`,
  listen untouched, a value the daemon refuses is reported and nothing written (FR-009, FR-010).

## Phase 4: US3, re-run (P2)

- [x] T008 [US3] Tests and implementation: existing door reported, decline leaves the file byte for byte, replacing
  password with Access removes the password in the same write and the reverse removes the Access keys, OpenID
  Connect reported and not replaced, restart offered only when running and changed (FR-005, FR-014, FR-017).

## Phase 5: Docs

- [x] T009 install.sh closing message names `crswd setup` first and keeps the manual steps; update
  internal/release tests that pin its output (FR-021).
- [x] T010 README.md install section and deploy/README.md name `crswd setup`; keep the manual path documented.
- [x] T011 Run specs/022-setup-command/quickstart.md by hand against a scratch configuration and record the result
  in the PR.
