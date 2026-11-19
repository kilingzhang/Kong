#!/usr/bin/env python3
"""Build, replace, and restart the local Kong installation."""

import argparse
import ctypes
import fcntl
import os
from pathlib import Path
import plistlib
import shutil
import signal
import subprocess
import sys
import tempfile
import time


APP = Path("/Applications/Kong.app")
REPO = Path(__file__).resolve().parents[1]
EXECUTABLE = "Contents/MacOS/Kong"
CORE = "Contents/Frameworks/libKongCore.dylib"
PROFILE = "Contents/embedded.provisionprofile"
HELPER_APP = "Contents/Resources/KongServer/Kong Server.app"
HELPER_EXE = f"{HELPER_APP}/Contents/MacOS/kong"
HELPER_ICON = f"{HELPER_APP}/Contents/Resources/AppIcon.icns"
HELPER_PLIST = f"{HELPER_APP}/Contents/Info.plist"


def run(*args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def signing_info(bundle, identifier="app.kong"):
    output = run("/usr/bin/codesign", "-dv", "--verbose=4", bundle,
                 capture_output=True, text=True).stderr
    info = {}
    for line in output.splitlines():
        key, _, value = line.partition("=")
        info.setdefault(key, value)
    if (info.get("Identifier") != identifier or not info.get("TeamIdentifier")
            or not info.get("Authority", "").startswith("Developer ID Application: ")):
        raise RuntimeError(f"Expected {identifier} signed with a Developer ID Application identity at {bundle}")
    return info


def file_identity(path):
    stat = path.stat()
    return stat.st_dev, stat.st_ino


def kong_env():
    overrides = {
        "KONG_SERVER", "KONG_SERVER_SOCK", "KONG_STATE_DIR", "KONG_SERVER_READY_PATH",
        "KONG_PREFERENCES_PATH", "KONG_USER_DATA_DIR", "KONG_ACTIVE_SLOT", "MYGO_AUTOMATION",
    }
    return {key: value for key, value in os.environ.items() if key not in overrides}


def verify_candidate(bundle, installed_info, needs_profile):
    run("/usr/bin/codesign", "--verify", "--deep", "--strict", bundle)
    if signing_info(bundle)["TeamIdentifier"] != installed_info["TeamIdentifier"]:
        raise RuntimeError("The candidate and the installed Kong have different signing teams")
    with (bundle / "Contents/Info.plist").open("rb") as file:
        info = plistlib.load(file)
    if (info.get("CFBundleExecutable") != "Kong" or info.get("KongWithE2E") is not False
            or not info.get("KongSourceSHA256")
            or not all((bundle / name).is_file() for name in (EXECUTABLE, CORE, "Contents/Helpers/kong",
                                                               HELPER_EXE, HELPER_ICON, HELPER_PLIST))):
        raise RuntimeError("Expected a complete, non-E2E Kong bundle from build-creation-bundle.sh")
    helper_info = signing_info(bundle / HELPER_APP, "app.kong.server")
    if helper_info["TeamIdentifier"] != installed_info["TeamIdentifier"]:
        raise RuntimeError("The bundled Kong Server helper has a different signing team")
    with (bundle / HELPER_PLIST).open("rb") as file:
        helper_plist = plistlib.load(file)
    if helper_plist.get("CFBundleIconFile") != "AppIcon.icns":
        raise RuntimeError("The bundled Kong Server helper does not declare its app icon")
    if needs_profile and not (bundle / PROFILE).is_file():
        raise RuntimeError("The installed Kong has an iCloud profile. Set KONG_PROVISION_PROFILE for the new build")
    return info


def build_bundle(workspace, identity, test_pattern):
    files = run("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard",
                cwd=REPO, capture_output=True).stdout
    files = [path for path in set(files.split(b"\0")) if path and os.path.lexists(REPO / os.fsdecode(path))]
    run("rsync", "-a", "--from0", "--files-from=-", f"{REPO}/", f"{workspace}/",
        input=b"\0".join(sorted(files)) + b"\0")
    env = kong_env()
    env["GOWORK"] = "off"
    profile = REPO / "script/Kong.provisionprofile"
    if profile.is_file():
        env.setdefault("KONG_PROVISION_PROFILE", str(profile))
    if env.get("KONG_PROVISION_PROFILE"):
        env["KONG_PROVISION_PROFILE"] = str((Path.cwd() / Path(env["KONG_PROVISION_PROFILE"]).expanduser()).resolve())
    bundle = Path("build/darwin-arm64/Kong.app")
    run("go", "tool", "mygo", "i18n", "check", ".", cwd=workspace, env=env)
    run("./script/build-creation-bundle.sh", "--release", "--sign", identity, "--out", bundle,
        cwd=workspace, env=env)
    run("go", "tool", "mygo", "vet", ".", cwd=workspace, env=env)
    if test_pattern is not None:
        with tempfile.TemporaryDirectory(prefix="tests-", dir=workspace) as directory:
            path = Path(directory)
            test_env = dict(env, CI="true", KONG_LIVE_PREVIEW="0", KONG_STATE_DIR=str(path / "state"),
                            KONG_PREFERENCES_PATH=str(path / "preferences.json"))
            run("./script/test.sh", ".", "-run", test_pattern, cwd=workspace, env=test_env)
    return workspace / bundle


def app_pids(bundle):
    executable = str(bundle / EXECUTABLE)
    rows = run("/bin/ps", "-ww", "-axo", "pid=,args=", capture_output=True, text=True).stdout.splitlines()
    pids = set()
    for row in rows:
        pid, _, command = row.strip().partition(" ")
        command = command.lstrip()
        if command == executable or command.startswith(executable + " "):
            mode = command[len(executable):].split(maxsplit=1)
            if not mode or mode[0] not in {"server", "api", "plugin", "creation", "inspect"}:
                pids.add(int(pid))
    return pids


def wait_for(predicate, seconds):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        if result := predicate():
            return result
        time.sleep(0.25)
    return None


def stop_app(bundle):
    for sig in (signal.SIGTERM, signal.SIGKILL):
        for pid in app_pids(bundle):
            try:
                os.kill(pid, sig)
            except ProcessLookupError:
                pass
        if wait_for(lambda: not app_pids(bundle), 4):
            return
    raise RuntimeError(f"Kong did not exit at {bundle}")


def start_app(bundle):
    run("/usr/bin/open", "-a", bundle, env=kong_env())


def running_core(bundle):
    for pid in app_pids(bundle):
        files = subprocess.run(["/usr/sbin/lsof", "-a", "-p", str(pid), "-d", "txt", "-Fn"],
                               capture_output=True, text=True).stdout.splitlines()
        if any(line.startswith("n") and line.endswith("/libKongCore.dylib") for line in files):
            return pid
    return None


def swap_bundles(left, right):
    # Darwin's renameatx_np can exchange two populated directories atomically.
    swap = ctypes.CDLL(None, use_errno=True).renameatx_np
    swap.argtypes = [ctypes.c_int, ctypes.c_char_p, ctypes.c_int, ctypes.c_char_p, ctypes.c_uint]
    swap.restype = ctypes.c_int
    at_fdcwd, rename_swap = -2, 0x00000002
    if swap(at_fdcwd, os.fsencode(left), at_fdcwd, os.fsencode(right), rename_swap):
        errno = ctypes.get_errno()
        raise OSError(errno, f"Could not exchange Kong bundles: {os.strerror(errno)}")


def install_bundle(app, candidate, original_id, installed_info):
    def check_current():
        if file_identity(app) != original_id or signing_info(app)["CDHash"] != installed_info["CDHash"]:
            raise RuntimeError("The installed Kong changed during the build. Run the installer again")

    check_current()
    # Stage beside the installed app so the swap works even when the build lives on another disk.
    stage = Path(tempfile.mkdtemp(prefix=".kong-install-", dir=app.parent))
    staged_app = stage / "Kong.app"
    keep_stage = False
    try:
        run("/usr/bin/ditto", candidate, staged_app)
        info = verify_candidate(staged_app, installed_info, (app / PROFILE).is_file())
        check_current()
        was_running = bool(app_pids(app))
        try:
            stop_app(app)
            check_current()
            swap_bundles(app, staged_app)
            start_app(app)
            pid = wait_for(lambda: running_core(app), 25)
            if pid is None:
                raise RuntimeError("Kong failed to load its core after launch")
            print(f"Installed Kong {info['CFBundleShortVersionString']} at {app} (PID {pid})")
            print(f"Installed source SHA-256: {info['KongSourceSHA256']}")
        except (Exception, KeyboardInterrupt):
            if file_identity(staged_app) == original_id:
                try:
                    stop_app(app)
                    swap_bundles(app, staged_app)
                except (Exception, KeyboardInterrupt):
                    keep_stage = True
                    print(f"The previous bundle is available at {staged_app}", file=sys.stderr)
                    raise
                print("Restored the previous signed Kong bundle", file=sys.stderr)
            if was_running and not app_pids(app):
                start_app(app)
            raise
    finally:
        if not keep_stage:
            shutil.rmtree(stage)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sign", default=os.environ.get("KONG_SIGN_IDENTITY"),
                        help="Developer ID Application identity. Defaults to the installed Kong's signer")
    parser.add_argument("--test", metavar="REGEX", help="run matching Kong tests before replacing the app")
    args = parser.parse_args()
    if sys.platform != "darwin" or not APP.is_dir() or APP.is_symlink():
        parser.error(f"an existing macOS installation at {APP} is required")

    try:
        # A stable directory lock serializes instances of this installer and leaves no lock file.
        directory_fd = os.open(APP.parent, os.O_RDONLY)
        try:
            try:
                fcntl.flock(directory_fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                raise RuntimeError("Another Kong installation is in progress") from None
            original_id = file_identity(APP)
            installed_info = signing_info(APP)
            identity = args.sign or installed_info["Authority"]
            with tempfile.TemporaryDirectory(prefix=".kong-daily-", dir=Path.home()) as directory:
                candidate = build_bundle(Path(directory), identity, args.test)
                install_bundle(APP, candidate, original_id, installed_info)
        finally:
            os.close(directory_fd)
    except (OSError, RuntimeError, subprocess.CalledProcessError, KeyboardInterrupt) as error:
        parser.exit(1, f"Could not install Kong: {error}\n")


if __name__ == "__main__":
    main()
