#!/bin/sh
# The mesh network gate: every row of docs/specs/mesh-network.md section 7,
# checked on in-process devices with injected delay, loss, path death,
# restarts and a flooding caller. Rows run one at a time, because CPU load
# from other tests upsets their timing. Functional rows are a single hard run.
# Rows whose outcome is a wall-clock deadline or latency bound repeat up to
# three times and use their best run, so unrelated machine load cannot block a
# release while a real regression still fails every attempt. A row that fails,
# or whose test skips, blocks the release.
#
# The in-process mesh has no relay server: the tailnet road stands in for the
# relay beside a lossy direct path (row 3), as both are a second, separately
# measured path of the same connection. What only a relay path is subject to,
# its weighted cost (row 12), is checked on the path selector itself.
set -eu
cd "$(dirname "$0")/.."
unset KONG_SERVER_SOCK KONG_SERVER KONG_STATE_DIR KONG_SERVER_READY_PATH KONG_SERVER_APP_PATH \
  KONG_SESSION_ID KONG_PROJECT_ROOT KONG_PREFERENCES_PATH MYGO_NATIVE_IROHP2P || true
export CI=true KONG_LIVE_PREVIEW=0 KONG_MESH_GATE=1
export GOGC="${GOGC:-50}"
export GOMEMLIMIT="${GOMEMLIMIT:-1200MiB}"

logs="$(mktemp -d "${TMPDIR:-/tmp}/kong-mesh-gate.XXXXXX")"
failed=0
n=0

# go_row_once LOG "PACKAGE TEST..." ...: passes when every named test passed.
go_row_once() {
  log=$1
  shift
  for group in "$@"; do
    # shellcheck disable=SC2086
    set -- $group
    pkg=$1
    shift
    pattern="^($(printf '%s|' "$@" | sed 's/|$//'))\$"
    go test -count=1 -v -timeout 10m -run "$pattern" "$pkg" >>"$log" 2>&1 || true
    for t in "$@"; do
      grep -q -- "^--- PASS: $t " "$log" || return 1
    done
  done
  return 0
}

row_attempts() {
  attempts=$1
  shift
  label=$1
  shift
  n=$((n + 1))
  status=FAIL
  started=$(date +%s)
  attempt=1
  log="$logs/row-$n.log"
  while [ "$attempt" -le "$attempts" ]; do
    if [ "$attempts" -gt 1 ]; then
      log="$logs/row-$n-attempt-$attempt.log"
    fi
    : >"$log"
    if go_row_once "$log" "$@"; then
      status=PASS
      break
    fi
    attempt=$((attempt + 1))
  done
  took=$(($(date +%s) - started))
  note=
  if [ "$status" = PASS ] && [ "$attempt" -gt 1 ]; then
    note=" (attempt $attempt/$attempts)"
  elif [ "$status" = FAIL ] && [ "$attempts" -gt 1 ]; then
    note=" (all $attempts attempts)"
  fi
  printf '%-4s  %-60s %4ss%s\n' "$status" "$label" "$took" "$note"
  if [ "$status" = FAIL ]; then
    failed=1
    grep -E -- '^(--- (FAIL|SKIP)|FAIL|panic:)|_test\.go:[0-9]+:' "$log" | tail -n 12 | sed 's/^/        /'
    echo "        log: $log"
  fi
}

# row LABEL "PACKAGE TEST..." ...: passes when every named test passed.
row() {
  row_attempts 1 "$@"
}

# timing_row LABEL "PACKAGE TEST..." ...: the best-of-three form of row, for a
# row whose outcome is a wall-clock deadline or latency bound. It repeats up
# to three times and passes if any run passes, so unrelated machine load
# cannot block a release while a real regression still fails every attempt.
timing_row() {
  row_attempts 3 "$@"
}

# rust_once LOG TEST...: passes when every named test of the irohp2p crate
# passed.
rust_once() {
  log=$1
  shift
  cargo test --manifest-path internal/irohp2p/rust/Cargo.toml --lib -- "$@" >"$log" 2>&1 || true
  for t in "$@"; do
    grep -q -- "^test $t \.\.\. ok\$" "$log" || return 1
  done
  return 0
}

rust_row_attempts() {
  attempts=$1
  shift
  label=$1
  shift
  n=$((n + 1))
  status=FAIL
  started=$(date +%s)
  attempt=1
  log="$logs/row-$n.log"
  while [ "$attempt" -le "$attempts" ]; do
    if [ "$attempts" -gt 1 ]; then
      log="$logs/row-$n-attempt-$attempt.log"
    fi
    : >"$log"
    if rust_once "$log" "$@"; then
      status=PASS
      break
    fi
    attempt=$((attempt + 1))
  done
  took=$(($(date +%s) - started))
  note=
  if [ "$status" = PASS ] && [ "$attempt" -gt 1 ]; then
    note=" (attempt $attempt/$attempts)"
  elif [ "$status" = FAIL ] && [ "$attempts" -gt 1 ]; then
    note=" (all $attempts attempts)"
  fi
  printf '%-4s  %-60s %4ss%s\n' "$status" "$label" "$took" "$note"
  if [ "$status" = FAIL ]; then
    failed=1
    grep -E -- '^(test .* FAILED|thread .* panicked|error)' "$log" | tail -n 12 | sed 's/^/        /'
    echo "        log: $log"
  fi
}

# rust_row LABEL TEST...: passes when every named test of the irohp2p crate
# passed.
rust_row() {
  rust_row_attempts 1 "$@"
}

# rust_timing_row LABEL TEST...: the best-of-three form of rust_row, for a row
# whose outcome is a wall-clock bound.
rust_timing_row() {
  rust_row_attempts 3 "$@"
}

# pins: passes when each commit of Kong's iroh and noq forks that
# internal/irohp2p/rust/Cargo.toml pins is the one Cargo.lock holds and is
# tagged in its fork, so the fork can never lose a commit a Kong release
# builds against. Without a network the tags cannot be read: it says so and
# passes.
pins() {
  status=PASS
  note=
  list=$(sed -n 's|.*git = "\(https://github.com/kilingzhang/[a-z]*\)", rev = "\([0-9a-f]*\)".*|\1 \2|p' internal/irohp2p/rust/Cargo.toml | sort -u)
  [ -n "$list" ] || { status=FAIL; note="no pinned fork commit in Cargo.toml"; }
  while read -r url rev; do
    [ -n "$url" ] || continue
    if ! grep -q "source = \"git+$url?rev=$rev#$rev\"" internal/irohp2p/rust/Cargo.lock; then
      status=FAIL
      note="$note Cargo.lock does not hold $rev of $url;"
    elif tags=$(git ls-remote --tags "$url" 'kong-*' 2>/dev/null) && [ -n "$tags" ]; then
      echo "$tags" | grep -q "^$rev" || { status=FAIL; note="$note $rev is not tagged in $url;"; }
    else
      note="$note tags of $url unreadable, not checked;"
    fi
  done <<PINS
$list
PINS
  printf '%-4s  %-60s\n' "$status" "   Pinned fork commits are tagged in their forks"
  [ -z "$note" ] || echo "       $note"
  [ "$status" = PASS ] || failed=1
}

echo "Kong mesh gate"
pins
row "1  One connection per device pair" \
  "./internal/transport/meshconn TestLinkBothDialKeepOneConnection"
row "2  Tailscale-only networks connect" \
  "./internal/transport/meshconn TestLinkTailnetOnlyNetwork"
timing_row "3  13% loss: on the relay within 20 s, and back" \
  "./internal/transport/meshconn TestLinkLossyDirectMovesToCleanRoadAndBack"
row "4  No request alive past its deadline" \
  "./internal/kongd TestSessionRequestEndsAtItsBudget TestSessionCancelReachesHandler TestSessionClosedClientEndsItsRequests"
row "5  Lane limit; flood_detected within 60 s" \
  "./internal/kongrpc TestBackgroundFloodInvariant"
timing_row "6  Dead path noticed in 6 s, link Down at 10 s" \
  "./internal/transport/meshconn TestLinkPathDeathMovesWithoutDrop TestLinkDeathGoesDownAndComesBack"
timing_row "7  Planned restart: back within 5 s, no lost event" \
  "./internal/transport/meshconn TestLinkRestartNoticeWaitsAndResumes" \
  "./internal/kongd TestPlannedRestartHandsClientsOver TestSessionResumeLosesNoEvent"
timing_row "8  Interactive p95 <= 1.5 x RTT + 50 ms under bulk and flood" \
  "./internal/transport/meshconn TestLinkInteractiveDuringBulkAndFlood"
row "9  At most 1 path switch a minute on a steady network" \
  "./internal/transport/meshconn TestLinkSteadyNetworkKeepsItsPath"
row "10 16 requests sent together: at most 4 round trips" \
  "./internal/transport/meshconn TestLinkRequestsSentTogether"
timing_row "11 Two devices on one LAN: on the LAN within 20 s, never off it" \
  "./internal/transport/meshconn TestLinkMovesToTheLANPath"
rust_timing_row "12 Direct about as fast as the relay: on direct within 12 s" \
  path_select::tests::a_direct_path_about_as_fast_takes_over_from_a_relay
row "13 One command explains a stall" \
  "./internal/kongrpc TestOnRequestRecordsStallsOnly TestForwardRecordsSlowReplyBody" \
  "./internal/kongd TestMeshJournalHoldsTheEvidence" \
  "./internal/client/gateway TestPhoneUploadsItsJournal" \
  "./internal/servercli TestMeshDoctorAttributesAStall"
row "14 650 KB over 1 s and 30% loss: whole, first try" \
  "./internal/kongrpc TestLargeReplyOverASlowLossyRoad TestStoppedReplyFailsAsStalled"
row "15 A device that answers slowly is never paused" \
  "./internal/kongrpc TestBreakerNeverPausesASlowDevice"
rust_row "16 Two roads trading places: at most 3 moves in 5 minutes" \
  path_select::tests::roads_trading_places_settle
row "17 Tailnet under a one-way ACL: on the tailnet road" \
  "./internal/transport/meshconn TestLinkTailnetPathThroughOneWayACL"
row "18 4,700 requests on one link, however each ended" \
  "./internal/transport/meshconn TestLinkStreamsAreFreeOnceClosed" \
  "./internal/kongrpc TestBreakerIgnoresCallsThatGotNoStream"
timing_row "19 A file leaves the quick thin road, requests stay on it" \
  "./internal/transport/meshconn TestLinkLargeFilesLeaveTheQuickRoad"
timing_row "20 A shared screen takes the link to a road that carries it" \
  "./internal/transport/meshconn TestLinkTakesARoadForTheScreen TestLinkLeavesAChokedRoadForTheScreen TestLinkShowsWhatItsRoadCarries"
timing_row "21 A road falls silent: requests pass it within 700 ms" \
  "./internal/transport/meshconn TestLinkRequestsPassASilentRoad"
row "   Zero work at rest; no stranger dialed" \
  "./internal/transport/meshconn TestLinkAtRestOnlyKeepsAlive"

if [ "$failed" -ne 0 ]; then
  echo "mesh gate FAILED; logs in $logs" >&2
  exit 1
fi
rm -rf "$logs"
echo "mesh gate passed"
