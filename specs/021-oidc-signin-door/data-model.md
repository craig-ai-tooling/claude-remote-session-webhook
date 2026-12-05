# Data model: OpenID Connect sign-in door

Nothing here is persisted to disk. Every value lives in configuration, a signed cookie, or process memory.

## OIDCConfig (internal/config, fields on `Config`)

| Field | Type | From | Notes |
|---|---|---|---|
| `OIDCIssuer` | string | `oidc_issuer` | empty = door off |
| `OIDCClientID` | string | `oidc_client_id` | |
| `OIDCClientSecret` | []byte | `oidc_client_secret` | secret; empty = public client |
| `OIDCRedirectURL` | string | `oidc_redirect_url` | path fixed to `/login/oidc/callback` |
| `OIDCName` | string | `oidc_name` | default: issuer host |
| `OIDCAllowedSubjects` | []string | `oidc_allowed_subjects` | secret |
| `OIDCAllowedEmails` | []string | `oidc_allowed_emails` | secret, lower-cased |
| `OIDCRequiredAMR` | []string | `oidc_required_amr` | |
| `OIDCSessionMax` | time.Duration | `oidc_session_max` | 5m–24h, default 12h |

`String()`/`GoString()` print the issuer, client ID, redirect URL and name; the secret as `<redacted>`/`unset`; the
allowlists as counts.

## ProviderMetadata (internal/access, memory)

`issuer`, `authorization_endpoint`, `token_endpoint`, `jwks_uri`. Fetched once, kept for the process. A failed fetch
leaves nothing cached and stamps the attempt time (60 s floor).

## Attempt (cookie `crsw_oidc_attempt`)

| Field | Size | Notes |
|---|---|---|
| state | 32 random bytes | sent to the provider, compared on callback |
| nonce | 32 random bytes | sent to the provider, compared with the ID token |
| verifier | 32 random bytes, base64url (43 chars) | PKCE; challenge = base64url(SHA-256(verifier)) |
| expiry | unix seconds | start + 10 min |
| MAC | HMAC-SHA256 | key: shared secret; label `crswd oidc attempt v1`; covers all of the above and the config digest |

State transitions: **issued** (start) → **consumed** (callback, state added to the consumed set) or **expired**.
A consumed or expired attempt refuses.

## ConsumedStates (memory)

Map of state → expiry, capped at 1024. Entries past expiry are dropped on each insert.

## OIDCSignIn (cookie `crsw_dashboard_oidc`)

Value `<expiry>.<hexSubjectDigest>.<hexHMAC>`. The subject digest is SHA-256 of `iss \n sub`, so the cookie carries
no provider text. MAC payload: `crswd oidc session v1`, hex config digest, hex subject digest, expiry; key: the shared
secret. Verified by recomputation only, as `passwordDoor.verifyValue` does. The allowlist is not re-checked per
request: it is inside the config digest, so editing it ends every outstanding sign-in.

Produces `access.VerifiedOperator{Email: "operator (oidc)", Owner: auth.CallerOperator}`.

## Door composition (internal/httpapi)

| Configured | `verifiedLayer1` returns |
|---|---|
| Access | `assertionDoor` |
| password | `*passwordDoor` |
| OIDC | `*oidcDoor` |
| password + OIDC | `eitherDoor{password, oidc}` |
| Access + any other | startup refusal (config) |
| none | `closedDoor` |
