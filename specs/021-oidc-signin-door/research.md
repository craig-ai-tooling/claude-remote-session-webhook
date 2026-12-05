# Research: OpenID Connect sign-in door

Facts below were read from the code on 2026-12-05 (branch `021-oidc-signin-door`, base `main` at 34ef746).

## R1. Where the verifier lives

- **Decision**: Add the OIDC verifier to `internal/access` as a second constructor beside `New`, in new files
  (`oidc.go`, `oidc_claims.go`). Change `newKeySet` to take the key-set URL instead of deriving it from the team domain;
  `New` passes `origin + certsPath` as today.
- **Rationale**: Everything security-critical already exists there and is tested. `signedClaims` checks segment
  shape, `alg == RS256` with no dispatch on the token's `alg`, refuses `crit`, and verifies PKCS1v15/SHA-256
  (`verify.go:156-213`). `keySet` fetches with a 5 s timeout, a 64 KiB cap, a 60 s refetch floor stamped on attempts,
  single-flight, and RSA ≥ 2048 (`keys.go`). All of it is unexported, so another package cannot reuse it without
  exporting security internals. A copy elsewhere would be a second implementation of the same check.
- **Alternatives**: a new `internal/oidc` package with a copy of the JWKS and RS256 code (two copies of security
  code to keep right; rejected). A shared `internal/jose` package that both use (moves tested code, a refactor
  outside the feature; rejected under Principle IV).

## R2. Algorithms

- **Decision**: RS256 only, the algorithm `signedClaims` already enforces.
- **Rationale**: OIDC Discovery requires RS256 support, and Home Login signs ID tokens with RS256 (home-panel
  `docs/home-login.md`). ES256/EdDSA would add a second verify path for no current provider.
- **Alternatives**: ES256 and EdDSA through `crypto/ecdsa` and `crypto/ed25519` (deferred, no consumer).

## R3. Discovery and outbound HTTP

- **Decision**: Fetch `<issuer>/.well-known/openid-configuration` lazily on the first sign-in start, not at startup.
  Cache it; on failure refuse and retry no sooner than 60 s later (the key set's floor). Require `issuer` equal to the
  configured issuer byte for byte, and `authorization_endpoint`, `token_endpoint` and `jwks_uri` to be https (http only
  on a loopback literal, as `loadTeamDomain` allows). Every outbound call (discovery, key set, token) uses a client with
  a 5 s timeout, a 64 KiB body cap, and `CheckRedirect` returning an error.
- **Rationale**: A provider being down at boot must not stop the daemon or a password beside it (spec edge case).
  Refusing redirects keeps every fetch on the URL that was checked. The access package's own client follows redirects
  today; that is a pre-existing gap outside this feature, noted for a fix-lane change, and the OIDC client does not
  inherit it because it passes its own client.
- **Alternatives**: discovery at startup (couples daemon start to provider uptime; rejected). Configuring endpoints by
  hand (more settings to get wrong; rejected).

## R4. The attempt (state, nonce, verifier)

- **Decision**: Stateless attempt cookie `crsw_oidc_attempt`, value = base64url(state ‖ nonce ‖ verifier ‖ expiry) plus
  an HMAC-SHA256 under the shared secret with label `crswd oidc attempt v1`. 10-minute expiry. `HttpOnly`,
  `SameSite=Lax`, `Path=/login/oidc`, `Secure` when `r.TLS != nil`. The callback clears it. Single use is enforced by
  an in-memory set of consumed `state` values kept until their expiry, capped at 1024 entries (a full set refuses new
  starts; the start route's budget makes that unreachable in practice).
- **Rationale**: Matches the password door's stateless style. `SameSite=Lax` cookies ride the provider's top-level GET
  redirect back. The consumed-state set closes replay of a captured callback inside the window; after a restart the
  provider's single-use code still refuses a second exchange.
- **Alternatives**: server-side attempt map only (no cookie binding to the browser; rejected). Encrypting the cookie
  (the verifier is useless without the code, which only the provider redirect carries; the MAC is what matters).

## R5. Routes

| Route | In front of layer 1 | Budget | Cross-site | Registered when |
|---|---|---|---|---|
| `GET /login` | yes | no | n/a | password or OIDC door |
| `POST /login` | yes | yes | refused | password door |
| `POST /login/oidc` | yes | yes | refused | OIDC door |
| `GET /login/oidc/callback` | yes | yes | **admitted** | OIDC door |
| `POST /logout` | no (action gate) | n/a | gate | password or OIDC door |

- **Decision**: The sign-in start is a POST from the sign-in page, not a GET. It answers a `200` forwarding page
  (meta refresh plus a link) rather than a `303`, because `form-action 'self'` in the door's CSP blocks a redirect to
  another origin after a form submission in Chromium (amended 12/5/26, found by the T8 block, checked in Chromium).
- **Rationale**: A GET start could be triggered by `<img src>` on a hostile page and spend the operator's budget, the
  reason `GET /login` is off the budget. The callback is necessarily a cross-site top-level navigation from the
  provider, so `crossSite` cannot apply to it; the attempt cookie, `state`, PKCE and `nonce` are what bind it.

## R6. Layer 1 with two doors

- **Decision**: A new `oidcDoor` implementing `layer1`, and a `eitherDoor{password, oidc}` composite that admits a
  request whose cookie either door verifies. `verifiedLayer1` builds password, OIDC, or both. `passwordDoorOf` and a new
  `oidcDoorOf` look through the composite, so route registration keeps asking the built door, never the config.
- **Rationale**: The existing rule that routes are registered from the door actually built (`server.go:939`) carries
  over unchanged.

## R7. The sign-in cookie

- **Decision**: Cookie `crsw_dashboard_oidc`, separate from `crsw_dashboard`. Wire form `<expiry>.<hexSubjectDigest>.<hexHMAC>`, MAC over
  `crswd oidc session v1 \n hex(configDigest) \n hex(sha256(iss \n sub)) \n expiry`, keyed by the shared secret.
  `configDigest` = SHA-256 over issuer, client ID, redirect URL, sorted allowlists, required `amr`, session max.
  Expiry = min(now + session max, `session_expiry` claim if present, never later than now + 24 h).
- **Rationale**: Changing the shared secret or any OIDC setting ends every outstanding sign-in (FR-015). The subject is
  in the MAC through a digest, so the cookie carries no provider text.
  `VerifiedOperator{Email: "operator (oidc)", Owner: auth.CallerOperator}`: the page token is minted from `Email`, so
  it is a constant like `passwordOperator`.
- **Alternatives**: one cookie for both doors (the password digest and the OIDC digest would have to share one MAC;
  rejected for clarity).

## R8. Token exchange

- **Decision**: `POST token_endpoint`, form `grant_type=authorization_code&code&redirect_uri&code_verifier&client_id`.
  Confidential client: HTTP Basic with the client secret (`client_secret_basic`). Public client: no secret. The ID token
  comes from the response; the access token is discarded unread. No refresh token is requested or stored.
- **Rationale**: `client_secret_basic` is the OIDC default and what Home registers by default. The daemon needs the
  identity only.

## R9. Claims checked

`iss` = configured issuer; `aud` contains client ID; `azp` = client ID when `aud` has more than one value; `exp` > now
(60 s leeway, the existing `clockLeeway`); `iat` ≤ now + leeway; `nonce` = attempt nonce (constant-time compare);
`sub` non-empty; for an email match, `email_verified` must be JSON `true`; every configured `amr` value present in the
`amr` array; `session_expiry` optional integer. Allowlist: subjects compared exactly; emails lower-cased and compared
exactly, as `loadAllowedEmails` does.

## R10. Configuration

| Variable | File key | Secret | Rule |
|---|---|---|---|
| `CRSW_OIDC_ISSUER` | `oidc_issuer` | no | https URL, no query/fragment/userinfo; http only on a loopback literal |
| `CRSW_OIDC_CLIENT_ID` | `oidc_client_id` | no | non-empty |
| `CRSW_OIDC_CLIENT_SECRET` | `oidc_client_secret` | yes | optional; ≥ 32 characters when set |
| `CRSW_OIDC_REDIRECT_URL` | `oidc_redirect_url` | no | absolute URL whose path is `/login/oidc/callback` |
| `CRSW_OIDC_NAME` | `oidc_name` | no | optional, ≤ 40 printable characters; default the issuer host |
| `CRSW_OIDC_ALLOWED_SUBJECTS` | `oidc_allowed_subjects` | yes | comma list |
| `CRSW_OIDC_ALLOWED_EMAILS` | `oidc_allowed_emails` | yes | comma list, lower-cased |
| `CRSW_OIDC_REQUIRED_AMR` | `oidc_required_amr` | no | comma list of tokens `[a-z0-9_-]` |
| `CRSW_OIDC_SESSION_MAX` | `oidc_session_max` | no | Go duration, 5 m to 24 h, default 12 h |

- Group rule: issuer, client ID and redirect URL all-or-nothing, and at least one allowlist entry when set.
- `validateDoors` gains: Access with OIDC refuses to start. Password with OIDC is accepted.
- `browserDoorAdmits` and `mayBindOffLoopback` count an OIDC issuer as a door that admits somebody.
- Both allowlists are secrets for the reason `access_allowed_emails` is one.
- The completeness tests in research item 8 of the mapping (Vars, README, `.env.example`, `config.example`, settings
  rows, IsSecret) each need the new keys; they fail until added, which is the point.

## R11. Audit

New actions `login.oidc.start` and `login.oidc.callback`; `login.view` and `login.signout` are reused. Reasons are
sentinels authored in `httpapi`: one per refusal (cross-site, budget, attempt missing/expired/mismatch/replayed,
provider error, discovery unavailable, token exchange failed, ID token refused, not allowlisted, amr missing) and two
allow reasons (`admitted by subject`, `admitted by email`).
