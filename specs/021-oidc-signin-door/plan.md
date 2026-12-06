# Implementation Plan: OpenID Connect sign-in door

**Branch**: `021-oidc-signin-door` | **Date**: 2026-12-05 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/021-oidc-signin-door/spec.md`

## Summary

Add a third, optional browser door: sign-in through any OpenID Connect provider (authorization code + PKCE `S256`),
alone or beside the password door, refused beside Access. The ID-token check reuses `internal/access`'s RS256 and key-set
code (made to take a key-set URL), the sign-in cookie mirrors the password door's stateless signed cookie, and the
routes follow the password door's rules: registered only from the door actually built, budgeted per source address,
refusing with the uniform 401. The Home tile is a separate one-file PR in `home-tiles` (#5, open).

## Technical Context

**Language/Version**: Go 1.26 toolchain, module `go 1.23.0` (`go.mod`)

**Primary Dependencies**: standard library only. No `go.sum` (security.md §5, asserted by tests)

**Storage**: none on disk. Signed cookies; process memory for provider metadata, keys and consumed `state` values

**Testing**: `go test ./...`, table-driven, `t.Parallel()`, `httptest` provider; existing `internal/access` key and token fixtures

**Target Platform**: Linux, systemd user unit (host build). The k8s build is unaffected beyond compiling

**Project Type**: single Go daemon with embedded web templates

**Performance Goals**: sign-in under 10 s with a responsive provider (SC-001); one discovery and one key fetch per process in steady state

**Constraints**: outbound calls 5 s timeout, 64 KiB body cap, no redirects; attempt lifetime 10 min; sign-in ≤ 24 h

**Scale/Scope**: one provider, one operator identity (`auth.CallerOperator`), tens of sign-ins a day

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | How |
|---|---|---|
| I. Security is a gate | pass | Server-side check on every request (cookie MAC); ownership unchanged (`auth.CallerOperator`); input validated at the boundary (query, cookie, token response, claims); incomplete config is a startup refusal; the client secret is `IsSecret` and never logged. security.md and auth-and-sessions.md gain an OIDC door section in the same PR |
| II. Unknowns surfaced | pass | Spec markers FR-021 and FR-022 answered by Craig 2026-12-05 (spec Clarifications) |
| III. Verifiable | pass | Every contract row is a test that fails without its check; quickstart §1 is CI |
| IV. Smallest change | pass, one justified item | `newKeySet` takes a URL instead of a team domain (Complexity Tracking) |
| V. Enforced standards | pass | Completeness tests force docs/settings/examples for every new key; no hook changes |
| VI. Blast radius | pass, two justified items | Off-loopback bind for an OIDC-only daemon, and outbound HTTPS to the issuer (Complexity Tracking). Sessions, caps, lifetimes, workdir allowlist untouched |
| VII. Design system | pass | Sign-in page reuses the existing button and field components; no new tokens |

Post-design re-check (after data-model.md and contracts/): unchanged, all pass.

## Project Structure

### Documentation (this feature)

```text
specs/021-oidc-signin-door/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── oidc-routes.md
│   └── oidc-config.md
├── checklists/requirements.md
└── tasks.md             # /speckit-tasks
```

### Source Code (repository root)

```text
internal/access/
├── keys.go              # newKeySet(url) instead of (teamDomain); client gets CheckRedirect via a parameter
├── verify.go            # New passes origin+certsPath; unchanged behaviour
├── oidc.go              # new: OIDCVerifier, discovery, token exchange, ID-token claims (R3, R8, R9)
└── oidc_test.go         # new

internal/config/
├── config.go            # OIDC fields, loaders, group rule, validateDoors, browserDoorAdmits
├── file.go              # Vars() entries
├── secret.go            # IsSecret: client secret, both allowlists
└── oidc_test.go         # new; door_test.go gains Access+OIDC refusal and password+OIDC acceptance

internal/audit/audit.go  # ActionLoginOIDCStart, ActionLoginOIDCCallback

internal/httpapi/
├── oidcdoor.go          # new: oidcDoor (layer1), session cookie, attempt cookie, consumed-state set, eitherDoor
├── oidclogin.go         # new: start and callback handlers
├── login.go             # login page renders by door; registration helper
├── logout.go            # clears every cookie door
├── server.go            # verifiedLayer1 builds OIDC / both; route registration; mayBindOffLoopback
├── settings.go          # door sentence, rows, sign-out condition
└── *_test.go

web/templates/login.html # password form and/or provider form
docs/security.md, docs/auth-and-sessions.md, README.md, config.example, .env.example
```

**Structure Decision**: No new package. The verifier sits in `internal/access` with the code it reuses (research R1);
the door and its routes sit in `internal/httpapi` beside the password door they mirror.

## Complexity Tracking

| Item | Why needed | Simpler alternative rejected because |
|---|---|---|
| `newKeySet` takes a URL | The OIDC key set lives at the provider's `jwks_uri`, not Cloudflare's fixed path | Copying the key-set code into a new package duplicates security code (R1) |
| OIDC-only daemon may bind off loopback (Principle VI) | A LAN install with only a provider door must be reachable, exactly as a password-only one is today. Now reachable: `GET /login`, `POST /login/oidc`, `GET /login/oidc/callback`, plus everything behind the door | Requiring a password beside every OIDC door would make the provider optional in name only |
| Outbound HTTPS to the issuer | Discovery, keys and token exchange | There is no OIDC without it. Bounded: configured issuer only, https, 5 s, 64 KiB, no redirects, lazy, 60 s refetch floor |
