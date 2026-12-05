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

## Failing-before evidence

| Task | Test | Failure line before the change |
|---|---|---|

## Iterations
