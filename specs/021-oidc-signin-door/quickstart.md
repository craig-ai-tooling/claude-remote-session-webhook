# Quickstart: prove the OIDC door

## 1. Automated (no provider needed)

```
go build ./...
go test ./...
go vet -tags tmux ./... && go vet -tags quickstart ./...
golangci-lint run
test ! -e go.sum
```

The unit suites stand up an `httptest` provider (discovery, JWKS, token endpoint) with keys minted by the existing
`internal/access` fixtures (`signingKeys`, `jwkFor`, `keySetJSON`, `mint`). Every row of
[contracts/oidc-routes.md](contracts/oidc-routes.md) and [contracts/oidc-config.md](contracts/oidc-config.md) is a test.

## 2. Against Home Login, on a LAN install

Prerequisites (home-panel side, Craig approves):

- A `crswd-lan` app in home-panel `config/apps.yaml`: `allow: {admin: true}`, `admin_tool: true`,
  `oidc.client_type: confidential`, `secret_env: HP_OIDC_SECRET_CRSWD_LAN`, `require: passkey`,
  `redirect_uris: [https://<lan-host>/login/oidc/callback]`, approved in Admin > Apps.
- The secret in 1Password and on the Home web pod.

crswd config (TLS proxy in front, listener on loopback):

```
oidc_issuer = https://home.craigcloud.io
oidc_client_id = crswd-lan
oidc_client_secret = <from 1Password>
oidc_redirect_url = https://<lan-host>/login/oidc/callback
oidc_name = Home
oidc_allowed_emails = nctiggy@gmail.com
oidc_required_amr = passkey
oidc_session_max = 1h
dashboard_password = <existing>
```

Checks:

1. `/login` shows the password form and "Sign in with Home".
2. Sign in with a passkey at Home: back on the fleet. `journalctl --user -u crswd` shows one `login.oidc.callback`
   allow, reason `admitted by email`.
3. In Home Admin, turn crswd off for the account and sign in again: refused (Home answers `access_denied`).
4. Sign out, stop Home access (or point `oidc_issuer` at an unreachable host on a test daemon), sign in by password:
   works.
5. Change `oidc_session_max` and restart: the existing Home sign-in is gone.

## 3. Craig's public install (no crswd change)

`crswd.craigcloud.io` stays on the Access door. Add Home Login as an OpenID Connect login method in Cloudflare Zero
Trust for the crswd Access application, beside Google, with its own `crswd` app in home-panel (admin only, passkey).
Out of this feature's code; tracked as a follow-up.
