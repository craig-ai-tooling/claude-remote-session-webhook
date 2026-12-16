---

description: "Task list for Connector settings"
---

# Tasks: Connector settings

**Input**: Design documents from `/specs/023-connector-settings/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/connector-admin.md

**Tests**: Required. AGENTS.md demands a test that fails without each change.

**Rules for every task**: standard library only; read `docs/security.md`, `docs/conventions.md`,
`docs/design-system.md` and `docs/components.md` before the first task that touches them; no secret in any output or
error; build, vet (default, `dev`, `quickstart`), test and lint green before the commit.

## Format: `[ID] [P?] [Story] Description`

## Phase 1: Foundation

- [x] T001 Baseline: `go build ./... && go test ./... && golangci-lint run` on the branch before any change.
- [x] T002 [US3] `connector_url` in internal/config: variable, field, loader with `ParseConnectorURL`, `Vars()`,
  `String()`; tests for good loopback forms and for off-host, `https`, path, query, userinfo, missing or bad port.
- [x] T003 [P] [US3] Register the key everywhere: General section and row value in internal/httpapi/settings.go,
  README table, `.env.example`, `config.example`, the unit's comment, and the private-variable list in
  internal/config/deployexample_test.go.
- [x] T004 [P] Export `auth.Sign` and have `Authenticator.sign` call it.

## Phase 2: The client

- [x] T005 [US1] internal/connector: `New`, `State`, `SetKill`, `SetValues`, never-repeating timestamp, 3 second
  timeout, no redirect, no proxy, 64 KiB cap, strict decode and validation (FR-004 to FR-006).
- [x] T006 [US1] Tests against `httptest` servers: a server that recomputes the MAC, and one table row for each
  rejection in contracts/connector-admin.md, a redirect, a down server, a slow server, an error that leaks.

## Phase 3: US1 and US2, the section and its routes

- [x] T007 Audit actions `connector.kill` and `connector.settings`; six outcome codes and their sentences.
- [x] T008 [US1] Panel, routes, `redirectSettings` and wiring in internal/httpapi/connector.go and server.go.
- [x] T009 [US1] The template block and menu entry in web/templates/settings.html, `.connector-form` in the existing
  `.create-form` rule.
- [x] T010 [US1] [US2] Page tests with a fake: absent, present, down, hanging, hostile text, default section never
  asks the connector.
- [x] T011 [US1] [US2] Route tests: happy paths forward the right body and actor, every refusal reaches nothing, the
  gate (no token, someone else's token, cross-site, no fetch metadata with a foreign origin, no sign-in, body past the
  cap), Kubernetes mode, GET answers nothing, the shipping build wires the client.

## Phase 4: Docs and guards

- [x] T012 docs/components.md, docs/security.md, AGENTS.md package list, settings.html header comment.
- [x] T013 Run the existing guard tests (stylesheet, partials, dashboard, settings, render). Fix markup or extend a
  guard honestly. Never weaken one.
- [ ] T014 Run specs/023-connector-settings/quickstart.md by hand against a stand-in connector on a scratch daemon, and
  record the result in the PR.
