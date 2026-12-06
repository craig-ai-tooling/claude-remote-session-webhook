# Validation contract: OpenID Connect sign-in door (021-oidc-signin-door)

What "done" means, decided before the loop runs. A checker with no history runs these against the built tree from
the repository root. Each line says how it is checked. Source: `specs/021-oidc-signin-door/` (spec, contracts).

## Behaviour

- Config refusals (contracts/oidc-config.md): `go test ./internal/config/ -run 'TestOIDCStartupRefusals' -v 2>&1 | grep -c -- '--- PASS: TestOIDCStartupRefusals/'` prints at least 9, and `go test ./internal/config/ -run 'TestAccessAndOIDCRefuse|TestPasswordAndOIDCStart'` exits 0.
- Discovery bounds: `go test ./internal/access/ -run 'TestOIDCDiscovery' -v 2>&1 | grep -c -- '--- PASS: TestOIDCDiscovery/'` prints at least 6.
- ID-token checks: `go test ./internal/access/ -run 'TestOIDCVerifyIDToken' -v 2>&1 | grep -c -- '--- PASS: TestOIDCVerifyIDToken/'` prints at least 14.
- Token exchange: `go test ./internal/access/ -run 'TestOIDCExchange' -v 2>&1 | grep -c -- '--- PASS: TestOIDCExchange/'` prints at least 6.
- Callback refusals: `go test ./internal/httpapi/ -run 'TestOIDCCallbackRefuses' -v 2>&1 | grep -c -- '--- PASS: TestOIDCCallbackRefuses/'` prints at least 15.
- Every named contract test exists and passes: `go test ./internal/httpapi/ -run 'TestOIDCRoutesExistOnlyWithAnOIDCDoor|TestOIDCStartRefusesCrossSite|TestOIDCStartSendsPKCEStateNonce|TestOIDCCallbackAdmitsBySubjectAndByEmail|TestOIDCSignInEndsWhenConfigChanges|TestOIDCLeaksNothing|TestOIDCOutboundRefusesRedirects|TestBothDoorsEachSignIn|TestNoOIDCSettingsNoOIDCRoutesNoFetch' -v 2>&1 | grep -cE -- '^--- PASS: Test(OIDC|Both|NoOIDC)'` prints 9.
- Existing door tests are unchanged in assertion: `git diff origin/main -- internal/httpapi/password_test.go internal/httpapi/logout_test.go internal/access/claims_test.go internal/access/allowlist_test.go | grep -c '^-[^-]'` prints `0`.
- The routes exist only with an OIDC door: `grep -n 'oidcDoorOf(browser)' internal/httpapi/server.go` prints at least one line, and `grep -n 'OIDCIssuer' internal/httpapi/server.go` shows it used in `verifiedLayer1`.
- Outbound calls refuse redirects: `grep -n 'CheckRedirect' internal/access/oidc.go` prints at least one line.
- Docs: `grep -c 'OIDC' docs/security.md` ≥ 5; `grep -n 'login/oidc/callback' README.md` prints a line; `grep -n 'oidc_issuer' config.example` and `grep -n 'CRSW_OIDC_ISSUER' .env.example` each print a line (the env file uses the environment spelling; corrected 12/5/26 after the F1 block).

## The suites and the guardrails

- `go build ./...` exits 0.
- `go test ./...` exits 0.
- `go vet -tags tmux ./...` exits 0.
- `go vet -tags quickstart ./cmd/crswd 2>&1 | grep -v 'quickstart_test.go:2604:27: testing.Context requires go1.24'` prints nothing.
- `go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2 run` exits 0.
- No `go.sum` exists: `test ! -e go.sum` exits 0.
- `go.mod` is unchanged: `git diff origin/main -- go.mod` prints nothing.
- No new package under `internal/`: `bash -c 'diff <(find internal -mindepth 1 -maxdepth 1 -type d | LC_ALL=C sort) <(git ls-tree -d --name-only origin/main internal/ | LC_ALL=C sort)'` prints nothing.
