# Implementation Plan: Connector settings

**Branch**: `023-connector-settings` | **Date**: 2026-12-16 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/023-connector-settings/spec.md`

## Summary

Add a `connector_url` key, a small `internal/connector` client that signs with the shared secret and validates every
answer, and a Connector section on the settings page with two action routes. The section reads the connector only when
it is the one shown. Both routes go through `handleAction` and answer with a redirect to the section carrying an
outcome code.

## Technical Context

**Language/Version**: Go, `go 1.23.0` in `go.mod`

**Primary Dependencies**: standard library only. The module has no third-party dependency and this feature adds none.

**Storage**: none. The connector owns its state. `connector_url` lives in the existing configuration file.

**Testing**: `go test ./...`, table-driven, `t.Parallel()`, `httptest` on loopback only, a fake for the page tests

**Target Platform**: host execution mode. Not offered in Kubernetes mode.

**Project Type**: feature on an existing daemon

**Performance Goals**: the page is never slower for a slow connector, except its own section, by at most 3 seconds

**Constraints**: loopback target only, no secret on the wire or in any output, no new CSS rule outside the existing
form stack, no new dependency

**Scale/Scope**: one new package, one new handler file, one template block, one config file, two audit actions

## Constitution Check

| Principle | Verdict | Why |
|---|---|---|
| I. Security is a gate | Pass | Both routes use `handleAction`: layer 1, cross-site check, page token, body cap. The target is held to loopback by the loader and again by the client. The secret signs and is never sent. The answer is capped and validated before it is rendered. |
| II. Unknowns surfaced | Pass | No open clarification. The decisions are in the spec's assumptions. |
| III. Verifiable | Pass | Every FR has a test: the client against an `httptest` server that recomputes the MAC, the loader table, the page with the key empty, set and down, and each route's happy path, refusals and gate. |
| IV. Smallest correct change | Pass | `auth.Sign` is exported from the existing signer rather than copied. The outcome vocabulary, page token, form stack and `.version-facts` list are reused. |
| V. Standards enforced | Pass | No hook or workflow change. Docs and guard tests updated with the code. |
| VI. Blast radius bounded | Pass | The feature can only lower what the connector allows or switch it off, and only on the loopback address the operator configured. |
| VII. Design system | Pass | No new button or input style. `.connector-form` shares `.create-form`'s rule. Nothing added to the coarse-pointer block. |

Re-checked after design: unchanged.

## Project Structure

### Documentation (this feature)

```text
specs/023-connector-settings/
├── spec.md
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/connector-admin.md
├── checklists/requirements.md
└── tasks.md
```

### Source Code (repository root)

```text
internal/config/
├── config.go          # EnvConnectorURL, Config.ConnectorURL, String()
├── connector.go       # ParseConnectorURL, loader
├── file.go            # Vars()
└── connector_test.go
internal/auth/hmac.go  # exported Sign
internal/connector/    # client and its tests
internal/audit/        # ActionConnectorKill, ActionConnectorSettings
internal/httpapi/
├── connector.go       # panel, routes, redirect
├── connector_test.go
├── outcome.go         # six codes
├── settings.go        # view field, classification, row value
└── server.go          # field, routes, wiring
web/templates/settings.html
web/static/crswd.css   # .connector-form joins .create-form's rule
README.md, .env.example, config.example, deploy/crswd.example.service
docs/components.md, docs/security.md, AGENTS.md
```

**Structure Decision**: the client is its own package because it is the one place that talks to another process and
the rules for doing so should be readable in one file. The page and routes live beside the other settings code.

## Complexity Tracking

No violations.
