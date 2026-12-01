#!/usr/bin/env bash
# Post-deploy smoke check for Floorproof.
#
#   bash scripts/smoke.sh https://floorproof.fly.dev
#
# Walks the demo review end to end against a running deployment: the health
# check, the UI, a new demo review with exactly three findings (RACK-02
# missing, TABLE-02 added, PED-01 moved 1.20 m), accepting the pedestal so two
# findings stay open, and the punch list export, which must list the same two.
# Each run creates one demo review and prints its private id.
#
# Needs only bash (3.2 or later) and curl. Requests retry on connection errors
# and 5xx answers, so a machine waking from auto-stop has time to start.
#
# If SMOKE_REVIEW_FILE is set, the review id is also written to that file (CI
# uses it to check the decision again after restarting the container).
set -euo pipefail

base="${1:-}"
if [[ -z "$base" ]]; then
  echo "usage: $0 <base-url>   (for example https://floorproof.fly.dev)" >&2
  exit 2
fi
base="${base%/}"

nl=$'\n'
cr=$'\r'
# JSON may or may not have whitespace around colons; the patterns allow both.
s='[[:space:]]*'

fail() {
  echo "smoke: FAIL $*" >&2
  exit 1
}

# request METHOD PATH WANT_STATUS [JSON_BODY]
# Sends one request and fails unless the answer has status WANT_STATUS.
# Sets $body (response body), $status and $ctype (response content type).
request() {
  local method="$1" path="$2" want="$3" data="${4:-}"
  local args=(--silent --show-error --max-time 20
    --retry 8 --retry-delay 3 --retry-connrefused
    --request "$method" --write-out "${nl}%{http_code} %{content_type}")
  if [[ -n "$data" ]]; then
    args+=(--header 'Content-Type: application/json' --data-binary "$data")
  fi
  local response meta
  response=$(curl "${args[@]}" "$base$path") || fail "$method $path: request failed"
  # The last line is the write-out; everything before it is the body.
  meta=${response##*"$nl"}
  body=${response%"$nl"*}
  status=${meta%% *}
  ctype=${meta#* }
  if [[ "$status" != "$want" ]]; then
    fail "$method $path: expected HTTP $want, got $status: ${body:0:600}"
  fi
}

# expect REGEX WHAT: the last response body must match the extended regex.
expect() {
  if ! [[ $body =~ $1 ]]; then
    fail "$2: expected /$1/ in: ${body:0:600}"
  fi
}

# all_matches REGEX: prints capture group 1 of every match in the last response
# body, in order, separated by single spaces.
all_matches() {
  local re="$1" rest="$body" out=""
  while [[ $rest =~ $re ]]; do
    out+="${out:+ }${BASH_REMATCH[1]}"
    rest=${rest#*"${BASH_REMATCH[0]}"}
  done
  printf '%s' "$out"
}

# The first request may reach a server that is still starting: a stopped Fly
# machine boots on demand, and a container that has just started can reset
# connections until the server listens. Keep trying for up to 90 seconds.
deadline=$((SECONDS + 90))
until curl --silent --fail --max-time 10 --output /dev/null "$base/healthz"; do
  ((SECONDS < deadline)) || fail "GET /healthz: no healthy answer within 90 s"
  sleep 2
done

request GET /healthz 200
expect "\"status\"$s:$s\"ok\"" "GET /healthz"
echo "smoke: healthz ok"

request GET / 200
[[ $ctype == text/html* ]] || fail "GET /: expected the UI (text/html), got '$ctype'"

request POST /api/reviews/demo 201 '{}'
id_re="\"id\"$s:$s\"([0-9a-f]{32})\""
[[ $body =~ $id_re ]] || fail "POST /api/reviews/demo: no 32-hex review id in: ${body:0:600}"
id=${BASH_REMATCH[1]}
expect "\"url\"$s:$s\"/r/$id\"" "POST /api/reviews/demo"
echo "smoke: created demo review $id ($base/r/$id)"
if [[ -n "${SMOKE_REVIEW_FILE:-}" ]]; then
  printf '%s\n' "$id" >"$SMOKE_REVIEW_FILE"
fi

request GET "/r/$id" 200
[[ $ctype == text/html* ]] || fail "GET /r/$id: expected the UI (text/html), got '$ctype'"

# The comparator sorts findings by kind (missing, added, moved), then fixture id.
request GET "/api/reviews/$id" 200
expect "\"ok\"$s:${s}true" "comparison report"
expect "Synthetic survey" "observed demo label"
findings=$(all_matches "\"id\"$s:$s\"((missing|added|moved):[^\"]*)\"")
[[ $findings == "missing:RACK-02 added:TABLE-02 moved:PED-01" ]] ||
  fail "expected exactly missing:RACK-02 added:TABLE-02 moved:PED-01, got: ${findings:-none}"
expect "\"displacement_m\"$s:${s}1[.]2([^0-9]|\$)" "PED-01 displacement"
expect "\"open_count\"$s:${s}3([^0-9]|\$)" "open count of a new review"
echo "smoke: 3 findings: $findings (PED-01 moved 1.20 m)"

request PUT "/api/reviews/$id/decisions/moved:PED-01" 200 \
  '{"status":"accepted","note":"Accepted by the post-deploy smoke check"}'
expect "\"finding_id\"$s:$s\"moved:PED-01\"" "accepting PED-01"
expect "\"status\"$s:$s\"accepted\"" "accepting PED-01"

request GET "/api/reviews/$id" 200
expect "\"open_count\"$s:${s}2([^0-9]|\$)" "open count after accepting PED-01"
expect "\"moved:PED-01\"$s:$s[{][^}]*\"status\"$s:$s\"accepted\"" "stored PED-01 decision"
echo "smoke: accepted moved:PED-01, 2 findings open"

request GET "/api/reviews/$id/punchlist.csv" 200
[[ $ctype == text/csv* ]] || fail "punchlist.csv: expected text/csv, got '$ctype'"
rows=()
while IFS= read -r line; do
  if [[ -n "$line" ]]; then rows+=("$line"); fi
done <<<"${body//"$cr"/}"
want_rows=(
  "finding_id,kind,fixture_id,type,displacement_m,planned_x,planned_z,observed_x,observed_z,status,note"
  "missing:RACK-02,missing,RACK-02,rack,,2.400,4.800,,,open,"
  "added:TABLE-02,added,TABLE-02,table,,,,8.600,4.400,open,"
)
if [[ ${#rows[@]} -ne ${#want_rows[@]} ]]; then
  fail "punchlist.csv: expected a header and 2 rows, got ${#rows[@]} lines: ${body:0:600}"
fi
for i in 0 1 2; do
  [[ ${rows[$i]} == "${want_rows[$i]}" ]] ||
    fail "punchlist.csv line $((i + 1)): expected '${want_rows[$i]}', got '${rows[$i]}'"
done

request GET "/api/reviews/$id/punchlist.json" 200
expect "\"review_id\"$s:$s\"$id\"" "punchlist.json"
open=$(all_matches "\"finding_id\"$s:$s\"([^\"]*)\"")
[[ $open == "missing:RACK-02 added:TABLE-02" ]] ||
  fail "punchlist.json: expected open missing:RACK-02 added:TABLE-02, got: ${open:-none}"
echo "smoke: punch list (CSV and JSON): $open"

# Review ids are private capabilities: an unknown id is simply not found.
request GET /api/reviews/00000000000000000000000000000000 404

echo "smoke: ok: $base review $id: 3 findings, PED-01 accepted, 2 open in the list and the punch list"
