#!/usr/bin/env python3
"""Rebuild the schema archive the Helm check validates the chart against.

The Helm check runs kubeconform with no network. Its schemas are the files
named in KINDS, taken from yannh/kubernetes-json-schema (Apache-2.0) for one
Kubernetes version and kept in one archive with a checksum for each file.

    python3 hack/update_kubeconform_schemas.py            # check the archive
    python3 hack/update_kubeconform_schemas.py --fetch    # download and rebuild

--fetch is the only part that uses the network. The archive is built the same
way every time (sorted names, fixed times and owners), so rebuilding from the
same files gives the same bytes.
"""

import argparse
import gzip
import hashlib
import io
import pathlib
import sys
import tarfile
import urllib.request

KUBERNETES_VERSION = "v1.37.0"
FLAVOUR = "standalone-strict"
SOURCE = "https://raw.githubusercontent.com/yannh/kubernetes-json-schema/master"
# One schema for each kind the chart can render: <kind>-<group>-<version>.
KINDS = [
    "apiservice-apiregistration-v1",
    "clusterrole-rbac-v1",
    "clusterrolebinding-rbac-v1",
    "cronjob-batch-v1",
    "daemonset-apps-v1",
    "deployment-apps-v1",
    "job-batch-v1",
    "networkpolicy-networking-v1",
    "role-rbac-v1",
    "rolebinding-rbac-v1",
    "secret-v1",
    "service-v1",
    "serviceaccount-v1",
]
MAX_SCHEMA_BYTES = 4 << 20

ROOT = pathlib.Path(__file__).resolve().parent / "kubeconform-schemas"
ARCHIVE = ROOT / f"{KUBERNETES_VERSION}-{FLAVOUR}.tar.gz"
SUMS = ROOT / "SHA256SUMS"


def sha256(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def fetch() -> dict[str, bytes]:
    files = {}
    for kind in KINDS:
        url = f"{SOURCE}/{KUBERNETES_VERSION}-{FLAVOUR}/{kind}.json"
        with urllib.request.urlopen(url, timeout=60) as response:  # noqa: S310 - fixed https source
            data = response.read(MAX_SCHEMA_BYTES + 1)
        if len(data) > MAX_SCHEMA_BYTES:
            raise SystemExit(f"{kind}.json is larger than {MAX_SCHEMA_BYTES} bytes")
        files[f"{kind}.json"] = data
    return files


def build(files: dict[str, bytes]) -> bytes:
    raw = io.BytesIO()
    with tarfile.open(fileobj=raw, mode="w", format=tarfile.USTAR_FORMAT) as archive:
        for name in sorted(files):
            info = tarfile.TarInfo(name)
            info.size, info.mode, info.mtime = len(files[name]), 0o644, 0
            info.uid = info.gid = 0
            info.uname = info.gname = ""
            archive.addfile(info, io.BytesIO(files[name]))
    packed = io.BytesIO()
    with gzip.GzipFile(fileobj=packed, mode="wb", mtime=0, filename="") as stream:
        stream.write(raw.getvalue())
    return packed.getvalue()


def read_archive(data: bytes) -> dict[str, bytes]:
    files = {}
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as archive:
        for member in archive:
            if not member.isfile() or "/" in member.name or member.name.startswith(".") or member.size > MAX_SCHEMA_BYTES:
                raise SystemExit(f"schema archive holds an unexpected entry: {member.name}")
            files[member.name] = archive.extractfile(member).read()
    return files


def sums_text(files: dict[str, bytes]) -> str:
    return "".join(f"{sha256(files[name])}  {name}\n" for name in sorted(files))


def check() -> int:
    if not ARCHIVE.is_file() or not SUMS.is_file():
        print(f"schema archive check: {ARCHIVE.name} or SHA256SUMS is missing; run with --fetch", file=sys.stderr)
        return 1
    data = ARCHIVE.read_bytes()
    files = read_archive(data)
    wanted = {f"{kind}.json" for kind in KINDS}
    if set(files) != wanted:
        print(f"schema archive check: archive holds {sorted(set(files) ^ wanted)} more or fewer than KINDS", file=sys.stderr)
        return 1
    if sums_text(files) != SUMS.read_text():
        print("schema archive check: a file in the archive does not match SHA256SUMS", file=sys.stderr)
        return 1
    if build(files) != data:
        print("schema archive check: the archive is not the one this script builds from its own files", file=sys.stderr)
        return 1
    print(f"schema archive check: {len(files)} schemas for Kubernetes {KUBERNETES_VERSION} match SHA256SUMS")
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--fetch", action="store_true", help="download the schemas and rebuild the archive and SHA256SUMS")
    parser.add_argument("--extract", metavar="DIR", help="check the archive, then unpack it into an empty directory")
    args = parser.parse_args()
    if args.fetch:
        files = fetch()
        ROOT.mkdir(exist_ok=True)
        for stale in ROOT.glob("*.tar.gz"):
            stale.unlink()
        ARCHIVE.write_bytes(build(files))
        SUMS.write_text(sums_text(files))
    status = check()
    if status == 0 and args.extract:
        target = pathlib.Path(args.extract)
        target.mkdir(parents=True, exist_ok=True)
        if any(target.iterdir()):
            print(f"schema archive check: {target} is not empty", file=sys.stderr)
            return 1
        for name, data in read_archive(ARCHIVE.read_bytes()).items():
            (target / name).write_bytes(data)
    return status


if __name__ == "__main__":
    sys.exit(main())
