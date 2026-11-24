#!/usr/bin/env python3
"""Stage the verified MyGo universal Remotehost library for a bundle build."""

import argparse
import hashlib
import io
import json
import os
import re
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parent.parent
LIBRARY = "libRemotehost.dylib"
PREPARE_ERRORS = (OSError, ValueError, KeyError, EOFError, tarfile.TarError,
                  subprocess.CalledProcessError)


def build_native(force=False):
    command = ["go", "tool", "mygo", "native", "build", "-target",
               "darwin-arm64,darwin-amd64", "-lang", "swift"]
    if force:
        command.append("-force")
    subprocess.run([*command, "internal/remotehost"], cwd=REPO_ROOT,
                   env=dict(os.environ, GOWORK="off"), check=True)


def stage_library(destination):
    manifest = json.loads((REPO_ROOT / "internal/remotehost/mygo-plugin.json").read_text())
    library = next((lib for lib in manifest["libraries"] if lib["name"] == "Remotehost"), {})
    digest = library.get("files", {}).get("darwin-universal", {}).get("sha256", "")
    if not re.fullmatch(r"[0-9a-f]{64}", digest):
        raise ValueError("MyGo's Remotehost manifest has no valid darwin-universal SHA-256")

    archive = REPO_ROOT / ".mygo/native/release" / f"Remotehost-darwin-universal-{digest[:12]}.tar.gz"
    data = archive.read_bytes()
    if hashlib.sha256(data).hexdigest() != digest:
        raise ValueError(f"SHA-256 mismatch for {archive}")
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as package:
        member = package.getmember(LIBRARY)
        if not member.isfile():
            raise ValueError(f"{archive} does not contain a regular {LIBRARY}")
        with package.extractfile(member) as library_file:
            destination.write_bytes(library_file.read())

    architectures = subprocess.check_output(["/usr/bin/lipo", "-archs", destination], text=True).split()
    if not {"arm64", "x86_64"}.issubset(architectures):
        raise ValueError(f"{LIBRARY} needs arm64 and x86_64, got {' '.join(architectures)}")


def prepare(destination):
    build_native()
    with tempfile.TemporaryDirectory(dir=destination.parent) as work:
        staged = Path(work) / LIBRARY
        try:
            stage_library(staged)
        except PREPARE_ERRORS as error:
            # MyGo skips compilation for matching sources even if its local archive is gone.
            print(f"==> Rebuilding the Remotehost archive ({error})", flush=True)
            build_native(force=True)
            stage_library(staged)
        staged.replace(destination)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("destination", type=Path)
    args = parser.parse_args()
    print("==> Preparing the universal Remotehost dylib", flush=True)
    try:
        prepare(args.destination)
    except PREPARE_ERRORS as error:
        sys.exit(f"error: could not prepare the universal Remotehost dylib: {error}")
    print("==> Verified Remotehost architectures arm64 and x86_64", flush=True)
