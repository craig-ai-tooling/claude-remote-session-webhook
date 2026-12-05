# Contract: the OIDC sign-in routes

**Files**: `internal/httpapi/oidclogin.go` (new), `internal/httpapi/login.go`, `internal/httpapi/server.go`,
`internal/access/oidc.go` (new)
**Tests**: `internal/httpapi/oidclogin_test.go`, `internal/access/oidc_test.go`
**Satisfies**: FR-001, FR-009 … FR-020

---

## GET /login

Registered when the built layer 1 is a password door, an OIDC door, or both. Not on the budget.

| Door | Page shows |
|---|---|
| password | the password form (unchanged) |
| OIDC | one form: `POST /login/oidc`, button "Sign in with <oidc_name>" |
| both | the password form, then the provider form |

Audit: `login.view`, allow.

## POST /login/oidc — start

Registered only when the built layer 1 contains an OIDC door. In order:

1. `crossSite(r)` → refuse (`errOIDCStartCrossSite`). Budget not spent.
2. `s.logins.allow(sourceOf(r))` → refuse (`errLoginRateExceeded`). Same budget as `POST /login`.
3. Provider metadata (cached, or fetched; R3) → refuse (`errOIDCProviderUnavailable`) on failure.
4. Mint state, nonce, verifier (32 bytes each from `crypto/rand`). Consumed-state set full → refuse.
5. Set `crsw_oidc_attempt` (data-model.md), answer `200` with the forwarding page `oidc-continue.html`: a
   `<meta http-equiv="refresh" content="0; url=…">` and a "Continue to <oidc_name>" link, both to
   `authorization_endpoint?response_type=code&client_id&redirect_uri&scope=openid%20email&state&nonce&code_challenge&code_challenge_method=S256`.
   Not a `303`: the browser door's CSP sends `form-action 'self'`, and Chromium applies it to the redirect that follows
   a form submission, so a `303` to the provider is blocked (checked in Chromium 12/5/26). A meta refresh is a new
   navigation, not a form submission. The page is `no-store` like every page on this door, and is the one body that
   carries state, nonce and challenge.

Refusals: the uniform 401 (`refuseBrowser`). Audit: `login.oidc.start`.

## GET /login/oidc/callback

Registered only when the built layer 1 contains an OIDC door. Cross-site is admitted (the provider's redirect is a
cross-site navigation). In order:

1. `s.logins.allow(sourceOf(r))` → refuse.
2. Query `error` present → refuse (`errOIDCProviderRefused`). The provider's text is not read further.
3. Attempt cookie missing, malformed, MAC mismatch, expired → refuse (one sentinel each).
4. Query `state` ≠ attempt state (constant time) → refuse. State already consumed → refuse. Record it consumed.
5. Clear the attempt cookie on every path past this point.
6. Token exchange (R8). Non-200, unreadable, no `id_token` → refuse (`errOIDCExchangeFailed`).
7. ID token: `signedClaims` against the provider key set, then R9 claims, `nonce` = attempt nonce → refuse
   (`errOIDCTokenRefused`).
8. Required `amr` missing → refuse (`errOIDCMethodMissing`).
9. Subject in the subject allowlist, else verified email in the email allowlist, else refuse
   (`errOIDCNotAllowlisted`).
10. Issue `crsw_dashboard_oidc`, answer `303` to `/` (the fleet).

Audit: `login.oidc.callback`. Allow reason `admitted by subject` or `admitted by email`; deny reason the sentinel.
Nothing from the query string, the token response or the ID token reaches the record, a log, an error, or a page.

## POST /logout

Registered when the built layer 1 contains a password or OIDC door. Behind layer 1 and the action gate (unchanged).
Clears every cookie door the daemon has (`crsw_dashboard`, `crsw_dashboard_oidc`), then `303` to `/login`.

## Contract tests

| Test | Must fail when |
|---|---|
| `TestOIDCRoutesExistOnlyWithAnOIDCDoor` | `/login/oidc*` is reachable on an Access, password-only, or closed daemon |
| `TestOIDCStartRefusesCrossSite` | a hostile page can spend the budget |
| `TestOIDCStartSendsPKCEStateNonce` | any of the three is missing, reused, or `plain` |
| `TestOIDCCallbackRefuses` (table) | any step above is skipped: missing/forged/expired attempt, state mismatch, replay, provider error, exchange failure, bad signature, `alg` none/HS256, wrong `iss`, wrong `aud`, multi-`aud` without `azp`, expired, wrong `nonce`, unverified email, missing `amr`, not allowlisted |
| `TestOIDCCallbackAdmitsBySubjectAndByEmail` | either path is broken |
| `TestOIDCSignInEndsAtSessionExpiry` | `session_expiry` earlier than the max is ignored |
| `TestOIDCSignInEndsWhenConfigChanges` | a cookie survives a changed allowlist or shared secret |
| `TestOIDCLeaksNothing` | code, state, nonce, verifier, tokens, client secret, or provider error text appear in audit, logs, body, or `Location` |
| `TestOIDCOutboundRefusesRedirects` | discovery, keys or token exchange follow a 3xx |
| `TestBothDoorsEachSignIn` | password + OIDC: either cookie admits, sign-out clears both |
