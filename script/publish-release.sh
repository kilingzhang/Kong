#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"
START_SECONDS=$SECONDS
export KONG_WINFSP_REQUIRED=1 # build-windows.sh then fails without the installer

SIGN_ID="${KONG_SIGN_IDENTITY:-}"
DEFAULT_KEY_FILE="${MYGO_UPDATER_PRIVATE_KEY_FILE:-$HOME/Library/Application Support/mygo/update-keys/mygo-update.key}"
DO_UPLOAD=0
DO_PUBLISH=0
RESUME_IOS=""
RESUME_UPLOAD=0
NOTES_FILE=""
BETA=0
SKIP_DMG=0
SKIP_WINDOWS=0
SKIP_MESH_GATE=0
EXTRA_ARGS=()
IOS_PID=""
IOS_LOG=""
IOS_LOG_POS=0
IOS_STATUS=""
SERVER_TARBALLS_PID=""
SERVER_TARBALLS_LOG=""
SERVER_TARBALLS_STATUS=""
WINDOWS_PID=""
WINDOWS_LOG=""
WINDOWS_STATUS=""
SIGN_HELPER=""
SERVER_LIBS_WORK=""
NOTARY_WORK=""

step() {
  local elapsed=$((SECONDS - START_SECONDS))
  printf '[+%02d:%02d] ==> %s\n' $((elapsed / 60)) $((elapsed % 60)) "$*"
}

kill_tree() {
  local pid="${1:-}"
  [ -n "$pid" ] || return 0
  pkill -TERM -P "$pid" 2>/dev/null || true
  kill -TERM "$pid" 2>/dev/null || true
  sleep 0.2
  if kill -0 "$pid" 2>/dev/null; then
    pkill -KILL -P "$pid" 2>/dev/null || true
    kill -KILL "$pid" 2>/dev/null || true
  fi
}

run_parallel_failfast() {
  python3 - "$@" <<'PY'
import os
import selectors
import signal
import subprocess
import sys
import time

args = sys.argv[1:]
if len(args) % 2 != 0 or not args:
    sys.exit("internal error: run_parallel_failfast expects label cmd pairs")

procs = []
sel = selectors.DefaultSelector()

def terminate_all():
    for entry in procs:
        p = entry["proc"]
        if p.poll() is None:
            try:
                os.killpg(p.pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
    deadline = time.monotonic() + 2.0
    while time.monotonic() < deadline:
        if all(entry["proc"].poll() is not None for entry in procs):
            break
        time.sleep(0.1)
    for entry in procs:
        p = entry["proc"]
        if p.poll() is None:
            try:
                os.killpg(p.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass

def handle_signal(signum, _frame):
    terminate_all()
    sys.exit(128 + signum)

signal.signal(signal.SIGTERM, handle_signal)
signal.signal(signal.SIGINT, handle_signal)

for i in range(0, len(args), 2):
    label, cmd = args[i], args[i + 1]
    p = subprocess.Popen(
        ["bash", "-c", cmd],
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
        start_new_session=True,
        bufsize=0,
    )
    os.set_blocking(p.stdout.fileno(), False)
    entry = {"label": label, "proc": p, "buf": b"", "done": False}
    procs.append(entry)
    sel.register(p.stdout, selectors.EVENT_READ, entry)

def flush_buf(entry, *, final=False):
    buf = entry["buf"]
    while b"\n" in buf:
        line, buf = buf.split(b"\n", 1)
        print(f"[{entry['label']}] {line.decode(errors='replace')}", flush=True)
    if final and buf:
        print(f"[{entry['label']}] {buf.decode(errors='replace')}", flush=True)
        buf = b""
    entry["buf"] = buf

failed_rc = 0
failed_label = None

try:
    while any(not e["done"] for e in procs):
        for key, _ in sel.select(timeout=0.5):
            entry = key.data
            try:
                chunk = os.read(key.fileobj.fileno(), 65536)
            except BlockingIOError:
                continue
            except OSError:
                chunk = b""
            if not chunk:
                sel.unregister(key.fileobj)
                key.fileobj.close()
                flush_buf(entry, final=True)
                entry["done"] = True
            else:
                entry["buf"] += chunk
                flush_buf(entry)

        for entry in procs:
            rc = entry["proc"].poll()
            if rc is not None and rc != 0 and failed_rc == 0:
                failed_rc = rc
                failed_label = entry["label"]
                print(
                    f"error: parallel task [{failed_label}] failed (exit {failed_rc}); "
                    "stopping remaining tasks early...",
                    file=sys.stderr,
                    flush=True,
                )
                # Drain any remaining unread bytes from the failed process before killing siblings.
                if not entry["done"]:
                    try:
                        while True:
                            chunk = entry["proc"].stdout.read(65536)
                            if not chunk:
                                break
                            entry["buf"] += chunk
                            flush_buf(entry)
                    except OSError:
                        pass
                    flush_buf(entry, final=True)
                    entry["done"] = True
                terminate_all()
                sys.exit(failed_rc)
finally:
    sel.close()

for entry in procs:
    rc = entry["proc"].wait()
    if rc != 0:
        sys.exit(rc)
PY
}

codesign_with_retry() {
  local attempt=1
  local max_attempts=4
  local delay=2
  while true; do
    if /usr/bin/codesign "$@"; then
      return 0
    fi
    if [ "$attempt" -ge "$max_attempts" ]; then
      return 1
    fi
    echo "warning: codesign failed (attempt ${attempt}/${max_attempts}), retrying in ${delay}s..." >&2
    sleep "$delay"
    attempt=$((attempt + 1))
    delay=$((delay * 2))
  done
}

cleanup() {
  local rc=$?
  trap - EXIT INT TERM
  if [ -n "$SIGN_HELPER" ]; then
    rm -rf "$SIGN_HELPER"
  fi
  if [ -n "$SERVER_LIBS_WORK" ]; then
    rm -rf "$SERVER_LIBS_WORK"
  fi
  if [ -n "$NOTARY_WORK" ]; then
    rm -rf "$NOTARY_WORK"
  fi
  if [ -n "$SERVER_TARBALLS_PID" ]; then
    if [ "$rc" -ne 0 ]; then
      kill_tree "$SERVER_TARBALLS_PID"
    fi
    wait "$SERVER_TARBALLS_PID" 2>/dev/null || true
    SERVER_TARBALLS_PID=""
  fi
  if [ -n "$SERVER_TARBALLS_LOG" ]; then
    rm -f "$SERVER_TARBALLS_LOG"
  fi
  if [ -n "$SERVER_TARBALLS_STATUS" ]; then
    rm -f "$SERVER_TARBALLS_STATUS"
  fi
  if [ -n "$WINDOWS_PID" ]; then
    if [ "$rc" -ne 0 ]; then
      kill_tree "$WINDOWS_PID"
    fi
    wait "$WINDOWS_PID" 2>/dev/null || true
    WINDOWS_PID=""
  fi
  if [ -n "$WINDOWS_LOG" ]; then
    rm -f "$WINDOWS_LOG"
  fi
  if [ -n "$WINDOWS_STATUS" ]; then
    rm -f "$WINDOWS_STATUS"
  fi
  if [ -n "$IOS_PID" ]; then
    if [ "$rc" -ne 0 ]; then
      step "Stopping background iOS TestFlight wait because the release failed (use --resume-ios if the IPA already uploaded)" >&2
      kill_tree "$IOS_PID"
      wait "$IOS_PID" 2>/dev/null || true
    else
      step "Waiting for the background iOS TestFlight upload before exiting" >&2
      wait "$IOS_PID" || true
    fi
    IOS_PID=""
  fi
  if [ -n "$IOS_LOG" ]; then
    rm -f "$IOS_LOG" "${IOS_LOG}.pos"
  fi
  if [ -n "$IOS_STATUS" ]; then
    rm -f "$IOS_STATUS"
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

while [ "$#" -gt 0 ]; do
  case "$1" in
    --upload)
      DO_UPLOAD=1
      shift
      ;;
    --publish)
      DO_UPLOAD=1
      DO_PUBLISH=1
      shift
      ;;
    --resume-ios)
      RESUME_IOS=1
      shift
      ;;
    --resume-upload)
      RESUME_UPLOAD=1
      shift
      ;;
    --notes-file)
      NOTES_FILE="${2:?--notes-file requires a path}"
      shift 2
      ;;
    --beta)
      BETA=1
      shift
      ;;
    --sign)
      SIGN_ID="${2:?--sign requires a signing identity}"
      shift 2
      ;;
    -h|--help)
      cat <<'EOF'
Usage: script/publish-release.sh --publish [--beta] [--skip-windows] [--skip-mesh-gate] [--notes-file FILE] [--sign "Developer ID ..."]
       script/publish-release.sh --publish [--beta] [--skip-windows] --resume-ios [--notes-file FILE]
       script/publish-release.sh (--upload|--publish) [--beta] [--skip-windows] --resume-upload [--notes-file FILE] [--sign "Developer ID ..."]
       script/publish-release.sh [--upload] [--beta] [--skip-windows] [--sign "Developer ID ..."] [-- extra mygo build flags]

--publish runs the full test suite, builds macOS and iOS, and starts the
verified iOS TestFlight upload while macOS packages. The macOS app and DMG
must pass Apple notarization and ticket validation, and TestFlight must
verify, before the macOS GitHub Release is published.
If the macOS build fails after the IPA is ready, the TestFlight
build may already exist; fix the macOS build, run --upload (or --resume-upload
if local macOS artifacts are already notarized), then rerun with --resume-ios.
--beta requires a prerelease version such as 0.2.9-beta.1.
Beta uploads target the internal Internal Testers group. Stable uploads target
the external Stable group and wait for beta app review, which requires Test
Information (contact name, email, and phone) in App Store Connect.
KONG_TESTFLIGHT_REVIEW_TIMEOUT sets the external review wait in seconds
(default 3600).
--resume-ios continues an interrupted --publish using the same macOS draft
and the already uploaded iOS build for the configured version and build number.
It validates the tickets on the uploaded macOS assets before publishing.
--resume-upload skips tests, builds, and Apple notarization when local signed
and stapled macOS artifacts already exist under build/darwin-arm64/, finishes
any missing server tarballs, uploads all assets concurrently, and (with
--publish) completes the paired TestFlight release.
--skip-mesh-gate skips the mesh network gate. Pass it only when the gate is
not needed for this run, such as a retry whose code cannot affect mesh
behavior and whose earlier attempt already passed the gate; the log states
that the run skipped it. Ordinary releases run the gate.
--notes-file supplies GitHub release notes. Otherwise the draft notes are used.
--upload notarizes and uploads macOS assets without running the paired release.
Without --publish or --upload, the script only builds signed macOS artifacts.
EOF
      exit 0
      ;;
    --)
      shift
      for arg in "$@"; do
        if [ "$arg" = "-skip-dmg" ] || [ "$arg" = "--skip-dmg" ]; then
          SKIP_DMG=1
        else
          EXTRA_ARGS+=("$arg")
        fi
      done
      break
      ;;
    -skip-dmg|--skip-dmg)
      SKIP_DMG=1
      shift
      ;;
    --skip-windows)
      SKIP_WINDOWS=1
      shift
      ;;
    --skip-mesh-gate)
      SKIP_MESH_GATE=1
      shift
      ;;
    *)
      EXTRA_ARGS+=("$1")
      shift
      ;;
  esac
done

if [ "$DO_PUBLISH" -eq 0 ] && { [ -n "$RESUME_IOS" ] || [ -n "$NOTES_FILE" ]; }; then
  echo "error: --resume-ios and --notes-file require --publish" >&2
  exit 1
fi
if [ "$RESUME_UPLOAD" -eq 1 ] && [ "$DO_UPLOAD" -eq 0 ]; then
  echo "error: --resume-upload requires --upload or --publish" >&2
  exit 1
fi
if [ "$RESUME_UPLOAD" -eq 1 ] && [ -n "$RESUME_IOS" ]; then
  echo "error: --resume-upload cannot be combined with --resume-ios (--publish --resume-upload already resumes iOS)" >&2
  exit 1
fi
if [ -n "$NOTES_FILE" ] && { [ ! -f "$NOTES_FILE" ] || [ ! -r "$NOTES_FILE" ]; }; then
  echo "error: cannot read release notes at $NOTES_FILE" >&2
  exit 1
fi
if [ -n "$NOTES_FILE" ]; then
  export KONG_TESTFLIGHT_WHATS_NEW="$(cat "$NOTES_FILE")"
fi

CFG_VERSION="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
D_VERSION="$(grep -rhE '^[[:space:]]*Version[[:space:]]+=[[:space:]]+"' internal/kongproto/*.go | head -n 1 | sed -E 's/.*"([^"]+)".*/\1/')"
if [ -z "$CFG_VERSION" ] || [ "$CFG_VERSION" != "$D_VERSION" ]; then
  echo "error: version mismatch: mygo.json=$CFG_VERSION internal/kongproto=$D_VERSION" >&2
  exit 1
fi

# Beta drafts must carry a prerelease version and be marked as prereleases so
# stable clients (which skip prereleases) never receive them by accident.
case "$CFG_VERSION" in
  *-*)
    if [ "$BETA" -ne 1 ]; then
      echo "error: $CFG_VERSION is a prerelease; pass --beta to publish it" >&2
      exit 1
    fi
    ;;
  *)
    if [ "$BETA" -eq 1 ]; then
      echo "error: --beta needs a prerelease version in mygo.json, such as 0.2.8-beta.1 (got $CFG_VERSION)" >&2
      exit 1
    fi
    ;;
esac

OUT_DIR="$REPO_ROOT/build/darwin-arm64"
WIN_OUT_DIR="$REPO_ROOT/build/windows-amd64"
TAR_NAME="kong-${CFG_VERSION}-darwin-arm64.tar.gz"
DMG_NAME="Kong-${CFG_VERSION}-darwin-arm64.dmg"
SRC_ARC_NAME="kong-${CFG_VERSION}-src.tar.zst"
MANIFEST_PATH="$OUT_DIR/update-darwin-arm64.json"
WIN_TAR_NAME="kong-${CFG_VERSION}-windows-amd64.tar.gz"
WIN_ZIP_NAME="Kong-${CFG_VERSION}-windows-amd64.zip"
WIN_SETUP_NAME="kong-setup-${CFG_VERSION}-amd64.exe"
WIN_SERVER_TAR_NAME="kong-server-${CFG_VERSION}-windows-amd64.tar.gz"
WIN_MANIFEST_PATH="$WIN_OUT_DIR/update-windows-amd64.json"
SUMS_PATH="$REPO_ROOT/build/SHA256SUMS"

collect_release_assets() {
  SUM_ASSET_PATHS=("$OUT_DIR/$TAR_NAME" "$OUT_DIR/$SRC_ARC_NAME")
  if [ "$SKIP_DMG" -eq 0 ]; then
    SUM_ASSET_PATHS+=("$OUT_DIR/$DMG_NAME")
  fi
  for srv_target in linux-amd64 linux-arm64 darwin-arm64 darwin-amd64; do
    SUM_ASSET_PATHS+=("$OUT_DIR/kong-server-${CFG_VERSION}-${srv_target}.tar.gz")
  done
  UPLOAD_ASSETS=("${SUM_ASSET_PATHS[@]}")
  UPLOAD_MANIFESTS=("$MANIFEST_PATH")
  if [ "$SKIP_WINDOWS" -eq 0 ]; then
    SUM_ASSET_PATHS+=(
      "$WIN_OUT_DIR/$WIN_TAR_NAME"
      "$WIN_OUT_DIR/$WIN_ZIP_NAME"
      "$WIN_OUT_DIR/$WIN_SERVER_TAR_NAME"
    )
    UPLOAD_ASSETS+=(
      "$WIN_OUT_DIR/$WIN_TAR_NAME"
      "$WIN_OUT_DIR/$WIN_ZIP_NAME"
      "$WIN_OUT_DIR/$WIN_SERVER_TAR_NAME"
    )
    if [ -f "$WIN_OUT_DIR/$WIN_SETUP_NAME" ]; then
      SUM_ASSET_PATHS+=("$WIN_OUT_DIR/$WIN_SETUP_NAME")
      UPLOAD_ASSETS+=("$WIN_OUT_DIR/$WIN_SETUP_NAME")
    fi
    if [ -f "$WIN_OUT_DIR/install.ps1" ]; then
      UPLOAD_ASSETS+=("$WIN_OUT_DIR/install.ps1")
    fi
    UPLOAD_MANIFESTS+=("$WIN_MANIFEST_PATH")
  fi
  UPLOAD_ASSETS+=("$SUMS_PATH")
}

regenerate_sha256sums() {
  collect_release_assets
  step "Regenerating $SUMS_PATH"
  python3 - "$SUMS_PATH" "${SUM_ASSET_PATHS[@]}" <<'PY'
import hashlib
import os
import sys

out_path = sys.argv[1]
paths = sys.argv[2:]
lines = []
for p in paths:
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
    lines.append(f"{h.hexdigest()}  {os.path.basename(p)}\n")
with open(out_path, "w", encoding="utf-8") as f:
    f.writelines(lines)
PY
}

collect_release_assets

github_draft_state() {
  local result
  if result=$(gh release view "$TAG" --repo "$REPO" --json isDraft --jq .isDraft 2>&1); then
    if [ "$result" = true ]; then
      echo draft
      return
    fi
    echo "error: $TAG is already public on $REPO. Use a new version for the next paired release." >&2
    return 1
  fi
  if [ "$result" = "release not found" ]; then
    echo missing
    return
  fi
  printf 'error: could not check GitHub release %s: %s\n' "$TAG" "$result" >&2
  return 1
}

verify_macos_draft() {
  local assets path name
  assets=$(gh release view "$TAG" --repo "$REPO" --json isDraft,isPrerelease,assets --jq \
    "select(.isDraft and .isPrerelease == $PRERELEASE) | .assets[] | select(.state == \"uploaded\" and .size > 0) | .name")
  if [ "$SKIP_DMG" -eq 1 ]; then
    case $'\n'"$assets"$'\n' in
      *$'\n'"$DMG_NAME"$'\n'*)
        echo "error: $TAG already includes $DMG_NAME. Run without --skip-dmg to verify it before publishing." >&2
        return 1
        ;;
    esac
  fi
  for path in "${UPLOAD_ASSETS[@]}" "${UPLOAD_MANIFESTS[@]}"; do
    name=${path##*/}
    case $'\n'"$assets"$'\n' in
      *$'\n'"$name"$'\n'*) ;;
      *) echo "error: $TAG requires a draft on the requested channel with uploaded asset $name" >&2; return 1 ;;
    esac
  done
}

notarize_macos() {
  local app="$OUT_DIR/Kong.app"
  local submission="$OUT_DIR/$DMG_NAME"
  if [ "$SKIP_DMG" -eq 1 ]; then
    NOTARY_WORK="$(mktemp -d "${TMPDIR:-/tmp}/kong-notary.XXXXXX")"
    submission="$NOTARY_WORK/Kong.zip"
    ditto -c -k --keepParent "$app" "$submission"
  fi

  # Apple issues tickets for the signed DMG and its enclosed app in one submission.
  step "Submitting ${submission##*/} for Apple notarization"
  local submit_json
  if ! submit_json="$(asc notarization submit --file "$submission" --output json)"; then
    echo "error: failed to submit ${submission##*/} for Apple notarization. macOS assets were not uploaded." >&2
    return 1
  fi
  if ! python3 - "$submit_json" "${SERVER_TARBALLS_STATUS:-}" "${IOS_STATUS:-}" "${WINDOWS_STATUS:-}" <<'PY'
import json
import os
import subprocess
import sys
import time

submit_raw, srv_status_file, ios_status_file, win_status_file = sys.argv[1:5]
try:
    result = json.loads(submit_raw)["data"]
    submission_id = result["id"]
    status = result["attributes"]["status"]
except (ValueError, KeyError, TypeError):
    sys.exit("error: Apple notarization submission did not return an ID and status")

print(f"==> Apple notarization submitted: {submission_id} (initial status: {status})", flush=True)
start = time.monotonic()
last_status = status
last_log = start
timeout_s = 2700
poll_s = 20

def check_sibling_failed(path, label):
    if not path or not os.path.isfile(path):
        return
    txt = open(path, "r", encoding="utf-8", errors="replace").read().strip()
    if txt and txt != "0":
        sys.exit(f"error: parallel {label} failed (exit {txt}) while waiting for Apple notarization")

while status not in ("Accepted", "Invalid", "Rejected"):
    elapsed = int(time.monotonic() - start)
    if elapsed >= timeout_s:
        sys.exit(f"error: Apple notarization timed out after {elapsed}s (submission {submission_id}, last status {status})")
    # Check parallel workers every 5s so a build/iOS failure aborts notarization wait early.
    slept = 0
    while slept < poll_s:
        check_sibling_failed(srv_status_file, "standalone server tarballs")
        check_sibling_failed(ios_status_file, "iOS TestFlight upload")
        check_sibling_failed(win_status_file, "Windows build")
        step_s = min(5, poll_s - slept)
        time.sleep(step_s)
        slept += step_s
    res = subprocess.run(
        ["asc", "notarization", "status", "--id", submission_id, "--output", "json"],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    if res.returncode != 0:
        err = (res.stderr or "").strip()
        print(f"  • Apple notarization status check failed (will retry): {err}", flush=True)
        continue
    try:
        status = json.loads(res.stdout)["data"]["attributes"]["status"]
    except (ValueError, KeyError, TypeError):
        continue
    now = time.monotonic()
    if status != last_status or (now - last_log) >= 60:
        mins, secs = divmod(int(now - start), 60)
        print(f"  • Apple notarization: {status} (submission {submission_id}, elapsed {mins:02d}:{secs:02d})", flush=True)
        last_status = status
        last_log = now

print(f"==> Apple notarization: {status} (submission {submission_id})", flush=True)
if status == "Accepted":
    sys.exit(0)

log_res = subprocess.run(
    ["asc", "notarization", "log", "--id", submission_id, "--fetch"],
    stdout=subprocess.PIPE,
    stderr=subprocess.PIPE,
    text=True,
)
if log_res.returncode == 0 and log_res.stdout.strip():
    lines = log_res.stdout.strip().splitlines()
    print("--- Apple notarization log ---", file=sys.stderr)
    print("\n".join(lines[:80]), file=sys.stderr)
sys.exit(1)
PY
  then
    echo "error: Apple notarization did not pass. macOS assets were not uploaded." >&2
    return 1
  fi
}

staple_macos() {
  local app="$OUT_DIR/Kong.app"
  xcrun stapler staple "$app"
  xcrun stapler validate "$app"
  if [ "$SKIP_DMG" -eq 0 ]; then
    xcrun stapler staple "$OUT_DIR/$DMG_NAME"
    xcrun stapler validate "$OUT_DIR/$DMG_NAME"
  fi
}

wait_for_server_tarballs() {
  if [ -z "$SERVER_TARBALLS_PID" ]; then
    return 0
  fi
  local pid="$SERVER_TARBALLS_PID"
  SERVER_TARBALLS_PID=""
  local rc=0
  if ! wait "$pid"; then
    rc=1
  fi
  if [ -n "$SERVER_TARBALLS_STATUS" ]; then
    rm -f "$SERVER_TARBALLS_STATUS"
    SERVER_TARBALLS_STATUS=""
  fi
  if [ -n "$SERVER_TARBALLS_LOG" ] && [ -f "$SERVER_TARBALLS_LOG" ]; then
    cat "$SERVER_TARBALLS_LOG"
    rm -f "$SERVER_TARBALLS_LOG"
    SERVER_TARBALLS_LOG=""
  fi
  if [ "$rc" -ne 0 ]; then
    echo "error: building multi-arch standalone server tarballs failed" >&2
    return 1
  fi
}

wait_for_windows_build() {
  if [ -z "$WINDOWS_PID" ]; then
    return 0
  fi
  local pid="$WINDOWS_PID"
  WINDOWS_PID=""
  local rc=0
  if ! wait "$pid"; then
    rc=1
  fi
  if [ -n "$WINDOWS_STATUS" ]; then
    rm -f "$WINDOWS_STATUS"
    WINDOWS_STATUS=""
  fi
  if [ -n "$WINDOWS_LOG" ] && [ -f "$WINDOWS_LOG" ]; then
    cat "$WINDOWS_LOG"
    rm -f "$WINDOWS_LOG"
    WINDOWS_LOG=""
  fi
  if [ "$rc" -ne 0 ]; then
    echo "error: building Windows release artifacts failed" >&2
    return 1
  fi
}

verify_draft_notarization() {
  local patterns=(--pattern "$TAR_NAME")
  local tar_path="$OUT_DIR/$TAR_NAME"
  local dmg_path="$OUT_DIR/$DMG_NAME"
  local need_download=0
  if [ "$SKIP_DMG" -eq 0 ]; then
    patterns+=(--pattern "$DMG_NAME")
  fi
  NOTARY_WORK="$(mktemp -d "${TMPDIR:-/tmp}/kong-notary-draft.XXXXXX")" || return 1
  step "Validating notarization tickets in the uploaded macOS draft"

  # Fast path: compare GitHub's authoritative server-side SHA-256 digest with
  # local build/darwin-arm64 artifacts so --resume-ios skips re-downloading 100+ MB.
  local assets_json
  assets_json="$(gh release view "$TAG" --repo "$REPO" --json assets 2>/dev/null || true)"
  if [ -n "$assets_json" ] && python3 - "$assets_json" "$OUT_DIR" "$TAR_NAME" "$DMG_NAME" "$SKIP_DMG" <<'PY'
import hashlib, json, os, sys

assets_json, out_dir, tar_name, dmg_name, skip_dmg = sys.argv[1:6]
data = json.loads(assets_json)
by_name = {a["name"]: a for a in data.get("assets", [])}
want = [tar_name] + ([] if skip_dmg == "1" else [dmg_name])

for name in want:
    asset = by_name.get(name)
    if not asset:
        sys.exit(1)
    digest = asset.get("digest") or ""
    if not digest.startswith("sha256:"):
        sys.exit(1)
    want_sha = digest.split(":", 1)[1].lower()
    local_path = os.path.join(out_dir, name)
    if not os.path.isfile(local_path) or os.path.getsize(local_path) != asset.get("size"):
        sys.exit(1)
    h = hashlib.sha256()
    with open(local_path, "rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            h.update(chunk)
    if h.hexdigest().lower() != want_sha:
        sys.exit(1)
sys.exit(0)
PY
  then
    echo "  • Local artifacts match GitHub draft SHA-256 digests; validating tickets locally"
    tar -xzf "$tar_path" -C "$NOTARY_WORK" Kong.app || return 1
    xcrun stapler validate "$NOTARY_WORK/Kong.app" || return 1
    if [ "$SKIP_DMG" -eq 0 ]; then
      xcrun stapler validate "$dmg_path" || return 1
    fi
    return 0
  fi

  gh release download "$TAG" --repo "$REPO" --dir "$NOTARY_WORK" "${patterns[@]}" || return 1
  tar -xzf "$NOTARY_WORK/$TAR_NAME" -C "$NOTARY_WORK" Kong.app || return 1
  xcrun stapler validate "$NOTARY_WORK/Kong.app" || return 1
  if [ "$SKIP_DMG" -eq 0 ]; then
    xcrun stapler validate "$NOTARY_WORK/$DMG_NAME" || return 1
  fi
}

upload_release_assets() {
  local draft_state="$1"
  local upload_jobs="${KONG_UPLOAD_JOBS:-4}"
  if [ "$draft_state" != draft ]; then
    step "Creating GitHub draft release $TAG in $REPO"
    # Releases live next to the source, so tag the commit that was built rather
    # than whatever the default branch points at. It must already be pushed.
    local create_args=(release create "$TAG" --repo "$REPO" --draft --title "Kong ${CFG_VERSION}"
      --target "$(git rev-parse HEAD)")
    if [ "$BETA" -eq 1 ]; then
      create_args+=(--prerelease)
    fi
    if [ -n "$NOTES_FILE" ]; then
      create_args+=(--notes-file "$NOTES_FILE")
    else
      create_args+=(--generate-notes)
    fi
    GH_NO_UPDATE_NOTIFIER=1 gh "${create_args[@]}" >/dev/null
  elif [ "$BETA" -eq 1 ]; then
    GH_NO_UPDATE_NOTIFIER=1 gh release edit "$TAG" --repo "$REPO" --prerelease >/dev/null
  fi

  collect_release_assets
  step "Uploading release assets for $TAG to $REPO (concurrency=${upload_jobs})"
  python3 - "$TAG" "$REPO" "$upload_jobs" "${UPLOAD_ASSETS[@]}" "${UPLOAD_MANIFESTS[@]}" <<'PY'
import concurrent.futures
import os
import subprocess
import sys
import threading
import time

tag = sys.argv[1]
repo = sys.argv[2]
try:
    jobs = max(1, int(sys.argv[3]))
except ValueError:
    jobs = 4
paths = sys.argv[4:]

# Largest-first (LPT) scheduling minimizes tail latency across concurrent uploads.
entries = sorted(((os.path.getsize(p), p) for p in paths), key=lambda x: -x[0])
total_files = len(entries)
total_bytes = sum(sz for sz, _ in entries)
lock = threading.Lock()
stop_event = threading.Event()
completed = 0
t_start = time.monotonic()

def fmt_size(n):
    if n >= 1024 * 1024:
        return f"{n / (1024 * 1024):.1f} MB"
    return f"{n / 1024:.1f} KB"

def upload_one(size_and_path):
    global completed
    size, path = size_and_path
    name = os.path.basename(path)
    env = dict(os.environ, GH_NO_UPDATE_NOTIFIER="1", NO_COLOR="1", CLICOLOR="0")
    t0 = time.monotonic()
    last_err = ""
    for attempt in range(1, 4):
        if stop_event.is_set():
            raise RuntimeError(f"cancelled upload of {name} after earlier failure")
        res = subprocess.run(
            ["gh", "release", "upload", tag, "--repo", repo, "--clobber", path],
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            env=env,
        )
        if res.returncode == 0:
            dt = time.monotonic() - t0
            with lock:
                completed += 1
                print(f"  ✓ [{completed}/{total_files}] Uploaded {name} ({fmt_size(size)}, {dt:.1f}s)", flush=True)
            return
        last_err = (res.stderr or res.stdout or f"exit {res.returncode}").strip()
        if attempt < 3 and not stop_event.is_set():
            delay = 3 * attempt
            with lock:
                print(f"  ! Retry {attempt}/2 for {name} in {delay}s: {last_err.splitlines()[-1] if last_err else 'error'}", flush=True)
            stop_event.wait(delay)
    stop_event.set()
    raise RuntimeError(f"failed to upload {name}: {last_err}")

with concurrent.futures.ThreadPoolExecutor(max_workers=min(jobs, max(1, total_files))) as pool:
    futures = [pool.submit(upload_one, item) for item in entries]
    errors = []
    for fut in concurrent.futures.as_completed(futures):
        try:
            fut.result()
        except Exception as exc:
            stop_event.set()
            errors.append(str(exc))

if errors:
    for err in errors:
        print(f"error: {err}", file=sys.stderr)
    sys.exit(1)

elapsed = time.monotonic() - t_start
print(f"==> Uploaded {total_files}/{total_files} assets ({fmt_size(total_bytes)} total) in {elapsed:.1f}s", flush=True)
PY
}

package_tar_and_resign_manifest() {
  step "Packaging $TAR_NAME"
  if command -v pigz >/dev/null 2>&1; then
    COPYFILE_DISABLE=1 tar -C "$OUT_DIR" -I pigz -cf "$OUT_DIR/$TAR_NAME" Kong.app
  else
    COPYFILE_DISABLE=1 tar -C "$OUT_DIR" -czf "$OUT_DIR/$TAR_NAME" Kong.app
  fi

  step "Resigning $MANIFEST_PATH for split bundle tarball"
  SIGN_HELPER="$(mktemp -d "${TMPDIR:-/tmp}/kong-sign-manifest.XXXXXX")"
  cat <<'GO' >"$SIGN_HELPER/sign.go"
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	tarPath, manifestPath := os.Args[1], os.Args[2]
	privRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("MYGO_UPDATER_PRIVATE_KEY")))
	if err != nil || len(privRaw) != ed25519.PrivateKeySize {
		fmt.Fprintf(os.Stderr, "invalid MYGO_UPDATER_PRIVATE_KEY\n")
		os.Exit(1)
	}
	f, err := os.Open(tarPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open tarball: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hash tarball: %v\n", err)
		os.Exit(1)
	}
	sig := ed25519.Sign(ed25519.PrivateKey(privRaw), h.Sum(nil))
	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read manifest: %v\n", err)
		os.Exit(1)
	}
	var m map[string]any
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		fmt.Fprintf(os.Stderr, "parse manifest: %v\n", err)
		os.Exit(1)
	}
	m["size"] = size
	m["signature"] = base64.StdEncoding.EncodeToString(sig)
	delete(m, "deltas")
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode manifest: %v\n", err)
		os.Exit(1)
	}
	out = append(out, '\n')
	if err := os.WriteFile(manifestPath, out, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write manifest: %v\n", err)
		os.Exit(1)
	}
}
GO
  go run "$SIGN_HELPER/sign.go" "$OUT_DIR/$TAR_NAME" "$MANIFEST_PATH"
}

flush_ios_log() {
  if [ -z "$IOS_LOG" ] || [ ! -f "$IOS_LOG" ]; then
    return 0
  fi
  python3 - "$IOS_LOG" "$IOS_LOG_POS" "${IOS_LOG}.pos" <<'PY'
import sys

path, pos_raw, pos_out = sys.argv[1:4]
pos = int(pos_raw or "0")
with open(path, "rb") as f:
    f.seek(pos)
    data = f.read()
    new_pos = f.tell()
if data:
    for line in data.decode(errors="replace").splitlines():
        print(f"[ios-upload] {line}", flush=True)
with open(pos_out, "w", encoding="utf-8") as out:
    out.write(str(new_pos))
PY
  if [ -f "${IOS_LOG}.pos" ]; then
    IOS_LOG_POS="$(cat "${IOS_LOG}.pos")"
  fi
}

check_ios_upload() {
  [ -n "$IOS_PID" ] || return 0
  flush_ios_log
  if [ -n "$IOS_STATUS" ] && [ -s "$IOS_STATUS" ]; then
    local rc
    rc="$(tr -d '[:space:]' <"$IOS_STATUS")"
    wait "$IOS_PID" 2>/dev/null || true
    IOS_PID=""
    if [ "$rc" != "0" ]; then
      echo "error: background iOS TestFlight upload failed (exit $rc); aborting macOS release early." >&2
      return 1
    fi
    IOS_DONE=1
  fi
  return 0
}

wait_for_ios_upload() {
  if [ "${IOS_DONE:-0}" -eq 1 ]; then
    flush_ios_log
    python3 "$SCRIPT_DIR/publish-ios-testflight.py" finish
    return $?
  fi
  local pid="$IOS_PID"
  [ -n "$pid" ] || return 0
  IOS_PID=""
  while kill -0 "$pid" 2>/dev/null; do
    flush_ios_log
    sleep 2
  done
  local rc=0
  if ! wait "$pid"; then
    rc=1
  fi
  flush_ios_log
  if [ "$rc" -ne 0 ]; then
    echo "error: the background iOS TestFlight upload failed. The macOS release remains a draft." >&2
    echo "If App Store Connect accepted the build, repeat with --resume-ios and the same version and build number." >&2
    return 1
  fi
  IOS_DONE=1
  python3 "$SCRIPT_DIR/publish-ios-testflight.py" finish
}

publish_pair() {
  local url
  local edit_args=(--draft=false "--prerelease=$PRERELEASE")
  if ! verify_macos_draft; then
    return 1
  fi
  if [ -n "$RESUME_IOS" ] && ! verify_draft_notarization; then
    echo "error: The macOS draft needs notarized assets. Rebuild it with --upload before resuming." >&2
    return 1
  fi

  if [ -n "$IOS_PID" ] || [ "${IOS_DONE:-0}" -eq 1 ]; then
    if ! wait_for_ios_upload; then
      echo "error: TestFlight verification failed. The macOS release remains a draft." >&2
      echo "If the configured iOS build reached App Store Connect, repeat with --resume-ios and the same version and build number." >&2
      return 1
    fi
  elif ! python3 "$SCRIPT_DIR/publish-ios-testflight.py" publish ${RESUME_IOS:+--resume}; then
    echo "error: TestFlight verification failed. The macOS release remains a draft." >&2
    echo "If the configured iOS build reached App Store Connect, repeat with --resume-ios and the same version and build number." >&2
    return 1
  fi

  if [ -n "$NOTES_FILE" ]; then
    edit_args+=(--notes-file "$NOTES_FILE")
  fi
  echo "==> Publishing macOS release $TAG"
  if ! gh release edit "$TAG" --repo "$REPO" "${edit_args[@]}"; then
    echo "error: iOS TestFlight is ready. If $TAG is still a GitHub draft, retry with --resume-ios." >&2
    return 1
  fi
  url=$(gh release view "$TAG" --repo "$REPO" --json isDraft,isPrerelease,url --jq \
    "select(.isDraft == false and .isPrerelease == $PRERELEASE) | .url")
  if [ -z "$url" ]; then
    echo "error: could not verify that $TAG is public on the requested channel" >&2
    return 1
  fi
  echo "==> macOS and iOS TestFlight release verified: $url ($((SECONDS - START_SECONDS))s)"
}

if [ "$DO_UPLOAD" -eq 1 ]; then
  REPO="${KONG_RELEASES_REPO:-$(python3 -c 'import json; print(json.load(open("mygo.json"))["updates"]["github"])')}"
  case "$REPO" in
    example/*)
      echo "error: set KONG_RELEASES_REPO=owner/repo or update mygo.json updates.github before uploading" >&2
      exit 1
      ;;
  esac
  TAG="v${CFG_VERSION}"
  PRERELEASE=false
  if [ "$BETA" -eq 1 ]; then
    PRERELEASE=true
  fi
  command -v asc >/dev/null || { echo "error: the asc CLI is required for Apple notarization and TestFlight" >&2; exit 1; }
fi

if [ "$DO_PUBLISH" -eq 1 ]; then
  draft_state=$(github_draft_state)
  if [ -n "$RESUME_IOS" ]; then
    if [ "$draft_state" != draft ]; then
      echo "error: --resume-ios requires an existing macOS draft for $TAG" >&2
      exit 1
    fi
    python3 "$SCRIPT_DIR/publish-ios-testflight.py" preflight --resume
    publish_pair
    exit 0
  fi
  python3 "$SCRIPT_DIR/publish-ios-testflight.py" preflight
fi

if [ "$RESUME_UPLOAD" -eq 1 ]; then
  if [ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ]; then
    if [ ! -f "$DEFAULT_KEY_FILE" ]; then
      echo "error: MYGO_UPDATER_PRIVATE_KEY is unset and key file was not found at $DEFAULT_KEY_FILE" >&2
      exit 1
    fi
    export MYGO_UPDATER_PRIVATE_KEY
    MYGO_UPDATER_PRIVATE_KEY="$(cat "$DEFAULT_KEY_FILE")"
  fi
  step "Resuming upload from local notarized macOS artifacts in $OUT_DIR"
  if [ ! -d "$OUT_DIR/Kong.app" ]; then
    echo "error: --resume-upload requires an existing signed and notarized $OUT_DIR/Kong.app" >&2
    exit 1
  fi
  if [ ! -f "$OUT_DIR/$SRC_ARC_NAME" ]; then
    echo "error: --resume-upload requires $OUT_DIR/$SRC_ARC_NAME" >&2
    exit 1
  fi
  if [ ! -f "$MANIFEST_PATH" ]; then
    echo "error: --resume-upload requires $MANIFEST_PATH" >&2
    exit 1
  fi
  /usr/bin/codesign --verify --deep --strict "$OUT_DIR/Kong.app"
  xcrun stapler validate "$OUT_DIR/Kong.app"
  if [ "$SKIP_DMG" -eq 0 ]; then
    if [ ! -f "$OUT_DIR/$DMG_NAME" ]; then
      echo "error: --resume-upload requires notarized $OUT_DIR/$DMG_NAME" >&2
      exit 1
    fi
    xcrun stapler validate "$OUT_DIR/$DMG_NAME"
  fi
  if [ ! -f "$OUT_DIR/$TAR_NAME" ] || [ "$OUT_DIR/Kong.app" -nt "$OUT_DIR/$TAR_NAME" ]; then
    package_tar_and_resign_manifest
  fi

  MISSING_TARGETS=()
  for srv_target in linux-amd64 linux-arm64 darwin-arm64 darwin-amd64; do
    if [ ! -f "$OUT_DIR/kong-server-${CFG_VERSION}-${srv_target}.tar.gz" ]; then
      MISSING_TARGETS+=("$srv_target")
    fi
  done
  if [ "${#MISSING_TARGETS[@]}" -gt 0 ]; then
    if [ -z "$SIGN_ID" ] || [ "$SIGN_ID" = "-" ]; then
      echo "error: missing server tarballs (${MISSING_TARGETS[*]}); set KONG_SIGN_IDENTITY or pass --sign to rebuild them" >&2
      exit 1
    fi
    step "Building missing standalone server tarballs: ${MISSING_TARGETS[*]}"
    chmod +x "$SCRIPT_DIR/build-server-tarballs.sh"
    "$SCRIPT_DIR/build-server-tarballs.sh" --out-dir "$OUT_DIR" --sign "$SIGN_ID" --targets "${MISSING_TARGETS[*]}"
  fi

  if [ "$SKIP_WINDOWS" -eq 0 ]; then
    if [ ! -f "$WIN_OUT_DIR/$WIN_TAR_NAME" ] || [ ! -f "$WIN_OUT_DIR/$WIN_ZIP_NAME" ] || [ ! -f "$WIN_OUT_DIR/$WIN_SERVER_TAR_NAME" ] || [ ! -f "$WIN_MANIFEST_PATH" ]; then
      step "Building missing Windows release artifacts"
      chmod +x "$SCRIPT_DIR/build-windows.sh"
      "$SCRIPT_DIR/build-windows.sh" --arch amd64 --out "$REPO_ROOT/build"
    fi
  fi

  regenerate_sha256sums
  if [ "$DO_PUBLISH" -eq 1 ]; then
    draft_state=$(github_draft_state)
  elif gh release view "$TAG" --repo "$REPO" >/dev/null 2>&1; then
    draft_state=draft
  else
    draft_state=missing
  fi
  upload_release_assets "$draft_state"
  if [ "$DO_PUBLISH" -eq 1 ]; then
    RESUME_IOS=1
    publish_pair
    exit 0
  fi
  resume_args=(--publish --resume-ios)
  if [ "$BETA" -eq 1 ]; then
    resume_args+=(--beta)
  fi
  if [ "$SKIP_DMG" -eq 1 ]; then
    resume_args+=(--skip-dmg)
  fi
  if [ "$SKIP_WINDOWS" -eq 1 ]; then
    resume_args+=(--skip-windows)
  fi
  step "Draft $TAG. Complete the paired release with:"
  echo "    ./script/publish-release.sh ${resume_args[*]} --notes-file <notes>"
  exit 0
fi

if [ -z "$SIGN_ID" ] || [ "$SIGN_ID" = "-" ]; then
  echo "error: formal Developer ID signing identity is required; set KONG_SIGN_IDENTITY or pass --sign" >&2
  exit 1
fi

if [ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ]; then
  if [ ! -f "$DEFAULT_KEY_FILE" ]; then
    echo "error: MYGO_UPDATER_PRIVATE_KEY is unset and key file was not found at $DEFAULT_KEY_FILE" >&2
    exit 1
  fi
  export MYGO_UPDATER_PRIVATE_KEY
  MYGO_UPDATER_PRIVATE_KEY="$(cat "$DEFAULT_KEY_FILE")"
fi

step "Running script syntax, i18n, generate, and vet checks for Kong $CFG_VERSION"
bash -n "$SCRIPT_DIR/build-creation-bundle.sh" "$SCRIPT_DIR/build-server-tarballs.sh" "$SCRIPT_DIR/build-windows.sh" "$SCRIPT_DIR/publish-release.sh"
python3 -m py_compile "$SCRIPT_DIR/publish-ios-testflight.py"
go tool mygo i18n check .
go tool mygo generate .
go tool mygo vet .
go run ./script/archlint --root "$REPO_ROOT"
if [ "$SKIP_WINDOWS" -eq 0 ]; then
  # Fetched here, so that a failed download stops the release at once.
  "$SCRIPT_DIR/fetch-winfsp.sh"
fi

SERVER_LIBS_WORK="$(mktemp -d "${TMPDIR:-/tmp}/kong-release-server-libs.XXXXXX")"
SERVER_LIBS="$SERVER_LIBS_WORK/libs"
python3 "$SCRIPT_DIR/prepare-server-libs.py" "$SERVER_LIBS"

if [ "$DO_PUBLISH" -eq 1 ]; then
  if [ "$SKIP_MESH_GATE" -eq 1 ]; then
    step "Skipping the mesh network gate (--skip-mesh-gate); this run has no mesh gate result"
  else
    # Timing rows must run alone, so the gate runs before the parallel suite.
    step "Running the mesh network gate (docs/specs/mesh-network.md section 7)"
    "$SCRIPT_DIR/mesh-gate.sh"
  fi
  step "Running full Kong test suite and iOS IPA build in parallel"
  run_parallel_failfast \
    "tests" "env -u KONG_SERVER_SOCK -u KONG_SERVER -u KONG_STATE_DIR -u KONG_PREFERENCES_PATH CI=true KONG_LIVE_PREVIEW=0 \"$SCRIPT_DIR/test.sh\"" \
    "ios-prepare" "python3 \"$SCRIPT_DIR/publish-ios-testflight.py\" prepare"
  # TestFlight processing is the longest network wait; start it before the
  # macOS build so Apple can process the verified IPA in parallel.
  step "Starting the verified iOS TestFlight upload in parallel with the macOS build"
  IOS_LOG="$(mktemp "${TMPDIR:-/tmp}/kong-ios-upload-log.XXXXXX")"
  IOS_STATUS="$(mktemp "${TMPDIR:-/tmp}/kong-ios-upload-status.XXXXXX")"
  : >"$IOS_STATUS"
  IOS_DONE=0
  (
    rc=0
    python3 "$SCRIPT_DIR/publish-ios-testflight.py" upload </dev/null || rc=$?
    printf '%d\n' "$rc" >"$IOS_STATUS"
    exit "$rc"
  ) >"$IOS_LOG" 2>&1 &
  IOS_PID=$!
fi

step "Building base Kong.app and update metadata via mygo build"
BUILD_ARGS=(-skip-dmg -sign "$SIGN_ID")
if [ "${#EXTRA_ARGS[@]}" -gt 0 ]; then
  BUILD_ARGS+=("${EXTRA_ARGS[@]}")
fi
go tool mygo build "${BUILD_ARGS[@]}"
check_ios_upload

step "Transforming Kong.app into slim Creation Mode split bundle"
KONG_PREPARED_SERVER_LIBS="$SERVER_LIBS" \
  "$SCRIPT_DIR/build-creation-bundle.sh" --release --no-local-cache --skip-base-build --sign "$SIGN_ID" --out "$OUT_DIR/Kong.app"
if [ ! -f "$OUT_DIR/$SRC_ARC_NAME" ]; then
  echo "error: expected external source archive at $OUT_DIR/$SRC_ARC_NAME" >&2
  exit 1
fi
check_ios_upload

rm -f "$OUT_DIR"/*.delta "$OUT_DIR/$TAR_NAME" "$OUT_DIR/$DMG_NAME"
if [ "$SKIP_DMG" -eq 0 ]; then
  step "Creating and signing $DMG_NAME"
  DMG_STAGE="$(mktemp -d /tmp/kong-dmg-stage.XXXXXX)"
  cp -R "$OUT_DIR/Kong.app" "$DMG_STAGE/Kong.app"
  ln -s /Applications "$DMG_STAGE/Applications"
  hdiutil create -volname Kong -srcfolder "$DMG_STAGE" -ov -format UDZO "$OUT_DIR/$DMG_NAME"
  rm -rf "$DMG_STAGE"
  codesign_with_retry --force --timestamp --sign "$SIGN_ID" "$OUT_DIR/$DMG_NAME"
fi
check_ios_upload

chmod +x "$SCRIPT_DIR/build-server-tarballs.sh" "$SCRIPT_DIR/build-windows.sh"
if [ "$DO_UPLOAD" -eq 1 ]; then
  # Build multi-arch standalone server tarballs and Windows release artifacts in
  # parallel with the Apple notarization wait. Wait for them to finish before
  # stapling Kong.app and regenerating SHA256SUMS.
  step "Starting multi-arch standalone server tarballs in parallel with Apple notarization"
  SERVER_TARBALLS_LOG="$(mktemp "${TMPDIR:-/tmp}/kong-server-tarballs-log.XXXXXX")"
  SERVER_TARBALLS_STATUS="$(mktemp "${TMPDIR:-/tmp}/kong-server-tarballs-status.XXXXXX")"
  : >"$SERVER_TARBALLS_STATUS"
  (
    rc=0
    KONG_PREPARED_SERVER_LIBS="$SERVER_LIBS" \
      "$SCRIPT_DIR/build-server-tarballs.sh" --out-dir "$OUT_DIR" --sign "$SIGN_ID" || rc=$?
    printf '%d\n' "$rc" >"$SERVER_TARBALLS_STATUS"
    exit "$rc"
  ) >"$SERVER_TARBALLS_LOG" 2>&1 &
  SERVER_TARBALLS_PID=$!

  if [ "$SKIP_WINDOWS" -eq 0 ]; then
    step "Starting Windows amd64 release build in parallel with Apple notarization"
    WINDOWS_LOG="$(mktemp "${TMPDIR:-/tmp}/kong-windows-build-log.XXXXXX")"
    WINDOWS_STATUS="$(mktemp "${TMPDIR:-/tmp}/kong-windows-build-status.XXXXXX")"
    : >"$WINDOWS_STATUS"
    (
      rc=0
      "$SCRIPT_DIR/build-windows.sh" --arch amd64 --out "$REPO_ROOT/build" || rc=$?
      printf '%d\n' "$rc" >"$WINDOWS_STATUS"
      exit "$rc"
    ) >"$WINDOWS_LOG" 2>&1 &
    WINDOWS_PID=$!
  fi

  notarize_macos
  wait_for_server_tarballs
  wait_for_windows_build
  check_ios_upload
  staple_macos
else
  step "Building multi-arch standalone server tarballs"
  KONG_PREPARED_SERVER_LIBS="$SERVER_LIBS" \
    "$SCRIPT_DIR/build-server-tarballs.sh" --out-dir "$OUT_DIR" --sign "$SIGN_ID"
  if [ "$SKIP_WINDOWS" -eq 0 ]; then
    step "Building Windows amd64 release artifacts"
    "$SCRIPT_DIR/build-windows.sh" --arch amd64 --out "$REPO_ROOT/build"
  fi
fi

package_tar_and_resign_manifest
check_ios_upload

regenerate_sha256sums
if [ "$DO_UPLOAD" -eq 1 ]; then
  if [ "$DO_PUBLISH" -eq 1 ]; then
    draft_state=$(github_draft_state)
  elif gh release view "$TAG" --repo "$REPO" >/dev/null 2>&1; then
    draft_state=draft
  else
    draft_state=missing
  fi

  upload_release_assets "$draft_state"
  if [ "$DO_PUBLISH" -eq 1 ]; then
    publish_pair
    exit 0
  else
    resume_args=(--publish --resume-ios)
    if [ "$BETA" -eq 1 ]; then
      resume_args+=(--beta)
    fi
    if [ "$SKIP_DMG" -eq 1 ]; then
      resume_args+=(--skip-dmg)
    fi
    step "Draft $TAG. Complete the paired release with:"
    echo "    ./script/publish-release.sh ${resume_args[*]} --notes-file <notes>"
  fi
fi

step "Done: release artifacts ready for Kong $CFG_VERSION in $OUT_DIR ($((SECONDS - START_SECONDS))s)"
