#!/usr/bin/env bash
# The offline chart validation must accept a valid object and refuse an
# unknown field, a wrong type, a duplicated key and a kind it has no schema
# for. Needs Docker.
set -Eeuo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/kube-memlens-validate-test.XXXXXX")
trap 'rm -rf -- "${work}"' EXIT

service() {
  printf 'apiVersion: v1\nkind: Service\nmetadata:\n  name: fixture\nspec:\n  ports:\n    - port: %s\n%s' "$1" "$2"
}

expect() {
  local want=$1 name=$2 file=$3
  if "${root}/hack/validate-rendered-chart.sh" "${file}" > "${work}/out.txt" 2>&1; then got=pass; else got=fail; fi
  if [ "${got}" != "${want}" ]; then
    echo "rendered chart check test: ${name} was expected to ${want} and did ${got}:" >&2
    cat "${work}/out.txt" >&2
    exit 1
  fi
}

service 443 '' > "${work}/valid.yaml"
service 443 '  madeUpField: true\n' > "${work}/unknown-field.yaml"
service '"not-a-number"' '' > "${work}/wrong-type.yaml"
printf 'apiVersion: v1\nkind: Service\nmetadata:\n  name: fixture\n  name: other\nspec:\n  ports:\n    - port: 443\n' > "${work}/duplicate-key.yaml"
printf 'apiVersion: policy/v1\nkind: PodDisruptionBudget\nmetadata:\n  name: fixture\nspec:\n  minAvailable: 1\n' > "${work}/no-schema.yaml"

expect pass "a valid Service" "${work}/valid.yaml"
expect fail "a Service with an unknown field" "${work}/unknown-field.yaml"
expect fail "a Service with a port that is not a number" "${work}/wrong-type.yaml"
expect fail "a Service with a duplicated key" "${work}/duplicate-key.yaml"
expect fail "a kind with no schema in the archive" "${work}/no-schema.yaml"
if grep -qi 'raw.githubusercontent.com\|failed downloading' "${work}/out.txt"; then
  echo "rendered chart check test: the validator tried to download a schema" >&2
  exit 1
fi
echo "rendered chart check test passed"
