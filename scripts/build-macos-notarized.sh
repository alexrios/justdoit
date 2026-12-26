#!/usr/bin/env sh
set -eu

VERSION="${1:-$(git describe --tags --always --dirty 2>/dev/null || echo 0.1.0)}"
PLATFORM="${2:-darwin/universal}"
IDENTITY="${JDI_SIGN_IDENTITY:-Developer ID Application: Alex Rios (6334YZ8ZTD)}"
KC="${JDI_KEYCHAIN:-$HOME/Library/Keychains/jdi-signing.keychain-db}"
PASS_FILE="${JDI_KEYCHAIN_PASS_FILE:-$HOME/.apple-signing/keychain.pass}"
NOTARY_PROFILE="${JDI_NOTARY_PROFILE:-jdi-notary}"
OUT_DIR="${JDI_OUT_DIR:-build}"
ENTITLEMENTS="${JDI_ENTITLEMENTS:-resources/entitlements.plist}"

if [ "$(uname -s)" != "Darwin" ]; then
  echo "Error: macOS signing and notarization must run on macOS." >&2
  exit 1
fi

if [ ! -f "$ENTITLEMENTS" ]; then
  echo "Error: entitlements plist not found: $ENTITLEMENTS" >&2
  exit 1
fi

TMP_DIR=""
KC_MODIFIED=0
KC_UNLOCKED=0
SAVED_KCS=""

CLEANED=0
cleanup() {
  if [ "$CLEANED" -eq 1 ]; then
    return
  fi
  CLEANED=1
  if [ "$KC_MODIFIED" -eq 1 ]; then
    OLD_IFS="$IFS"
    IFS='
'
    set -f
    # shellcheck disable=SC2086
    set -- $SAVED_KCS
    set +f
    IFS="$OLD_IFS"
    security list-keychains -d user -s ${1+"$@"} >/dev/null 2>&1 || true
  fi
  if [ "$KC_UNLOCKED" -eq 1 ]; then
    security lock-keychain "$KC" >/dev/null 2>&1 || true
  fi
  if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

HAS_CUSTOM_KC=0
if [ -f "$KC" ] && [ -f "$PASS_FILE" ]; then
  # Follow symlinks with -L so the target file's permissions are checked.
  PASS_PERM="$(stat -L -f '%Lp' "$PASS_FILE")"
  case "$PASS_PERM" in
    400|600) ;;
    *)
      echo "Error: $PASS_FILE must be chmod 600 or 400 (currently $PASS_PERM)." >&2
      exit 1
      ;;
  esac
  # Reject multi-line pass files (even without trailing newline) so embedded newlines cannot inject extra security -i commands.
  if [ "$(awk 'END { print NR }' "$PASS_FILE")" -gt 1 ]; then
    echo "Error: $PASS_FILE must contain a single line password." >&2
    exit 1
  fi
  # Feed unlock-keychain via security -i stdin so the password never appears in process argv.
  ESC_PASS="$(sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' "$PASS_FILE")"
  ESC_KC="$(printf '%s' "$KC" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g')"
  printf 'unlock-keychain -p "%s" "%s"\n' "$ESC_PASS" "$ESC_KC" | security -i
  unset ESC_PASS ESC_KC
  KC_UNLOCKED=1
  SAVED_KCS="$(security list-keychains -d user | sed 's/^[[:space:]]*"//; s/"[[:space:]]*$//')"
  # Preserve existing user keychains (including paths with spaces) without duplicating $KC.
  if ! printf '%s\n' "$SAVED_KCS" | grep -Fqx "$KC"; then
    OLD_IFS="$IFS"
    IFS='
'
    set -f
    # shellcheck disable=SC2086
    set -- $SAVED_KCS
    set +f
    IFS="$OLD_IFS"
    security list-keychains -d user -s "$KC" ${1+"$@"}
    KC_MODIFIED=1
  fi
  HAS_CUSTOM_KC=1
fi

run_codesign() {
  if [ "$HAS_CUSTOM_KC" -eq 1 ]; then
    codesign --keychain "$KC" "$@"
  else
    codesign "$@"
  fi
}

run_notary() {
  if [ "$HAS_CUSTOM_KC" -eq 1 ]; then
    xcrun notarytool submit "$@" --keychain "$KC"
  else
    xcrun notarytool submit "$@"
  fi
}

echo "==> Building ${PLATFORM} (${VERSION})..."
: "${OUT_DIR:?JDI_OUT_DIR must not be empty}"
NORM_OUT="$OUT_DIR"
while [ "${NORM_OUT%/}" != "$NORM_OUT" ] && [ "$NORM_OUT" != "/" ]; do
  NORM_OUT="${NORM_OUT%/}"
done
if [ -z "$NORM_OUT" ]; then
  NORM_OUT="/"
fi
case "$NORM_OUT" in
  /|.|..|"$HOME")
    echo "Error: refusing to remove unsafe OUT_DIR=$OUT_DIR" >&2
    exit 1
    ;;
esac
if [ -e "$OUT_DIR" ]; then
  if [ ! -d "$OUT_DIR" ]; then
    echo "Error: OUT_DIR=$OUT_DIR exists and is not a directory" >&2
    exit 1
  fi
  REAL_OUT="$(cd -- "$OUT_DIR" 2>/dev/null && pwd -P)"
  REAL_PWD="$(pwd -P)"
  REAL_HOME="$(cd -- "$HOME" 2>/dev/null && pwd -P || printf '%s' "$HOME")"
  case "$REAL_OUT" in
    /|"$REAL_PWD"|"$REAL_HOME")
      echo "Error: refusing to remove unsafe OUT_DIR=$OUT_DIR ($REAL_OUT)" >&2
      exit 1
      ;;
  esac
  case "$REAL_PWD/" in
    "$REAL_OUT/"*)
      echo "Error: refusing to remove ancestor of current directory OUT_DIR=$OUT_DIR ($REAL_OUT)" >&2
      exit 1
      ;;
  esac
  case "$REAL_HOME/" in
    "$REAL_OUT/"*)
      echo "Error: refusing to remove ancestor of HOME OUT_DIR=$OUT_DIR ($REAL_OUT)" >&2
      exit 1
      ;;
  esac
fi
rm -rf -- "$NORM_OUT"
go tool mygo build -platform "$PLATFORM" -sign - -skip-notarize -skip-dmg -version "$VERSION" -o "$OUT_DIR"

APP_PATH="$(find "$OUT_DIR" -maxdepth 2 -name "*.app" -type d | head -n 1)"
if [ -z "$APP_PATH" ]; then
  echo "Error: no .app bundle found in $OUT_DIR" >&2
  exit 1
fi

echo "==> Signing app bundle: $APP_PATH"
run_codesign --force --deep --options runtime --timestamp --entitlements "$ENTITLEMENTS" --sign "$IDENTITY" "$APP_PATH"
codesign --verify --deep --strict --verbose=2 "$APP_PATH"

TMP_DIR="$(mktemp -d)"

echo "==> Notarizing app bundle: $APP_PATH"
APP_ZIP="$TMP_DIR/app.zip"
ditto -c -k --keepParent "$APP_PATH" "$APP_ZIP"
run_notary "$APP_ZIP" --keychain-profile "$NOTARY_PROFILE" --wait
xcrun stapler staple "$APP_PATH"
xcrun stapler validate "$APP_PATH"

echo "==> Building DMG from stapled app bundle..."
ARCH_SUFFIX="$(printf '%s' "$PLATFORM" | tr '/' '-')"
DMG_NAME="jdi-${VERSION}-${ARCH_SUFFIX}.dmg"
DMG_PATH="${OUT_DIR}/${DMG_NAME}"
DMG_STAGE="$TMP_DIR/dmg-stage"
mkdir -p "$DMG_STAGE"
ditto "$APP_PATH" "$DMG_STAGE/$(basename "$APP_PATH")"
ln -s /Applications "$DMG_STAGE/Applications"
hdiutil create -volname "Just Do it!" -srcfolder "$DMG_STAGE" -ov -format UDZO "$DMG_PATH"

echo "==> Signing and notarizing DMG: $DMG_PATH"
run_codesign --force --timestamp --sign "$IDENTITY" "$DMG_PATH"
run_notary "$DMG_PATH" --keychain-profile "$NOTARY_PROFILE" --wait
xcrun stapler staple "$DMG_PATH"
xcrun stapler validate "$DMG_PATH"

echo "==> Gatekeeper check:"
spctl --assess --type execute --verbose=4 "$APP_PATH"
spctl --assess --type open --context context:primary-signature --verbose=4 "$DMG_PATH"

echo "==> Done! Artifacts in $OUT_DIR:"
ls -lh "$OUT_DIR"
