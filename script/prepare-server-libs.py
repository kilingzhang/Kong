#!/usr/bin/env python3
"""Stage the verified universal Swift libraries that the server links, for a bundle build."""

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
PREPARE_ERRORS = (OSError, ValueError, KeyError, EOFError, tarfile.TarError,
                  subprocess.CalledProcessError)


def server_modules():
    """The Swift modules that the server links, by library name.

    The bundle build stages Applecloud from the app, which links it too.
    """
    out = subprocess.check_output(["go", "list", "-deps", "-f", "{{.Dir}}", "./cmd/kong"], cwd=REPO_ROOT, text=True,
                                  env=dict(os.environ, GOWORK="off", GOOS="darwin", GOARCH="arm64", CGO_ENABLED="0"))
    modules = {}
    for line in out.splitlines():
        package = Path(line)
        if REPO_ROOT not in package.parents or not (package / "swift/Package.swift").is_file():
            continue
        name = re.search(r'name: "(\w+)"', (package / "swift/Package.swift").read_text()).group(1)
        if name != "Applecloud":
            modules[name] = package
    if not {"Remotehost", "Screenwatch"}.issubset(modules):
        raise ValueError(f"the server links only {sorted(modules)}")
    return modules


def build_native(package, force=False):
    command = ["go", "tool", "mygo", "native", "build", "-target",
               "darwin-arm64,darwin-amd64", "-lang", "swift"]
    if force:
        command.append("-force")
    subprocess.run([*command, str(package.relative_to(REPO_ROOT))], cwd=REPO_ROOT,
                   env=dict(os.environ, GOWORK="off"), check=True)


def stage_library(name, package, destination):
    manifest = json.loads((package / "mygo-plugin.json").read_text())
    library = next((lib for lib in manifest["libraries"] if lib["name"] == name), {})
    digest = library.get("files", {}).get("darwin-universal", {}).get("sha256", "")
    if not re.fullmatch(r"[0-9a-f]{64}", digest):
        raise ValueError(f"MyGo's {name} manifest has no valid darwin-universal SHA-256")

    archive = REPO_ROOT / ".mygo/native/release" / f"{name}-darwin-universal-{digest[:12]}.tar.gz"
    data = archive.read_bytes()
    if hashlib.sha256(data).hexdigest() != digest:
        raise ValueError(f"SHA-256 mismatch for {archive}")
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as package_file:
        member = package_file.getmember(destination.name)
        if not member.isfile():
            raise ValueError(f"{archive} does not contain a regular {destination.name}")
        with package_file.extractfile(member) as library_file:
            destination.write_bytes(library_file.read())

    architectures = subprocess.check_output(["/usr/bin/lipo", "-archs", destination], text=True).split()
    if not {"arm64", "x86_64"}.issubset(architectures):
        raise ValueError(f"{destination.name} needs arm64 and x86_64, got {' '.join(architectures)}")


def prepare(name, package, directory):
    library = f"lib{name}.dylib"
    build_native(package)
    with tempfile.TemporaryDirectory(dir=directory.parent) as work:
        staged = Path(work) / library
        try:
            stage_library(name, package, staged)
        except PREPARE_ERRORS as error:
            # MyGo skips compilation for matching sources even if its local archive is gone.
            print(f"==> Rebuilding the {name} archive ({error})", flush=True)
            build_native(package, force=True)
            stage_library(name, package, staged)
        staged.replace(directory / library)
    print(f"==> Verified {name} architectures arm64 and x86_64", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    args = parser.parse_args()
    args.directory = args.directory.resolve()
    args.directory.mkdir(parents=True, exist_ok=True)
    print("==> Preparing the server's universal Swift libraries", flush=True)
    try:
        for name, package in sorted(server_modules().items()):
            prepare(name, package, args.directory)
    except PREPARE_ERRORS as error:
        sys.exit(f"error: could not prepare the server's libraries: {error}")
