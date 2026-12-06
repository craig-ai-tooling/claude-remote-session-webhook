---

description: "Task list for the OpenID Connect sign-in door"
---

# Tasks: OpenID Connect sign-in door

**Input**: Design documents from `/specs/021-oidc-signin-door/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/oidc-routes.md, contracts/oidc-config.md

**Tests**: Required. AGENTS.md demands a test that fails without each change, and negative cases for auth code
(spec SC-003). Each story writes its tests first and watches them fail.

**Rules for every task**: standard library only, `test ! -e go.sum` stays true; read `docs/security.md`,
`docs/auth-and-sessions.md` and `docs/conventions.md` before the first Go task; errors are sentinels, never caller
text; `go build ./... && go test ./... && golangci-lint run` green before each commit.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run in parallel (different files, no dependency on an unfinished task)
- **[Story]**: US1–US4 from spec.md

---

## Phase 1: Setup

- [ ] T001 Record the baseline: run `go build ./... && go test ./... && go vet -tags tmux ./... && golangci-lint run`
  on the branch before any change and note any pre-existing failure in specs/021-oidc-signin-door/PROGRESS.md (known:
  `go vet -tags quickstart` fails at cmd/crswd/quickstart_test.go:2599 on `main`)

---

## Phase 2: Foundational (blocks every story)

- [ ] T002 Make the key set take its URL and client: change `newKeySet` in internal/access/keys.go to
  `newKeySet(keysURL string, client *http.Client, clk clock)`; `New` in internal/access/verify.go passes
  `origin + certsPath` and today's client, so Access behaviour is byte-for-byte unchanged. Update
  internal/access/keys_test.go helpers (`mustKeySet`) to the new signature only. All existing access tests pass
  unchanged in assertion (research R1)
- [ ] T003 [P] Add `ActionLoginOIDCStart = "login.oidc.start"` and `ActionLoginOIDCCallback = "login.oidc.callback"` to
  internal/audit/audit.go and their rows to the spelling table in internal/audit/audit_test.go
- [ ] T004 Write failing tests in internal/config/oidc_test.go for every row of contracts/oidc-config.md "Startup
  refusals", and in internal/config/door_test.go for Access+OIDC refusal and password+OIDC acceptance
- [ ] T005 Declare the nine `CRSW_OIDC_*` variables (research R10) in internal/config/config.go, add them to `Vars()`
  in internal/config/file.go, add `oidc_client_secret`, `oidc_allowed_subjects`, `oidc_allowed_emails` to `IsSecret`
  in internal/config/secret.go, add the `Config` fields from data-model.md, the loaders, the all-or-nothing group rule,
  the Access+OIDC refusal in `validateDoors`, and the OIDC issuer in `browserDoorAdmits`; redact in `String()` and
  `GoString()` (secret `<redacted>`/`unset`, allowlists as counts). T004 passes
- [ ] T006 Satisfy the completeness tests named in contracts/oidc-config.md: rows in README.md's variable table,
  `.env.example`, `config.example` (commented examples with the LAN-only note from FR-022), and settings rows in
  internal/httpapi/settings.go (`sectionNetwork`, secrets in `secretConfigured`)

**Checkpoint**: `go test ./...` green; with no `oidc_*` keys nothing behaves differently.

---

## Phase 3: User Story 1 — sign in with a provider (P1) 🎯 MVP

**Goal**: an OIDC-only daemon signs an allowlisted person in through the provider and refuses everyone else.

**Independent test**: internal/httpapi/oidclogin_test.go against an `httptest` provider: allowlisted subject and
email reach the fleet; every refusal row in contracts/oidc-routes.md refuses.

### Tests first

- [ ] T007 [P] [US1] internal/access/oidc_test.go: an `httptest` provider (discovery, JWKS from `keySetJSON`, token
  endpoint) and failing tests for discovery (issuer mismatch, non-https endpoint, 3xx refused, >64 KiB refused,
  60 s floor after failure), token exchange (Basic auth for confidential, none for public, PKCE verifier sent,
  non-200/no `id_token` refused, 3xx refused), and ID-token claims (research R9: each claim wrong once; `alg` none and
  HS256 via `mintHS256`; multi-`aud` without `azp`; `email_verified` false or absent; `session_expiry` read)
- [ ] T008 [P] [US1] internal/httpapi/oidclogin_test.go: failing tests for every row of the contract-tests table in
  contracts/oidc-routes.md except `TestBothDoorsEachSignIn`

### Implementation

- [ ] T009 [US1] internal/access/oidc.go: `OIDCVerifier` built from the config fields; lazy cached discovery
  (research R3); `AuthorizeURL(state, nonce, challenge)`; `Exchange(ctx, code, verifier) (rawIDToken, error)`;
  `VerifyIDToken(raw, nonce) (OIDCIdentity, error)` reusing `signedClaims` with the provider key set; outbound client
  with 5 s timeout, 64 KiB cap, `CheckRedirect` erroring. Exported sentinels for each refusal kind, no caller text.
  T007 passes
- [ ] T010 [US1] internal/httpapi/oidcdoor.go: the attempt cookie (mint, MAC, verify, clear; `Path=/login/oidc`), the
  consumed-state set (cap 1024, expiry sweep on insert), the sign-in cookie `crsw_dashboard_oidc`
  (`<expiry>.<hexSubjectDigest>.<hexHMAC>`, config digest in the MAC, expiry rule from research R7), and `oidcDoor`
  implementing `layer1` with `Verify` returning `VerifiedOperator{Email: "operator (oidc)", Owner: auth.CallerOperator}`
  and `oidcDoorOf(layer1)`
- [ ] T011 [US1] internal/httpapi/oidclogin.go: `POST /login/oidc` and `GET /login/oidc/callback` exactly in the order
  of contracts/oidc-routes.md, mounted with `handleLogin`, budgeted on `s.logins`, refusing through `refuseBrowser`,
  recording `login.oidc.start` / `login.oidc.callback` with daemon-authored reasons
- [ ] T012 [US1] internal/httpapi/server.go: `verifiedLayer1` builds `oidcDoor` when `cfg.OIDCIssuer != ""`;
  register `GET /login`, the two OIDC routes and `POST /logout` from `oidcDoorOf(browser)`; `mayBindOffLoopback` counts
  the OIDC door
- [ ] T013 [US1] web/templates/login.html and internal/httpapi/login.go: the page renders a data struct
  `{Password bool; OIDCName string; Token string}`; OIDC form posts to `/login/oidc` with the provider name on the
  button; reuse the existing button and field components (docs/components.md)
- [ ] T014 [US1] internal/httpapi/logout.go: clear `crsw_dashboard_oidc` with attributes matching its issue
- [ ] T015 [US1] internal/httpapi/settings.go: door sentence "This dashboard signs in through <name>." and the
  sign-out control for an OIDC door. T008 passes

**Checkpoint**: an OIDC-only daemon works end to end in tests.

---

## Phase 4: User Story 2 — existing installs unchanged (P1)

**Goal**: no OIDC settings means no change; Access+OIDC refuses.

- [ ] T016 [P] [US2] internal/httpapi/oidclogin_test.go: `TestNoOIDCSettingsNoOIDCRoutesNoFetch` — Access, password and
  closed daemons answer `/login/oidc` and the callback as an unknown route, and a counting provider sees zero requests
- [ ] T017 [US2] Run the existing suites internal/httpapi/password_test.go, login_test.go, logout_test.go,
  internal/access/*_test.go and internal/config/door_test.go unchanged; any edit to an existing assertion is a stop
  and a note in PROGRESS.md, not a fix

---

## Phase 5: User Story 3 — password and provider side by side (P2)

**Goal**: both doors configured; either signs in; sign-out clears both.

- [ ] T018 [US3] internal/httpapi/oidclogin_test.go: `TestBothDoorsEachSignIn` and a login-page test that shows both
  forms (failing first)
- [ ] T019 [US3] internal/httpapi/oidcdoor.go: `eitherDoor{password, oidc}` implementing `layer1`; `passwordDoorOf` and
  `oidcDoorOf` see through it; `verifiedLayer1` builds it when both are configured; settings door sentence
  "… with a password or through <name>." T018 passes

---

## Phase 6: User Story 4 — Home tile (P3)

- [ ] T020 [US4] craig-ai-tooling/home-tiles#5 (`tiles/crswd/tile.yaml`, admin only): confirm its `check` CI passed;
  Craig merges. No change in this repository

---

## Phase 7: Polish & cross-cutting

- [ ] T021 [P] docs/security.md: an "OIDC door" section beside "The password door" covering FR-009–FR-022, the
  cross-site callback exception, outbound-call bounds, and the revocation limit (FR-021); add its items to the
  pre-merge checklist
- [ ] T022 [P] docs/auth-and-sessions.md: layer-1 table and "Two doors" section updated for three doors and the
  password+OIDC pair
- [ ] T023 [P] README.md: how to configure a provider, Home Login as the worked example, the LAN-only rule and the
  "public install: add the provider to Access instead" note
- [ ] T024 Leak sweep: grep the audit trail and logs produced by the full test run for any code, state, nonce,
  verifier, token or secret value used in fixtures (SC-004); `test ! -e go.sum` (SC-005)
- [ ] T025 Run quickstart.md §1; open the PR with the spec link, the Complexity Tracking table, and the security
  checklist ticked item by item
- [ ] T026 Follow-up issue (not code): home-panel `crswd` app registration and the Cloudflare Access login method for
  crswd.craigcloud.io (quickstart §3); and the pre-existing redirect-following in internal/access/keys.go (research R3)

---

## Dependencies

- T001 → T002, T003, T004
- T004 → T005 → T006
- Phase 2 → US1 (T007–T015)
- US1 → US2 (T016–T017), US3 (T018–T019)
- US4 (T020) depends on nothing here
- US1–US3 → Phase 7

Within US1: T007 → T009; T008 → T010 → T011 → T012 → T013, T014, T015.

## Parallel opportunities

- T002 and T003 (different packages).
- T007 and T008 (different packages, both test-only).
- T021, T022, T023 (docs).
- T020 runs any time.

## Implementation strategy

1. Phases 1–2, commit.
2. US1 to its checkpoint, commit per task. This is the MVP: an OIDC-only LAN install.
3. US2 regression proof, then US3 for the password+provider pair.
4. Polish, then one PR. Craig reviews before merge (code owner, security-touching).
