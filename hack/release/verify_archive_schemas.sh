#!/usr/bin/env bash
set -Eeuo pipefail

# Every release archive must carry the published JSON Schemas, byte for byte as
# they are in the repository. GoReleaser builds an archive without them, and
# exits 0, when the glob in .goreleaser.yml matches no file.

dist=${1:?usage: verify_archive_schemas.sh DIST [SCHEMAS]}
schemas=${2:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)/schemas}

expected=$(find "${schemas}" -maxdepth 1 -type f -name '*.schema.json' -exec basename '{}' \; | LC_ALL=C sort)
if [ -z "${expected}" ]; then
  echo "no published schema found in ${schemas}: nothing to check the archives against" >&2
  exit 1
fi

archives=$(find "${dist}" -maxdepth 1 -type f \( -name 'kube-memlens_*.tar.gz' -o -name 'kube-memlens_*.zip' \) | LC_ALL=C sort)
if [ -z "${archives}" ]; then
  echo "no release archive found in ${dist}" >&2
  exit 1
fi

list_entries() {
  case "$1" in
    *.zip) unzip -Z1 "$1" ;;
    *) tar -tzf "$1" ;;
  esac
}

print_entry() {
  case "$1" in
    *.zip) unzip -p "$1" "$2" ;;
    *) tar -xOzf "$1" "$2" ;;
  esac
}

failed=0
while IFS= read -r archive; do
  name=$(basename "${archive}")
  carried=$(list_entries "${archive}" | sed -n 's#^schemas/\([^/]*\.schema\.json\)$#\1#p' | LC_ALL=C sort)
  if [ "${carried}" != "${expected}" ]; then
    echo "${name}: the schemas/ directory does not hold the published schemas" >&2
    echo "  missing from the archive:$(comm -23 <(printf '%s\n' "${expected}") <(printf '%s\n' "${carried}") | tr '\n' ' ' | sed 's/^/ /; s/ $//')" >&2
    echo "  in the archive but not published:$(comm -13 <(printf '%s\n' "${expected}") <(printf '%s\n' "${carried}") | tr '\n' ' ' | sed 's/^/ /; s/ $//')" >&2
    echo "  check the schemas glob under archives.files in .goreleaser.yml" >&2
    failed=1
    continue
  fi
  while IFS= read -r schema; do
    if ! print_entry "${archive}" "schemas/${schema}" | cmp -s - "${schemas}/${schema}"; then
      echo "${name}: schemas/${schema} differs from ${schemas}/${schema}" >&2
      failed=1
    fi
  done <<< "${expected}"
done <<< "${archives}"

if [ "${failed}" -ne 0 ]; then
  exit 1
fi
echo "every release archive carries the published schemas"
