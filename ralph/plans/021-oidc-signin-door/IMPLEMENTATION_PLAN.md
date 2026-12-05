# Implementation plan: OpenID Connect sign-in door (021-oidc-signin-door)

Feature lane. The spec, plan, research, data model and contracts are on this branch under
`specs/021-oidc-signin-door/` and are the requirements. This file turns `specs/021-oidc-signin-door/tasks.md` into
loop-sized tasks. Where this file and `tasks.md` differ in task boundaries, this file wins; where they differ in
behaviour, the spec's documents win and the task stops with `- [!]`.

## Read before any task

- `specs/021-oidc-signin-door/spec.md` (FR-001 … FR-023, Clarifications)
- `specs/021-oidc-signin-door/research.md` (R1 … R11: every design decision)
- `specs/021-oidc-signin-door/data-model.md`
- `specs/021-oidc-signin-door/contracts/oidc-routes.md` and `contracts/oidc-config.md` (the contract-test tables)

## Facts measured at planning time (12/5/26, branch `021-oidc-signin-door` at `d4fefc8`, `main` at `34ef746`)

- Baseline: `go build ./...`, `go test ./...`, `go vet -tags tmux ./...` exit 0. `test ! -e go.sum` exits 0.
- `go vet -tags quickstart ./cmd/crswd` FAILS on the baseline with exactly one line:
  `cmd/crswd/quickstart_test.go:2604:27: testing.Context requires go1.24 or later (file is go1.23)`. Pre-existing on
  `main`. Not this milestone's to fix. The check below accepts that line and nothing else.
- `golangci-lint` on PATH is built with go1.25 and panics on this go1.26 toolchain. Use
  `go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2 run` (measured: `0 issues.`).
- `~/code/ai-lawnmower/loop/safe-commit.sh` exists and is executable on this host.
- Key code (file:line on `main` 34ef746):
  - `internal/access/verify.go:156` `(*Validator).signedClaims`: three segments, raw-URL base64, `alg` must equal
    `algorithmRS256` (`:24`), `crit` refused, `rsa.VerifyPKCS1v15` SHA-256. `New(teamDomain, aud, allowedEmails)` `:106`.
  - `internal/access/keys.go`: `certsPath` `:42`, `refetchFloor = 60s` `:52`, `fetchTimeout = 5s` `:57`,
    `maxKeySetBytes = 64<<10` `:62`, `newKeySet` builds `url: origin + certsPath` `:176` and its own client `:177`.
    No `CheckRedirect` anywhere in the package.
  - `internal/access/claims.go:21` `clockLeeway = 60s`; `claimSet` `:466`; `audience` accepts string or array `:487`.
  - Test fixtures (package `access`): `signingKeys`, `signingKey(t,n)`, `jwkFor`, `keySetJSON`, `newKeyServer`,
    `newStepClock`, `mustKeySet` (keys_test.go); `mint`, `mintHS256` (verify_test.go); `mintClaims` (claims_test.go).
  - `internal/httpapi/browser.go:78` `layer1` interface; `assertionDoor` `:105`; `closedDoor` `:153`;
    `refuseBrowser` `:385`; `OperatorFrom` `:277`.
  - `internal/httpapi/password.go`: `cookieDashboardSession = "crsw_dashboard"` `:55`, `dashboardSessionLifetime` `:69`,
    `passwordOperator` `:107`, `newPasswordDoor` `:167`, `passwordDoorOf` `:197`, `issue` `:277`, `clear` `:331`,
    `sign` `:348`, `verifyValue` `:360`, `mac` `:426`.
  - `internal/httpapi/server.go:477` `verifiedLayer1`; `:939-943` login routes registered from `passwordDoorOf(browser)`;
    `:1504` `mayBindOffLoopback`.
  - `internal/httpapi/login.go`: `handleLogin` `:121`, `loginPage` `:170`, `login` `:190`, `admitLogin` `:253`;
    `s.logins` limiter (`server.go:218`), `sourceOf` (`ratelimit.go:303`), `errLoginRateExceeded` (`ratelimit.go:323`).
  - `internal/httpapi/stream.go:464` `crossSite`. `internal/httpapi/middleware.go:149` `Deny`, `:168` `allow`.
  - `internal/audit/audit.go:349-370` login action constants; `internal/audit/audit_test.go:~335` spelling table.
  - `internal/config/config.go`: `browserDoorAdmits` `:1703`, `loadListen` `:1721`, `loadTeamDomain` `:1778`,
    `loadAllowedEmails` `:1843`, `validateDoors` `:1989`. `internal/config/secret.go:28` `IsSecret`.
  - `internal/httpapi/settings.go`: value switch `~:533`, `secretConfigured` `~:611`, `settingSectionOf` `~:724`,
    `doorSentence` `:362`, `doorFactsOf` `:208`.
- Completeness tests that will fail until every new variable is everywhere: `TestVarsNamesEveryDeclaredVariable`,
  `TestREADMEDocumentsEveryVariable`, `TestEnvExampleNamesEveryVariable`, `TestEnvExampleDescribesEveryVariable`,
  `TestConfigExampleParsesAndCoversEveryKey`, `TestSettingsRendersOneRowPerKey`,
  `TestSettingsStatesTheValueOfEveryNonSecretKey`, `TestEverySecretKeyReportsItsPresence`,
  `TestIsSecretIsTheOnlyClassifier`. T3 therefore adds the variables and their docs/settings rows in one task.

## Decisions already made (do not reopen them)

D1 to D11 are research.md R1 to R11, verbatim. In short:

- D1 The verifier lives in `internal/access` (new `oidc.go`), reusing `signedClaims` and `keySet`. No new package. The key set gains `newKeySetAt(url, client, clk)`; `newKeySet(teamDomain, clk)` is unchanged and calls it (decided 12/5/26 after T1 blocked: no existing test changes).
- D2 RS256 only.
- D3 Discovery lazy on first sign-in start; issuer must match byte for byte; endpoints https (http only on a loopback
  IP literal); every outbound call: 5 s timeout, 64 KiB cap, `CheckRedirect` returns an error; 60 s floor after a
  failed fetch. Do NOT change the Access client's redirect behaviour (out of scope).
- D4 Attempt cookie `crsw_oidc_attempt`, `Path=/login/oidc`, 10 min, MAC label `crswd oidc attempt v1`; consumed-state
  set capped at 1024.
- D5 Routes as the research R5 table. Start answers a `200` forwarding page `oidc-continue.html` (meta refresh plus link), never a `303` (amended 12/5/26 after the T8 block; already implemented in commit after bd31829). Start is `POST /login/oidc` (cross-site refused, budgeted). Callback is
  `GET /login/oidc/callback` (cross-site admitted, budgeted).
- D6 `oidcDoor` implements `layer1`; `eitherDoor{password, oidc}` when both; `passwordDoorOf`/`oidcDoorOf` see through it.
- D7 Sign-in cookie `crsw_dashboard_oidc`, value `<expiry>.<hexSubjectDigest>.<hexHMAC>`, MAC label
  `crswd oidc session v1` over config digest, subject digest, expiry; expiry = min(now+session max,
  `session_expiry`, now+24h). Operator `VerifiedOperator{Email: "operator (oidc)", Owner: auth.CallerOperator}`.
- D8 Token exchange: `client_secret_basic` when a secret is set, else public; access token discarded; no refresh token.
- D9 Claims: research R9 list.
- D10 Nine `CRSW_OIDC_*` variables as the research R10 table, rules as contracts/oidc-config.md.
- D11 Audit actions `login.oidc.start`, `login.oidc.callback`; reasons are sentinels; allow reasons
  `admitted by subject` / `admitted by email`; the provider's subject is never recorded.

## Pre-commit commands (every task, in this order)

1. `gofmt -l .` prints nothing.
2. `go build ./...` exits 0.
3. `go vet ./...` exits 0.
4. `go vet -tags tmux ./...` exits 0.
5. `go vet -tags quickstart ./cmd/crswd 2>&1 | grep -v 'quickstart_test.go:2604:27: testing.Context requires go1.24'`
   prints nothing (the one accepted pre-existing line is filtered; any other line is a failure).
6. `GOLANGCI_LINT_CACHE=$(mktemp -d) go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2 run` exits 0.
7. `test ! -e go.sum` exits 0.
8. `git status --short` lists only paths in "Files touched" or this notebook directory.

## Tasks

- [x] T1 access: give the key set a URL-taking constructor (D1). In `internal/access/keys.go` add `newKeySetAt(keysURL string, client *http.Client, clk clock) (*keySet, error)` holding everything `newKeySet` does after it has validated the team domain and built its URL and client; `newKeySet(teamDomain, clk)` keeps its exact signature, validation and `origin` field, and ends by calling `newKeySetAt(origin+certsPath, &http.Client{Timeout: fetchTimeout}, clk)` (then sets `origin` on the result if `newKeySetAt` does not). `newKeySetAt` refuses a nil client and a nil clock. No existing test file changes. Add `TestNewKeySetAtUsesTheGivenURLAndClient` in `keys_test.go` (a `newKeyServer` at a non-Cloudflare path, a client with `CheckRedirect` set: the fetch hits that exact path, and a 302 from it is refused). Verify: `go test ./internal/access/` exits 0 and `git diff origin/main -- internal/access/keys_test.go internal/access/verify_test.go | grep -c '^-[^-]'` prints `0`.
- [x] T2 audit: add `ActionLoginOIDCStart = "login.oidc.start"` and `ActionLoginOIDCCallback = "login.oidc.callback"` beside the login actions in `internal/audit/audit.go`, and their rows in the spelling table in `audit_test.go`. Verify: `go test ./internal/audit/` exits 0.
- [x] T3 config core (D10, contracts/oidc-config.md). Tests first: new `internal/config/oidc_test.go` with table test `TestOIDCStartupRefusals`, one row per line of the contract's "Startup refusals" table; `TestAccessAndOIDCRefuse` and `TestPasswordAndOIDCStart` in `internal/config/door_test.go`. Then in `config.go`: the nine `Env*` constants, `Config` fields (data-model.md), loaders, all-or-nothing group rule, Access+OIDC refusal in `validateDoors`, OIDC issuer in `browserDoorAdmits` and `warnNoIdentityProvider`, redaction in `String()`/`GoString()`; `Vars()` in `file.go`; the three secrets in `IsSecret` (`secret.go`, and `secret_test.go` if it lists keys). Completeness tests in other files may fail until T3b. Verify: `go test ./internal/config/ -run 'OIDC|Door|Secret'` exits 0.
- [x] T3b config completeness: make every completeness test listed in "Facts measured" pass for the nine new variables. README variable table rows; `.env.example` entries with descriptions; `config.example` commented entries with the LAN-only note (FR-022); settings rows in `internal/httpapi/settings.go` (`sectionNetwork`, non-secrets in the value switch, secrets in `secretConfigured`). Unit file (decided 12/5/26 after the T3b block): add all nine `config.EnvOIDC*` constants to `deploymentSpecific()` in `internal/config/deployexample_test.go` (adding map entries, no assertion changed), and in `deploy/crswd.example.service` add one comment paragraph after the `CRSW_DASHBOARD_PASSWORD` paragraph that names each of the nine variables, says they configure the optional OpenID Connect door, that they belong in the 0600 config file or the env file and never in an `Environment=` line, that the door is for a LAN or the operator's own proxy, and that they cannot be combined with the Access values. No `Environment=` line, commented or not, for any of them. Verify: `go test ./internal/config/ ./internal/httpapi/` exits 0.
- [x] T4 access: discovery and the outbound client (D3). Tests first in new `internal/access/oidc_test.go` with an `httptest` provider: `TestOIDCDiscovery` table (good metadata; issuer mismatch; non-https endpoint on a non-loopback host; 3xx refused; body > 64 KiB refused; second call inside 60 s after a failure does not fetch). Then `internal/access/oidc.go`: `NewOIDC(cfg OIDCConfig) (*OIDCVerifier, error)` (an `OIDCConfig` struct in this package, filled by the caller; no import of `internal/config` from `access` if it does not already import it), lazy cached discovery, the outbound client, and `AuthorizeURL(state, nonce, challenge string) (string, error)` building the query in contracts/oidc-routes.md step 5 with `url.Values`. Verify: `go test ./internal/access/ -run OIDC` exits 0.
- [x] T5 access: token exchange and ID-token verification (D2, D8, D9). Tests first: `TestOIDCExchange` table (Basic auth for confidential, none for public, `code_verifier` and `redirect_uri` sent, non-200 refused, missing `id_token` refused, 3xx refused); `TestOIDCVerifyIDToken` table, one row per claim in research R9 wrong once, plus `alg` none, HS256 via `mintHS256`, unknown kid, multi-`aud` without `azp`, `email_verified` false and absent, `amr` missing a required value, and a good token returning subject, verified email or none, `amr`, `session_expiry`. Then `Exchange(ctx, code, verifier) (string, error)` and `VerifyIDToken(raw, nonce string) (OIDCIdentity, error)` reusing `signedClaims` with a `keySet` at the discovered `jwks_uri` and the outbound client. Exported sentinels only; no provider text in any error. Verify: `go test ./internal/access/` exits 0.
- [x] T6 httpapi: the door's cookies and state (D4, D6, D7). Tests first in new `internal/httpapi/oidcdoor_test.go`: attempt cookie round trip, forged MAC, expired, wrong path/attributes; consumed-state set (replay refused, cap refuses, expiry sweep); sign-in cookie round trip, forged, expired, `session_expiry` earlier than max honoured, 24 h ceiling, config change invalidates (`TestOIDCSignInEndsWhenConfigChanges`), shared-secret change invalidates; `oidcDoor.Verify` returns the D7 operator. Then `internal/httpapi/oidcdoor.go`. Verify: `go test ./internal/httpapi/ -run 'OIDC'` exits 0.
- [x] T7 httpapi: start route and wiring (D5, contracts/oidc-routes.md). Tests first in new `internal/httpapi/oidclogin_test.go` with an `httptest` provider and a small stdlib RSA/JWT minting helper in that file (this package cannot import access test helpers): `TestOIDCRoutesExistOnlyWithAnOIDCDoor`, `TestOIDCStartRefusesCrossSite`, `TestOIDCStartSendsPKCEStateNonce`. Then `internal/httpapi/oidclogin.go` with the start handler; in `server.go` `verifiedLayer1` builds `oidcDoor` when `cfg.OIDCIssuer != ""`, routes registered from `oidcDoorOf(browser)` (`GET /login` too; callback route may be a stub answering the uniform refusal until T7b), `mayBindOffLoopback` counts it. Verify: `go test ./internal/httpapi/` exits 0.
- [x] T7b httpapi: callback route (contracts/oidc-routes.md steps 1-10). Tests first in `oidclogin_test.go`: `TestOIDCCallbackRefuses` (one row per refusal the contract lists), `TestOIDCCallbackAdmitsBySubjectAndByEmail`, `TestOIDCLeaksNothing`, `TestOIDCOutboundRefusesRedirects`. Then the callback handler in `oidclogin.go`, in the contract's order. Verify: `go test ./internal/httpapi/` exits 0.
- [x] T8 httpapi: page, sign-out, settings (FR-019, contracts/oidc-config.md "Settings page"). Tests first: login page for OIDC-only shows one provider form posting to `/login/oidc` with "Sign in with <name>" and no password field; password-only page unchanged; sign-out on an OIDC daemon clears `crsw_dashboard_oidc` with matching attributes; settings door sentence and sign-out control for an OIDC door. Then `web/templates/login.html` (data struct `{Password bool; OIDCName string}`; reuse existing classes from docs/components.md; no new CSS token), `login.go` `loginPage`, `logout.go`, `settings.go` `doorSentence`/`doorFactsOf`. Verify: `go test ./internal/httpapi/` exits 0.
- [ ] T9 httpapi: US2 regression. Add `TestNoOIDCSettingsNoOIDCRoutesNoFetch` to `oidclogin_test.go`: Access, password and closed daemons answer `POST /login/oidc` and `GET /login/oidc/callback` exactly as an unknown route on that door, and a counting `httptest` provider receives zero requests. Change no existing assertion anywhere. Verify: `go test ./internal/httpapi/ -run 'NoOIDC|Password|Login|Logout'` exits 0 and `git diff origin/main -- internal/httpapi/password_test.go internal/httpapi/logout_test.go | grep -c '^-[^-]'` prints `0`.
- [ ] T10 httpapi: both doors (US3, D6). Tests first: `TestBothDoorsEachSignIn` (either cookie admits; sign-out clears both) and a login page test showing both forms. Then `eitherDoor` in `oidcdoor.go`; `passwordDoorOf` (password.go) and `oidcDoorOf` see through it; `verifiedLayer1` builds it when both are configured; settings sentence "This dashboard signs in with a password or through <name>.". Verify: `go test ./internal/httpapi/` exits 0.
- [ ] T11 docs: `docs/security.md` gains "The OIDC door" after "The password door" (FR-009 … FR-022; the cross-site callback exception; outbound bounds; the revocation limit FR-021; LAN-only FR-022) and its items in the pre-merge checklist; `docs/auth-and-sessions.md` layer-1 table and doors section updated for three doors and the password+OIDC pair. Verify: `grep -c 'OIDC' docs/security.md` prints at least 5 and `grep -c 'OIDC' docs/auth-and-sessions.md` prints at least 2, and `go test ./...` exits 0.
- [ ] T12 README: a "Sign in through an OpenID Connect provider" section: the settings, Home Login as the worked example (`oidc_issuer = https://home.craigcloud.io`, `oidc_required_amr = passkey`, `oidc_session_max = 1h`), the LAN-only rule, and "a public install keeps Cloudflare Access and adds the provider as an Access login method". Verify: `grep -n 'login/oidc/callback' README.md` prints at least one line and `go test ./internal/config/` exits 0.
- [ ] F1 final: run every command in `VALIDATION_CONTRACT.md` and record each result in PROGRESS.md. Verify: `go test ./... && go vet -tags tmux ./... && test ! -e go.sum` exits 0.

## Files touched

The loop may create or edit these paths and no others (its own notebook directory
`ralph/plans/021-oidc-signin-door/` is always in scope):

```allowlist
internal/access/keys.go
internal/access/keys_test.go
internal/access/verify.go
internal/access/verify_test.go
internal/access/oidc.go
internal/access/oidc_test.go
internal/audit/audit.go
internal/audit/audit_test.go
internal/config/config.go
internal/config/file.go
internal/config/secret.go
internal/config/secret_test.go
internal/config/oidc_test.go
internal/config/door_test.go
internal/httpapi/oidcdoor.go
internal/httpapi/oidcdoor_test.go
internal/httpapi/oidclogin.go
internal/httpapi/oidclogin_test.go
internal/httpapi/server.go
internal/httpapi/login.go
internal/httpapi/login_test.go
internal/httpapi/logout.go
internal/httpapi/password.go
internal/httpapi/settings.go
internal/httpapi/settings_test.go
web/templates/login.html
web/templates/oidc-continue.html
internal/httpapi/partials_test.go
web/templates/settings.html
docs/security.md
docs/auth-and-sessions.md
README.md
.env.example
config.example
deploy/crswd.example.service
internal/config/deployexample_test.go
internal/httpapi/render_test.go
internal/httpapi/dashboard_test.go
internal/httpapi/isolation_test.go
internal/httpapi/middleware_test.go
internal/httpapi/browser.go
```

The five `internal/httpapi` files after `deployexample_test.go` are listed so a task may add rows or cases for the new
routes to tests that enumerate routes, and so `browser.go` may gain a door sentence constant if needed. Existing
assertions in them still never change.

Not in scope, ever, in this milestone: `AGENTS.md`, `specs/`, `k8s/`, `internal/session/`, `internal/tmuxctl/`,
`go.mod`, `go.sum`, any new directory under `internal/`, `cmd/crswd/quickstart_test.go`.
