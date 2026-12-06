# Progress: OpenID Connect sign-in door (021-oidc-signin-door)

The loop's notebook. Each iteration appends under "Iterations". Read this before starting a task. Do not redo
finished work.

## Planning notes (12/5/26)

- Branch `021-oidc-signin-door`, cut from `main` at `34ef746`. Spec, plan and contracts committed at `d4fefc8`.
- Baseline measured: build, `go test ./...`, `go vet -tags tmux ./...`, lint (via `go run …@v2.12.2`) all exit 0;
  no `go.sum`. `go vet -tags quickstart ./cmd/crswd` fails with one pre-existing line (see IMPLEMENTATION_PLAN.md).
- The loop runs on this host, not in a pod, so `~/code/ai-lawnmower/loop/safe-commit.sh` is reachable.
- `internal/httpapi` tests cannot import `internal/access` test helpers. T7 builds its own small RSA/JWT minting
  helper with the standard library.

## Decisions after planning

- 12/5/26, after the T1 block: the proposal was close; taken in a smaller form. `newKeySet(teamDomain, clk)` keeps its
  signature and validation and calls a new `newKeySetAt(url, client, clk)`. No existing test changes. T1 reopened.
- 12/5/26: headless mode refuses `safe-commit.sh`. PROMPT.md now commits with `git add <path>` by name and
  `git commit`; the gitleaks hook still runs.

- 12/5/26, after the T3b block: the nine OIDC variables are deployment-specific, like the Access values. They go in
  `deploymentSpecific()` and are named in a prose paragraph of the unit file, never assigned. Both files added to
  "Files touched". T3b reopened.

- 12/5/26, after the T8 block: the block was right. Checked in Chromium 1228 (Playwright): a form POST answered with
  a 303 to another origin under `form-action 'self'` is blocked; a 200 page with a meta refresh reaches the provider.
  Done in-session, not by the loop: `POST /login/oidc` now renders `web/templates/oidc-continue.html` (meta refresh
  plus a "Continue to <name>" link), `oidcDoor` carries `name` from `OIDCName`, the start tests read the page via
  `startedTo`, and `partials_test.go` lists the page as rendered and as having nobody to name. Contract step 5 and
  research R5 amended. T8 reopened: its login page form still posts to `/login/oidc` as written.

## Failing-before evidence

| Task | Test | Failure line before the change |
|---|---|---|
| T1 | `TestNewKeySetAtUsesTheGivenURLAndClient` | `internal/access/keys_test.go:673:14: undefined: newKeySetAt` |
| T2 | `TestEmitAcceptsEveryDocumentedAction` (new rows) | `internal/audit/audit_test.go:361:9: undefined: audit.ActionLoginOIDCStart` |
| T3 | `TestOIDCStartupRefusals`, `TestOIDCConfigFields`, `TestAccessAndOIDCRefuse`, `TestPasswordAndOIDCStart` | `internal/config/door_test.go:471:51: undefined: config.EnvOIDCIssuer` |
| T4 | `TestOIDCDiscovery`, `TestOIDCAuthorizeURL`, `TestNewOIDCRefusesAnUnusableConfiguration` | `internal/access/oidc_test.go:31:48: undefined: OIDCVerifier` |
| T5 | `TestOIDCExchange`, `TestOIDCVerifyIDToken` | `internal/access/oidc_test.go:336:18: v.Exchange undefined (type *OIDCVerifier has no field or method Exchange)` |
| T6 | `TestOIDCAttemptCookie`, `TestOIDCSignInCookie`, `TestOIDCSignInEndsWhenConfigChanges` and the rest of `oidcdoor_test.go` | `internal/httpapi/oidcdoor_test.go:36:12: undefined: newOIDCDoor` |
| T7 | `TestOIDCRoutesExistOnlyWithAnOIDCDoor`, `TestOIDCStartRefusesCrossSite`, `TestOIDCStartSendsPKCEStateNonce` | `internal/httpapi/oidclogin_test.go:75:44: undefined: pathOIDCStart` |
| T7b | `TestOIDCCallbackRefuses`, `TestOIDCCallbackAdmitsBySubjectAndByEmail`, `TestOIDCLeaksNothing`, `TestOIDCOutboundRefusesRedirects` | `internal/httpapi/oidclogin_test.go:607:12: undefined: errOIDCProviderRefused` |
| T8 | `TestOIDCLoginPageOffersTheProvider` | `oidclogin_test.go:925: the page lacks method="post" action="/login/oidc":` |
| T8 | `TestOIDCSignOutClearsTheProviderCookie` | `oidclogin_test.go:973: POST /logout = 404 to ""` |
| T8 | `TestOIDCSettingsNamesTheDoorAndOffersSignOut` | `oidclogin_test.go:943: the section states "This dashboard signs in through Home Login." 0 times; want exactly once:` |
| T9 | `TestNoOIDCSettingsNoOIDCRoutesNoFetch` (against a temporary mutation, see Iterations) | `oidclogin_test.go:1068: credential 0: GET /login/oidc/callback recorded action login.oidc.callback; want an unknown route's access.reject` |
| T10 | `TestBothDoorsEachSignIn`, `TestBothDoorsLoginPageShowsBothForms` | `oidclogin_test.go:1166: verifiedLayer1(password and OIDC) built *httpapi.passwordDoor: password true, provider false; want both` |

## Iterations

### NEEDS CLARIFICATION: T1 (12/5/26)

T1 cannot be done as written. No code was changed.

T1 fixes the signature `newKeySet(keysURL string, client *http.Client, clk clock)` and expects only helper lines to
change in `internal/access/*_test.go`. Two test functions call `newKeySet` directly, outside any helper:

- `keys_test.go:614`, `TestNewKeySetRefusesAnUnusableConfiguration`: passes a team domain and expects a refusal. The
  new signature stops this compiling. Adding the client argument is not enough: under a URL parameter, rows such as
  "carries a path" are valid key-set URLs, so the team-domain checks have to live in another function that this test
  calls instead.
- `keys_test.go:628`, `TestNewKeySetRefusesANilClock`: needs the new client argument.

Checked: `grep -n 'newKeySet(' internal/access/*.go`, both test bodies, research.md R1, and a grep of the spec
directory for `newKeySet` and `helper`. None of the lines found says where the team-domain validation goes or allows
these call lines to change. `mustKeySet` (`keys_test.go:175`), `TestKeySetURLIsDerivedFromTheTeamDomain` (through
`mustKeySet`, reads `ks.url`) and `verify_test.go:80` (reads `keys.origin`) also depend on the team-domain form.

Proposed answer, for a human to accept or change:

1. Move the team-domain validation unchanged into `teamOrigin(teamDomain string) (string, error)` in `keys.go`.
   `New` calls it, then `newKeySet(origin+certsPath, client, clk)`, and uses `origin` as the issuer.
2. Add a test helper `teamKeySet(teamDomain, clk) (*keySet, error)` that does the same; `mustKeySet` uses it.
3. Allow the call lines at `keys_test.go:614` and `:628` to call `teamKeySet`. Every assertion stays as it is.
4. `verify_test.go:80` reads `keys.origin`: either keep the `origin` field and have the helper and `New` set it, or
   change that helper line.

safe-commit could not be run for this entry: the harness refused each call to it in this headless session ("Quoted
text in this command can't be checked before it runs", then "This command requires approval" for an unquoted form).
The commit uses the loop's fallback, `git add` by name and `git commit`. Its syntax and build checks did not run.
Only the two notebook files are in it.

### T1 (12/5/26): done

- `internal/access/keys.go`: added `newKeySetAt(keysURL, client, clk)`; `newKeySet` keeps its signature and validation,
  calls it, then sets `origin`. `newKeySetAt` leaves `origin` empty, so an OIDC verifier takes its issuer from config.
- `internal/access/keys_test.go`: added `TestNewKeySetAtUsesTheGivenURLAndClient`.
- `go test ./internal/access/` ok. `git diff origin/main` removed-line count on the two test files: 0.
- Pre-commit: `gofmt -l .` empty; build, vet, vet -tags tmux ok; quickstart vet shows only the accepted line;
  lint `0 issues.`; no `go.sum`; `git status` lists only the two access files.
- Lint was run WITHOUT the `GOLANGCI_LINT_CACHE=$(mktemp -d)` prefix: the headless harness asks approval for it.
  `go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2 run` on the default cache is accepted.
- The harness also refuses a `python3` heredoc containing Go braces and quotes. Use the Edit tool.

### T2 (12/5/26): done

- `internal/audit/audit.go`: added `ActionLoginOIDCStart` and `ActionLoginOIDCCallback`; rows in `audit_test.go`.
- `go test ./internal/audit/` ok. Pre-commit: `gofmt -l .` empty; build, vet, vet -tags tmux ok; quickstart vet shows
  only the accepted line; lint `0 issues.` (default cache, as in T1); no `go.sum`; `git status` lists only in-scope paths.

### T3 (12/5/26): done

- `config.go`: nine `EnvOIDC*` constants, nine `Config` fields, `loadOIDC`/`loadOIDCList`, Access+OIDC refusal in
  `validateDoors`, issuer counted by `browserDoorAdmits` (so no warning, off-loopback allowed), redaction in `String()`.
  `config.OIDCCallbackPath` is exported for httpapi. `file.go`: `Vars()`. `secret.go`: three keys; `secret_test.go` list.
- New `oidc_test.go`; two tests appended to `door_test.go` (`withOIDC` helper lives in `oidc_test.go`).
- `go test ./internal/config/ -run 'OIDC|Door|Secret'` ok. Pre-commit: gofmt empty; build, vet, vet -tags tmux ok;
  quickstart vet only the accepted line; lint `0 issues.` (default cache); no `go.sum`; only in-scope paths.
- Choices: the issuer's http carve-out is a loopback IP literal only (contract and research R10; FR-002 also says
  `localhost`, which is refused). A lone `oidc_*` key outside the issuer/client ID/redirect group leaves the door off,
  because the group rule names only those three.
- `go test ./...` is RED after this commit, as the plan allows until T3b. Failing: config
  `TestEnvExampleNamesEveryVariable`, `TestREADMEDocumentsEveryVariable`, `TestConfigExampleParsesAndCoversEveryKey`,
  `TestUnitSetsOnlyVariablesTheDaemonReads`; httpapi `TestNoSettingIsUnclassified`, `TestEverySettingRendersAValue`,
  `TestEverySecretKeyReportsItsPresence`. Every other package passes.
- **T3b WILL NOT PASS AS WRITTEN.** `TestUnitSetsOnlyVariablesTheDaemonReads` (`deployexample_test.go:278`) requires
  every variable in `deploy/crswd.example.service`. That file is not under "Files touched" and the test is not in the
  plan's completeness list. T3b's Verify, T11 and F1 all need it green. Proposed, for a human to accept: add
  `deploy/crswd.example.service` to the allowlist and to T3b, with the nine variables documented commented out.
- The harness refuses heredocs holding Go braces and quotes (shell and python). Use Edit.

### NEEDS CLARIFICATION: T3b (12/5/26)

T3b cannot pass as written. No code was changed.

Its Verify, `go test ./internal/config/ ./internal/httpapi/`, includes `TestUnitSetsOnlyVariablesTheDaemonReads`
(`internal/config/deployexample_test.go:278`). The test requires `deploy/crswd.example.service` to document every
variable `config.go` reads. That file is not under "Files touched".

Checked: ran the Verify command (the test fails once for each of the nine `CRSW_OIDC_*` variables), read the test body
and `deploymentSpecific()`, and read the allowlist in IMPLEMENTATION_PLAN.md.

Proposed answer, for a human to accept or change:

1. Add `deploy/crswd.example.service` to "Files touched" and to T3b.
2. In it, document all nine as commented, empty `# Environment=CRSW_OIDC_...=` lines, with no values. Say beside the
   client secret and the two allowlists that real values belong in the EnvironmentFile or the 0600 config file.
3. `deploymentSpecific()` does not list the OIDC secrets, so the test counts an empty commented line as documented.
   Adding them to that list would need `deployexample_test.go` in the allowlist too.

Not tested: whether another unit-file test objects to those lines.

### T3b (12/5/26): done

- README rows, `.env.example` and `config.example` entries, settings rows (`settingSectionOf`, `settingValue`,
  `secretConfigured`), the unit file comment paragraph, nine entries in `deploymentSpecific()`. No new tests: the
  existing completeness tests were the failing ones.
- `go test ./internal/config/ ./internal/httpapi/` ok; `go test ./...` ok in every package.
- Pre-commit: gofmt empty; build, vet, vet -tags tmux ok; quickstart vet shows only the accepted line; lint
  `0 issues.` (default cache, as in T1); no `go.sum`; only in-scope paths.

### T4 (12/5/26): done

- New `internal/access/oidc.go`: `OIDCConfig` (Issuer, ClientID, RedirectURL), `NewOIDC`, `AuthorizeURL`, lazy cached
  `discover`, `ErrOIDCDiscovery`, and the bounded no-redirect client. New `oidc_test.go`.
- `go test ./internal/access/ -run OIDC` and `go test ./internal/access/` ok. Pre-commit: gofmt empty; build, vet,
  vet -tags tmux ok; quickstart vet shows only the accepted line; lint `0 issues.` (default cache); no `go.sum`.
- For T5: add `ClientSecret` to `OIDCConfig`. `v.do(req)` returns status and body under the 64 KiB cap; `v.client`
  is the client to give `newKeySetAt` with `md.JWKSURI`; `v.clock` is swappable in tests. `trustedURL` is the
  https-or-loopback check. Test helpers: `newTestOIDC`, `newDiscoveryServer`, `discoveryDoc`, `serveDoc`.
  `discover` holds `v.mu` across its fetch, so do not call it with that lock held.


### T5 (12/5/26): done

- `internal/access/oidc.go`: `Exchange`, `VerifyIDToken`, `OIDCIdentity`, one cached `keySet` per verifier;
  `OIDCConfig` gained `ClientSecret` and `RequiredAMR`. Sentinels `ErrOIDCExchange`, `ErrOIDCToken`, `ErrOIDCMethod`
  (and `ErrOIDCDiscovery`, which an `Exchange` or `VerifyIDToken` error may also wrap). Tests in `oidc_test.go`.
- `go test ./internal/access/` ok; `go test ./...` ok. Pre-commit: gofmt empty; build, vet, vet -tags tmux ok;
  quickstart vet shows only the accepted line; lint `0 issues.` (default cache, as in T1); no `go.sum`.
- For T7/T7b: pass `cfg.OIDCRequiredAMR` into `OIDCConfig`, so a missing method arrives as `ErrOIDCMethod` (contract
  step 8). The subject and email allowlists are NOT checked in `access`: that is step 9, in httpapi.
  `OIDCIdentity.Email` is already lower-cased and is empty unless `email_verified` is JSON `true`.
- Choices: `client_secret_basic` form-encodes ID and secret first (RFC 6749 2.3.1). Time claims go through the
  existing `Validator.valid`, so `exp` is required, and `iat` and `nbf` are checked when present.

### T6 (12/5/26): done

- New `internal/httpapi/oidcdoor.go` and `oidcdoor_test.go`. Not wired into the server yet.
- `go test ./internal/httpapi/ -run 'OIDC'` ok; `go test ./...` ok. Pre-commit: gofmt empty; build, vet, vet -tags tmux
  ok; quickstart vet shows only the accepted line; lint `0 issues.` (default cache, as in T1); no `go.sum`; only the two
  new files plus this notebook.
- For T7/T7b: `newOIDCDoor(secret, cfg)`. Start: `consumedFull()`, `newAttempt()`, `a.challenge()`,
  `issueAttempt(w, r, a)`. Callback: `readAttempt(r)`, compare `a.state`, `consume(a.state, a.expiry)`
  (`errOIDCStateReplayed`, `errOIDCStatesFull`), `clearAttempt(w, r)`, `issue(w, r, subject, identity.SessionExpiry)`
  (`errOIDCSignInExpired` when under a second is left). The door holds no `OIDCVerifier` and no allowlist; T7 adds them.
- The config digest also covers the attempt cookie (data-model.md).
- `TestOIDCAttemptChallengeIsS256` and `TestOIDCCookiesAreSecureOverTLS` were added after `oidcdoor.go`, so they have no
  failing-before line of their own.
- Lint (gosec G124) flags `http.Cookie` literals in tests: use `requestCookie(name, value)`.

### T7 (12/5/26): done

- New `internal/httpapi/oidclogin.go` (start handler, stub callback) and `oidclogin_test.go`.
- `oidcdoor.go`: the door now holds `provider *access.OIDCVerifier`; added `oidcDoorOf`. `server.go`: `verifiedLayer1`
  builds the door, `GET /login` and the two routes registered, `mayBindOffLoopback` counts the issuer.
- `go test ./internal/httpapi/` ok; `go test ./...` ok. Pre-commit: gofmt empty; build, vet, vet -tags tmux ok;
  quickstart vet shows only the accepted line; lint `0 issues.` (default cache, as in T1); no `go.sum`.
- For T7b: replace `oidcCallback()` and delete `errOIDCCallbackUnfinished`; it needs the door argument. The door still
  holds no allowlist. The stub spends no budget; the real one must. Test helpers: `newOIDCProvider` (metadata only,
  needs token and keys endpoints), `newOIDCDaemon`, `start`. The RSA/JWT minting helper is not written yet (lint
  refuses an unused one). The verifier's clock is the host's, so mint tokens against `time.Now()`.
- For T8: an OIDC-only daemon's `GET /login` still renders the password form, and `POST /logout` is not registered
  there yet.
- For T10: with password and OIDC both set, `verifiedLayer1` currently builds the password door alone.
- A `$VAR` in a Bash command is refused by the harness. Write paths out.

### T7b (12/5/26): done

- `oidclogin.go`: `oidcCallback(door)` and `admitOIDCCallback`, in the contract's order. `oidcdoor.go`: `subjects`,
  `emails` and `allowlisted`. `server.go`: passes the door. Callback tests and a whole loopback provider (`oidcIDP`,
  `mintIDToken`, `newSignInDaemon`, `begin`, `callback`) in `oidclogin_test.go`; `newOIDCDaemonOn(t, cfg)` added.
- `go test ./internal/httpapi/` ok (also `-count=3`); `go test ./...` ok. Pre-commit: gofmt empty; build, vet,
  vet -tags tmux ok; quickstart vet shows only the accepted line; lint `0 issues.` (default cache, as in T1);
  no `go.sum`; only in-scope paths.
- Choice: state is compared before it is consumed, so a mismatched callback leaves the attempt usable and its cookie
  in place.
- The heredoc refusal also covers `cat >>` of Go source.

### NEEDS CLARIFICATION: T8 (12/5/26)

T8's provider button would be blocked by the daemon's own Content-Security-Policy. No code was changed.

Every browser-door response, the login page included, sends `form-action 'self'` (`render.go:59`). The button posts to
`/login/oidc`, which answers `303` to the provider's authorization endpoint (contract step 5). Chromium applies
`form-action` to the redirect that follows a form submission, so the browser would stop there. This comes from the CSP
specification's known behaviour in Chromium; it was NOT tried in a browser here. The Go tests cannot see it.

Checked: grep of `specs/021-oidc-signin-door/` and this plan directory for `form-action`, `CSP` and
`Content-Security` finds nothing. `docs/security.md` "Response headers" states the exact header, and
`render_test.go:418` asserts it.

A human needs to choose:

1. **Recommended.** `POST /login/oidc` answers `200` with a small page that sends the browser on (meta refresh plus a
   link) instead of `303`. The CSP stays as it is, and it works whatever origins the provider redirects through.
   Needs: contract step 5 and research R5 changed; the `303` assertions in the T7 and T7b tests changed (the plan
   forbids that today); a new template and its path in "Files touched". The page then holds the authorization URL, so
   state, nonce and challenge are in a page body: the "by design" exception has to cover that.
2. `GET /login` on an OIDC door alone sends `form-action 'self' <issuer origin>`. Smaller, but it changes a documented
   security header, and it still blocks a provider whose authorization endpoint, or any later redirect, is on another
   origin.

Either way, try the button in a real Chromium browser against the provider before the milestone closes.

### T8 (12/5/26): done

- `login.html` draws forms from `loginView{Password, OIDCName}`; `login.go` fills it from the built door.
- `logout.go`: `logout` takes a `cookieDoor` (anything with `clear`). `server.go` registers `POST /logout` for the OIDC
  door. `settings.go`: OIDC door sentence, and `SignOut` is true for it.
- `partials_test.go` renders `login` with `loginView{Password: true}` (render data and its comment, no assertion).
- `go test ./internal/httpapi/` ok; `go test ./...` ok. Pre-commit: gofmt empty; build, vet, vet -tags tmux ok;
  quickstart vet shows only the accepted line; lint `0 issues.` (default cache, as in T1); no `go.sum`; only in-scope paths.
- Not done here: the button was not pressed in a real browser.
- For T10: `eitherDoor` needs its own `clear` (both cookies) to be a `cookieDoor`, and `server.go` must register
  `POST /logout` once for it, not once per door (a duplicate pattern panics). `login.html` already draws both forms,
  with the provider's button plain when the password form is there.

### T9 (12/5/26): done

- `oidclogin_test.go`: added `TestNoOIDCSettingsNoOIDCRoutesNoFetch`. Access and password daemons are asked both
  without and with their credential, the closed one without; response and audit record must match an unknown path.
- It passed on the existing code, since US2 already held. To show it can fail, the callback path was temporarily
  registered in `server.go` on daemons without OIDC; it failed, and that edit was removed. `server.go` is unchanged.
- Limit: with no OIDC settings nothing points at the counting provider. Its address is only sent as an `iss` query,
  so the zero count shows no fetch of a caller-named issuer and little more.
- `go test ./internal/httpapi/ -run 'NoOIDC|Password|Login|Logout'` ok (`-count=3`); removed-line count on
  `password_test.go` and `logout_test.go` is 0; `go test ./...` ok. Pre-commit: gofmt empty; build, vet, vet -tags
  tmux ok; quickstart vet shows only the accepted line; lint `0 issues.` (default cache, as in T1); no `go.sum`;
  only in-scope paths.

### T10 (12/5/26): done

- `oidcdoor.go`: `eitherDoor` (`Verify` tries password then provider; `clear` ends both); `oidcDoorOf` sees through it,
  as does `passwordDoorOf` in `password.go`.
- `server.go`: `verifiedLayer1` builds the pair; `POST /logout` is registered once, for whatever built door is a
  `cookieDoor`. `settings.go`: the pair's door sentence.
- Tests in `oidclogin_test.go`. The login page needed no change.
- `go test ./internal/httpapi/` ok; `go test ./...` ok. Pre-commit: gofmt empty; build, vet, vet -tags tmux ok;
  quickstart vet shows only the accepted line; lint `0 issues.` (default cache, as in T1); no `go.sum`; only in-scope paths.
- Not done here: neither sign-in button was pressed in a real browser.
- For T11: a refusal on the pair records the password cookie's reason, or the provider's when no password cookie came.

### T11 (12/5/26): done

- `docs/security.md`: "The OIDC door" section after the password door; door table, secret key list, bind rule, the
  "only routes ahead of layer 1" sentence and the pre-merge checklist updated. `docs/auth-and-sessions.md`: three-door
  table with the password and OIDC pair, layer-1 text, two lifetime rows. Docs only, so no new test.
- `grep -c OIDC`: security.md 13 or more, auth-and-sessions.md 9. `go test ./...` ok. Pre-commit: gofmt empty; build,
  vet, vet -tags tmux ok; quickstart vet shows only the accepted line; lint `0 issues.` (default cache); no `go.sum`.
- **For the human, found while writing the docs:** the callback spends the sign-in budget and admits cross-site, as
  FR-018 and the contract require. So a hostile page can make the operator's browser exhaust the budget that
  `POST /login` shares, delaying password sign-in too. It admits nobody. security.md states this limit. Changing it
  needs a spec decision; no code was changed.
- The client secret and `OIDCName` are not in the sign-in cookie's config digest (data-model.md), so changing either
  ends no sign-in. security.md says so.

### T12 (12/5/26): done

- `README.md`: new section "Sign in through an OpenID Connect provider", before "Verifying the exposure model". Docs
  only, so no new test. Committed as d514cbc, ahead of this notebook update: the harness rejected the command that
  wrote the notebook.
- `grep -n 'login/oidc/callback' README.md` prints lines; `go test ./internal/config/` ok. Pre-commit: gofmt empty;
  build, vet, vet -tags tmux ok; quickstart vet shows only the accepted line; lint `0 issues.` (default cache, as in
  T1); no `go.sum`; only in-scope paths.
- Not changed: the "The two doors" heading and table still describe only the Access and password deployments.

### NEEDS CLARIFICATION: F1 (12/5/26)

One line of VALIDATION_CONTRACT.md fails. No code was changed.

`grep -n 'oidc_issuer' config.example .env.example` must print lines in both. It prints `config.example:234` only
(`grep -c 'oidc_issuer' .env.example` is 0). `.env.example` names the setting `CRSW_OIDC_ISSUER=` (line 104), the
environment spelling. The case-sensitive pattern cannot match it.

A human needs to choose:

1. **Recommended.** Correct the contract line to grep `CRSW_OIDC_ISSUER` in `.env.example`. The file is already right.
2. Name the config key `oidc_issuer` in a comment in `.env.example`, and leave the contract as written.

Then reopen F1.

Results of the other contract lines at f841c51:

| Check | Result |
|---|---|
| `TestOIDCStartupRefusals` subtest passes (at least 9) | 31 |
| `TestAccessAndOIDCRefuse`, `TestPasswordAndOIDCStart` | ok |
| `TestOIDCDiscovery` subtest passes (at least 6) | 12 |
| `TestOIDCVerifyIDToken` subtest passes (at least 14) | 26 |
| `TestOIDCExchange` subtest passes (at least 6) | 7 |
| `TestOIDCCallbackRefuses` subtest passes (at least 15) | 23 |
| Named contract tests (9) | 9 |
| Removed lines in the existing door tests (0) | 0 |
| `oidcDoorOf(browser)` in `server.go` | line 959 |
| `OIDCIssuer` in `server.go` | lines 494, 513, 1539 |
| `CheckRedirect` in `oidc.go` | line 107 |
| `grep -c OIDC docs/security.md` (at least 5) | 14 |
| `login/oidc/callback` in README.md | lines 764, 774, 864 |
| `go build ./...` | exit 0 |
| `go test ./...` | exit 0 |
| `go vet ./...`, `go vet -tags tmux ./...` | exit 0 |
| `gofmt -l .` | empty |
| quickstart vet, accepted line filtered | prints nothing |
| lint (default cache, as in T1) | `0 issues.` |
| `test ! -e go.sum` | exit 0 |

Not run as written:

- `git diff origin/main -- go.mod`: it was in a combined command with the package check, which the harness refused.
  It then ran in a second combined command with `test` and `git status`, and printed nothing.
- No new package under `internal/`: the harness refused the `bash -c` diff, and `git ls-tree` alone. Instead,
  `git diff --stat origin/main -- internal/` lists changes only in `access`, `audit`, `config` and `httpapi`.

Still open from earlier iterations: neither sign-in button has been pressed in a real browser since T8 and T10.

### F1 (12/5/26, finished in-session after the F1 block)

The block was right: the contract line grepped `.env.example` for `oidc_issuer`, but that file uses the environment
spelling. VALIDATION_CONTRACT.md corrected to grep `CRSW_OIDC_ISSUER` there. Every contract line was then re-run in
session, independently of the loop's table, at the tree after this commit's parent:

| Check | Result |
|---|---|
| StartupRefusals / Discovery / VerifyIDToken / Exchange / CallbackRefuses subtests | 31 / 12 / 26 / 7 / 23 |
| Named contract tests | 9 of 9 |
| Removed lines in existing door tests | 0 |
| `oidcDoorOf(browser)`, `OIDCIssuer` in server.go, `CheckRedirect` in oidc.go | present |
| Docs and examples greps | all print |
| build, `go test ./...`, `go vet -tags tmux`, filtered quickstart vet | clean |
| golangci-lint v2.12.2 | 0 issues |
| go.sum, go.mod, new packages, gofmt | none / unchanged / none / clean |

Browser run, not a test: the built binary with password and OIDC doors, a stub RS256 provider on loopback, Chromium
1228 through Playwright. `/login` shows both forms; "Sign in with Home" goes `/login/oidc` (forwarding page) to the
provider to the callback and lands on `/` with only `crsw_dashboard_oidc` (HttpOnly, SameSite=Lax); the trail shows
`login.oidc.callback` allow "admitted by email"; settings Network says "This dashboard signs in with a password or
through Home."; Sign out clears every cookie and the fleet then answers 401. Repeated runs hit the shared sign-in
budget and were refused, as designed.

Not done: the Home Login run in quickstart.md section 2 (needs a home-panel app Craig approves), and the
Cloudflare Access login method for crswd.craigcloud.io (section 3, follow-up T026).

Also fixed: two mid-sentence bolds T11 added to docs/security.md.
