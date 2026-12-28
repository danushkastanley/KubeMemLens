#!/usr/bin/env bash
# Validate rendered chart manifests against Kubernetes schemas with no
# network. The schemas come from the archive in hack/kubeconform-schemas,
# checked against its SHA256SUMS before use. A kind with no schema in the
# archive fails the run: add it to hack/update_kubeconform_schemas.py.
set -Eeuo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
manifest=${1:?usage: validate-rendered-chart.sh <rendered manifests>}
image=${KUBECONFORM_IMAGE:-ghcr.io/yannh/kubeconform:v0.7.0@sha256:85dbef6b4b312b99133decc9c6fc9495e9fc5f92293d4ff3b7e1b30f5611823c}

[ -f "${manifest}" ] || { echo "rendered chart check: ${manifest} is not a file" >&2; exit 2; }
schemas=$(mktemp -d "${TMPDIR:-/tmp}/kube-memlens-schemas.XXXXXX")
trap 'rm -rf -- "${schemas}"' EXIT
python3 "${root}/hack/update_kubeconform_schemas.py" --extract "${schemas}" >/dev/null
chmod -R a+rX "${schemas}"

# --network none is what makes "no download" a property of the check and not
# of the flags: kubeconform cannot reach its default schema source.
docker run --rm -i --network none \
  -v "${schemas}:/schemas:ro" \
  "${image}" \
  -strict -summary \
  -schema-location '/schemas/{{ .ResourceKind }}{{ .KindSuffix }}.json' \
  < "${manifest}"
