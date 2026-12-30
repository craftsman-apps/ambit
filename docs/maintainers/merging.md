# Merging a pull request

This page is for people who merge pull requests into `main`. It describes merging with GitHub's **merge queue**.
Until the owner turns the queue on (see [Settings for the queue](#settings-for-the-queue)), follow the merge rules in
`CLAUDE.md`.

## What the queue does

Think of a queue at a counter. You do not push your change to the front by yourself; you join the line, and GitHub
serves one change (or a small group) at a time. For each place in the line, GitHub makes a temporary branch: the
current `main` plus your pull request (plus the pull requests ahead of you). It runs the full CI on that branch. If the
required checks pass, GitHub merges. If they fail, GitHub removes your pull request from the line and `main` stays as it
was.

The result: `main` is only ever changed by a commit that has been tested together with the current `main`. You do not
need to update your branch from `main` any more, and you do not need to wait for other people to finish merging first.

## Steps

1. Open the pull request as a draft: `gh pr create --draft`. Draft pull requests run the cheap checks. Push fixes freely.
2. When the change is complete, write the changelog fragment if users can see the change (`changelog/unreleased/`),
   then mark it ready: `gh pr ready <number>`. This runs quickstart on the pull request (when the change needs it).
   The full e2e does not run on the pull request once the queue is on; it runs in the queue (see
   [What runs where](#what-runs-where)). To try a risky change against the full e2e earlier, see
   [Run the e2e before the queue](#run-the-e2e-before-the-queue).
3. Run the Codex review and fix what it finds.
4. When every check of the pull request is green, join the queue. Name the commit you reviewed, so a late push cannot slip in:

   ```
   gh pr merge <number> --merge --auto --match-head-commit <the head commit you reviewed>
   ```

   The merge method is the one in the queue settings (a merge commit); `--merge` says the same. `--auto` means "merge when the queue says the checks passed".
5. Watch the pull request. GitHub builds the queue branch (`gh-readonly-queue/main/pr-<number>-...`) and runs the `ci`
   workflow on it. It looks the same as a pull request run, with the event `merge_group`. When the checks pass, GitHub
   merges and closes the pull request. Then remove your worktree.
6. If the queue run fails, GitHub takes your pull request out of the queue and posts why. Open the failed run, fix the
   cause on your branch, push, wait for the pull request checks, and join the queue again. Do not re-run a failed job
   without reading why it failed; a flaky test gets an issue.

Never use `--admin`, never push to `main`, and never create tags: those rules do not change.

## What replaces the old files

| Before | Now |
|---|---|
| `/tmp/ambit-merge-queue` (a file of pull request numbers; only the first line may merge) | The GitHub merge queue. The order is the order in which pull requests join. Do not write to the file any more. |
| `/tmp/ambit-merge.lock` (a lock held for the last step) | Not needed. GitHub merges one queue entry at a time. |
| `gh pr update-branch` and "wait for CI again when `main` moved" | Not needed. The queue tests your change on top of the current `main`. |
| "CI green on a head that contains the current `main`" | The queue's own run is that proof. |

The kind cluster lock (`/tmp/ambit-kind.lock`) is for local clusters and does not change.
Always pass `-k` to `lockf` (`lockf -k ...`): without it, `lockf` removes the lock file when its command ends, so a second job can start next to a running one; a kind cluster holds `/tmp/ambit-heavy.lock` from its creation to its deletion.

## What runs where

| Where | What runs | Time when runners are free (measured 2026-11-25) |
|---|---|---|
| Draft pull request | The quick checks: `changes`, `build`, `image`, `cli-unit` on three systems, the `cli-*` jobs the path filter asks for. No quickstart, no e2e. | about 10 minutes: the slowest job is `cli-snapshot` (9 minutes), then `build` (5) and `image` (4) |
| Pull request that is ready | The same, plus `quickstart` when the path filter asks for it. **No e2e** once the queue is on. | about 10 minutes, the same jobs plus `quickstart` (2 minutes) |
| Merge queue (event `merge_group`) | Everything the path filter asks for: the quick checks, `quickstart`, and the full e2e (`e2e (a)` to `e2e (capture)`, every part of the matrix in `.github/scripts/e2e-parts.sh`). | about 31 minutes for the full run (31 jobs) when no other queue run is active: median of the full runs since 2026-12-19 |
| A manual run of `ci.yml` (event `workflow_dispatch`) | Every job, for any branch, whatever files changed; with `-f parts=...` it limits the e2e matrix only. | about 31 minutes, as in the queue |
| A manual run of `e2e-parts.yml` | `changes`, `image` and the e2e parts you name, nothing else ([Run the e2e before the queue](#run-the-e2e-before-the-queue)). | about 3 minutes for `image`, then the longest part you name (17 to 32 minutes) |

The rule that keeps `main` safe: the one required check is `merge-gate`. On a queue branch it fails when e2e was skipped
although the path filter says the change needs it. On a pull request it accepts "e2e not run here" only when the
repository variable `MERGE_QUEUE` is `true`. So nothing reaches `main` without the full e2e passing on the queue's
combined commit (the current `main` plus the pull request).

The times are the running times of the jobs. The runner pool is shared, and a job can wait for a runner before it starts:
in the manual run of 2026-11-25 (all jobs, 16:25 to 17:25 UTC) the quick checks finished after 44 minutes and the e2e
parts after 60 minutes, because jobs waited more than 10 minutes each for a free runner. Before this change, 82 pull
request runs that ran e2e took a median of 25 minutes (a quarter of them 34 minutes or more).

The path filters keep their meaning: a change to documentation only needs no e2e, and then the queue skips it on purpose.

Pushes to a branch named `step-*` (the old way of testing a change) still run every job, e2e included: they are not
pull requests, so nothing there depends on the switch.

**The switch.** The repository variable `MERGE_QUEUE` is the only difference between "e2e on every pull request" (today)
and "e2e only in the queue". Only the owner sets it, together with turning the queue on (Settings, Secrets and
variables, Actions, Variables: name `MERGE_QUEUE`, value `true`). Without it, nothing changes for pull requests, so
this change can be merged before the queue is on. The repository rules must also make the merge queue mandatory for
`main`: if a pull request could be merged without the queue, it would have no e2e at all. Before setting the variable,
check these four things in the repository rules: (1) the merge queue is required for `main`; (2) `merge-gate` is a
required check; (3) nobody can bypass the rules, administrators included; (4) a trusted person reviews changes to
`.github/` (for example with a CODEOWNERS entry), because the queue runs the workflow and `merge-gate.sh` from the
candidate commit itself, so a change to them is judged by the version it brings.

## Site preview on a pull request

A pull request that changes `docs/`, `site/`, `README.md` or a workflow file always builds and checks the site
(`site` workflow), but it gets no Vercel preview by default: each preview is billed. To get one, add the label
`site-preview` to the pull request. Adding the label starts the build and the preview; every later push to the pull
request deploys the preview again while the label stays. The preview URL appears as a comment on the pull request.
Pull requests from forks never get a preview, because the deploy uses secrets. Adding any other label runs nothing.

## How long an e2e part takes

Each part runs on its own runner and its own kind cluster. Measured in the merge-queue runs of 2026-11-26 to 2026-11-29
(8 runs that passed; running time of the job, in minutes; the median, and in brackets the longest):

| Part | Steps | Before | After |
|---|---|---|---|
| a | 0 1 2 3 3b 3c args, Playwright | 11 (15) | 11 (15) |
| b | 8 fallback | 15 (16) | 15 (16) |
| c | 10 keys 9 compress sa | 16 (17) | 16 (17) |
| d | 12 ext savings guardrec evidence collectorcreds | 13 (15) | about 25 (not measured yet) |
| e | 4a 4b 4c 4d 5 6 7 guard fd platforms rotate | 17 (18) | 18 (19) |
| f | agents agentconn stderr | 17 (18) | 17 (18) |
| g | oauth | 32 (35) | removed |
| g1 | oauth1: checks 1 to 10, 12, 14, 17, 18 | | 12 |
| g2 | oauth2: check 15 (two waits of 5 minutes) | | 16 |
| g3 | oauth3: checks 16, 19, 20 | | 13 |
| refusal | refusal (the reasons of refused requests, #564) | | not measured in CI yet (the step alone: 1.5 to 3 minutes on a private kind cluster) |
| capture | capture (content capture on the real start route: windows of every scope kind, masking, boundaries, erasure, expiry, off) | | not measured in CI yet |

The OAuth step (`test/stepoauth.sh`) is one script that took 33 minutes. It runs as three parts now: `test/stepoauth1.sh`
to `stepoauth3.sh` set `OAUTH_PART` and run it. Every part runs check 0 (the install), the set-up that the later checks share
(`fd` in the script), and check 13 (the removal), so a part does not depend on another part. Without `OAUTH_PART`
(`make test`, the default of `STEPS`) the script runs every check, in the old order. No check was removed or shortened. Check 15 alone
is 12 minutes, because it waits twice for 5 minutes (the Gateway fetches the signing keys every 5 minutes); this is why g2
is the longest of the three. To move a check to another part, change `SECTIONS` in `test/stepoauth.sh`, and run the part (see
[Run the e2e before the queue](#run-the-e2e-before-the-queue)): `gh workflow run e2e-parts.yml --ref <branch> -f parts="g1 g2 g3"`.

**Where the setup time goes**, per part (median of the 8 runs): about 2.5 minutes of the 11 to 17. The kind cluster 54 s (the node
image pull is 6 s of it; the control plane takes 17 s to become ready), loading the images and `helm install` 70 s
(helm itself 12 s), Hydra, PostgreSQL and the other services of a step are part of the step and are counted in the tests.
The Docker Hub images are pulled in the background while the Ambit image loads, so they do not add to it. A prepared kind node image
or preloaded images would save about 6 s, not the 2 minutes the change asked for; so there is none. The time is in the tests.

## Run the e2e before the queue

Do not start a full e2e by hand before the queue. The queue runs the full e2e on every change anyway, so a hand-made full
run only repeats that work and uses Actions minutes and runners (one full run is about 50 minutes of Actions time).

When you need e2e evidence early (the gateway, the charts, the controller), run only the part your change touches.
The parts and their steps are listed in `.github/scripts/e2e-parts.sh`:

```
gh workflow run e2e-parts.yml --ref <your branch> -f parts=f
gh workflow run e2e-parts.yml --ref <your branch> -f parts="a e"
```

This starts `changes`, `image` and the named parts, and nothing else: the pull request's own CI already runs the other
jobs. `parts` is a space-separated list of part names (or `all`). An unknown name or an empty list stops the run at once.
The Playwright specs run as two shards in two parts: `ui` (shard 1/2) and `a` (shard 2/2, after the steps of part a); to
run all of them by hand, name both: `-f parts="a ui"`. A new run on the same branch cancels the older one.

Its checks are named `parts / <job>` (for example `parts / e2e (f)`), so none of them is a required check, and it has no
`merge-gate`. `hack/wait-pr.sh` and `hack/queue-pr.sh` leave this run out: they do not wait for it, and a failed part
does not stop them. **Look at its result yourself before you queue**: `gh run list --workflow e2e-parts.yml --branch <your branch>`.

`gh workflow run ci.yml --ref <your branch>` still runs every job (with `-f parts=...` it limits the e2e matrix only).
Use it when you need the other jobs too, for example when there is no pull request. No manual run is the required check
for merging; it is for you to learn early. A pull request and the merge queue always run every part.

## Wait with one script

Use `hack/wait-pr.sh` for every wait on a pull request. Do not write your own loop that checks `state != OPEN`: it
misses a pull request that leaves the queue or becomes unmergeable, and then it waits for ever.

With `--checks`, green needs `merge-gate` with the result success. While `merge-gate` is not there or not finished, the
script keeps waiting. A cancelled `cli-unit macos, first try` is accepted when the second try and `cli-unit (macos-latest)`
of the same run are green (no macOS runner was free for the first one).

```
hack/wait-pr.sh <number>                 # after `gh pr merge --auto`: wait for the merge
hack/wait-pr.sh <number> --checks        # wait only until the pull request's own checks are finished
hack/wait-pr.sh <number> --timeout 3h --interval 60
```

It ends with one line that says why, and an exit code: 0 merged (with `--checks`: all checks green), 2 closed without a
merge, 3 removed from the merge queue (no auto-merge request and no queue entry on two polls in a row; the reason from
the timeline is printed), 4 merge conflict, 5 a check failed (the check name and the run link are printed), 6 timeout,
1 wrong usage or `gh` keeps failing (an empty or failed queue answer is retried; it never counts as "removed"). Its test
is `hack/wait-pr_test.sh`.

### Queue a pull request with one script

`hack/queue-pr.sh` queues a pull request and waits for the merge. It is for the step after review, when the head commit is
accepted:

```
hack/queue-pr.sh <number> --head <the full commit that was accepted>
hack/queue-pr.sh <number> --head <sha> --timeout 3h --interval 60
```

It refuses (exit 2, nothing is queued) when the head of the pull request is not `--head`, when the pull request is not open
or is a draft, or when its own checks are not all green (it asks `hack/wait-pr.sh --checks`, and prints that line). Then it runs
`gh pr merge <number> --merge --auto --match-head-commit <sha>` and waits with `hack/wait-pr.sh`.

This check is an early refusal; the required checks and the merge queue still decide the merge. When the pull request
leaves the queue, it takes the job that failed first (the earlier end time, then the lower job id; every attempt of a rerun counts) in the queue
runs of this pull request since GitHub added it to the queue, and reads its log for the first error line (the first `##[error]` line; for a runner that was lost, the first
annotation of the job). It requeues **once**, and only when that line is one of these infrastructure lines (a line that
starts with `FAIL`, or says what a test expected or asserted, never counts), the log could be read, **and** the head is still `--head`:

| First error line contains | Cause |
|---|---|
| `lost communication with the server`, `received a shutdown signal` | the runner was lost (macOS) |
| `toomanyrequests`, `429 Too Many Requests` | Docker Hub rate limit |
| `curl: (56)` | the download was cut |
| `connection reset by peer` | the network |
| `etcdserver: request timed out` | the test cluster |

Any other first error line is printed and the script stops (exit 3): look at it yourself. A second failure stops, whatever it
is (exit 4). Exit codes: 0 merged, 1 wrong usage or `gh` failed, 2 refused, 3 left the queue and was not requeued, 4 left
the queue again after the requeue, 5 the wait ended for another reason (closed, conflict, timeout). The test is
`hack/queue-pr_test.sh` (fake `gh`; it runs in the `changes-test` job and in `make ci-scripts-test`).

## Which checks must pass

One name is the proof that the whole CI passed: **`merge-gate`** (the last job of `ci.yml`). It waits for every other job
and fails when a job failed, was cancelled, or was skipped although `.github/scripts/changes.sh` says the change needs
it. A job skipped on purpose (for example e2e for a change to documentation only) counts as passed. This is the old
rule, "skipped never counts unless the path filter skips it on purpose", written as code and tested in
`.github/scripts/merge-gate_test.sh`.

Why not require `e2e (a)` to `e2e (g)` by name: when e2e is skipped on purpose, GitHub reports one check named
`e2e (${{ matrix.part.name }})`, and the five part names never arrive. A required check that never arrives blocks the
queue for ever. `merge-gate` always arrives.

How the same jobs run for a queue branch: `ci.yml` also listens for `merge_group`. The job `changes` compares the
queue branch with the point where it left the branch it merges into (`.github/scripts/changed-files.sh`), so the path
filters work the same as for a pull request. It does not use the `base_sha` of the event: with several entries in the
queue it can be the commit of the entry ahead, and then a documentation-only entry behind a Go entry would skip the jobs
the Go change needs. A moved file counts with both paths. When the comparison fails, every job runs.
`.github/scripts/changed-files_test.sh` checks this on real commits: a pull request and a merge group for the same
change run the same jobs, also when `main` moved in between, and for a second entry in the queue.
The gate also reads every leg of `cli-unit` and `e2e` from the list of jobs of the run, because GitHub has reported a
matrix as passed when one leg was cancelled before it got a runner.

**Local checks before you push.** Run `make precheck`. It reads the files you changed (`git diff origin/main...HEAD`, your
uncommitted changes and your new files), runs only the checks those paths need, one after the other, and ends with one
summary block. A change to one Go package takes a few minutes; the checks below run only when their paths change:

| Changed path | Check |
|---|---|
| a `*.go` file (`go.mod`, `go.sum`: every package) | `go vet` and `go test -count=1` of its package, with the API server binaries of the integration tests (a failed setup fails the check, because those tests would skip); `go vet` of the packages that import it; the tests of a new `_test.go` file again with `-count=5`, by name; the front end build first when the console package needs `web/dist` |
| a file with a build tag (`dev`, `tokencheck`, `interop`) | compiled with its tag; tested with it for `dev` and `tokencheck`, as CI does |
| a Go program with `//go:build ignore` | `go vet` of the file |
| a data file in or under a Go package (`testdata/`, embedded files in `internal/`, `cmd/`, `api/`, `deploy/`, `kind/`) | the tests of that package; also `charts/` and `internal/cli/checks`, `docs/presets.md` and `internal/presets`, `ci.yml` and `cmd/presetcheck`, and the others `changes.sh` names |
| `internal/console` | the ClickHouse tests of the build job, SKIP unless `AMBIT_TEST_CLICKHOUSE_ADDR` points to a ClickHouse (the ordinary `go test` run ignores that variable; the three databases are created by the check) |
| `.github/scripts/`, `test/`, `security/`, `charts/` | `make ci-scripts-test`, and `python3 -I hack/attack-report.py --validate-registry` |
| a `.py` file with a `_test.py` next to it | that test; the attack tests for `test/attack/` |
| a `.sh` file | `bash -n`; a script that starts with `#!` must be executable in git and on disk; no new line that ends a pipeline in `grep -q`, `grep -m` or `head` in a script that turns pipefail on (it fails at random there; `.github/scripts/workflow-pipes.py --scripts`; write `precheck-ok` on a line that is a false alarm) |
| `.github/workflows/*.yml` | no new `run:` step that pipes into `tee`, `grep` or `head` without `shell: bash` or `set -o pipefail` before the pipe (a step without `shell:` runs `bash -e` without pipefail, so a failing first command is hidden; `.github/scripts/workflow-pipes.py`); no npm token; `actionlint` (SKIP when it is not installed) |
| `security/*.json` | valid JSON; `release-exceptions.json` passes the release gate's validator (dates `YYYY-MM-DD`) |
| `charts/` | `helm lint`, a render that gives the same text twice, `test/chart.sh`, `python3 hack/versions_test.py`; the alert rules and the two collector tests when their inputs change (`values*.yaml`, the alert and collector files; they need Docker, and are a SKIP when it is not running; the collector session test also runs with `OTELCOL` set) |
| `internal/presets/` | `presetcheck lockcheck` against `origin/main` |
| `api/`, `hack/keep_crds.py`, a new `CONTROLLER_GEN_VERSION` | `make generate` changes nothing, then `.github/scripts/crd-versions.sh` |
| `web/` | front end build and `node --test` with the `*.test.mjs` files found under `web/scripts` (named one by one: Node 25 does not take a folder; `npm ci` first when the lock file changed). The build changes the tracked file `web/tsconfig.tsbuildinfo`; precheck puts it back at the end unless it had changes of its own |
| `hack/NAME.sh` or `hack/NAME_test.sh` | `hack/NAME_test.sh` |

It cannot run an e2e part. It prints the parts your change touches (from the step scripts in `.github/scripts/e2e-parts.sh`:
a changed step script or a helper file that a step script names maps to its parts, `web/` to the part with Playwright) and
the command that runs them on GitHub after you push the branch (see [Run the e2e before the queue](#run-the-e2e-before-the-queue)).
A changed file that no step script names (Go code, charts) can affect any part: the summary says so and lists the parts, and
you choose. The summary looks like this:

```
==== precheck summary ====
PASS    0.1 min  script-syntax
PASS    0.0 min  pipe-patterns
PASS    1.4 min  go-vet
FAIL    2.9 min  go-test
total 4.4 min, 1 FAILED
e2e parts this change touches: g1 g2 g3
  push the branch, then run them on GitHub:
  gh workflow run e2e-parts.yml --ref <branch> -f parts="g1 g2 g3"
```

It runs every check even after one failed, and exits with 1 when a check failed (a SKIP is not a pass). The last 40 lines of a
failed check are printed when it fails, and the file with its whole output is named. `make precheck PRECHECK_ARGS=--plan` lists the checks and runs nothing;
`PRECHECK_ARGS="--base origin/release"` compares with another base. When several people share one computer, run it under
the lock you use for other heavy steps (`lockf -k /tmp/ambit-heavy.lock make precheck`). Its test is `hack/precheck_test.sh`
(part of `make ci-scripts-test`).

Without `make precheck`: run `make test-go` for Go changes, `make lint` for the chart, and `make ci-scripts-test` for changes
under `.github/scripts/`, `test/` or `charts/`. `make ci-scripts-test` runs every `.github/scripts/*_test.sh`, the light
`test/*_test.sh` script tests that need no cluster, and `hack/precheck_test.sh`.

The check "preset versions bumped" runs on the pull request (against `origin/<base branch>`) and in the queue. In the
queue its base is `github.event.merge_group.base_sha`, the commit the entry is built on: `main` for the first entry,
the entry ahead for later ones. So two entries that change the same preset in the same way fail on the second one.
`.github/scripts/preset-base.sh` chooses the base; `cmd/presetcheck/ciwiring_test.go` checks it and the step in `ci.yml`.

## Count the failures per step

Every failure of an e2e step script prints one line that a program can read, next to the human line `FAIL ...`:

```
E2E-FAIL step=oauth check=16
```

`step` is the step script (`test/step<step>.sh`; the three parts of the OAuth step all say `oauth`). `check` is the first
word of the message of `fail` in `test/lib.sh`, so a message must start with the number or the name of the check. The
OAuth Python tests add a line for each check that failed (`check=rotate:J2`: the script, then the check). A command that
stopped a step script without `fail` (for example a `kubectl` call under `set -e`) is `check=stopped`; the command and
its error are in the lines above it. The same line is printed on standard error, so it can appear twice in a log.

To see which steps fail most, run this script (it needs `gh`, logged in, and `jq`). It reads the last N runs of
`ci.yml` in the merge queue and on `main` (the default is 30; GitHub keeps the logs for 90 days):

```
.github/scripts/e2e-failures.sh 30
```

It prints three tables: failures by step and check (a failed e2e job counts once, by its first `E2E-FAIL` line; a job from
before the line existed is counted by its first `FAIL` line and shown as `(part <name>)`; `merge-gate` is left out because it
fails whenever another job failed), the running time of each e2e part, and the minutes from joining the queue to the merge.

To count failures per job and step over time, run `hack/ci-failures.sh --days 7`. It reads the merge-queue runs of `ci`
from the last 7 days and prints how often each job and step failed, which jobs were cancelled (and whether they ever got
a runner), and how often a step failed and passed on its retry. Its test is `hack/ci-failures_test.sh`.

**One retry, recorded.** In the merge queue a failed e2e step script and a failed `docker build` of the `image` job run once
more (`.github/scripts/retry-once.sh`), in the same job and on the same cluster: a step script that does not restore its state
when it fails can fail again for that reason, and then it fails the job as before (fix its exit trap). Step `oauth1` of e2e
part `g1` is not retried: on the same cluster a second run timed out in the Helm upgrade in every failed run (6 of 6, 2026-12-16
to 18) and hid the first error, so that step runs once and its first error is the job's result. The macOS unit tests are
not run again after a test failure; only when the job never got a runner (GitHub ends it as cancelled after about 15 minutes)
does `cli-unit (macos-latest)` try once more, on `macos-15-intel`, so an arm64 problem cannot pass on Intel. A step that
passes on its retry still passes the job, but it is flaky, not green: the job gets a step named "Flaky retry ..." and an
annotation, and the job summary names each step, its failing check and its first error. A step that fails twice fails the job.
There is never a third run. Playwright keeps its own retry of one run for each test. Read the "Flaky retries" table of
`hack/ci-failures.sh` the same way as the failures: a step that is flaky twice gets an issue and a fix.

**The rule: a step that fails twice gets an issue and a fix. It is not re-run blindly.** Run the script, find the step and
check, and open a GitHub issue with the step, the check and the two run links. Then fix the cause, or fix the test if the
test is wrong. Re-running a failed job without a reason hides the problem and spends minutes: one e2e part is 15 minutes
and one full e2e run is about 50 minutes of Actions time.

## Settings for the queue

Only the owner changes the repository rules. The recommended values:

| Setting | Value | Why |
|---|---|---|
| Required status check | `merge-gate` (only this one) | It covers every job, quickstart and e2e included, and every leg of the matrix jobs (`cli-unit`, `e2e`). The gate reads the parts from `.github/scripts/e2e-parts.sh`, so a new part is required at once. Do not require `e2e (a)` to `e2e (g)` by name. |
| Branch rule "Require branches to be up to date before merging" | Off | The queue builds on the current `main` itself. With the rule on, every merge of another pull request would mark the others out of date. |
| Merge method | Merge commit | The merge rule for this repository. |
| Maximum pull requests to build | 2 | Up to two queue branches are tested at the same time; each one includes the ones ahead of it. |
| Maximum pull requests to merge | 5 | Up to five pull requests can be merged by one run. One e2e run takes about 50 minutes of Actions time, so grouping saves minutes. |
| Minimum pull requests to merge | 1 | A single pull request does not wait for others. (The setting "wait time to meet the minimum" then does nothing.) |
| Status check timeout | 240 minutes | The e2e parts take 15 to 20 minutes when a runner is free. The runner pool is shared, and jobs have waited more than an hour for a runner. |
| Required checks of a group | Every entry must pass (the default) | The combined commit of every entry is tested; a group that fails is split and its pull requests are tested again without the failing one. |

If the owner prefers to keep the six checks that are required today (`build`, `cli-unit (ubuntu-latest)`,
`cli-unit (macos-latest)`, `cli-unit (windows-latest)`, `cli-local`, `cli-partial`) next to `merge-gate`, that works too:
`merge-gate` already contains them.

The required checks apply to the pull request too. Since e2e runs only in the queue, a pull request needs `merge-gate`
green with "e2e not run here"; the queue then runs e2e once, on the combined commit.
