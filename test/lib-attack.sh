# shellcheck shell=bash
# Attack-test case IDs shared by test/lib.sh and the standalone cluster scripts (test/workload-accounts.sh,
# test/sa-token-secrets.sh). Source from the repository root: the record's `where` file is relative to $PWD.
# at_case ID [ID...] tags the next pass or fail. That line then ends with "[ID ...]" and, when AMBIT_ATTACK_DIR is set,
# one JSON-Lines record per ID is appended to $AMBIT_ATTACK_DIR/<AMBIT_ATTACK_JOB or local>.jsonl:
#   {"id":"AT-...","where":"test/step9.sh#3","result":"pass","job":"e2e-c"}
# at_case_where CHECK ID [ID...] does the same with an explicit check name (for a check line whose first word is not
# the check number of the registry, such as test/workload-accounts.sh#7a-7f).
# Without AMBIT_ATTACK_DIR nothing is written. The case IDs do not change the exit status or the E2E-FAIL line.
AT_IDS=(); AT_CHECK=; AT_FILE=
at_case() { AT_IDS=("$@"); AT_CHECK=; AT_FILE=$(_at_file_of "${BASH_SOURCE[1]:-$0}"); }
at_case_where() { AT_CHECK=$1; shift; AT_IDS=("$@"); AT_FILE=$(_at_file_of "${BASH_SOURCE[1]:-$0}"); }
_at_ids_suffix() { [[ ${#AT_IDS[@]} -gt 0 ]] && printf ' [%s]' "${AT_IDS[*]}"; }
_at_check_of() { local c=${1%%[ :]*}; c=${c//[^A-Za-z0-9._\/-]/_}; echo "${c:-unknown}"; }
_at_file_of() {
  local f=$1
  case "$f" in "$PWD"/*) f=${f#"$PWD"/} ;; ./*) f=${f#./} ;; esac
  echo "$f"
}
_at_job() { # the job name is one file name component of a JSONL file
  local j=${AMBIT_ATTACK_JOB:-local}
  [[ "$j" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || { echo "at_case: invalid AMBIT_ATTACK_JOB '$j' (want a file name component: letters, digits, . _ -)" >&2; return 1; }
  printf %s "$j"
}
_at_record() { # result message caller-file: one record per pending ID, then clear the pending IDs
  [[ ${#AT_IDS[@]} -gt 0 ]] || { AT_CHECK=; AT_FILE=; return 0; }
  if [[ -n "${AMBIT_ATTACK_DIR:-}" ]]; then
    local job where id check
    job=$(_at_job) || { AT_IDS=(); AT_CHECK=; AT_FILE=; return 1; }
    check=${AT_CHECK:-$(_at_check_of "$2")}
    local file=${AT_FILE:-$(_at_file_of "$3")}
    where="$file#$check"
    mkdir -p "$AMBIT_ATTACK_DIR"
    for id in "${AT_IDS[@]}"; do
      jq -cn --arg id "$id" --arg where "$where" --arg result "$1" --arg job "$job" '{id:$id,where:$where,result:$result,job:$job}' >> "$AMBIT_ATTACK_DIR/$job.jsonl" || { AT_IDS=(); AT_CHECK=; AT_FILE=; return 1; }
    done
  fi
  AT_IDS=(); AT_CHECK=; AT_FILE=
}
