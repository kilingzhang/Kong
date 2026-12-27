#!/usr/bin/env python3
"""Prepare Kong's signed iOS artifact and publish it to TestFlight.

Beta releases use the internal Testers group. Stable promotions use the
external Stable group, which requires Apple's beta app review.
"""

import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import plistlib
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time


ROOT = Path(__file__).resolve().parent.parent
BUNDLE_ID = "app.kong"
NUMERIC_VERSION = r"[0-9]+\.[0-9]+\.[0-9]+"
RELEASE_VERSION = rf"({NUMERIC_VERSION})(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?"
TESTFLIGHT_GROUPS = {"beta": "Internal Testers", "stable": "Stable"}


class ReleaseError(Exception):
    pass


def read_config():
    config = json.loads((ROOT / "mygo.json").read_text())
    ios = config["ios"]
    info = ios.get("infoPlist", {})
    release = config["version"]
    match = re.fullmatch(RELEASE_VERSION, release)
    build = ios.get("buildNumber", "")
    team = ios.get("team", "")

    if not match or info.get("CFBundleShortVersionString", release) != match[1]:
        raise ReleaseError(
            "The iOS marketing version must match mygo.json version without its prerelease suffix. "
            "Set ios.infoPlist.CFBundleShortVersionString to the numeric version."
        )
    if not re.fullmatch(r"[0-9]+(?:\.[0-9]+){0,2}", build):
        raise ReleaseError("Set ios.buildNumber to an explicit numeric build number.")
    if info.get("CFBundleVersion", build) != build:
        raise ReleaseError("ios.infoPlist.CFBundleVersion must match ios.buildNumber.")
    if config["identifier"] != BUNDLE_ID or info.get("CFBundleIdentifier", BUNDLE_ID) != BUNDLE_ID:
        raise ReleaseError(f"Kong's configured iOS bundle ID must be {BUNDLE_ID}.")
    if ios.get("distribution") != "app-store" or not team:
        raise ReleaseError("Set ios.distribution to app-store and configure ios.team.")

    # MyGo stores the IPA under its device output directory using the full
    # top-level version, including any prerelease suffix omitted from Info.plist.
    slug = config.get("slug") or re.sub(r"[^a-z0-9]+", "-", config["name"].lower()).strip("-")
    ipa = ROOT / config.get("out", "build") / "ios-arm64" / f"{slug}-{release}.ipa"
    return match[1], build, team, ipa, release


_ACTIVE_PROC = None


def _handle_termination(signum, _frame):
    proc = _ACTIVE_PROC
    if proc is not None and proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(timeout=3)
        except subprocess.TimeoutExpired:
            proc.kill()
    raise SystemExit(128 + signum)


def run(*args, capture=False):
    global _ACTIVE_PROC
    proc = subprocess.Popen(
        args,
        cwd=ROOT,
        stdout=subprocess.PIPE if capture else None,
        stderr=subprocess.PIPE if capture else None,
    )
    _ACTIVE_PROC = proc
    try:
        stdout, stderr = proc.communicate()
    finally:
        if _ACTIVE_PROC is proc:
            _ACTIVE_PROC = None
    result = subprocess.CompletedProcess(args, proc.returncode, stdout, stderr)
    if result.returncode:
        command = " ".join(args[:3]) if args[0] == "asc" else args[0]
        message = f"{command} failed (exit {result.returncode})."
        if result.stderr:
            lines = result.stderr.decode(errors="replace").splitlines()
            if args[0] == "asc":
                # Omit debug output, API URLs and raw upload receipts.
                lines = [line for line in lines if line.startswith("Error:")]
                lines = [
                    re.sub(r"https?://[^\s]+|eyJ[A-Za-z0-9_.-]+", "(redacted)", line)
                    for line in lines
                    if not any(secret in line.lower() for secret in ("authorization", "private key", "presigned"))
                ]
            if lines:
                message += "\n" + "\n".join(lines)
        raise ReleaseError(message)
    return result


# App Store Connect now and then refuses a valid key for one request, as
# missing credentials or a missing agreement that the next request does not
# see (about 1 call in 40 on 2026-12-09). A refused request was not carried
# out, so sending it again is safe.
TRANSIENT_REFUSALS = (
    "Authentication credentials are missing or invalid",
    "A required agreement is missing or has expired",
)
# A request that timed out or lost its connection may have reached Apple, so
# only a read is sent again after one (a TestFlight poll failed this way
# after the upload was committed, 2026-12-09).
TRANSIENT_NETWORK = (
    "context deadline exceeded",
    "i/o timeout",
    "TLS handshake timeout",
    "connection reset by peer",
    "unexpected EOF",
)
ASC_ATTEMPTS = 4
# A new build can be listed as VALID while adding it to a group still says
# there is no such build (two releases, 2026-12-16 and 2026-12-17).
BUILD_NOT_READY = "There is no resource of type 'builds'"
BUILD_WAIT_ATTEMPTS = 10
BUILD_WAIT_SECONDS = 30


def asc(*args, retry=True):
    """Run an asc command and return its JSON. Pass retry=False for a command
    that does several requests in one call, which a refusal can stop halfway."""
    read = any(word in ("view", "list") for word in args[:3])
    transient = TRANSIENT_REFUSALS + (TRANSIENT_NETWORK if read else ())
    for attempt in range(1, ASC_ATTEMPTS + 1):
        try:
            output = run("asc", *args, "--output", "json", capture=True).stdout
            break
        except ReleaseError as error:
            if not retry or attempt == ASC_ATTEMPTS or not any(r in str(error) for r in transient):
                raise
            print(f"==> asc {' '.join(args[:2])} failed for a moment; retrying", flush=True)
            time.sleep(5 * attempt)
    try:
        return json.loads(output)
    except (TypeError, ValueError) as error:
        raise ReleaseError(f"asc {' '.join(args[:2])} returned invalid JSON.") from error


def target_group(app_id, group_name):
    app = asc("apps", "view", "--id", app_id, "--fields", "bundleId")["data"]
    if app["id"] != app_id or app["attributes"]["bundleId"] != BUNDLE_ID:
        raise ReleaseError(f"App Store Connect app {app_id} must have bundle ID {BUNDLE_ID}.")

    groups = asc("testflight", "groups", "list", "--app", app_id, "--paginate")["data"]
    # Apple uses a non-breaking space in some default TestFlight group names.
    matches = [
        group for group in groups
        if group["attributes"]["name"].replace("\u00a0", " ") == group_name.replace("\u00a0", " ")
    ]
    if len(matches) != 1:
        raise ReleaseError(f"Expected one TestFlight group named {group_name!r}.")
    group = matches[0]
    return group["id"], group["attributes"]["isInternalGroup"] is True


def exact_build(app_id, version, build_number):
    response = asc(
        "builds", "list", "--app", app_id, "--platform", "IOS",
        "--version", version, "--build-number", build_number, "--processing-state", "all",
        "--include", "preReleaseVersion,buildUpload", "--paginate",
    )
    versions = {
        item["id"]: item["attributes"]
        for item in response.get("included", [])
        if item["type"] == "preReleaseVersions"
    }
    builds = response["data"]
    for build in builds:
        version_id = build["relationships"]["preReleaseVersion"]["data"]["id"]
        train = versions.get(version_id, {})
        if (
            build["attributes"]["version"] != build_number
            or train.get("version") != version
            or train.get("platform") != "IOS"
        ):
            raise ReleaseError("App Store Connect returned a build outside the requested iOS version.")
    if len(builds) > 1:
        raise ReleaseError(f"Multiple App Store Connect builds match iOS {version} ({build_number}).")
    return builds[0] if builds else None


def check_build_state(build, *, processing_ok=False):
    attrs = build["attributes"]
    if attrs["expired"] is not False:
        raise ReleaseError(f"TestFlight build {build['id']} has expired or its expiry is unknown.")
    state = attrs["processingState"]
    if state != "VALID" and (state != "PROCESSING" or not processing_ok):
        raise ReleaseError(f"TestFlight build {build['id']} is {state}, expected VALID.")
    return state


def check_upload_state(attributes, version, build_number, *, complete_required=False):
    if (
        attributes.get("cfBundleShortVersionString") != version
        or attributes.get("cfBundleVersion") != build_number
    ):
        raise ReleaseError("App Store Connect returned a different build upload.")
    state = attributes.get("state") or {}
    state_name = state.get("state") or "UNKNOWN"
    errors = state.get("errors") or []
    if errors or state_name == "FAILED":
        detail = "; ".join(
            f"{error.get('code', 'error')}: {error.get('description', '')}".strip()
            for error in errors
        )
        raise ReleaseError(
            f"App Store Connect rejected the upload ({state_name})"
            + (f": {detail}" if detail else ".")
        )
    if complete_required and state_name != "COMPLETE":
        raise ReleaseError(f"App Store Connect build upload is {state_name}, expected COMPLETE.")
    return state_name


def verify_upload(upload_id, version, build_number):
    attributes = asc("builds", "uploads", "view", "--id", upload_id)["data"]["attributes"]
    check_upload_state(attributes, version, build_number, complete_required=True)


def find_matching_upload(app_id, version, build_number):
    response = asc(
        "builds", "uploads", "list", "--app", app_id, "--platform", "IOS",
        "--cf-bundle-short-version", version, "--cf-bundle-version", build_number,
        "--sort", "-uploadedDate", "--paginate",
    )
    matches = []
    for item in response.get("data", []):
        attrs = item.get("attributes") or {}
        if (
            attrs.get("cfBundleShortVersionString") != version
            or attrs.get("cfBundleVersion") != build_number
            or attrs.get("platform") != "IOS"
        ):
            continue
        state_name = (attrs.get("state") or {}).get("state")
        if state_name == "FAILED":
            continue
        matches.append(item)
    return matches[0] if matches else None


def verify_ipa(ipa, version, build_number, team):
    with tempfile.TemporaryDirectory(prefix="kong-verify-ipa-") as work:
        run("ditto", "-x", "-k", str(ipa), work)
        bundles = list((Path(work) / "Payload").glob("*.app"))
        if len(bundles) != 1:
            raise ReleaseError("The IPA must contain exactly one top-level app bundle.")
        bundle = bundles[0]
        with (bundle / "Info.plist").open("rb") as handle:
            info = plistlib.load(handle)
        for key, expected in (
            ("CFBundleIdentifier", BUNDLE_ID),
            ("CFBundleSupportedPlatforms", ["iPhoneOS"]),
            ("CFBundleShortVersionString", version),
            ("CFBundleVersion", build_number),
        ):
            if info.get(key) != expected:
                raise ReleaseError(f"IPA {key} is {info.get(key)!r}, expected {expected!r}.")

        run("codesign", "--verify", "--deep", "--strict", str(bundle), capture=True)
        signature = run("codesign", "--display", "--verbose=4", str(bundle), capture=True)
        details = signature.stderr.decode(errors="replace").splitlines()
        if f"TeamIdentifier={team}" not in details or not any(
            line.startswith(("Authority=Apple Distribution:", "Authority=iPhone Distribution:"))
            for line in details
        ):
            raise ReleaseError("The IPA signature must use the configured team's Apple Distribution identity.")

        profile = plistlib.loads(run(
            "security", "cms", "-D", "-i", str(bundle / "embedded.mobileprovision"), capture=True,
        ).stdout)
        profile_entitlements = profile["Entitlements"]
        app_id = profile_entitlements["application-identifier"]
        if (
            team not in profile["TeamIdentifier"]
            or app_id.split(".", 1)[-1] != BUNDLE_ID
            or profile_entitlements.get("get-task-allow") is True
            or profile.get("ProvisionedDevices")
            or profile.get("ProvisionsAllDevices")
            or profile["ExpirationDate"].replace(tzinfo=timezone.utc) <= datetime.now(timezone.utc)
        ):
            raise ReleaseError("The IPA must embed an unexpired App Store profile for the configured app and team.")

        ent = plistlib.loads(run(
            "codesign", "-d", "--entitlements", ":-", str(bundle), capture=True,
        ).stdout)
        if (
            ent.get("application-identifier") != app_id
            or ent.get("com.apple.developer.team-identifier") != team
        ):
            raise ReleaseError("The IPA's signature does not match its embedded profile.")
        if ent.get("aps-environment") != "production":
            raise ReleaseError(
                f"The IPA's aps-environment is {ent.get('aps-environment')!r}, expected 'production' for Live Activity APNs push."
            )
        if "com.apple.developer.icloud-container-development-container-identifiers" in ent:
            raise ReleaseError("The app is signed with a development iCloud container entitlement.")
        environment = ent.get("com.apple.developer.icloud-container-environment")
        if environment is not None and environment != "Production":
            raise ReleaseError(
                "The app's iCloud container environment is "
                f"{environment!r}, expected 'Production' for App Store distribution."
            )
        services = ent.get("com.apple.developer.icloud-services")
        if services is not None and (
            not isinstance(services, list) or any(not isinstance(service, str) or "*" in service for service in services)
        ):
            raise ReleaseError(f"The app's iCloud services are {services!r}, expected concrete service names.")
        for key in (
            "com.apple.developer.icloud-container-identifiers",
            "com.apple.developer.ubiquity-container-identifiers",
        ):
            containers = ent.get(key)
            if containers is not None and (
                not isinstance(containers, list)
                or any(not isinstance(container, str) or "*" in container for container in containers)
            ):
                raise ReleaseError(f"The app's {key} is {containers!r}, expected concrete container identifiers.")
        kvstore = ent.get("com.apple.developer.ubiquity-kvstore-identifier")
        prefix = app_id.split(".", 1)[0]
        if kvstore is not None and (
            not isinstance(kvstore, str)
            or "*" in kvstore
            or not kvstore.startswith(prefix + ".")
        ):
            raise ReleaseError(
                "The app's com.apple.developer.ubiquity-kvstore-identifier is "
                f"{kvstore!r}, expected a concrete identifier beginning with {prefix + '.'!r}."
            )

        appex = bundle / "PlugIns" / "KongLiveActivity.appex"
        if not appex.is_dir():
            raise ReleaseError("The IPA is missing PlugIns/KongLiveActivity.appex.")
        with (appex / "Info.plist").open("rb") as handle:
            ext_info = plistlib.load(handle)
        for key, expected in (
            ("CFBundleIdentifier", f"{BUNDLE_ID}.liveactivity"),
            ("CFBundleShortVersionString", version),
            ("CFBundleVersion", build_number),
        ):
            if ext_info.get(key) != expected:
                raise ReleaseError(
                    f"KongLiveActivity.appex {key} is {ext_info.get(key)!r}, expected {expected!r}."
                )
        run("codesign", "--verify", "--deep", "--strict", str(appex), capture=True)
        ext_profile = plistlib.loads(run(
            "security", "cms", "-D", "-i", str(appex / "embedded.mobileprovision"), capture=True,
        ).stdout)
        ext_ent = ext_profile["Entitlements"]
        ext_app_id = ext_ent["application-identifier"]
        if (
            team not in ext_profile["TeamIdentifier"]
            or ext_app_id.split(".", 1)[-1] != f"{BUNDLE_ID}.liveactivity"
            or ext_ent.get("get-task-allow") is True
            or ext_profile.get("ProvisionedDevices")
            or ext_profile.get("ProvisionsAllDevices")
            or ext_profile["ExpirationDate"].replace(tzinfo=timezone.utc) <= datetime.now(timezone.utc)
        ):
            raise ReleaseError(
                "KongLiveActivity.appex must embed an unexpired App Store profile for app.kong.liveactivity."
            )


def ipa_digest(path):
    with path.open("rb") as handle:
        digest = hashlib.sha256()
        for block in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(block)
        return digest.hexdigest()


def group_contains_build(app_id, group_id, internal, build_id):
    membership = asc("builds", "groups", "list", "--build-id", build_id)
    if (
        membership["appId"] != app_id
        or membership["buildId"] != build_id
        or membership["complete"] is not True
    ):
        raise ReleaseError("App Store Connect did not return complete membership for the requested build.")
    expected_type = "internal" if internal else "external"
    return any(
        group["id"] == group_id and group["type"] == expected_type
        for group in membership["groups"]
    )


def add_to_group(app_id, group_id, internal, build_id):
    """Put the build in the group and report whether it is there now. A build
    just listed as VALID may not be there yet for this call, so wait for it."""
    for attempt in range(1, BUILD_WAIT_ATTEMPTS + 1):
        if group_contains_build(app_id, group_id, internal, build_id):
            return True
        try:
            asc("builds", "add-groups", "--build-id", build_id, "--group", group_id)
        except ReleaseError as error:
            if attempt == BUILD_WAIT_ATTEMPTS or BUILD_NOT_READY not in str(error):
                raise
            print("==> App Store Connect cannot share the build yet; waiting", flush=True)
            time.sleep(BUILD_WAIT_SECONDS)
            continue
        return group_contains_build(app_id, group_id, internal, build_id)


def verify_distribution(app_id, group_id, group_name, internal, version, build_number, build_id):
    if not add_to_group(app_id, group_id, internal, build_id):
        raise ReleaseError(f"The build is not a member of TestFlight group {group_name!r}.")

    if internal:
        detail = asc("builds", "build-beta-detail", "view", "--build-id", build_id)["data"]
        state = detail["attributes"]["internalBuildState"]
        if state != "IN_BETA_TESTING":
            raise ReleaseError(
                f"TestFlight internalBuildState is {state}. "
                "Retry with --resume-ios once App Store Connect makes the build available."
            )
        return

    wait_for_external_testing(app_id, version, build_number, build_id)


def _poll_config():
    try:
        poll_interval = max(5, int(os.environ.get("KONG_TESTFLIGHT_POLL_INTERVAL", "30")))
    except ValueError:
        poll_interval = 30
    try:
        timeout = max(60, int(os.environ.get("KONG_TESTFLIGHT_TIMEOUT", "1800")))
    except ValueError:
        timeout = 1800
    return poll_interval, timeout


def _review_timeout():
    try:
        return max(60, int(os.environ.get("KONG_TESTFLIGHT_REVIEW_TIMEOUT", "3600")))
    except ValueError:
        return 3600


def ensure_review_details(app_id):
    details = asc("testflight", "review", "view", "--app", app_id)["data"]
    if len(details) != 1:
        raise ReleaseError("App Store Connect did not return one beta app review detail.")
    attributes = details[0]["attributes"]
    missing = [
        label for key, label in (
            ("contactFirstName", "contact first name"),
            ("contactLastName", "contact last name"),
            ("contactEmail", "contact email"),
            ("contactPhone", "contact phone"),
        )
        if not (attributes.get(key) or "").strip()
    ]
    if missing:
        raise ReleaseError(
            "External TestFlight requires App Store Connect Test Information; missing "
            + ", ".join(missing)
            + ". Set it with `asc testflight review edit --id <detail-id> ...` "
            "before promoting a stable build."
        )


def ensure_build_test_notes(build_id, version, build_number):
    entries = asc("builds", "test-notes", "list", "--build-id", build_id)["data"]
    missing = [
        entry for entry in entries
        if not (entry["attributes"].get("whatsNew") or "").strip()
    ]
    if not missing:
        return
    notes = os.environ.get("KONG_TESTFLIGHT_WHATS_NEW", "").strip()
    if not notes:
        notes = f"Kong {version} ({build_number}) stable release."
    notes = notes[:4000]
    for entry in missing:
        asc(
            "builds", "test-notes", "update",
            "--build-id", build_id,
            "--locale", entry["attributes"]["locale"],
            "--whats-new", notes,
        )


def external_build_state(build_id):
    detail = asc("builds", "build-beta-detail", "view", "--build-id", build_id)["data"]
    return detail["attributes"].get("externalBuildState")


def wait_for_external_testing(app_id, version, build_number, build_id):
    label = f"iOS {version} ({build_number})"
    poll_interval, _ = _poll_config()
    timeout = _review_timeout()
    start = time.monotonic()
    submitted = False
    last_summary = None
    last_log = start

    while True:
        state = external_build_state(build_id)
        if state == "IN_BETA_TESTING":
            return
        if state in ("BETA_REJECTED", "EXPIRED", "PROCESSING_EXCEPTION", "MISSING_EXPORT_COMPLIANCE"):
            raise ReleaseError(
                f"External TestFlight review for {label} is {state}. Resolve it in App Store "
                "Connect, then retry with --resume-ios."
            )
        if not submitted and state in ("READY_FOR_BETA_SUBMISSION", "READY_FOR_BETA_TESTING"):
            ensure_review_details(app_id)
            ensure_build_test_notes(build_id, version, build_number)
            try:
                asc("testflight", "review", "submit", "--build-id", build_id, "--confirm")
            except ReleaseError:
                if external_build_state(build_id) not in ("WAITING_FOR_BETA_REVIEW", "IN_BETA_TESTING"):
                    raise
            submitted = True
            state = external_build_state(build_id)
            if state == "IN_BETA_TESTING":
                return

        now = time.monotonic()
        elapsed = int(now - start)
        if state != last_summary or (now - last_log) >= 60:
            mins, secs = divmod(elapsed, 60)
            print(
                f"  • [{label}] external TestFlight state={state} "
                f"(elapsed {mins:02d}:{secs:02d})",
                flush=True,
            )
            last_summary = state
            last_log = now

        if elapsed >= timeout:
            raise ReleaseError(
                f"Timed out after {elapsed}s waiting for beta app review of {label} "
                f"(externalBuildState {state}). Rerun with --resume-ios after Apple approves it."
            )
        time.sleep(poll_interval)


def wait_for_upload_and_build(app_id, version, build_number, *, upload_id=None, build_id=None):
    label = f"iOS {version} ({build_number})"
    poll_interval, timeout = _poll_config()
    start = time.monotonic()
    last_summary = None
    last_log = start
    upload_state = None

    while True:
        if upload_id and upload_state != "COMPLETE":
            attrs = asc("builds", "uploads", "view", "--id", upload_id)["data"]["attributes"]
            upload_state = check_upload_state(attrs, version, build_number)

        build = exact_build(app_id, version, build_number)
        if build:
            if build_id and build["id"] != build_id:
                raise ReleaseError(f"The App Store Connect build for {label} changed while processing.")
            linked_upload = build["relationships"].get("buildUpload", {}).get("data")
            if upload_id and linked_upload and linked_upload["id"] != upload_id:
                raise ReleaseError(
                    f"The upload receipt did not match the App Store Connect build for {label}. "
                    "Check App Store Connect before retrying with --resume-ios."
                )
            build_state = check_build_state(build, processing_ok=True)
            if build_state == "VALID" and (not upload_id or upload_state == "COMPLETE"):
                return build
            summary = f"build {build['id']} processingState={build_state}"
            if upload_state and upload_state != "COMPLETE":
                summary = f"upload {upload_id} state={upload_state}, {summary}"
        else:
            summary = f"upload {upload_id or '?'} state={upload_state or 'UNKNOWN'}, waiting for build record"

        now = time.monotonic()
        elapsed = int(now - start)
        if summary != last_summary or (now - last_log) >= 60:
            mins, secs = divmod(elapsed, 60)
            print(f"  • [{label}] {summary} (elapsed {mins:02d}:{secs:02d})", flush=True)
            last_summary = summary
            last_log = now

        if elapsed >= timeout:
            raise ReleaseError(
                f"Timed out after {elapsed}s waiting for {label} in App Store Connect ({summary}). "
                "Rerun with --resume-ios once App Store Connect finishes processing."
            )
        time.sleep(poll_interval)


def upload_prepared(version, build_number, team, ipa, app_id, group_id):
    label = f"iOS {version} ({build_number})"
    receipt_path = ipa.with_suffix(".testflight.json")
    target = dict(app=app_id, group=group_id, version=version, build=build_number, team=team)
    if not receipt_path.is_file():
        raise ReleaseError("Run prepare to build and verify the current IPA before upload.")
    receipt = json.loads(receipt_path.read_text())
    with tempfile.TemporaryDirectory(prefix="kong-upload-ipa-") as work:
        # Upload the exact verified bytes even if another build replaces ios-arm64.
        upload_ipa = Path(work) / ipa.name
        shutil.copyfile(ipa, upload_ipa)
        if receipt != dict(target, sha256=ipa_digest(upload_ipa)):
            raise ReleaseError("The prepared IPA or TestFlight target changed. Run prepare again.")
        print(f"==> Uploading {label} to App Store Connect", flush=True)
        try:
            upload = asc(
                "builds", "upload", "--app", app_id, "--ipa", str(upload_ipa), "--platform", "IOS",
                "--version", version, "--build-number", build_number,
                retry=False,
            )
        except ReleaseError as error:
            raise ReleaseError(
                f"{error} If App Store Connect accepted {label}, rerun with --resume-ios once it is visible."
            ) from error
    upload_id = upload.get("uploadId")
    if not upload_id:
        raise ReleaseError(f"App Store Connect did not return an uploadId for {label}.")
    print(f"==> Committed {label} upload ({upload_id}); polling App Store Connect for processing...", flush=True)
    build = wait_for_upload_and_build(app_id, version, build_number, upload_id=upload_id)
    linked_upload = build["relationships"].get("buildUpload", {}).get("data")
    if not linked_upload or linked_upload["id"] != upload_id:
        raise ReleaseError(
            f"The upload receipt did not match the App Store Connect build for {label}. "
            "Check App Store Connect before retrying with --resume-ios."
        )
    return build


def finish_build(app_id, group_id, group_name, internal, version, build_number):
    label = f"iOS {version} ({build_number})"
    build = exact_build(app_id, version, build_number)
    if not build:
        pending_upload = find_matching_upload(app_id, version, build_number)
        if not pending_upload:
            raise ReleaseError(f"No App Store Connect build matches {label}.")
        print(
            f"==> Found pending {label} upload ({pending_upload['id']}); waiting for App Store Connect...",
            flush=True,
        )
        build = wait_for_upload_and_build(app_id, version, build_number, upload_id=pending_upload["id"])
    else:
        state = check_build_state(build, processing_ok=True)
        if state == "PROCESSING":
            print(f"==> Waiting for {label} to finish processing", flush=True)
            build = wait_for_upload_and_build(app_id, version, build_number, build_id=build["id"])

    linked_upload = build["relationships"].get("buildUpload", {}).get("data")
    if not linked_upload:
        raise ReleaseError("The App Store Connect build has no build upload.")
    verify_upload(linked_upload["id"], version, build_number)
    check_build_state(build)
    verify_distribution(app_id, group_id, group_name, internal, version, build_number, build["id"])
    print(f"==> TestFlight {label} is VALID and IN_BETA_TESTING in {group_name}", flush=True)


def release(phase, resume):
    version, build_number, team, ipa, release_version = read_config()
    channel = "beta" if "-" in release_version else "stable"
    app_id = os.environ.get("KONG_ASC_APP_ID", "6836250287")
    group_name = os.environ.get("KONG_TESTFLIGHT_GROUP", TESTFLIGHT_GROUPS[channel])
    if not re.fullmatch(r"[0-9]+", app_id) or not group_name.strip():
        raise ReleaseError("Set a numeric KONG_ASC_APP_ID and a nonempty KONG_TESTFLIGHT_GROUP.")

    group_id, internal = target_group(app_id, group_name)
    if internal != (channel == "beta"):
        expected = "internal" if channel == "beta" else "external"
        raise ReleaseError(
            f"{channel} releases target the {expected} TestFlight group "
            f"{TESTFLIGHT_GROUPS[channel]!r}; {group_name!r} is "
            f"{'internal' if internal else 'external'}."
        )
    build = exact_build(app_id, version, build_number)
    existing_upload = None if build else find_matching_upload(app_id, version, build_number)
    label = f"iOS {version} ({build_number})"

    if phase == "preflight":
        if resume:
            if build:
                state = check_build_state(build, processing_ok=True)
                print(f"==> TestFlight preflight OK: {label} exists ({state})", flush=True)
                return
            if existing_upload:
                state = check_upload_state(existing_upload["attributes"], version, build_number)
                print(f"==> TestFlight preflight OK: {label} upload {existing_upload['id']} ({state})", flush=True)
                return
            raise ReleaseError(f"No App Store Connect build matches {label} for --resume.")
        if build or existing_upload:
            raise ReleaseError(
                f"App Store Connect already has {label}. Use --resume-ios for that release "
                "or increment ios.buildNumber for a new build."
            )
        if not internal:
            ensure_review_details(app_id)
        print(f"==> TestFlight preflight OK: {label} ({channel}) ready for {group_name}", flush=True)
        return

    if phase == "prepare":
        if resume:
            if build:
                state = check_build_state(build, processing_ok=True)
                print(f"==> Resuming {label} in TestFlight ({state})", flush=True)
                return
            if existing_upload:
                state = check_upload_state(existing_upload["attributes"], version, build_number)
                print(f"==> Resuming {label} in TestFlight (upload {existing_upload['id']} {state})", flush=True)
                return
            raise ReleaseError(f"No App Store Connect build matches {label} for --resume.")
        if build or existing_upload:
            raise ReleaseError(
                f"App Store Connect already has {label}. Use --resume-ios for that release "
                "or increment ios.buildNumber for a new build."
            )
        receipt_path = ipa.with_suffix(".testflight.json")
        target = dict(app=app_id, group=group_id, version=version, build=build_number, team=team)
        receipt_path.unlink(missing_ok=True)
        print(f"==> Building App Store IPA for {label}", flush=True)
        run(
            "bash",
            str(ROOT / "script" / "build-ios-live-activity.sh"),
            "--sdk", "iphoneos",
            "--version", version,
            "--build-number", build_number,
        )
        # Apple's python3 sets SDKROOT to the Mac's SDK for everything it
        # starts, and the Rust libraries would then link against that one.
        os.environ.pop("SDKROOT", None)
        run("go", "tool", "mygo", "build", "-platform", "ios")
        digest = ipa_digest(ipa)
        verify_ipa(ipa, version, build_number, team)
        if ipa_digest(ipa) != digest:
            raise ReleaseError("The IPA changed during verification. Run prepare again.")
        receipt_path.write_text(json.dumps(dict(target, sha256=digest)) + "\n")
        print(f"==> Verified App Store IPA {os.path.relpath(ipa, ROOT)}", flush=True)
        return

    if phase == "upload":
        if resume:
            raise ReleaseError("--resume applies to publish, not upload.")
        if build or existing_upload:
            raise ReleaseError(
                f"App Store Connect already has {label}. Use --resume-ios for that release "
                "or increment ios.buildNumber for a new build."
            )
        build = upload_prepared(version, build_number, team, ipa, app_id, group_id)
        state = check_build_state(build, processing_ok=True)
        print(f"==> Uploaded {label} to App Store Connect ({state})", flush=True)
        return

    if phase == "finish":
        finish_build(app_id, group_id, group_name, internal, version, build_number)
        return

    if resume:
        if not build and not existing_upload:
            raise ReleaseError(f"No App Store Connect build matches {label} for --resume.")
        finish_build(app_id, group_id, group_name, internal, version, build_number)
        return

    if build or existing_upload:
        raise ReleaseError(
            f"App Store Connect already has {label}. Use --resume-ios for that release "
            "or increment ios.buildNumber for a new build."
        )
    upload_prepared(version, build_number, team, ipa, app_id, group_id)
    finish_build(app_id, group_id, group_name, internal, version, build_number)


def main():
    signal.signal(signal.SIGTERM, _handle_termination)
    signal.signal(signal.SIGINT, _handle_termination)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("phase", choices=("preflight", "prepare", "upload", "finish", "publish"))
    parser.add_argument("--resume", action="store_true", help="Reuse the exact build already in App Store Connect.")
    args = parser.parse_args()
    try:
        release(args.phase, args.resume)
    except (ReleaseError, OSError, ValueError, KeyError, TypeError) as error:
        sys.exit(f"error: {error}")


if __name__ == "__main__":
    main()
