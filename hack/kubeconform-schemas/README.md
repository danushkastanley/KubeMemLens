# Kubernetes schemas for the Helm check

The Helm check validates the rendered chart with kubeconform and no network
(`hack/validate-rendered-chart.sh`). Its schemas are in the archive in this
directory, one JSON Schema for each kind the chart renders.

- **Source:** [yannh/kubernetes-json-schema](https://github.com/yannh/kubernetes-json-schema),
  the `v1.37.0-standalone-strict` directory. It is the source kubeconform
  downloads from by default. Licence: Apache-2.0, the same as this repository.
- **Contents:** listed with a SHA-256 for each file in `SHA256SUMS`. The
  archive holds those files and nothing else.
- **Why an archive:** the 13 files are 3.1 MB as JSON and 345 KB packed.

## Checking it

```sh
python3 hack/update_kubeconform_schemas.py
```

This unpacks the archive in memory, compares every file with `SHA256SUMS`,
and rebuilds the archive from those files to confirm the bytes are the same.
CI runs it before validating the chart.

## Changing it

To add a kind or move to another Kubernetes version, edit `KINDS` or
`KUBERNETES_VERSION` in `hack/update_kubeconform_schemas.py`, then:

```sh
python3 hack/update_kubeconform_schemas.py --fetch
hack/test-validate-rendered-chart.sh
```

`--fetch` is the only step that uses the network. Review the change to
`SHA256SUMS` against the upstream files. A kind the chart renders that has no
schema here fails the Helm check; it is never skipped.
