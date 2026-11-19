#!/usr/bin/env python3
"""Serve the private mobile build archive or publish packages from build/."""

import argparse
import hashlib
import html
import http.server
import itertools
import os
import plistlib
import re
import subprocess
import tempfile
import urllib.parse
import zipfile
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path

ARCHIVE = ".local/share/kong-mobile-downloads/artifacts"
MOUNT = "/kong-downloads"
PACKAGE_TYPES = {".ipa": "iOS IPA", ".apk": "Android APK", ".aab": "Android AAB"}
PACKAGE_NAME = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9._+() -]*\.(ipa|apk|aab)$", re.I)
ARTIFACT_ID = re.compile(r"[0-9a-f]{64}")
VERSION = re.compile(r"(?<!\d)\d+\.\d+(?:\.\d+)*(?:-[0-9a-zA-Z]+(?:\.[0-9a-zA-Z]+)*)?")


@dataclass(frozen=True)
class Package:
    key: str
    path: Path
    version: str
    size: int
    modified: float
    ios: dict

    @property
    def kind(self):
        return PACKAGE_TYPES[self.path.suffix.lower()]

    @property
    def download_name(self):
        name = self.path.name
        if self.path.stem.lower() == "kong" or name.lower().startswith("kong-"):
            return "Kong" + name[4:]
        return name


def catalog(root):
    packages = []
    for folder in root.iterdir():
        if not ARTIFACT_ID.fullmatch(folder.name) or folder.is_symlink() or not folder.is_dir():
            continue
        for path in folder.iterdir():
            if not PACKAGE_NAME.fullmatch(path.name) or path.is_symlink() or not path.is_file():
                continue
            ios = {}
            stat = path.stat()
            if path.suffix.lower() == ".ipa":
                try:
                    with zipfile.ZipFile(path) as archive:
                        info = next(p for p in archive.namelist() if re.fullmatch(r"Payload/[^/]+\.app/Info\.plist", p))
                        ios = plistlib.loads(archive.read(info))
                except (OSError, ValueError, StopIteration, zipfile.BadZipFile, plistlib.InvalidFileException):
                    continue
                if not ios.get("CFBundleIdentifier") or not ios.get("CFBundleVersion"):
                    continue
            match = VERSION.search(path.stem)
            version = str(ios.get("CFBundleShortVersionString") or (match.group() if match else "Unversioned"))
            packages.append(Package(folder.name, path, version, stat.st_size, stat.st_mtime, ios))

    def order(pkg):
        version, _, prerelease = pkg.version.partition("-")
        parts = version.split(".")
        numbers = tuple(map(int, parts)) if all(p.isdecimal() for p in parts) else ()
        return numbers, not prerelease, pkg.version, pkg.modified

    return sorted(packages, key=order, reverse=True)


def package_url(pkg, action):
    name = pkg.path.name + ".plist" if action == "manifest" else pkg.path.name
    return f"{MOUNT}/{action}/{pkg.key}/{urllib.parse.quote(name)}"


def install_manifest(pkg, origin):
    return plistlib.dumps({
        "items": [{
            "assets": [{"kind": "software-package", "url": origin + package_url(pkg, "file")}],
            "metadata": {
                "bundle-identifier": pkg.ios["CFBundleIdentifier"],
                "bundle-version": str(pkg.ios["CFBundleVersion"]),
                "kind": "software",
                "title": pkg.ios.get("CFBundleDisplayName") or "Kong",
            },
        }],
    })


def index_page(packages, origin):
    escape = html.escape
    sections = []
    for version, group in itertools.groupby(packages, lambda pkg: pkg.version):
        rows = []
        for pkg in group:
            link = escape(package_url(pkg, "file"), quote=True)
            if pkg.ios:
                manifest = origin + package_url(pkg, "manifest")
                uri = "itms-services://?action=download-manifest&url=" + urllib.parse.quote(manifest, safe="")
                actions = (f'<a class="primary" href="{escape(uri, quote=True)}">Install</a>'
                           f'<a href="{link}">Download IPA</a>')
            else:
                suffix = pkg.path.suffix[1:].upper()
                actions = f'<a class="primary" href="{link}">Download {suffix}</a>'
            details = [
                f"{pkg.size / (1024 * 1024):.1f} MB",
                datetime.fromtimestamp(pkg.modified).strftime("%Y-%m-%d %H:%M"),
            ]
            if pkg.ios:
                details.append("Build " + str(pkg.ios["CFBundleVersion"]))
            rows.append(
                f'<article><div class="detail"><strong>{escape(pkg.kind)}</strong>'
                f'<div class="file">{escape(pkg.download_name)}</div><small>{escape(" · ".join(details))}</small>'
                f'</div><div class="actions">{actions}</div></article>'
            )
        sections.append(f'<section><h2>{escape(version)}</h2>{"".join(rows)}</section>')
    listing = "".join(sections) or "<p>No mobile builds yet.</p>"
    return f"""<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow"><meta name="color-scheme" content="light dark">
<title>Kong Mobile Downloads</title>
<style>
:root {{color-scheme:light dark;--canvas:#f4f5f8;--surface:#fff;--ink:#202432;--muted:#555d6f;--line:#dde1eb;--accent:#304eae}}
@media(prefers-color-scheme:dark) {{:root {{--canvas:#12151d;--surface:#1e2430;--ink:#f0f2f9;--muted:#b1bacc;--line:#343d50;--accent:#395ac2}}}}
* {{box-sizing:border-box}}
body {{margin:0;background:var(--canvas);color:var(--ink);font:16px/1.45 -apple-system,BlinkMacSystemFont,system-ui,sans-serif}}
main {{max-width:660px;margin:auto;padding:42px 18px}}
h1 {{font-size:30px;letter-spacing:-.03em;margin:0 0 26px}}
h2 {{font-size:19px;margin:24px 0 10px}}
section article {{display:flex;align-items:center;justify-content:space-between;gap:12px;background:var(--surface);border:1px solid var(--line);border-radius:12px;padding:14px;margin:8px 0}}
.detail {{min-width:0}}
.file {{overflow-wrap:anywhere;font-size:14px}}
small {{color:var(--muted)}}
.actions {{display:flex;align-items:center;gap:6px;flex-wrap:wrap;flex-shrink:0}}
a {{display:inline-flex;align-items:center;min-height:44px;text-decoration:none;white-space:nowrap;color:var(--ink);border:1px solid var(--line);border-radius:8px;padding:0 12px;font-size:14px}}
a.primary {{background:var(--accent);border-color:var(--accent);color:white;font-weight:600}}
@media(max-width:420px) {{section article {{align-items:flex-start;flex-direction:column}}}}
</style>
</head>
<body><main><h1>Kong Mobile Downloads</h1>{listing}</main></body>
</html>""".encode()


class Downloads(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.respond(send_body=True)

    def do_HEAD(self):
        self.respond(send_body=False)

    def respond(self, send_body):
        path = urllib.parse.unquote(urllib.parse.urlsplit(self.path).path)
        if path == MOUNT or path.startswith(MOUNT + "/"):
            path = path[len(MOUNT):]
        parts = path.strip("/").split("/")
        packages = catalog(self.server.archive)
        if parts == [""]:
            self.send_bytes(index_page(packages, self.server.origin), "text/html; charset=utf-8", send_body)
            return
        if len(parts) != 3:
            self.send_error(404)
            return
        action, key, filename = parts
        if action == "manifest":
            if not filename.endswith(".plist"):
                self.send_error(404)
                return
            filename = filename.removesuffix(".plist")
        pkg = next((p for p in packages if p.key == key and p.path.name == filename), None)
        if pkg is None:
            self.send_error(404)
        elif action == "manifest" and pkg.ios:
            self.send_bytes(install_manifest(pkg, self.server.origin), "text/xml", send_body)
        elif action == "file":
            self.send_file(pkg, send_body)
        else:
            self.send_error(404)

    def send_asset_headers(self, mime, size, status=200):
        self.send_response(status)
        self.send_header("Content-Type", mime)
        self.send_header("Content-Length", str(size))
        self.send_header("Cache-Control", "private, no-store")
        self.send_header("X-Content-Type-Options", "nosniff")

    def send_bytes(self, data, mime, send_body):
        self.send_asset_headers(mime, len(data))
        self.end_headers()
        if send_body:
            self.wfile.write(data)

    def send_file(self, pkg, send_body):
        with pkg.path.open("rb") as stream:
            start, end = 0, pkg.size - 1
            requested = self.headers_in_range()
            if requested:
                first, last = requested.groups()
                if first:
                    start = int(first)
                    end = min(end, int(last)) if last else end
                else:
                    start = max(0, pkg.size - int(last)) if last else pkg.size
                if start > end:
                    self.send_response(416)
                    self.send_header("Content-Range", f"bytes */{pkg.size}")
                    self.send_header("Content-Length", "0")
                    self.end_headers()
                    return
            length = end - start + 1
            self.send_asset_headers("application/octet-stream", length, 206 if requested else 200)
            self.send_header("Accept-Ranges", "bytes")
            self.send_header("Content-Disposition", f'attachment; filename="{pkg.download_name}"')
            if requested:
                self.send_header("Content-Range", f"bytes {start}-{end}/{pkg.size}")
            self.end_headers()
            if send_body:
                stream.seek(start)
                try:
                    while length:
                        chunk = stream.read(min(length, 256 * 1024))
                        if not chunk:
                            break
                        self.wfile.write(chunk)
                        length -= len(chunk)
                except (BrokenPipeError, ConnectionResetError):
                    pass

    def headers_in_range(self):
        return re.fullmatch(r"bytes=(\d{0,18})-(\d{0,18})", self.headers.get("Range", ""))

    def log_message(self, fmt, *args):
        pass


def publish(build_dir, files, local_archive, remote):
    if not files:
        files = sorted(p for p in build_dir.rglob("*") if not any(part.endswith(".staging")
                       for part in p.relative_to(build_dir).parts))
    files = [p for p in files if PACKAGE_NAME.fullmatch(p.name) and p.is_file()]
    if not files:
        raise SystemExit(f"No IPA, APK or AAB packages in {build_dir}")
    with tempfile.TemporaryDirectory(prefix="kong-mobile-publish.") as directory:
        stage = Path(directory)
        for index, file in enumerate(files):
            snapshot = stage / str(index)
            with file.open("rb") as original, snapshot.open("wb") as copy:
                before = os.fstat(original.fileno())
                digest = hashlib.sha256()
                for chunk in iter(lambda: original.read(1024 * 1024), b""):
                    digest.update(chunk)
                    copy.write(chunk)
                after = os.fstat(original.fileno())
                if (before.st_size, before.st_mtime_ns) != (after.st_size, after.st_mtime_ns):
                    raise SystemExit(f"Package is still being written: {file}")
            if not zipfile.is_zipfile(snapshot):
                raise SystemExit(f"Package is incomplete or invalid: {file}")
            folder = stage / "artifacts" / digest.hexdigest()
            folder.parent.mkdir(exist_ok=True)
            folder.mkdir(exist_ok=True)
            os.utime(snapshot, ns=(before.st_atime_ns, before.st_mtime_ns))
            snapshot.replace(folder / file.name)
        if local_archive is None:
            if not remote:
                raise SystemExit("set --remote or KONG_MOBILE_HOST, or pass --local-archive")
            ssh = ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5"]
            subprocess.run([*ssh, remote, f"umask 077; mkdir -p ~/{ARCHIVE}"], check=True)
            destination = ["-e", " ".join(ssh), "--rsync-path=umask 077 && /usr/bin/rsync"]
            archive_path = f"{remote}:~/{ARCHIVE}/"
        else:
            local_archive.mkdir(parents=True, exist_ok=True)
            destination = []
            archive_path = str(local_archive) + "/"
        subprocess.run([
            "/usr/bin/rsync", "-rt", "--ignore-existing", "--timeout=45", *destination,
            str(stage / "artifacts") + "/", archive_path,
        ], check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    serve = commands.add_parser("serve")
    serve.add_argument("--origin", required=True)
    serve.add_argument("--port", type=int, default=51183)
    serve.add_argument("--archive", type=Path, default=Path.home() / ARCHIVE)
    upload = commands.add_parser("publish")
    upload.add_argument("build_dir", type=Path, nargs="?", default=Path(__file__).resolve().parent.parent / "build")
    upload.add_argument("--file", type=Path, action="append", default=[])
    upload.add_argument("--local-archive", type=Path)
    upload.add_argument("--remote", default=os.environ.get("KONG_MOBILE_HOST"),
                        help="SSH destination for the archive host (or set KONG_MOBILE_HOST)")
    args = parser.parse_args()
    if args.command == "publish":
        publish(args.build_dir, args.file, args.local_archive, args.remote)
        return
    with http.server.ThreadingHTTPServer(("127.0.0.1", args.port), Downloads) as server:
        server.archive = args.archive
        server.origin = args.origin.rstrip("/")
        server.serve_forever()


if __name__ == "__main__":
    main()
