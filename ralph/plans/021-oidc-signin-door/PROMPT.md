# Ralph loop prompt: OpenID Connect sign-in door (021-oidc-signin-door)

You run headless, one task per iteration, with a fresh context. You remember nothing from earlier iterations.
Everything you need is on disk.

## Files you work from

- The plan: `ralph/plans/021-oidc-signin-door/IMPLEMENTATION_PLAN.md`
- The notebook: `ralph/plans/021-oidc-signin-door/PROGRESS.md`
- The definition of done: `ralph/plans/021-oidc-signin-door/VALIDATION_CONTRACT.md`
- The requirements, read only: `specs/021-oidc-signin-door/` (spec.md, research.md, data-model.md, contracts/)

## Start an iteration

1. Read `AGENTS.md`.
2. Read `docs/conventions.md`.
3. Read `docs/security.md`.
4. Read `docs/auth-and-sessions.md`.
5. Read `ralph/plans/021-oidc-signin-door/IMPLEMENTATION_PLAN.md`, including "Facts measured" and "Decisions already made".
6. Read `ralph/plans/021-oidc-signin-door/PROGRESS.md`.
7. Read the parts of `specs/021-oidc-signin-door/` the task names.
8. If any task in IMPLEMENTATION_PLAN.md is marked `- [!]`, stop. Change nothing and commit nothing.
9. Take the topmost task marked `- [ ]`. Take exactly one.
10. Do the task, following "Prove a new test fails against the old code" for every task that adds tests.
11. Follow "Finish an iteration".

## Rules

- Change only paths listed under "Files touched" in IMPLEMENTATION_PLAN.md, plus this notebook directory.
- Never edit `AGENTS.md`.
- Never edit anything under `specs/`.
- Never edit anything under `k8s/`, `internal/session/` or `internal/tmuxctl/`.
- Never add a package under `internal/`.
- Never add a dependency, never edit `go.mod`, never create `go.sum`. Standard library only.
- Never invent a requirement. The decisions in IMPLEMENTATION_PLAN.md and the spec documents are the requirements.
- Never put a code, state, nonce, verifier, token, client secret, password, or any provider-supplied text in an error
  string, a log line, an audit record, a page, or a URL the daemon builds for the browser (other than the
  authorization request itself, which carries state, nonce and challenge by design).
- Never change an existing test's assertion. Changing a helper's signature to follow a renamed function is allowed in T1 only.
- Never weaken or skip a security check to make a test pass. If a test and a check disagree, stop with `- [!]`.
- Never stage with `git add -A` or `git add .`.
- Never push to `main`. Never push at all: the human pushes.
- Never route around a hook.
- Tests are table-driven where there is more than one case, call `t.Parallel()`, touch no network beyond `httptest`
  on loopback, and use the tmux fake, never a real tmux.
- Do not redo a task already marked `- [x]`.

## Prove a new test fails against the old code

1. Write the test before you change the code it covers.
2. Run the task's Verify command.
3. Confirm the new test fails (a compile failure of the new test file because the code does not exist yet counts),
   and copy one failure line.
4. Add a row to the "Failing-before evidence" table in PROGRESS.md: task ID, test name, failure line.
5. Make the code change.
6. Run the task's Verify command again and confirm it exits 0.

## If the task is unclear or cannot be finished

Use this for an ambiguity in the plan or spec, and for an outside cause such as a precondition not met.

1. Do not guess, and do not move to a later task.
2. Revert your uncommitted changes with `git checkout -- <path>` for each tracked path you touched, and delete new
   files you created.
3. Append a `NEEDS CLARIFICATION` entry to PROGRESS.md saying what is unclear and what you checked.
4. Change the task's box to `- [!]` in IMPLEMENTATION_PLAN.md.
5. Commit those two files with `~/code/ai-lawnmower/loop/safe-commit.sh "$PWD" -m "chore(ralph): block <task ID>" -- ralph/plans/021-oidc-signin-door/IMPLEMENTATION_PLAN.md ralph/plans/021-oidc-signin-door/PROGRESS.md`.
6. Stop.

## Finish an iteration

1. Run the task's Verify command from IMPLEMENTATION_PLAN.md. It must exit 0. If it does not, fix the work or follow
   "If the task is unclear or cannot be finished".
2. Run every "Pre-commit command" in IMPLEMENTATION_PLAN.md, in order. Each must pass.
3. Change the task's `- [ ]` to `- [x]` in `ralph/plans/021-oidc-signin-door/IMPLEMENTATION_PLAN.md`.
4. Append to `ralph/plans/021-oidc-signin-door/PROGRESS.md` under "Iterations": the task ID, what you changed, the
   commands you ran and their results, and anything the next iteration would otherwise rediscover.
5. Commit with `~/code/ai-lawnmower/loop/safe-commit.sh "$PWD" -m "<type>(<scope>): <task ID> <summary>" -- <each path you touched, by name>`.
   Include IMPLEMENTATION_PLAN.md and PROGRESS.md in the path list. If safe-commit exits non-zero, nothing was
   committed: fix the cause and run it again.
6. Stop. Do not start another task.

## If safe-commit cannot be reached

1. Record in PROGRESS.md that safe-commit could not be run, and why.
2. Run `git add <path>` once for each path you touched, by name.
3. Run `git commit -m "<type>(<scope>): <task ID> <summary>"`.
4. Stop.

## Completion

1. When every task in IMPLEMENTATION_PLAN.md is `- [x]`, run `go test ./...` and confirm it exits 0.
2. Append a line containing exactly the loop's completion sentinel, `RALPH_` followed by `COMPLETE`, to PROGRESS.md.
3. Commit PROGRESS.md with safe-commit as in step 5 of "Finish an iteration".
4. Stop.
