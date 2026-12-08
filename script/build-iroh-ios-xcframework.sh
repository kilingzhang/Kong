#!/usr/bin/env bash
# Build Kong's unified Rust iroh 1.5 crate (Cubic + 4 MiB datagram buffers +
# Stream Priority + MemoryLookup + ConnStats) as an iOS XCFramework targeting
# physical devices (aarch64-apple-ios) and Apple Silicon simulators
# (aarch64-apple-ios-sim).
#
# Prerequisites:
#   rustup target add aarch64-apple-ios aarch64-apple-ios-sim
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
CRATE_DIR="$ROOT_DIR/internal/irohp2p/rust"
OUT_DIR="${1:-$ROOT_DIR/build/ios-xcframeworks}"
TARGET_DIR="$ROOT_DIR/.mygo/native/cargo-ios"

if ! command -v rustup >/dev/null 2>&1; then
  echo "error: rustup is required to cross-compile Rust for iOS (aarch64-apple-ios)." >&2
  echo "install rustup from https://rustup.rs and run:" >&2
  echo "  rustup target add aarch64-apple-ios aarch64-apple-ios-sim" >&2
  exit 1
fi

for target in aarch64-apple-ios aarch64-apple-ios-sim; do
  if ! rustup target list --installed | grep -qx "$target"; then
    echo "Installing missing Rust target: $target"
    rustup target add "$target"
  fi
done

mkdir -p "$OUT_DIR"

echo "Building irohp2p staticlib for aarch64-apple-ios..."
CARGO_TARGET_DIR="$TARGET_DIR" \
IPHONEOS_DEPLOYMENT_TARGET=17.5 \
  cargo build --release --manifest-path "$CRATE_DIR/Cargo.toml" \
    --target aarch64-apple-ios --lib

echo "Building irohp2p staticlib for aarch64-apple-ios-sim..."
CARGO_TARGET_DIR="$TARGET_DIR" \
IPHONEOS_DEPLOYMENT_TARGET=17.5 \
  cargo build --release --manifest-path "$CRATE_DIR/Cargo.toml" \
    --target aarch64-apple-ios-sim --lib

DEVICE_LIB="$TARGET_DIR/aarch64-apple-ios/release/libirohp2p.a"
SIM_LIB="$TARGET_DIR/aarch64-apple-ios-sim/release/libirohp2p.a"
XCFRAMEWORK="$OUT_DIR/KongIrohCore.xcframework"

rm -rf "$XCFRAMEWORK"
xcodebuild -create-xcframework \
  -library "$DEVICE_LIB" \
  -library "$SIM_LIB" \
  -output "$XCFRAMEWORK"

echo "Built unified iOS XCFramework: $XCFRAMEWORK"
