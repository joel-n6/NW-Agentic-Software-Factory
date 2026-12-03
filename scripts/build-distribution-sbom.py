#!/usr/bin/env python3
"""Inventory the packaged Go binaries with pinned Syft and bind the SPDX to the archive."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import tarfile
from tempfile import TemporaryDirectory

# Anchore Syft 1.57.0, measured after verifying the official release archives.
SYFT_SHA256 = {
    ("Darwin", "arm64"): "93061fb540d88ff7e424f056eed3a9d1c1a93bf3271d310a6f16d62b633c2cd7",
    ("Linux", "x86_64"): "103469021520fc36c94fe5d2139bb45506f520a8043c61b8dcb161053933ba9e",
}
BINARIES = {"bin/" + name for name in ("factory", "factoryd", "factory-worker", "factory-beads", "factory-spend-authz")}
LINKED_FACTORYD = {"go.temporal.io/sdk", "github.com/open-policy-agent/opa"}


def sha256(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def stage_binaries(archive, directory):
    (directory / "bin").mkdir()
    files = {}
    with tarfile.open(archive, "r:gz") as bundle:
        for member in bundle:
            if not member.name.startswith("bin/"):
                continue
            if member.name not in BINARIES or not member.isfile() or member.name in files:
                raise ValueError("distribution has an unexpected or repeated binary")
            target = directory / member.name
            with bundle.extractfile(member) as source, target.open("xb") as destination:
                shutil.copyfileobj(source, destination)
            files[member.name] = sha256(target)
    if files.keys() != BINARIES:
        raise ValueError("distribution is missing an expected binary")
    return files


def validate_sbom(data, archive, version, files):
    spdx = json.loads(data)
    if (spdx["spdxVersion"] != "SPDX-2.3" or spdx["name"] != archive or
            "Tool: syft-1.57.0" not in spdx["creationInfo"]["creators"] or
            not any(p["name"] == archive and p.get("versionInfo") == version for p in spdx["packages"])):
        raise ValueError("Syft did not bind the SPDX to the archive digest")
    by_path = {f["fileName"]: f for f in spdx["files"]}
    for name, digest in files.items():
        if {"algorithm": "SHA256", "checksumValue": digest} not in by_path.get(name, {}).get("checksums", []):
            raise ValueError(f"SPDX is missing the packaged binary checksum for {name}")
    factoryd = by_path["bin/factoryd"]["SPDXID"]
    related = {r["spdxElementId"] for r in spdx["relationships"]
               if r["relatedSpdxElement"] == factoryd and r["relationshipType"] == "OTHER"
               and r.get("comment", "").startswith("evident-by:")}
    linked = {p["name"] for p in spdx["packages"] if p["SPDXID"] in related and p.get("versionInfo")}
    if not LINKED_FACTORYD <= linked:
        raise ValueError("SPDX is missing expected linked Go modules in factoryd")


def build(archive, scanner):
    expected = SYFT_SHA256.get((platform.system(), platform.machine()))
    if not expected or not scanner.is_absolute() or sha256(scanner) != expected:
        raise ValueError("use the pinned Syft release executable for this host")
    archive = archive.resolve(strict=True)
    destination = archive.with_name(archive.name + ".spdx.json")
    with TemporaryDirectory(prefix="factory-distribution-sbom-") as work:
        root = Path(work)
        snapshot, payload = root / "archive.tar.gz", root / "payload"
        shutil.copyfile(archive, snapshot)
        version = "sha256:" + sha256(snapshot)
        payload.mkdir()
        files = stage_binaries(snapshot, payload)
        data = subprocess.check_output([
            str(scanner), "scan", "dir:payload", "--source-name", archive.name, "--source-version", version,
            "--override-default-catalogers", "go-module-binary-cataloger,file-digest-cataloger", "-o", "spdx-json",
        ], cwd=root, env={
            "HOME": work, "PATH": os.defpath, "SYFT_CHECK_FOR_APP_UPDATE": "false",
            "SYFT_GOLANG_SEARCH_LOCAL_MOD_CACHE_LICENSES": "false", "SYFT_GOLANG_SEARCH_LOCAL_VENDOR_LICENSES": "false",
            "SYFT_GOLANG_SEARCH_REMOTE_LICENSES": "false", "SYFT_GOLANG_USE_PACKAGES_LIB": "false",
            "SYFT_FILE_METADATA_SELECTION": "all",
        }, timeout=60)
        validate_sbom(data, archive.name, version, files)
        if "sha256:" + sha256(archive) != version:
            raise ValueError("distribution changed during inventory")
        with destination.open("xb") as output:
            output.write(data)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--archive", type=Path, required=True)
    parser.add_argument("--syft", type=Path, required=True)
    args = parser.parse_args()
    try:
        build(args.archive, args.syft)
    except (OSError, ValueError, KeyError, tarfile.TarError, subprocess.SubprocessError) as error:
        raise SystemExit(str(error)) from None
