#!/usr/bin/env python3
"""Prepare Kong's signed iOS artifact and publish it to internal TestFlight."""

import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import plistlib
import re
import shutil
import subprocess
import sys
import tempfile


ROOT = Path(__file__).resolve().parent.parent
BUNDLE_ID = "app.kong"
NUMERIC_VERSION = r"[0-9]+\.[0-9]+\.[0-9]+"
RELEASE_VERSION = rf"({NUMERIC_VERSION})(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?"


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
    return match[1], build, team, ipa


def run(*args, capture=False):
    result = subprocess.run(
        args,
        cwd=ROOT,
        check=False,
        stdout=subprocess.PIPE if capture else None,
        stderr=subprocess.PIPE if capture else None,
    )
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


def asc(*args):
    output = run("asc", *args, "--output", "json", capture=True).stdout
    try:
        return json.loads(output)
    except (TypeError, ValueError) as error:
        raise ReleaseError(f"asc {' '.join(args[:2])} returned invalid JSON.") from error


def target_group(app_id, group_name):
    app = asc("apps", "view", "--id", app_id, "--fields", "bundleId")["data"]
    if app["id"] != app_id or app["attributes"]["bundleId"] != BUNDLE_ID:
        raise ReleaseError(f"App Store Connect app {app_id} must have bundle ID {BUNDLE_ID}.")

    groups = asc("testflight", "groups", "list", "--app", app_id, "--internal", "--paginate")["data"]
    # Apple uses a non-breaking space in some default TestFlight group names.
    matches = [
        group["id"] for group in groups
        if group["attributes"]["isInternalGroup"] is True
        and group["attributes"]["name"].replace("\u00a0", " ") == group_name.replace("\u00a0", " ")
    ]
    if len(matches) != 1:
        raise ReleaseError(f"Expected one internal TestFlight group named {group_name!r}.")
    return matches[0]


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


def verify_upload(upload_id, version, build_number):
    attributes = asc("builds", "uploads", "view", "--id", upload_id)["data"]["attributes"]
    if (
        attributes.get("cfBundleShortVersionString") != version
        or attributes.get("cfBundleVersion") != build_number
    ):
        raise ReleaseError("App Store Connect returned a different build upload.")
    state = attributes.get("state") or {}
    if state.get("state") == "COMPLETE" and not state.get("errors"):
        return
    detail = "; ".join(
        f"{error.get('code', 'error')}: {error.get('description', '')}".strip()
        for error in state.get("errors") or []
    )
    raise ReleaseError(
        f"App Store Connect rejected the upload ({state.get('state', 'unknown')})"
        + (f": {detail}" if detail else ".")
    )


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


def ipa_digest(path):
    with path.open("rb") as handle:
        digest = hashlib.sha256()
        for block in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(block)
        return digest.hexdigest()


def group_contains_build(app_id, group_id, build_id):
    membership = asc("builds", "groups", "list", "--build-id", build_id)
    if (
        membership["appId"] != app_id
        or membership["buildId"] != build_id
        or membership["complete"] is not True
    ):
        raise ReleaseError("App Store Connect did not return complete membership for the requested build.")
    return any(group["id"] == group_id and group["type"] == "internal" for group in membership["groups"])


def verify_distribution(app_id, group_id, build_id):
    member = group_contains_build(app_id, group_id, build_id)
    if not member:
        asc("builds", "add-groups", "--build-id", build_id, "--group", group_id)
        member = group_contains_build(app_id, group_id, build_id)

    detail = asc("builds", "build-beta-detail", "view", "--build-id", build_id)["data"]
    state = detail["attributes"]["internalBuildState"]
    if not member or state != "IN_BETA_TESTING":
        raise ReleaseError(
            f"TestFlight group membership is {member} and internalBuildState is {state}. "
            "Retry with --resume-ios once App Store Connect makes the build available."
        )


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
                "--version", version, "--build-number", build_number, "--wait",
            )
        except ReleaseError as error:
            raise ReleaseError(
                f"{error} If App Store Connect accepted {label}, rerun with --resume-ios once it is visible."
            ) from error
    verify_upload(upload["uploadId"], version, build_number)
    build = exact_build(app_id, version, build_number)
    linked_upload = build["relationships"].get("buildUpload", {}).get("data") if build else None
    if (
        not build
        or upload.get("buildId") != build["id"]
        or not linked_upload
        or upload.get("uploadId") != linked_upload["id"]
    ):
        raise ReleaseError(
            f"The upload receipt did not match the App Store Connect build for {label}. "
            "Check App Store Connect before retrying with --resume-ios."
        )
    return build


def finish_build(app_id, group_id, group_name, version, build_number):
    label = f"iOS {version} ({build_number})"
    build = exact_build(app_id, version, build_number)
    if not build:
        raise ReleaseError(f"No App Store Connect build matches {label}.")
    state = check_build_state(build, processing_ok=True)
    if state == "PROCESSING":
        print(f"==> Waiting for {label} to finish processing", flush=True)
        asc("builds", "wait", "--build-id", build["id"], "--fail-on-invalid")
        verified = exact_build(app_id, version, build_number)
        if not verified or verified["id"] != build["id"]:
            raise ReleaseError(f"The App Store Connect build for {label} changed while processing.")
        build = verified

    linked_upload = build["relationships"].get("buildUpload", {}).get("data")
    if not linked_upload:
        raise ReleaseError("The App Store Connect build has no build upload.")
    verify_upload(linked_upload["id"], version, build_number)
    check_build_state(build)
    verify_distribution(app_id, group_id, build["id"])
    print(f"==> TestFlight {label} is VALID and IN_BETA_TESTING in {group_name}", flush=True)


def release(phase, resume):
    version, build_number, team, ipa = read_config()
    app_id = os.environ.get("KONG_ASC_APP_ID", "6836250287")
    group_name = os.environ.get("KONG_TESTFLIGHT_GROUP", "Internal Testers")
    if not re.fullmatch(r"[0-9]+", app_id) or not group_name.strip():
        raise ReleaseError("Set a numeric KONG_ASC_APP_ID and a nonempty KONG_TESTFLIGHT_GROUP.")

    group_id = target_group(app_id, group_name)
    build = exact_build(app_id, version, build_number)
    label = f"iOS {version} ({build_number})"

    if phase == "prepare":
        if resume:
            if not build:
                raise ReleaseError(f"No App Store Connect build matches {label} for --resume.")
            state = check_build_state(build, processing_ok=True)
            print(f"==> Resuming {label} in TestFlight ({state})", flush=True)
            return
        if build:
            raise ReleaseError(
                f"App Store Connect already has {label}. Use --resume-ios for that release "
                "or increment ios.buildNumber for a new build."
            )
        receipt_path = ipa.with_suffix(".testflight.json")
        target = dict(app=app_id, group=group_id, version=version, build=build_number, team=team)
        receipt_path.unlink(missing_ok=True)
        print(f"==> Building App Store IPA for {label}", flush=True)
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
        if build:
            raise ReleaseError(
                f"App Store Connect already has {label}. Use --resume-ios for that release "
                "or increment ios.buildNumber for a new build."
            )
        build = upload_prepared(version, build_number, team, ipa, app_id, group_id)
        state = check_build_state(build, processing_ok=True)
        print(f"==> Uploaded {label} to App Store Connect ({state})", flush=True)
        return

    if phase == "finish":
        finish_build(app_id, group_id, group_name, version, build_number)
        return

    if resume:
        if not build:
            raise ReleaseError(f"No App Store Connect build matches {label} for --resume.")
        finish_build(app_id, group_id, group_name, version, build_number)
        return

    if build:
        raise ReleaseError(
            f"App Store Connect already has {label}. Use --resume-ios for that release "
            "or increment ios.buildNumber for a new build."
        )
    upload_prepared(version, build_number, team, ipa, app_id, group_id)
    finish_build(app_id, group_id, group_name, version, build_number)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("phase", choices=("prepare", "upload", "finish", "publish"))
    parser.add_argument("--resume", action="store_true", help="Reuse the exact build already in App Store Connect.")
    args = parser.parse_args()
    try:
        release(args.phase, args.resume)
    except (ReleaseError, OSError, ValueError, KeyError, TypeError) as error:
        sys.exit(f"error: {error}")


if __name__ == "__main__":
    main()
