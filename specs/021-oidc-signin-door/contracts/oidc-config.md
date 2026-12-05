# Contract: OIDC configuration

**Files**: `internal/config/config.go`, `internal/config/file.go`, `internal/config/secret.go`,
`internal/httpapi/settings.go`, `config.example`, `.env.example`, `README.md`
**Tests**: `internal/config/door_test.go`, `internal/config/oidc_test.go` (new), the completeness tests listed below
**Satisfies**: FR-001 … FR-008, FR-022

---

Keys and rules: research.md R10.

## Startup refusals (each its own test)

| Configuration | Result |
|---|---|
| no `oidc_*` keys | starts; no OIDC route; no outbound request |
| issuer without client ID or redirect URL (any partial group) | refuse, naming the missing keys |
| group complete, both allowlists empty | refuse |
| issuer not https (http allowed only on a loopback IP literal), or with userinfo/query/fragment | refuse |
| redirect URL path ≠ `/login/oidc/callback` | refuse |
| client secret set and shorter than 32 characters | refuse |
| session max outside 5m–24h or unparseable | refuse |
| `oidc_required_amr` token outside `[a-z0-9_-]` | refuse |
| Access (team domain or `access_enabled`) with `oidc_issuer` | refuse: "… each configure the browser door …" |
| password with OIDC | starts; both doors |
| OIDC only, listener off loopback | starts (OIDC counts as a door that admits) |

## Settings page

- Section: network, beside the Access keys and the password.
- `oidc_client_secret`, `oidc_allowed_subjects`, `oidc_allowed_emails`: present/absent only, not editable.
- Door sentence: "This dashboard signs in through <oidc_name>." / "… with a password or through <oidc_name>."
- Sign-out control drawn for an OIDC door, as for the password door.

## Completeness tests that must include the new keys

`TestVarsNamesEveryDeclaredVariable`, `TestREADMEDocumentsEveryVariable`, `TestEnvExampleNamesEveryVariable`,
`TestEnvExampleDescribesEveryVariable`, `TestConfigExampleParsesAndCoversEveryKey`, `TestSettingsRendersOneRowPerKey`,
`TestSettingsStatesTheValueOfEveryNonSecretKey`, `TestEverySecretKeyReportsItsPresence`, `TestIsSecretIsTheOnlyClassifier`.
