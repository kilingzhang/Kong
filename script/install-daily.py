#!/usr/bin/env python3
"""Build, replace, and restart the local Kong installation."""

import argparse
import ctypes
import fcntl
import json
import os
from pathlib import Path
import plistlib
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from urllib.parse import unquote, urlparse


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


def code_entitlements(bundle):
    result = run("/usr/bin/codesign", "-d", "--entitlements", ":-", bundle,
                 capture_output=True)
    if not result.stdout.strip():
        raise RuntimeError(f"Expected signed entitlements at {bundle}")
    return plistlib.loads(result.stdout)


def file_identity(path):
    stat = path.stat()
    return stat.st_dev, stat.st_ino


def kong_env():
    overrides = {
        "KONG_SERVER", "KONG_SERVER_SOCK", "KONG_STATE_DIR", "KONG_SERVER_READY_PATH",
        "KONG_CLI_INSTALL_HOME", "KONG_CLI_TARGET_BIN",
        "KONG_PREFERENCES_PATH", "KONG_USER_DATA_DIR", "KONG_ACTIVE_SLOT",
        "KONG_SERVER_APP_PATH", "MYGO_AUTOMATION", "MYGO_NATIVE_APPLECLOUD",
        "MYGO_NATIVE_REMOTEHOST", "MYGO_GHOSTTY_VT",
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
    if not str(info.get("NSMicrophoneUsageDescription", "")).strip():
        raise RuntimeError("The candidate Kong.app does not explain microphone access")
    if not str(info.get("NSCameraUsageDescription", "")).strip():
        raise RuntimeError("The candidate Kong.app does not explain camera access")
    if not str(info.get("NSLocalNetworkUsageDescription", "")).strip():
        raise RuntimeError("The candidate Kong.app does not explain local network access")
    if "_kong._tcp" not in info.get("NSBonjourServices", []):
        raise RuntimeError("The candidate Kong.app does not declare the _kong._tcp Bonjour service")
    helper_info = signing_info(bundle / HELPER_APP, "app.kong.server")
    if helper_info["TeamIdentifier"] != installed_info["TeamIdentifier"]:
        raise RuntimeError("The bundled Kong Server helper has a different signing team")
    with (bundle / HELPER_PLIST).open("rb") as file:
        helper_plist = plistlib.load(file)
    if helper_plist.get("CFBundleIconFile") != "AppIcon.icns":
        raise RuntimeError("The bundled Kong Server helper does not declare its app icon")
    if helper_plist.get("CFBundleExecutable") != "kong":
        raise RuntimeError("The bundled Kong Server helper has the wrong executable")
    if helper_plist.get("CFBundlePackageType") != "APPL":
        raise RuntimeError("The bundled Kong Server helper is not an application bundle")
    if helper_plist.get("LSUIElement") is not True:
        raise RuntimeError("The bundled Kong Server helper must stay out of the Dock")
    if helper_plist.get("NSPrincipalClass") != "NSApplication":
        raise RuntimeError("The bundled Kong Server helper does not declare NSPrincipalClass=NSApplication")
    if not str(helper_plist.get("NSLocalNetworkUsageDescription", "")).strip():
        raise RuntimeError("The bundled Kong Server helper does not explain local network access")
    if "_kong._tcp" not in helper_plist.get("NSBonjourServices", []):
        raise RuntimeError("The bundled Kong Server helper does not declare the _kong._tcp Bonjour service")
    owner_entitlements = code_entitlements(bundle)
    helper_entitlements = code_entitlements(bundle / HELPER_APP)
    app_id = owner_entitlements.get("com.apple.application-identifier")
    if not app_id or not app_id.startswith(installed_info["TeamIdentifier"] + "."):
        raise RuntimeError("The candidate Kong.app has an invalid application identifier")
    for key in (
        "com.apple.application-identifier",
        "com.apple.developer.team-identifier",
        "com.apple.developer.ubiquity-kvstore-identifier",
    ):
        if helper_entitlements.get(key) != owner_entitlements.get(key):
            raise RuntimeError(f"The bundled Kong Server helper has a different {key}")
    if helper_entitlements.get("com.apple.developer.icloud-container-identifiers") != owner_entitlements.get(
            "com.apple.developer.icloud-container-identifiers"):
        raise RuntimeError("The bundled Kong Server helper has different iCloud containers")
    if app_id not in helper_entitlements.get("keychain-access-groups", []):
        raise RuntimeError("The bundled Kong Server helper cannot share Kong.app keychain access")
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


def dock_tile_matches(tile, bundle_id, app_path):
    data = tile.get("tile-data") if isinstance(tile, dict) else None
    if not isinstance(data, dict):
        return False
    if bundle_id and data.get("bundle-identifier") == bundle_id:
        return True
    file_data = data.get("file-data")
    url_str = file_data.get("_CFURLString", "") if isinstance(file_data, dict) else ""
    if url_str:
        parsed = urlparse(url_str)
        if parsed.scheme.lower() == "file" and parsed.path:
            tile_path = os.path.normpath(unquote(parsed.path))
            if tile_path.lower() == os.path.normpath(str(app_path)).lower():
                return True
    return False


def prune_duplicate_dock_recent_apps(bundle_id, app_path):
    """Remove duplicate (or pinned-redundant) Dock recent-apps entries only when present."""
    try:
        exported = subprocess.run(
            ["/usr/bin/defaults", "export", "com.apple.dock", "-"],
            check=True,
            capture_output=True,
        ).stdout
        dock = plistlib.loads(exported)
    except (OSError, subprocess.CalledProcessError, plistlib.InvalidFileException):
        return
    recent = dock.get("recent-apps")
    if not isinstance(recent, list) or not recent:
        return
    persistent = dock.get("persistent-apps")
    pinned = isinstance(persistent, list) and any(
        dock_tile_matches(tile, bundle_id, app_path) for tile in persistent
    )
    matched = [i for i, tile in enumerate(recent) if dock_tile_matches(tile, bundle_id, app_path)]
    if not matched or (not pinned and len(matched) <= 1):
        return

    target_norm = os.path.normpath(str(app_path)).lower()

    def sort_key(idx):
        data = recent[idx].get("tile-data", {})
        file_data = data.get("file-data", {})
        parsed = urlparse(file_data.get("_CFURLString", "")) if isinstance(file_data, dict) else None
        path_match = 1 if (parsed and parsed.scheme.lower() == "file"
                           and os.path.normpath(unquote(parsed.path)).lower() == target_norm) else 0
        mod_date = data.get("file-mod-date", 0)
        return (path_match, mod_date if isinstance(mod_date, int) else 0, idx)

    keep_idx = None if pinned else max(matched, key=sort_key)
    updated = [
        tile for i, tile in enumerate(recent)
        if i == keep_idx or not dock_tile_matches(tile, bundle_id, app_path)
    ]
    if len(updated) == len(recent):
        return
    xml_payload = plistlib.dumps(updated, fmt=plistlib.FMT_XML).decode("utf-8")
    try:
        subprocess.run(
            ["/usr/bin/defaults", "write", "com.apple.dock", "recent-apps", xml_payload],
            check=True,
        )
        subprocess.run(["/usr/bin/killall", "Dock"], check=False)
    except (OSError, subprocess.CalledProcessError):
        pass


def install_bundle(app, candidate, original_id, installed_info):
    app_contents = app / "Contents"
    original_contents_id = file_identity(app_contents)

    def check_current():
        if (file_identity(app) != original_id
                or file_identity(app_contents) != original_contents_id
                or signing_info(app)["CDHash"] != installed_info["CDHash"]):
            raise RuntimeError("The installed Kong changed during the build. Run the installer again")

    check_current()
    # Stage beside the installed app so the swap works even when the build lives on another disk.
    stage = Path(tempfile.mkdtemp(prefix=".kong-install-", dir=app.parent))
    staged_app = stage / "Kong.app"
    staged_contents = staged_app / "Contents"
    keep_stage = False
    try:
        run("/usr/bin/ditto", candidate, staged_app)
        info = verify_candidate(staged_app, installed_info, (app / PROFILE).is_file())
        check_current()
        was_running = bool(app_pids(app))
        try:
            stop_app(app)
            check_current()
            # Swap Contents in-place so Kong.app keeps its directory inode and Dock recent-apps bookmark.
            swap_bundles(app_contents, staged_contents)
            os.utime(app, None)
            prune_duplicate_dock_recent_apps("app.kong", app)
            start_app(app)
            pid = wait_for(lambda: running_core(app), 25)
            if pid is None:
                raise RuntimeError("Kong failed to load its core after launch")
            print(f"Installed Kong {info['CFBundleShortVersionString']} at {app} (PID {pid})")
            print(f"Installed source SHA-256: {info['KongSourceSHA256']}")
        except (Exception, KeyboardInterrupt):
            if file_identity(staged_contents) == original_contents_id:
                try:
                    stop_app(app)
                    swap_bundles(app_contents, staged_contents)
                    os.utime(app, None)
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


def sync_mesh(bundle, hosts, force=False, no_relaunch=False):
    helper = bundle / "Contents/Helpers/kong"
    if not helper.is_file():
        raise RuntimeError(f"Expected kong helper at {helper}")
    cmd = [str(helper), "update", "push", "--bundle", str(bundle)]
    for host in hosts or []:
        cmd.extend(["--host", host])
    if force:
        cmd.append("--force")
    if no_relaunch:
        cmd.append("--no-relaunch")
    run(*cmd, env=kong_env())


def devicectl_env(base=None):
    env = dict(base if base is not None else kong_env())
    if env.get("DEVELOPER_DIR"):
        return env
    probe = subprocess.run(["/usr/bin/xcrun", "--find", "devicectl"], env=env,
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    if probe.returncode == 0:
        return env
    for candidate in ("/Applications/Xcode.app/Contents/Developer", "/Applications/Xcode-beta.app/Contents/Developer"):
        if Path(candidate).is_dir():
            env["DEVELOPER_DIR"] = candidate
            break
    return env


def connected_ios_devices(explicit=None):
    env = devicectl_env()
    with tempfile.NamedTemporaryFile(prefix="kong-devicectl-", suffix=".json", delete=False) as tmp:
        out_path = Path(tmp.name)
    try:
        run("/usr/bin/xcrun", "devicectl", "list", "devices", "--json-output", str(out_path),
            capture_output=True, env=env)
        payload = json.loads(out_path.read_text())
    finally:
        out_path.unlink(missing_ok=True)
    devices = []
    wanted = {item.strip().lower() for item in (explicit or []) if item.strip()}
    for dev in payload.get("result", {}).get("devices", []):
        hp = dev.get("hardwareProperties", {})
        cp = dev.get("connectionProperties", {})
        dp = dev.get("deviceProperties", {})
        # Older iPadOS builds omit hardwareProperties.reality for physical devices,
        # so exclude simulators explicitly instead of requiring "physical".
        if hp.get("platform") != "iOS" or hp.get("reality") == "simulated" or cp.get("transportType") == "sameMachine":
            continue
        if cp.get("pairingState") != "paired":
            continue
        transport = cp.get("transportType", "")
        tunnel = cp.get("tunnelState", "")
        if tunnel not in ("connected", "available") and transport not in ("wired", "localNetwork"):
            continue
        udid = hp.get("udid") or dev.get("identifier", "")
        name = dp.get("name") or hp.get("marketingName") or udid
        if wanted and udid.lower() not in wanted and name.lower() not in wanted:
            continue
        devices.append((udid, name, hp.get("marketingName") or "iOS"))
    return devices


def stage_workspace(workspace):
    files = run("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard",
                cwd=REPO, capture_output=True).stdout
    files = [path for path in set(files.split(b"\0")) if path and os.path.lexists(REPO / os.fsdecode(path))]
    run("rsync", "-a", "--from0", "--files-from=-", f"{REPO}/", f"{workspace}/",
        input=b"\0".join(sorted(files)) + b"\0")


def helper_supports_ios_push(helper):
    if not helper.is_file():
        return False
    res = subprocess.run([str(helper), "update", "push", "--help"], capture_output=True, text=True, env=kong_env())
    return "--ios-app" in (res.stdout + res.stderr)


def resolve_ios_push_helper(workspace, env):
    installed = APP / "Contents/Helpers/kong"
    if helper_supports_ios_push(installed):
        return installed
    built = workspace / "kong-cli-helper"
    run("go", "build", "-o", str(built), "./cmd/kong", cwd=workspace, env=env)
    return built


def sync_ios(
    explicit_devices=None,
    profile_name="Kong XR Ad Hoc",
    live_activity_profile="Kong Live Activity XR Ad Hoc",
    distribution="ad-hoc",
    hosts=None,
    use_mesh=True,
):
    local_devices = connected_ios_devices(explicit_devices) if not hosts else []
    if not local_devices and not use_mesh:
        print("No paired physical iOS devices currently reachable via USB/local network.")
        print("Tip: plug in an iPhone/iPad (or keep it on the same Wi-Fi with Xcode pairing), or publish via ./script/publish-ios-testflight.py for remote TestFlight updates.")
        return
    with tempfile.TemporaryDirectory(prefix=".kong-daily-ios-", dir=Path.home()) as directory:
        workspace = Path(directory)
        stage_workspace(workspace)
        cfg_path = workspace / "mygo.json"
        cfg = json.loads(cfg_path.read_text())
        ios_cfg = cfg.setdefault("ios", {})
        ios_cfg["distribution"] = distribution
        ios_cfg["provisioningProfile"] = profile_name
        for ext in ios_cfg.get("extensions", []):
            if isinstance(ext, dict) and "KongLiveActivity.appex" in str(ext.get("path", "")):
                ext["provisioningProfile"] = live_activity_profile
        cfg_path.write_text(json.dumps(cfg, indent=2) + "\n")

        env = devicectl_env(kong_env())
        env["GOWORK"] = "off"
        live_activity_script = workspace / "script/build-ios-live-activity.sh"
        if live_activity_script.is_file() and ios_cfg.get("extensions"):
            ver = ios_cfg.get("infoPlist", {}).get("CFBundleShortVersionString") or cfg["version"].split("-", 1)[0]
            build_num = str(ios_cfg.get("buildNumber", "1"))
            run("bash", str(live_activity_script), "--sdk", "iphoneos",
                "--version", ver, "--build-number", build_num, cwd=workspace, env=env)
        print(f"==> Building iOS {distribution} bundle (profile: {profile_name})", flush=True)
        run("go", "tool", "mygo", "build", "-platform", "ios", cwd=workspace, env=env)

        out_dir = workspace / cfg.get("out", "build") / "ios-arm64"
        ipas = sorted(out_dir.glob("*.ipa"))
        app_bundle = out_dir / f"{cfg.get('name', 'Kong')}.app"
        package_path = ipas[0] if ipas else (app_bundle if app_bundle.is_dir() else None)
        if package_path is None:
            raise RuntimeError(f"Expected built iOS .app or .ipa under {out_dir}")

        if use_mesh:
            helper = resolve_ios_push_helper(workspace, env)
            cmd = [str(helper), "update", "push", "--ios-only", "--ios-app", str(package_path)]
            for host in hosts or []:
                cmd.extend(["--host", host])
            for dev in explicit_devices or []:
                cmd.extend(["--ios-device", dev])
            # Provide bundled Iroh library so p2p:// mesh hosts can be probed even when using a temporary helper binary.
            bundled_iroh = APP / "Contents/Resources/libIrohp2p.dylib"
            if bundled_iroh.is_file():
                env.setdefault("MYGO_NATIVE_IROHP2P", str(bundled_iroh))
            print("==> Pushing iOS development bundle across local + mesh Macs via devicectl", flush=True)
            run(*cmd, env=env)
            return

        if not app_bundle.is_dir():
            extracted_dir = workspace / "extracted-ipa"
            run("/usr/bin/ditto", "-x", "-k", str(ipas[0]), str(extracted_dir))
            bundles = sorted((extracted_dir / "Payload").glob("*.app"))
            if not bundles:
                raise RuntimeError(f"No Payload/*.app found inside {ipas[0]}")
            app_bundle = bundles[0]

        failed = []
        for udid, name, model in local_devices:
            print(f"==> Installing {app_bundle.name} to {name} ({model}, {udid})", flush=True)
            result = subprocess.run(
                ["/usr/bin/xcrun", "devicectl", "device", "install", "app", "--device", udid, str(app_bundle)],
                env=env,
            )
            if result.returncode != 0:
                failed.append(f"{name} ({udid})")
        if failed:
            raise RuntimeError("Failed to install iOS bundle to: " + ", ".join(failed))
        print(f"Installed iOS Kong to {len(local_devices)} device(s): " + ", ".join(name for _, name, _ in local_devices))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sign", default=os.environ.get("KONG_SIGN_IDENTITY"),
                        help="Developer ID Application identity. Defaults to the installed Kong's signer")
    parser.add_argument("--test", metavar="REGEX", help="run matching Kong tests before replacing the app")
    parser.add_argument("--candidate", metavar="APP",
                        help="install an existing Kong.app instead of building the current workspace")
    parser.add_argument("--sync-mesh", action="store_true",
                        help="after installing locally, push the signed Kong.app to all enabled remote mesh Mac hosts")
    parser.add_argument("--sync-host", action="append", metavar="HOST",
                        help="push the signed Kong.app to specific mesh host(s) after installing locally (repeatable)")
    parser.add_argument("--sync-only", action="store_true",
                        help="skip building/replacing local Kong.app and push the currently installed /Applications/Kong.app to mesh hosts")
    parser.add_argument("--sync-ios", action="store_true",
                        help="build a signed development iOS app and install it to all connected physical iOS devices")
    parser.add_argument("--ios-only", action="store_true",
                        help="skip macOS build/install and only build + install iOS to connected physical iOS devices")
    parser.add_argument("--ios-device", action="append", metavar="UDID_OR_NAME",
                        help="target specific connected physical iOS device(s) (repeatable; implies --sync-ios)")
    parser.add_argument("--ios-profile", default="Kong XR Ad Hoc",
                        help="iOS provisioning profile name for direct installs (default: 'Kong XR Ad Hoc', uses Production CloudKit)")
    parser.add_argument("--ios-live-activity-profile", default="Kong Live Activity XR Ad Hoc",
                        help="iOS provisioning profile for KongLiveActivity.appex (default: 'Kong Live Activity XR Ad Hoc')")
    parser.add_argument("--ios-distribution", choices=("ad-hoc", "development"), default=None,
                        help="iOS signing distribution mode (default: inferred from --ios-profile; ad-hoc uses Production CloudKit)")
    parser.add_argument("--ios-local-only", action="store_true",
                        help="only probe local devicectl instead of also probing enabled remote mesh Macs for paired iOS devices")
    parser.add_argument("--sync-all", action="store_true",
                        help="update local Mac + all enabled mesh Macs + all reachable physical iOS devices (local + via mesh Macs)")
    parser.add_argument("--force-sync", action="store_true",
                        help="push to mesh hosts even when their KongSourceSHA256 already matches")
    args = parser.parse_args()
    if sys.platform != "darwin":
        parser.error("install-daily.py requires macOS")
    if not args.ios_only and (not APP.is_dir() or APP.is_symlink()):
        parser.error(f"an existing macOS installation at {APP} is required")
    if args.candidate and args.test:
        parser.error("--candidate cannot be combined with --test")
    if (args.sync_only or args.ios_only) and (args.candidate or args.test):
        parser.error("--sync-only/--ios-only cannot be combined with --candidate or --test")

    do_macos_local = not args.sync_only and not args.ios_only
    do_mesh = args.sync_all or args.sync_only or args.sync_mesh or bool(args.sync_host)
    do_ios = args.sync_all or args.ios_only or args.sync_ios or bool(args.ios_device)

    try:
        if do_macos_local:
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
                if args.candidate:
                    candidate = Path(args.candidate).expanduser().resolve()
                    if not candidate.is_dir() or candidate.is_symlink():
                        raise RuntimeError(f"The candidate at {candidate} is not a Kong.app directory")
                    install_bundle(APP, candidate, original_id, installed_info)
                else:
                    with tempfile.TemporaryDirectory(prefix=".kong-daily-", dir=Path.home()) as directory:
                        candidate = build_bundle(Path(directory), identity, args.test)
                        install_bundle(APP, candidate, original_id, installed_info)
            finally:
                os.close(directory_fd)
        if do_mesh:
            sync_mesh(APP, args.sync_host, force=args.force_sync)
        if do_ios:
            ios_dist = args.ios_distribution
            if not ios_dist:
                ios_dist = "development" if "development" in args.ios_profile.lower() else "ad-hoc"
            sync_ios(
                explicit_devices=args.ios_device,
                profile_name=args.ios_profile,
                live_activity_profile=args.ios_live_activity_profile,
                distribution=ios_dist,
                hosts=args.sync_host,
                use_mesh=not args.ios_local_only,
            )
    except (OSError, RuntimeError, subprocess.CalledProcessError, KeyboardInterrupt) as error:
        parser.exit(1, f"Could not install Kong: {error}\n")


if __name__ == "__main__":
    main()
