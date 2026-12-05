# Feature Specification: OpenID Connect sign-in door

**Feature Branch**: `021-oidc-signin-door`

**Created**: 2026-12-05

**Status**: Clarified

**Input**: User description: "Optional OpenID Connect sign-in door for the crswd browser dashboard, generic for any OIDC provider (Home Login at home.craigcloud.io is the first one used). Off unless configured, so existing installs keep the password door or the Cloudflare Access door unchanged. The OIDC door can stand alone or beside the password door (login page offers both); never beside the Access door. Authorization code + PKCE S256, confidential or public client, stdlib only (no go.sum), ID token verified against the issuer's JWKS (RS256 at least) with iss/aud/exp/nonce, allowlist by subject and/or verified email, optional required amr (e.g. passkey), session lifetime capped by a configured max and by a session_expiry claim if present, stateless signed cookie like the password door. Also: a link tile for crswd in the home-tiles repo, admin only."

## Context

Today the browser reaches the dashboard through exactly one of two doors, chosen in configuration: Cloudflare Access
(an identity provider checked at the edge, then re-checked by the daemon) or the dashboard password. This feature adds a
third, optional door: sign-in through any OpenID Connect provider the operator names. Home Login
(`https://home.craigcloud.io`) is the first provider it will be used with, and nothing in the door is specific to it.

A request that passes the browser door causes unsandboxed code execution on the host. The new door is held to
`docs/security.md` and `docs/auth-and-sessions.md` exactly as the existing two are.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Sign in with an OpenID Connect provider (Priority: P1)

An operator configures the daemon with a provider's issuer, a client registered at that provider, and the identities
allowed in. They open the dashboard, are sent to the provider, sign in there, and land on the dashboard as the operator.
Anyone the provider signs in who is not on the daemon's allowlist is refused.

**Why this priority**: It is the feature. Without it nothing else here has a use.

**Independent Test**: Configure the door against a test provider, sign in as an allowlisted identity and as a
non-allowlisted one, and confirm the first reaches the dashboard and the second gets the uniform refusal.

**Acceptance Scenarios**:

1. **Given** the OIDC door is the only browser door, **When** an unauthenticated browser opens the dashboard, **Then** it
   is shown a sign-in page with one "Sign in with <provider name>" control and no other way in.
2. **Given** that page, **When** an allowlisted person completes sign-in at the provider, **Then** they return to the
   dashboard signed in as the operator, and one audit record says so.
3. **Given** a person the provider signs in who is not on the allowlist, **When** they return, **Then** they get the same
   uniform refusal every other layer-1 failure gives, and the audit record names the reason server-side only.
4. **Given** a returning request whose state, nonce, code verifier, issuer, audience, signature or expiry does not check
   out, **When** it arrives at the daemon, **Then** it is refused, no sign-in is created, and the reason is recorded.
5. **Given** the door requires an authentication method (for example `passkey`), **When** the provider's token does not
   list it, **Then** the sign-in is refused.

---

### User Story 2 - Existing installs are unchanged (Priority: P1)

An operator who configures nothing new keeps exactly the door they have today: Access or password. No new route,
control, or network call appears.

**Why this priority**: crswd is used by people who will never run an OpenID Connect provider. The feature must cost them
nothing.

**Independent Test**: Run the existing Access and password suites with no OIDC settings and confirm they pass unchanged
and that the OIDC routes are not registered.

**Acceptance Scenarios**:

1. **Given** no OIDC settings, **When** the daemon starts, **Then** it behaves exactly as before, the OIDC routes match
   nothing, and the daemon makes no request to any provider.
2. **Given** Access settings and OIDC settings together, **When** the daemon starts, **Then** it refuses to start and
   names the conflict.
3. **Given** partial OIDC settings (for example an issuer without a client), **When** the daemon starts, **Then** it
   refuses to start and names what is missing.

---

### User Story 3 - Password and provider side by side (Priority: P2)

An operator configures both the dashboard password and an OpenID Connect provider. The sign-in page offers both. Either
one, on its own, signs the operator in. The password stays a way back in when the provider is down.

**Why this priority**: It is what lets an install use a provider without losing its standalone sign-in.

**Independent Test**: With both configured, sign in once by password and once through the provider, and confirm each
reaches the dashboard and each sign-out ends only that browser's sign-in.

**Acceptance Scenarios**:

1. **Given** both doors configured, **When** an unauthenticated browser opens the dashboard, **Then** the sign-in page
   shows the password form and the provider control.
2. **Given** the provider is unreachable, **When** the operator uses the password, **Then** they sign in as today.
3. **Given** a sign-in by either door, **When** the operator signs out, **Then** that browser is signed out and returned
   to the sign-in page.

---

### User Story 4 - A crswd tile on Home (Priority: P3)

Craig sees a crswd tile on home.craigcloud.io that opens the dashboard in a new tab. Only admins see it.

**Why this priority**: Convenience. It is a separate repository (`home-tiles`) and does not depend on the door: the tile
is a link, and the dashboard's own door decides who gets in.

**Independent Test**: The `home-tiles` check passes for the new tile, and after merge the tile shows for an admin and
not for adult, kid or guest roles.

**Acceptance Scenarios**:

1. **Given** the tile is merged, **When** an admin opens Home, **Then** a crswd tile is present and opens
   `https://crswd.craigcloud.io/` in a new tab.
2. **Given** an adult, kid or guest, **When** they open Home, **Then** no crswd tile is shown.

---

## Clarifications

### Session 2026-12-05

- Q: If someone is switched off at the provider, how fast must crswd let them go? → A: Short cookie only. Stateless
  cookie, no back-channel logout; they stay in until the sign-in's maximum (FR-021).
- Q: May the OIDC door face the public internet with no Cloudflare Access in front? → A: No. LAN or the operator's own
  proxy only, as the password door. Public installs keep Access and add the provider as an Access login method (FR-022).

### Edge Cases

- The provider is unreachable or slow at startup, or when its signing keys are needed: sign-in fails closed with a
  uniform page; the daemon does not admit anyone on stale or missing keys, and a password beside it still works.
- The provider rotates its signing key: a token signed with a key the daemon has not seen triggers at most one key
  refresh, rate-limited, before refusal.
- A returning browser carries a code from an abandoned or second sign-in attempt, or replays a callback: refused.
- A callback arrives with a provider error (`access_denied`, `login_required`): uniform refusal, reason recorded.
- The provider's token has `alg` none, an unexpected algorithm, or an HMAC algorithm keyed by the public key: refused.
- The allowlisted email is in the token but marked unverified: not admitted by email.
- The token carries `session_expiry` earlier than the configured maximum: the sign-in ends at `session_expiry`.
- The daemon's shared secret or the OIDC client configuration changes: every outstanding provider sign-in ends.
- The sign-in page is opened from a hostile site, or the callback is triggered cross-site: the callback still requires
  the state and verifier bound to this browser, so nothing is created.

## Requirements *(mandatory)*

### Functional Requirements

**Configuration**

- **FR-001**: The door MUST be off unless an issuer is configured. With no OIDC settings the daemon MUST register no
  OIDC route and make no request to any provider.
- **FR-002**: The operator MUST configure: issuer URL (https only, except `http://127.0.0.1` / `localhost` for tests),
  client ID, an optional client secret (confidential client) or none (public client), the redirect URL the provider
  calls back, a display name for the sign-in control, and at least one allowlist entry.
- **FR-003**: The allowlist MUST accept subject identifiers and email addresses. A subject matches only together with
  the configured issuer. An email matches only when the provider marks it verified.
- **FR-004**: The operator MAY require authentication methods (`amr` values, for example `passkey`). When set, a token
  that lacks any one of them MUST be refused.
- **FR-005**: The operator MAY set a maximum sign-in length. The default MUST be 12 hours, the same as the password door's cookie.
- **FR-006**: Access settings and OIDC settings together MUST be a startup refusal naming the conflict. Password and
  OIDC settings together MUST be accepted.
- **FR-007**: Incomplete or invalid OIDC settings MUST be a startup refusal naming what is wrong, never a warning.
- **FR-008**: The client secret MUST be treated as a secret everywhere the password is: shown only as present/absent on
  the settings page, not editable from it, and never logged, audited, rendered, or put in an error or URL.

**Sign-in**

- **FR-009**: Sign-in MUST use the authorization code flow with PKCE `S256`, a fresh `state` and `nonce` per attempt,
  and the exact configured redirect URL.
- **FR-010**: The state, nonce and code verifier MUST be bound to the browser that started the attempt, MUST expire
  within 10 minutes, and MUST be usable once.
- **FR-011**: The daemon MUST discover the provider's endpoints and signing keys from the issuer's published metadata
  and MUST refuse metadata whose `issuer` differs from the configured issuer.
- **FR-012**: The ID token MUST be verified before anything is created: signature against the provider's published keys
  chosen by `kid`, an algorithm from a fixed allowlist (RS256 at minimum, never `none` or HMAC), `iss` equal to the
  configured issuer, `aud` containing the client ID (and `azp` equal to it when several audiences are present), `exp` in
  the future, `iat` not in the future beyond a small skew, and `nonce` equal to the one this attempt sent.
- **FR-013**: The identity admitted MUST be the configured operator (`auth.CallerOperator`), the same owner the other
  doors resolve to, so every session is visible whichever door was used.
- **FR-014**: The sign-in MUST end at the earliest of: the configured maximum, the token's `session_expiry` claim when
  present.
- **FR-015**: The sign-in credential MUST be a signed, stateless cookie with the password door's attributes (`HttpOnly`,
  `SameSite=Lax`, `Path=/`, `Secure` only over TLS read from the connection), keyed from the shared secret under its
  own label, and carrying the issuer, subject, expiry and a digest of the OIDC configuration so that changing the shared
  secret or the client configuration ends every outstanding sign-in.
- **FR-016**: Behind the door, everything MUST be unchanged: the action gate, page tokens, ownership checks, and the API
  door's layers 2 and 3.

**Refusals, sign-out, audit**

- **FR-017**: Every refusal on this door MUST give the caller the uniform layer-1 refusal and record a reason authored by
  the daemon. No token, code, state, nonce, verifier, secret or provider error text may reach a log, audit record, page,
  error or URL.
- **FR-018**: Sign-in attempts and callbacks MUST be counted per source address on the same budget the password form
  uses, spent before any verification work.
- **FR-019**: Sign-out MUST be behind layer 1 and the action gate, clear the cookie with attributes matching its issue,
  and answer with the sign-in page. Ending the provider's own session is out of scope.
- **FR-020**: Each sign-in start, callback (allowed or denied) and sign-out MUST leave exactly one audit record, with
  the operator as caller on an allowed one and no credential material. The provider's subject is not recorded: it is
  text the provider authored, and the trail carries none (the repo's FR-042 rule). Which allowlist entry kind matched
  (subject or email) is recorded as a daemon-authored reason.

- **FR-021**: Revocation at the provider MUST NOT be promised sooner than the sign-in's own end. The cookie is stateless,
  so a person switched off at the provider stays signed in until FR-014's limit. Back-channel logout is out of scope.
  Rotating the shared secret or changing the OIDC configuration ends every sign-in at once, and the README MUST say so.
  (Clarified 2026-12-05: short cookie only.)

**Exposure**

- **FR-022**: The OIDC door MUST carry the password door's exposure rule: it is for networks the operator controls
  (loopback behind their own TLS proxy, or a LAN), not for a public hostname without an edge in front. It MUST admit
  somebody for the purpose of the non-loopback bind rule, exactly as the password door does. The README and
  `docs/security.md` MUST state that a public deployment keeps Cloudflare Access as its door and adds the provider as an
  Access login method instead. (Clarified 2026-12-05: LAN or own proxy only.)

**Home tile**

- **FR-023**: A link tile `crswd` MUST be added to the `home-tiles` repository, opening `https://crswd.craigcloud.io/`,
  visible to and added for the `admin` role only.

### Key Entities

- **OIDC provider configuration**: issuer, client ID, optional client secret, redirect URL, display name, allowlist
  (subjects and emails), required authentication methods, maximum sign-in length.
- **Sign-in attempt**: state, nonce, code verifier, start time; bound to one browser, single use, short-lived.
- **Provider sign-in**: issuer, subject, expiry; the signed cookie the browser holds.
- **Provider metadata and keys**: endpoints and signing keys read from the issuer, refreshed within bounds.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: An allowlisted person goes from the sign-in page to the dashboard in one provider round trip, under
  10 seconds when the provider is responsive.
- **SC-002**: 100% of the existing Access and password test suites pass unchanged with no OIDC settings.
- **SC-003**: Every refusal case in the edge-case list has a test that fails if the check is removed, including the
  negative cases the repo requires for auth code: bad signature, wrong issuer, wrong audience, expired, replayed state,
  wrong nonce, unverified email, missing required method.
- **SC-004**: No provider secret, token, code, state, nonce or verifier appears in any log, audit record, page or URL,
  asserted by test.
- **SC-005**: The root module still has no `go.sum`: the door adds no third-party dependency.
- **SC-006**: On a LAN install with both doors, an operator signs in through Home Login with a passkey, and through the
  password with Home unreachable.

## Assumptions

- The provider supports discovery (`/.well-known/openid-configuration`), JWKS, the authorization code flow and PKCE
  `S256`. Home Login does, per home-panel `docs/home-login.md`.
- RS256 is required; ES256 and EdDSA may be added in the plan if they cost nothing beyond the standard library.
- The provider is registered by the operator outside crswd. For Home that is an `apps.yaml` entry (admin only,
  `require: passkey`, `admin_tool: true`) that Craig approves in Home's admin page; that change is in home-panel, not here.
- One provider per daemon. Several providers at once is out of scope.
- The API door (HMAC, per-session tokens) is unchanged and never accepts a provider sign-in.
- Craig's own `crswd.craigcloud.io` stays on the Access door (FR-022). Home reaches it by adding Home Login as a login
  method on that Access application, beside Google, with a `crswd` app in home-panel `config/apps.yaml` (admin only,
  `require: passkey`, `admin_tool: true`) that Craig approves. That is home-panel and Cloudflare configuration, tracked
  as a follow-up, and needs no crswd code.
- The tile is a link only. A card tile with live session counts is out of scope.
- The 12-hour default follows the password door's cookie. An install like Craig's, where Home registers crswd as an
  admin tool, would normally set 1 hour.
