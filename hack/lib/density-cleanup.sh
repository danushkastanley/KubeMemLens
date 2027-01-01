#!/usr/bin/env bash

# Removal of the soak's own namespace.
# This library is sourced by soak-live-density.sh, which owns these variables.
# shellcheck disable=SC2154

# density_remove_namespace deletes the labelled soak namespace and waits for
# it to go. It prints nothing when the namespace is gone. It returns 1 with one
# line on stderr when the namespace cannot be read, is not the soak's own,
# cannot be deleted, or is still there after cleanup_timeout; that last line
# counts the Pods that remain, so a slow removal can be told from a stuck one.
density_remove_namespace() {
  local namespace_json="${work_dir}/namespace-cleanup.json"
  local namespace_error="${work_dir}/namespace-cleanup.err"
  local owner remaining
  if ! k get namespace "${namespace}" -o json >"${namespace_json}" 2>"${namespace_error}"; then
    if grep -Eqi 'not[[:space:]]+found|NotFound' "${namespace_error}"; then
      return 0
    fi
    echo "density soak could not verify its namespace before cleanup" >&2
    return 1
  fi
  owner=$(jq -r '.metadata.labels["app.kubernetes.io/managed-by"] // ""' "${namespace_json}")
  if [ "${owner}" != kube-memlens-density-soak ]; then
    echo "density soak refused to delete a namespace with different ownership" >&2
    return 1
  fi
  if k delete namespace "${namespace}" --wait=true --timeout="${cleanup_timeout}" >/dev/null 2>"${namespace_error}"; then
    return 0
  fi
  if grep -Eqi 'not[[:space:]]+found|NotFound' "${namespace_error}"; then
    return 0
  fi
  if ! grep -qi 'timed out' "${namespace_error}"; then
    echo "density soak could not delete its namespace" >&2
    return 1
  fi
  remaining=$(k get pods -n "${namespace}" --request-timeout=5s -o json 2>/dev/null | jq '.items | length' 2>/dev/null) || remaining=
  echo "density soak could not remove its namespace within ${cleanup_timeout}: ${remaining:-an unknown number of} Pods remain" >&2
  return 1
}
