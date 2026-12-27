#!/bin/sh
# Run uncached headless tests by default; pass KONG_LIVE_PREVIEW=1 CI=false for live macOS PiP preview.
# By default, root-package test builds:
#   1) disable SSA optimization/inlining and limit backend concurrency (-N -l -c=1)
#      while preserving full Go stack traces (pclntab); set KONG_TEST_OPTIMIZE=1 to opt out.
#   2) exclude server-only Tailscale/gVisor archives from the root UI test binary
#      (-tags kong_no_tailscale), cutting linker RSS and binary size in half
#      while keeping full dependencies for ./internal/kongd and ./cmd/... tests;
#      set KONG_TEST_FULL_DEPS=1 to opt out.
set -eu
cd "$(dirname "$0")/.."
# A shell that Kong opened points at the installed app's network library; the
# tests are for the one built here.
unset MYGO_NATIVE_IROHP2P || true
unset KONG_SERVER_SOCK KONG_SERVER KONG_STATE_DIR ANTHROPIC_AUTH_TOKEN ANTHROPIC_BASE_URL CLAUDE_CODE_MODEL_CATALOG || true
if [ "${KONG_LIVE_PREVIEW:-0}" != "1" ]; then
  export CI="${CI:-true}"
fi

export GOGC="${GOGC:-50}"
export GOMEMLIMIT="${GOMEMLIMIT:-1200MiB}"
build_p="${KONG_TEST_BUILD_P:-2}"
slim_root_tags="kong_no_tailscale"

if [ "${KONG_SKIP_ARCHLINT:-0}" != "1" ]; then
  archlint_bin=".build/archlint"
  rebuild_archlint=0
  if [ ! -x "$archlint_bin" ]; then
    rebuild_archlint=1
  else
    for archlint_src in script/archlint/main.go internal/archlint/*.go; do
      if [ "$archlint_src" -nt "$archlint_bin" ]; then
        rebuild_archlint=1
        break
      fi
    done
  fi
  if [ "$rebuild_archlint" = "1" ]; then
    mkdir -p .build
    go build -o "${archlint_bin}.$$" ./script/archlint
    mv -f "${archlint_bin}.$$" "$archlint_bin"
  fi
  "$archlint_bin" --root .
fi

run_go_test() {
  if [ "${KONG_TEST_OPTIMIZE:-0}" = "1" ]; then
    go test -p "$build_p" "$@"
  else
    go test -p "$build_p" \
      -gcflags="kong=-N -l -c=1" \
      -gcflags="kong/locales=-N -l -c=1" \
      -ldflags="-w" \
      "$@"
  fi
}

sharded=1
short_flag=""
verbose_flag=""
has_pkg=0
has_user_tags=0
non_root_pkg=0
prev_takes_val=0
if [ "${KONG_LIVE_PREVIEW:-0}" = "1" ] || [ -n "${KONG_RENDER_DIR:-}" ] || [ "${KONG_TEST_SHARDS:-}" = "1" ]; then
  sharded=0
fi
for arg in "$@"; do
  if [ "$prev_takes_val" = "1" ]; then
    prev_takes_val=0
    continue
  fi
  case "$arg" in
    -short|--short) short_flag="-test.short" ;;
    -v|--v) verbose_flag="-test.v" ;;
    -tags|--tags) has_user_tags=1; sharded=0; prev_takes_val=1 ;;
    -tags=*|--tags=*) has_user_tags=1; sharded=0 ;;
    -run|-skip|-timeout|-count|-parallel|-cpu|-bench|-benchtime|-fuzz|-fuzztime|-fuzzminimizetime|-o|-p|-gcflags|-ldflags|-coverprofile|-coverpkg|-cpuprofile|-memprofile|-blockprofile|-mutexprofile|-trace|-exec|-mod|-outputdir)
      sharded=0; prev_takes_val=1 ;;
    -*) sharded=0 ;;
    *)
      sharded=0
      has_pkg=1
      if [ "$arg" != "." ] && [ "$arg" != "./" ]; then
        non_root_pkg=1
      fi
      ;;
  esac
done

use_slim_root=0
if [ "${KONG_TEST_FULL_DEPS:-0}" != "1" ] && [ "$has_user_tags" = "0" ]; then
  use_slim_root=1
fi

if [ "$sharded" = "1" ]; then
  shards="${KONG_TEST_SHARDS:-}"
  auto_shards=0
  if [ -z "$shards" ]; then
    auto_shards=1
    shards=$(sysctl -n hw.perflevel0.logicalcpu 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || sysctl -n hw.logicalcpu 2>/dev/null || echo 4)
  fi
  case "$shards" in
    *[!0-9]*|"") shards=4 ;;
  esac
  if [ "$auto_shards" = "1" ] && [ "$shards" -gt 4 ]; then
    shards=4
  fi
  if [ "$shards" -gt 1 ]; then
    tmpdir=$(mktemp -d "${TMPDIR:-/tmp}/kong-test-shards.XXXXXX")
    trap 'rm -rf "$tmpdir"' EXIT INT HUP TERM
    t_all=$(date +%s)

    # Compile root kong.test first before spawning subpackage builds so root
    # compilation never overlaps with subpackage compilation for peak RAM.
    t0=$(date +%s)
    if [ "$use_slim_root" = "1" ]; then
      run_go_test -tags "$slim_root_tags" -c -o "$tmpdir/kong.test" .
    else
      run_go_test -c -o "$tmpdir/kong.test" .
    fi

    # Run non-root packages in parallel with the lightweight sharded kong.test
    # execution workers (each worker uses ~60-120 MiB RSS).
    (
      # Go stops a package after 10 minutes in all, and ./internal/kongd takes
      # longer than that on a busy computer. Its tests have limits of their own.
      run_go_test -count=1 -timeout=30m "$@" ./cmd/... ./internal/... ./locales/... > "$tmpdir/subpkgs.log" 2>&1
    ) &
    subpkg_pid=$!

    "$tmpdir/kong.test" -test.list '^Test' > "$tmpdir/tests.txt"
    idx=0
    while IFS= read -r name || [ -n "$name" ]; do
      case "$name" in
        Test*) idx=$((idx + 1)) ;;
      esac
    done < "$tmpdir/tests.txt"

    failed=0
    if [ "$idx" -gt 0 ]; then
      chunks=$((shards * 4))
      if [ "$chunks" -gt "$idx" ]; then
        chunks="$idx"
      fi
      if [ "$shards" -gt "$chunks" ]; then
        shards="$chunks"
      fi
      i=0
      while IFS= read -r name || [ -n "$name" ]; do
        case "$name" in
          Test*)
            b=$((i % chunks))
            if [ -s "$tmpdir/pat-$b" ]; then
              printf '|%s' "$name" >> "$tmpdir/pat-$b"
            else
              printf '%s' "$name" > "$tmpdir/pat-$b"
            fi
            i=$((i + 1))
            ;;
        esac
      done < "$tmpdir/tests.txt"

      pids=""
      w=0
      while [ "$w" -lt "$shards" ]; do
        (
          rc=0
          c=0
          while [ "$c" -lt "$chunks" ]; do
            if [ -s "$tmpdir/pat-$c" ]; then
              if mkdir "$tmpdir/claim-$c" 2>/dev/null; then
                if ! "$tmpdir/kong.test" -test.timeout=10m $short_flag $verbose_flag -test.run "^($(cat "$tmpdir/pat-$c"))$" > "$tmpdir/out-$c.log" 2>&1; then
                  rc=1
                  echo "$c" > "$tmpdir/fail-$c"
                fi
              fi
            fi
            c=$((c + 1))
          done
          exit "$rc"
        ) &
        pids="$pids $!"
        w=$((w + 1))
      done

      for pid in $pids; do
        if ! wait "$pid"; then
          failed=1
        fi
      done
    fi
    t1=$(date +%s)

    subpkg_failed=0
    if ! wait "$subpkg_pid"; then
      subpkg_failed=1
    fi
    cat "$tmpdir/subpkgs.log"

    if [ "$idx" -gt 0 ]; then
      c=0
      while [ "$c" -lt "$chunks" ]; do
        if [ -f "$tmpdir/fail-$c" ] || { [ -n "$verbose_flag" ] && [ -f "$tmpdir/out-$c.log" ]; }; then
          cat "$tmpdir/out-$c.log"
        fi
        c=$((c + 1))
      done
    fi

    if [ "$failed" != "0" ]; then
      echo "FAIL	kong"
    elif [ "$idx" -eq 0 ]; then
      echo "ok  	kong	0s (0 tests)"
    else
      echo "ok  	kong	$((t1 - t0))s (${shards} workers, ${chunks} chunks, ${idx} tests; total $(( $(date +%s) - t_all ))s)"
    fi
    if [ "$failed" != "0" ] || [ "$subpkg_failed" != "0" ]; then
      exit 1
    fi
    exit 0
  fi
fi

if [ "$has_pkg" = "1" ]; then
  if [ "$use_slim_root" = "1" ] && [ "$non_root_pkg" = "0" ]; then
    run_go_test -tags "$slim_root_tags" -count=1 "$@"
  else
    run_go_test -count=1 "$@"
  fi
  exit $?
fi
run_go_test -count=1 "$@" ./...
