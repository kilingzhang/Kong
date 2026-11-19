#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
OUT="$ROOT/script/icons/AppIcon.car"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/kong-app-icon.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT

mkdir -p "$TMP/AppIcon.icon/Assets" "$TMP/out" "$(dirname "$OUT")"
cp "$ROOT/resources/icon.png" "$TMP/AppIcon.icon/Assets/light.png"
cp "$ROOT/resources/appicons/default-dark@dock.png" "$TMP/AppIcon.icon/Assets/dark.png"

cat > "$TMP/AppIcon.icon/icon.json" <<'JSON'
{
  "fill": "none",
  "groups": [
    {
      "layers": [
        {
          "name": "Light",
          "image-name": "light.png",
          "glass": false,
          "hidden-specializations": [
            {"value": false},
            {"appearance": "dark", "value": true}
          ],
          "opacity": 1,
          "position": {"scale": 1.243, "translation-in-points": [0, 0]}
        },
        {
          "name": "Dark",
          "image-name": "dark.png",
          "glass": false,
          "hidden-specializations": [
            {"value": true},
            {"appearance": "dark", "value": false}
          ],
          "opacity": 1,
          "position": {"scale": 1.243, "translation-in-points": [0, 0]}
        }
      ],
      "lighting": "individual",
      "shadow": {"kind": "none", "opacity": 0},
      "specular": false,
      "translucency": {"enabled": false, "value": 0}
    }
  ],
  "supported-platforms": {"squares": "shared"}
}
JSON

xcrun actool "$TMP/AppIcon.icon" \
  --compile "$TMP/out" \
  --output-format human-readable-text \
  --platform macosx \
  --target-device mac \
  --minimum-deployment-target 13.0 \
  --app-icon AppIcon \
  --output-partial-info-plist "$TMP/out/partial.plist"

xcrun assetutil --info "$TMP/out/Assets.car" >"$TMP/out/assets.json"
if ! grep -q 'NSAppearanceNameDarkAqua' "$TMP/out/assets.json"; then
  echo "error: generated app icon catalog has no dark appearance" >&2
  exit 1
fi

cp "$TMP/out/Assets.car" "$OUT"
echo "Wrote $OUT"
