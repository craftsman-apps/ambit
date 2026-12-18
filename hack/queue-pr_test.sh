#!/usr/bin/env bash
# Tests for queue-pr.sh with a fake `gh` and a fake wait script (no network). Each case sets the state in files of a temp directory:
#   head      the head of the pull request now         checks   what `wait-pr.sh --checks` answers (green|failed|pending)
#   waits     the exit codes of the waits for the merge, one per line (3 = left the queue, 0 = merged)
#   log       the log of the failed job                 annot    the annotation of the failed job (for a lost runner)
set -uo pipefail
cd "$(dirname "$0")"
SELF=$PWD
fails=0
ok()  { echo "ok   $1"; }
bad() { echo "FAIL $1"; fails=$((fails + 1)); }
T=$(mktemp -d) || exit 1; trap 'rm -rf "$T"' EXIT
mkdir "$T/bin"
OLD=1111111111111111111111111111111111111111
NEW=2222222222222222222222222222222222222222

cat >"$T/bin/gh" <<'GH'
#!/usr/bin/env bash
# the fake: prints what the real gh would, from the files in $T
jobof() { # the job id in a path like .../jobs/1/logs or check-runs/1/annotations
  sed -n 's|.*/jobs/\([0-9]*\)/logs.*|\1|p; s|.*/check-runs/\([0-9]*\)/annotations.*|\1|p' <<<"$1"
}
case "$1 $2" in
  "pr view") echo "$(cat "$T/state" 2>/dev/null || echo OPEN) $(cat "$T/draft" 2>/dev/null || echo false) main $(cat "$T/head")" ;;
  "pr merge") echo "$*" >>"$T/merges"; echo "! The merge strategy for main is set by the merge queue" ;;
  "api --paginate") # the timeline: the pull request was added to the queue at 10:30 (an earlier entry at 09:00)
    echo '[{"event":"added_to_merge_queue","created_at":"2026-12-18T09:00:00Z"},{"event":"removed_from_merge_queue","created_at":"2026-12-18T10:10:00Z"},{"event":"added_to_merge_queue","created_at":"2026-12-18T10:30:00Z"}]' ;;
  "run list") # run 50 is the queue run of an earlier entry of this pull request, 77 (and 88, when $T/second exists) of this entry, 99 of pull request 6
    runs='{"databaseId":50,"headBranch":"gh-readonly-queue/main/pr-5-aaa","createdAt":"2026-12-18T10:00:00Z"},{"databaseId":77,"headBranch":"gh-readonly-queue/main/pr-5-bbb","createdAt":"2026-12-18T11:00:00Z"},{"databaseId":99,"headBranch":"gh-readonly-queue/main/pr-6-ccc","createdAt":"2026-12-18T12:00:00Z"}'
    [ -e "$T/second" ] && runs="$runs,"'{"databaseId":88,"headBranch":"gh-readonly-queue/main/pr-5-ddd","createdAt":"2026-12-18T11:01:00Z"}'
    echo "[$runs]" ;;
  "run view")
    case $3 in
      50) echo '{"jobs":[{"name":"old failure","databaseId":5,"conclusion":"failure","completedAt":"2026-12-18T10:05:00Z"}]}' ;;
      77) echo '{"jobs":[{"name":"e2e (a)","databaseId":3,"conclusion":"cancelled","completedAt":"2026-12-18T11:05:00Z"},
                   {"name":"'"$(cat "$T/jobname" 2>/dev/null || echo 'cli-unit (macos-latest)')"'","databaseId":1,"conclusion":"failure","completedAt":"2026-12-18T11:02:00Z"},
                   {"name":"build","databaseId":2,"conclusion":"failure","completedAt":"2026-12-18T11:04:00Z"},
                   {"name":"image","databaseId":4,"conclusion":"success","completedAt":"2026-12-18T11:01:00Z"}]}' ;;
      88) echo '{"jobs":[{"name":"e2e (g1)","databaseId":6,"conclusion":"failure","completedAt":"2026-12-18T11:00:30Z"}]}' ;;
      99) echo '{"jobs":[{"name":"other pull request","databaseId":7,"conclusion":"failure","completedAt":"2026-12-18T10:50:00Z"}]}' ;;
      *) exit 1 ;;
    esac ;;
  "api --allow-escape-sequences") id=$(jobof "$3"); [ -r "$T/log.$id" ] || exit 1; cat "$T/log.$id"; [ ! -e "$T/once" ] || rm -f "$T/log.$id" ;; # once: the log is gone after the first read
  api*) # the annotations of a job, through the --jq filter the script gives
    id=$(jobof "$2"); [ -r "$T/annot.$id" ] || { echo ""; exit 0; }
    filter=; prev=; for a in "$@"; do [ "$prev" = --jq ] && filter=$a; prev=$a; done
    jq -r "$filter" "$T/annot.$id" ;;
esac
exit 0
GH
cat >"$T/bin/wait" <<'WAIT'
#!/usr/bin/env bash
# the fake hack/wait-pr.sh
if [[ " $* " == *" --checks "* ]]; then
  case $(cat "$T/checks") in
    green) echo "CHECKS GREEN #5 (20 checks)"; exit 0 ;;
    failed) echo "CHECK FAILED #5: build (ci) https://github.com/o/r/actions/runs/1"; exit 5 ;;
    *) echo "TIMEOUT #5 after 1"; exit 6 ;;
  esac
fi
n=$(( $(cat "$T/wcount" 2>/dev/null || echo 0) + 1 )); echo $n >"$T/wcount"
rc=$(sed -n "${n}p" "$T/waits")
case $rc in
  0) echo "MERGED #5" ;; 3) echo "REMOVED FROM QUEUE #5: no auto-merge request and not in the queue (removed_from_merge_queue)" ;; *) echo "OTHER #5" ;;
esac
exit "${rc:-6}"
WAIT
chmod +x "$T/bin/gh" "$T/bin/wait"
export T QUEUE_PR_WAIT="$T/bin/wait"
export PATH="$T/bin:$PATH"

GATE="2026-12-18T11:02:00.1234567Z"

# run NAME EXPECTED-EXIT [args...]: the case files are set by the caller; prints the output into $T/out
run() {
  local name=$1 want=$2; shift 2
  : >"$T/merges"; rm -f "$T/wcount"
  "$SELF/queue-pr.sh" 5 "$@" >"$T/out" 2>&1; local rc=$?
  if [ "$rc" = "$want" ]; then ok "$name: exit $rc"; else bad "$name: exit $rc, wanted $want: $(tr '\n' '|' <"$T/out")"; fi
}
merges() { grep -c . "$T/merges"; }
says() { # says NAME TEXT: the output has TEXT
  grep -qF -- "$2" "$T/out" && ok "$1" || bad "$1: no '$2' in: $(tr '\n' '|' <"$T/out")"
}
# set_case HEAD CHECKS WAITS LOG1: the first failed job (id 1) has the log LOG1; every other file of a case is removed
set_case() {
  rm -f "$T"/log.* "$T"/annot.* "$T/second" "$T/once" "$T/state" "$T/draft" "$T/jobname"
  echo "$1" >"$T/head"; echo "$2" >"$T/checks"; printf '%s\n' ${3:-0} >"$T/waits"
  [ -z "${4:-}" ] || printf '%s\n' "$4" >"$T/log.1"
  printf '%s\n' "$GATE ##[error]curl: (56) an older queue run of this pull request" >"$T/log.5"   # run 50 is older than the queue entry
  printf '%s\n' "$GATE ##[error]curl: (56) another pull request" >"$T/log.7"
}

# ---- refusals: nothing is queued
set_case $NEW green 0
run "head is not the accepted one" 2 --head $OLD; says "head refusal says both commits" "not the accepted $OLD"; [ "$(merges)" = 0 ] && ok "head refusal: nothing queued" || bad "head refusal: queued"
set_case $OLD failed 0
run "a check failed" 2 --head $OLD; says "failed checks are named" "CHECK FAILED #5: build"; [ "$(merges)" = 0 ] && ok "failed check: nothing queued" || bad "failed check: queued"
set_case $OLD pending 0
run "checks still running" 2 --head $OLD; says "pending checks are said" "the checks are not green: TIMEOUT"; [ "$(merges)" = 0 ] && ok "pending checks: nothing queued" || bad "pending checks: queued"
run "no --head" 1; run "a short --head" 1 --head abc123; run "a bad number" 1 --head $OLD x

# ---- a merge on the first try
set_case $OLD green 0
run "merged at once" 0 --head $OLD; [ "$(merges)" = 1 ] && ok "merged at once: queued once" || bad "merged at once: $(merges) merges"
grep -qF -- "--match-head-commit $OLD" "$T/merges" && ok "the merge is pinned to the accepted head" || bad "no --match-head-commit: $(cat "$T/merges")"

# ---- each known infrastructure line: one requeue, then the merge
infra() { # infra NAME LOG-LINE [ANNOTATION-JSON]
  set_case $OLD green "3
0" "$GATE ##[group]Run x
$GATE ##[error]$2"
  [ -z "${3:-}" ] || echo "$3" >"$T/annot.1"
  run "infra: $1" 0 --head $OLD
  [ "$(merges)" = 2 ] && ok "infra: $1: queued twice" || bad "infra: $1: $(merges) merges"
}
infra "Docker 429" "toomanyrequests: You have reached your unauthenticated pull rate limit"
infra "Docker 429 text" "Error response from daemon: 429 Too Many Requests"
infra "curl 56" "curl: (56) OpenSSL SSL_read: Connection reset by peer"
infra "connection reset" "read tcp 10.0.0.1:443: connection reset by peer"
infra "etcdserver" "Error from server: etcdserver: request timed out"
infra "macOS runner lost (the annotation, no log line)" "" '[{"annotation_level":"failure","message":"The hosted runner: GitHub Actions 5 lost communication with the server."}]'
# the log of the lost runner has no error line at all
set_case $OLD green "3
0" "$GATE ##[group]Run x"
echo '[{"annotation_level":"failure","message":"The runner has received a shutdown signal."},{"annotation_level":"notice","message":"x"}]' >"$T/annot.1"
run "runner shutdown signal in the annotation" 0 --head $OLD; [ "$(merges)" = 2 ] && ok "shutdown signal: queued twice" || bad "shutdown signal: $(merges) merges"

# ---- the first error is the one that counts, not a later infrastructure word
set_case $OLD green "3
0" "$GATE ##[error]FAIL e2e 12: the console answered 500
$GATE ##[error]curl: (56) Recv failure"
run "another failure first" 3 --head $OLD; [ "$(merges)" = 1 ] && ok "another failure: not requeued" || bad "another failure: requeued"
says "the first error line is printed" "FIRST ERROR #5: cli-unit (macos-latest): FAIL e2e 12: the console answered 500"
says "it says why it stopped" "not a known infrastructure line"

# ---- no error line anywhere
set_case $OLD green 3 "$GATE ##[group]Run x"
run "no error line found" 3 --head $OLD; says "no line: said" "no error line found"; [ "$(merges)" = 1 ] && ok "no line: not requeued" || bad "no line: requeued"

# ---- the head changed after the failure
set_case $OLD green 3 "$GATE ##[error]curl: (56) Recv failure"
cp "$T/bin/gh" "$T/bin/gh.real"
# the head moves when the log is read (the failure happened, then somebody pushed)
sed -i.bak 's|"api --allow-escape-sequences") id=|"api --allow-escape-sequences") echo '"$NEW"' >"$T/head"; id=|' "$T/bin/gh"
run "the head changed after the failure" 3 --head $OLD; says "changed head: said" "the head changed to $NEW"; [ "$(merges)" = 1 ] && ok "changed head: not requeued" || bad "changed head: requeued"
cp "$T/bin/gh.real" "$T/bin/gh"; chmod +x "$T/bin/gh"

# ---- the second failure stops, also an infrastructure line
set_case $OLD green "3
3
0" "$GATE ##[error]connection reset by peer"
run "infrastructure line twice" 4 --head $OLD; [ "$(merges)" = 2 ] && ok "twice: queued twice, not three times" || bad "twice: $(merges) merges"
says "twice: says why" "it left the queue again after the requeue"

# ---- the wait ends for another reason
set_case $OLD green 2 ""
run "closed without a merge" 5 --head $OLD; [ "$(merges)" = 1 ] && ok "closed: queued once" || bad "closed: $(merges) merges"

# ---- more ways a real failure must not be requeued
set_case $OLD green "3
0" "$GATE ##[error]FAIL: expected connection reset by peer but received HTTP 200"
run "a test line that names an infrastructure word" 3 --head $OLD; [ "$(merges)" = 1 ] && ok "test line: not requeued" || bad "test line: requeued"
set_case $OLD green "3
0" "$GATE ##[error]Unit tests completed with exit code 56"
run "exit code 56 of a test" 3 --head $OLD; [ "$(merges)" = 1 ] && ok "exit code 56: not requeued" || bad "exit code 56: requeued"
set_case $OLD green "3
0" "$GATE ##[error]FAIL e2e: toomanyrequests"
run "a FAIL line" 3 --head $OLD; [ "$(merges)" = 1 ] && ok "FAIL line: not requeued" || bad "FAIL line: requeued"
set_case $OLD green "3
0" "$GATE ##[error]assertion failed: 3 != 4"
echo "connection reset by peer" >"$T/jobname"
run "an infrastructure phrase only in the job name" 3 --head $OLD; [ "$(merges)" = 1 ] && ok "job name: not requeued" || bad "job name: requeued"

# ---- the job that failed first counts, over all queue runs since the entry (not the newest run, not an older entry, not another pull request)
set_case $OLD green "3
0" "$GATE ##[error]toomanyrequests: rate limit"
touch "$T/second"; printf '%s\n' "$GATE ##[error]FAIL e2e g1: the console answered 500" >"$T/log.6"
run "a real failure in an earlier job of another workflow run" 3 --head $OLD; [ "$(merges)" = 1 ] && ok "earlier real failure: not requeued" || bad "earlier real failure: requeued"
says "the first failed job is named" "FIRST ERROR #5: e2e (g1): FAIL e2e g1: the console answered 500"
set_case $OLD green "3
0" "$GATE ##[error]FAIL e2e: the console answered 500"
run "an older infrastructure failure of an earlier entry" 3 --head $OLD; [ "$(merges)" = 1 ] && ok "earlier entry's infrastructure failure: ignored" || bad "earlier entry: requeued"
says "the earlier entry did not hide the real error" "FIRST ERROR #5: cli-unit (macos-latest): FAIL e2e: the console answered 500"

# ---- a log that cannot be read stops (no guess from the annotation); colours; a draft
set_case $OLD green 3 ""
echo '[{"annotation_level":"failure","message":"connection reset by peer"}]' >"$T/annot.1"
run "the log cannot be read" 3 --head $OLD; says "unreadable log: said" "no error line found"; [ "$(merges)" = 1 ] && ok "unreadable log: not requeued" || bad "unreadable log: requeued"
set_case $OLD green "3
0" "$(printf '\033')[36;1m##[group]Run x$(printf '\033')[0m
$GATE ##[error]read tcp 10.1.1.1:443: connection reset by peer"
run "colour codes before the error line" 0 --head $OLD; [ "$(merges)" = 2 ] && ok "colours: requeued once" || bad "colours: $(merges) merges"
set_case $OLD green 0
echo true >"$T/draft"
run "a draft pull request" 2 --head $OLD; says "draft: said" "is a draft"; [ "$(merges)" = 0 ] && ok "draft: nothing queued" || bad "draft: queued"
set_case $OLD green 0
echo CLOSED >"$T/state"
run "a closed pull request" 2 --head $OLD; says "closed: said" "is CLOSED, not open"
set_case $OLD green "3
3" "$GATE ##[error]read tcp: connection reset by peer"
touch "$T/once"
run "the second failure has no log" 4 --head $OLD; [ "$(merges)" = 2 ] && ok "no log the second time: stopped after two" || bad "no log the second time: $(merges) merges"

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
