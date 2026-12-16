#!/usr/bin/env bash
set -Eeuo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
verify=${root}/hack/release/verify_archive_schemas.sh
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/kube-memlens-archive-schemas-test.XXXXXX")

cleanup() {
  rm -rf "${work_dir}"
}
trap cleanup EXIT

schemas=${work_dir}/published
mkdir -p "${schemas}"
printf '{"title":"A"}\n' > "${schemas}/A.v1.schema.json"
printf '{"title":"B"}\n' > "${schemas}/B.v2.schema.json"
printf 'package schemas\n' > "${schemas}/schemas.go"

# pack DIST [TREE]: writes one tar.gz and one zip, as a release has both, from
# TREE, which defaults to the published schemas under schemas/.
pack() {
  local dist=$1 tree=${2:-}
  if [ -z "${tree}" ]; then
    tree=${work_dir}/tree-$(basename "${dist}")
    mkdir -p "${tree}/schemas"
    cp "${schemas}"/*.schema.json "${tree}/schemas/"
  fi
  printf 'binary\n' > "${tree}/kubectl-memlens"
  mkdir -p "${dist}"
  # GoReleaser writes entries without a leading ./, so both archives do too.
  python3 - "${tree}" "${dist}/kube-memlens_1.2.3_windows_amd64.zip" <<'PY'
import os, sys, zipfile
tree, target = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(target, "w") as archive:
    for folder, _, files in os.walk(tree):
        for name in sorted(files):
            path = os.path.join(folder, name)
            archive.write(path, os.path.relpath(path, tree))
PY
  (cd "${tree}" && find . -type f | sed 's#^\./##' | LC_ALL=C sort > "${work_dir}/entries.txt" && \
    tar -czf "${dist}/kube-memlens_1.2.3_linux_amd64.tar.gz" -T "${work_dir}/entries.txt")
}

# refuses NAME DIST WANT: the check must fail and name WANT.
refuses() {
  local name=$1 dist=$2 want=$3
  if "${verify}" "${dist}" "${schemas}" >"${work_dir}/out" 2>"${work_dir}/err"; then
    echo "${name}: the archives passed the schema check" >&2
    exit 1
  fi
  if ! grep -Fq -- "${want}" "${work_dir}/err"; then
    echo "${name}: the failure does not name ${want}:" >&2
    cat "${work_dir}/err" >&2
    exit 1
  fi
}

pack "${work_dir}/good"
"${verify}" "${work_dir}/good" "${schemas}" >/dev/null

# What GoReleaser builds when the glob matches nothing: no schemas at all.
mkdir -p "${work_dir}/tree-none"
pack "${work_dir}/none" "${work_dir}/tree-none"
refuses 'archives without schemas' "${work_dir}/none" 'kube-memlens_1.2.3_linux_amd64.tar.gz: the schemas/ directory does not hold'
refuses 'archives without schemas' "${work_dir}/none" 'kube-memlens_1.2.3_windows_amd64.zip: the schemas/ directory does not hold'
refuses 'archives without schemas' "${work_dir}/none" 'missing from the archive: A.v1.schema.json B.v2.schema.json'

mkdir -p "${work_dir}/tree-missing/schemas"
cp "${schemas}/A.v1.schema.json" "${work_dir}/tree-missing/schemas/"
pack "${work_dir}/missing" "${work_dir}/tree-missing"
refuses 'one schema left out' "${work_dir}/missing" 'missing from the archive: B.v2.schema.json'

mkdir -p "${work_dir}/tree-extra/schemas"
cp "${schemas}"/*.schema.json "${work_dir}/tree-extra/schemas/"
printf '{}\n' > "${work_dir}/tree-extra/schemas/C.v1.schema.json"
pack "${work_dir}/extra" "${work_dir}/tree-extra"
refuses 'a schema that is not published' "${work_dir}/extra" 'in the archive but not published: C.v1.schema.json'

mkdir -p "${work_dir}/tree-stale/schemas"
cp "${schemas}"/*.schema.json "${work_dir}/tree-stale/schemas/"
printf '{"title":"old"}\n' > "${work_dir}/tree-stale/schemas/B.v2.schema.json"
pack "${work_dir}/stale" "${work_dir}/tree-stale"
refuses 'a schema with other bytes' "${work_dir}/stale" 'schemas/B.v2.schema.json differs'

mkdir -p "${work_dir}/empty"
refuses 'no archive' "${work_dir}/empty" 'no release archive found'

echo 'archive schema check refuses each broken release bundle'
