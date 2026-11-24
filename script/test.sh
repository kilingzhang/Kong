#!/bin/sh
# Run uncached headless tests by default; pass KONG_LIVE_PREVIEW=1 CI=false for live macOS PiP preview.
set -eu
cd "$(dirname "$0")/.."
if [ "${KONG_LIVE_PREVIEW:-0}" != "1" ]; then
  export CI="${CI:-true}"
fi

sharded=1
short_flag=""
verbose_flag=""
has_pkg=0
if [ "${KONG_LIVE_PREVIEW:-0}" = "1" ] || [ -n "${KONG_RENDER_DIR:-}" ] || [ "${KONG_TEST_SHARDS:-}" = "1" ]; then
  sharded=0
fi
for arg in "$@"; do
  case "$arg" in
    -short|--short) short_flag="-test.short" ;;
    -v|--v) verbose_flag="-test.v" ;;
    -*) sharded=0 ;;
    *) sharded=0; has_pkg=1 ;;
  esac
done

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
    # Run non-root packages in parallel with the sharded root package tests so
    # long packages (such as internal/kongd) overlap with the root UI suite.
    (
      go test -count=1 "$@" ./cmd/... ./internal/... ./locales/... > "$tmpdir/subpkgs.log" 2>&1
    ) &
    subpkg_pid=$!

    t0=$(date +%s)
    go test -c -o "$tmpdir/kong.test" .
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
  exec go test -count=1 "$@"
fi
exec go test -count=1 "$@" ./...
