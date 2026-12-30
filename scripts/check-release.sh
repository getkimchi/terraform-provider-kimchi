#!/usr/bin/env bash

set -euo pipefail

fail() {
  printf 'release check failed: %s\n' "$*" >&2
  exit 1
}

DIST_DIR=${1:-dist}
EXPECTED_ZIPS=13
EXPECTED_BINARY_PREFIX=terraform-provider-kimchi_

[ -d "$DIST_DIR" ] || fail "distribution directory '$DIST_DIR' does not exist"
command -v unzip >/dev/null 2>&1 || fail "unzip is required"

zip_list=$(find "$DIST_DIR" -maxdepth 1 -type f -name '*.zip' | sort)
[ -n "$zip_list" ] || fail "no zip archives found"
zip_count=$(printf '%s\n' "$zip_list" | awk 'END { print NR }')
[ "$zip_count" -eq "$EXPECTED_ZIPS" ] || fail "expected $EXPECTED_ZIPS zip archives, found $zip_count"

version=
while IFS= read -r zip; do
  base=${zip##*/}
  if [[ ! "$base" =~ ^terraform-provider-kimchi_([^_]+)_([^_]+)_([^_]+)\.zip$ ]]; then
    fail "unexpected archive name '$base'"
  fi
  zip_version=${BASH_REMATCH[1]}
  zip_os=${BASH_REMATCH[2]}

  if [ -z "$version" ]; then
    version=$zip_version
  elif [ "$zip_version" != "$version" ]; then
    fail "archives contain multiple versions ('$version' and '$zip_version')"
  fi

  expected_binary="terraform-provider-kimchi_v${zip_version}"
  if [ "$zip_os" = windows ]; then
    expected_binary="${expected_binary}.exe"
  fi

  entries=$(unzip -Z1 "$zip") || fail "cannot read '$base'"
  binary_count=0
  while IFS= read -r entry; do
    case "$entry" in
      "$expected_binary")
        binary_count=$((binary_count + 1))
        ;;
      LICENSE | README | README.md)
        ;;
      *)
        fail "unexpected file '$entry' in '$base'"
        ;;
    esac
  done <<< "$entries"
  [ "$binary_count" -eq 1 ] || fail "expected exactly one '$expected_binary' in '$base'"
done <<< "$zip_list"

checksum_name="${EXPECTED_BINARY_PREFIX}${version}_SHA256SUMS"
manifest_name="${EXPECTED_BINARY_PREFIX}${version}_manifest.json"
checksum_path="${DIST_DIR}/${checksum_name}"
manifest_path="${DIST_DIR}/${manifest_name}"
manifest_source=terraform-registry-manifest.json
[ -f "$checksum_path" ] || fail "missing '$checksum_name'"

staged_manifest=
if [ ! -f "$manifest_path" ]; then
  [ -f "$manifest_source" ] || fail "missing '$manifest_source'"
  cp "$manifest_source" "$manifest_path"
  staged_manifest=$manifest_path
  trap 'rm -f "$staged_manifest"' EXIT
fi

expected_files="$(
  {
    while IFS= read -r zip; do
      printf '%s\n' "${zip##*/}"
    done <<< "$zip_list"
    printf '%s\n' "$manifest_name"
  } | sort
)"
actual_files="$(awk '{ name = $2; sub(/^\*/, "", name); print name }' "$checksum_path" | sort)"
if [ "$actual_files" != "$expected_files" ]; then
  printf 'Expected checksum entries:\n%s\nActual checksum entries:\n%s\n' "$expected_files" "$actual_files" >&2
  fail "SHA256SUMS must list all $EXPECTED_ZIPS zip archives and '$manifest_name'"
fi

(
  cd "$DIST_DIR"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -c "$checksum_name"
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 -c "$checksum_name"
  else
    printf 'release check failed: sha256sum or shasum is required\n' >&2
    exit 1
  fi
) || exit 1

printf 'Release artifacts verified: %s zip archives, manifest, and valid checksums.\n' "$EXPECTED_ZIPS"
