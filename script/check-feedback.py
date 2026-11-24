#!/usr/bin/env python3
"""Unified feedback & crash triage CLI backed exclusively by GitHub Issues.

TestFlight feedback & crash submissions (iOS/iPadOS via `asc`) are automatically
synced into `kilingzhang/kong-feedback` as GitHub Issues tagged with
`source:testflight` and `<!-- kong-tf-id:<id> -->` so every platform and source
shares one issue tracker with zero local triage files.
"""

import argparse
import base64
from datetime import datetime, timezone
import json
from pathlib import Path
import re
import subprocess
import sys
import urllib.request

DEFAULT_APP_ID = "6836250287"
DEFAULT_FEEDBACK_REPO = "kilingzhang/kong-feedback"
TF_MARKER_RE = re.compile(r"<!--\s*kong-tf-id:([A-Za-z0-9_\-]+)\s*-->")
MAX_CRASH_LOG_CHARS = 16000

LABEL_STYLES = {
    "source:testflight": ("0052cc", "Synced from Apple TestFlight"),
    "type:feedback": ("1d76db", "User feedback or feature request"),
    "type:bug": ("d93f0b", "Bug report"),
    "type:crash": ("b60205", "Application crash report"),
    "platform:macos": ("5319e7", "macOS client"),
    "platform:ios": ("0e8a16", "iOS client"),
    "platform:ipados": ("006b75", "iPadOS client"),
}


def run_cmd(*cmd, input_text=None):
    res = subprocess.run(cmd, input=input_text, capture_output=True, text=True)
    if res.returncode != 0:
        raise RuntimeError(
            f"{' '.join(cmd[:5])} failed (exit {res.returncode}): {res.stderr.strip()}"
        )
    return res.stdout


def run_json(*cmd, input_text=None):
    return json.loads(run_cmd(*cmd, input_text=input_text))


def normalize_tf_platform(device_family):
    fam = (device_family or "").strip().lower()
    if "ipad" in fam:
        return "ipados"
    return "ios"


def fetch_testflight(app_id, limit):
    builds_resp = run_json(
        "asc", "builds", "list", "--app", app_id, "--sort", "-uploadedDate",
        "--limit", "30", "--include", "preReleaseVersion", "--output", "json",
    )
    prv_by_id = {
        i["id"]: i.get("attributes", {}).get("version", "?")
        for i in builds_resp.get("included", [])
        if i.get("type") == "preReleaseVersions"
    }
    build_ver_map = {}
    for b in builds_resp.get("data", []):
        bid = b["id"]
        bnum = b.get("attributes", {}).get("version", "?")
        pr_id = (b.get("relationships", {}).get("preReleaseVersion", {}).get("data") or {}).get("id")
        build_ver_map[bid] = (prv_by_id.get(pr_id, "?"), bnum)

    def normalize(kind, resp):
        inc = {(i["type"], i["id"]): i.get("attributes", {}) for i in resp.get("included", [])}
        out = []
        for item in resp.get("data", []):
            a = item.get("attributes", {})
            rels = item.get("relationships", {})
            bid = (rels.get("build", {}).get("data") or {}).get("id")
            tid = (rels.get("tester", {}).get("data") or {}).get("id")
            b_attr = inc.get(("builds", bid), {})
            t_attr = inc.get(("betaTesters", tid), {})
            mver, bnum = build_ver_map.get(bid, ("?", b_attr.get("version", "?")))
            out.append({
                "id": item["id"],
                "kind": kind,
                "platform": normalize_tf_platform(a.get("deviceFamily")),
                "device_family": (a.get("deviceFamily") or "IPHONE").lower(),
                "created_date": a.get("createdDate", ""),
                "version": mver,
                "build": bnum,
                "tester": t_attr.get("email") or a.get("email") or tid or "-",
                "device": a.get("deviceModel", ""),
                "os_version": a.get("osVersion", ""),
                "comment": (a.get("comment") or "").strip(),
                "screenshots": a.get("screenshots") or [],
            })
        return out

    fb = run_json(
        "asc", "testflight", "feedback", "list", "--app", app_id,
        "--sort", "-createdDate", "--limit", str(limit),
        "--include", "build,tester", "--include-screenshots", "--output", "json",
    )
    cr = run_json(
        "asc", "testflight", "crashes", "list", "--app", app_id,
        "--sort", "-createdDate", "--limit", str(limit),
        "--include", "build,tester", "--output", "json",
    )
    # Oldest first when creating issues so issue numbers follow chronological order.
    items = normalize("feedback", fb) + normalize("crash", cr)
    items.sort(key=lambda x: x.get("created_date") or "")
    return items


def fetch_github_issues(repo, limit):
    try:
        issues = run_json(
            "gh", "issue", "list", "-R", repo, "--state", "all", "--limit", str(limit),
            "--json", "number,title,state,labels,createdAt,closedAt,comments,url,body",
        )
    except Exception as exc:
        return [], {}, str(exc)

    out = []
    tf_index = {}
    for it in issues:
        labels = [l.get("name", "") for l in (it.get("labels") or [])]
        kind = "feedback"
        platform = "unknown"
        version = "?"
        source = "github"
        for lb in labels:
            if lb.startswith("type:"):
                kind = lb.split(":", 1)[1]
            elif lb.startswith("platform:"):
                platform = lb.split(":", 1)[1]
            elif lb.startswith("ver:"):
                version = lb.split(":", 1)[1]
            elif lb == "source:testflight":
                source = "testflight"
        body = it.get("body") or ""
        tf_match = TF_MARKER_RE.search(body)
        tf_id = tf_match.group(1) if tf_match else ""
        if tf_id:
            source = "testflight"
        comments = it.get("comments") or []
        last_note = comments[-1].get("body", "").splitlines()[0] if comments else ""
        rec = {
            "source": source,
            "id": f"GH-{it['number']}",
            "number": it["number"],
            "tf_id": tf_id,
            "kind": kind,
            "platform": platform,
            "created_date": it.get("createdAt", ""),
            "closed_at": it.get("closedAt") or "",
            "state": (it.get("state") or "OPEN").upper(),
            "version": version,
            "title": it.get("title") or "",
            "last_note": last_note,
            "url": it.get("url") or "",
            "labels": labels,
        }
        out.append(rec)
        if tf_id:
            tf_index[tf_id] = rec
    return out, tf_index, None


def ensure_labels(repo, labels, known_labels):
    for lb in labels:
        if not lb or lb in known_labels:
            continue
        color, desc = LABEL_STYLES.get(lb, ("ededed", ""))
        cmd = ["gh", "label", "create", lb, "-R", repo, "--color", color, "--force"]
        if desc:
            cmd.extend(["--description", desc])
        res = subprocess.run(cmd, capture_output=True, text=True)
        if res.returncode == 0:
            known_labels.add(lb)


def upload_testflight_screenshot(repo, tf_id, idx, url):
    try:
        req = urllib.request.Request(url, headers={"User-Agent": "Kong-Feedback-Sync/1.0"})
        with urllib.request.urlopen(req, timeout=20) as resp:
            data = resp.read()
            ctype = (resp.headers.get("Content-Type") or "").lower()
    except Exception:
        return None
    if not data:
        return None
    ext = "png" if "png" in ctype else "jpg"
    rel_path = f"attachments/testflight/{tf_id}/screenshot-{idx}.{ext}"
    payload = {
        "message": f"chore(testflight): archive screenshot {idx} for {tf_id}",
        "content": base64.b64encode(data).decode("ascii"),
    }
    # If already uploaded from an earlier run, reuse existing blob URL.
    check = subprocess.run(
        ["gh", "api", f"repos/{repo}/contents/{rel_path}"],
        capture_output=True, text=True,
    )
    if check.returncode == 0:
        return f"https://github.com/{repo}/blob/main/{rel_path}?raw=1"
    put = subprocess.run(
        ["gh", "api", "-X", "PUT", f"repos/{repo}/contents/{rel_path}", "--input", "-"],
        input=json.dumps(payload), capture_output=True, text=True,
    )
    if put.returncode != 0:
        return None
    return f"https://github.com/{repo}/blob/main/{rel_path}?raw=1"


def fetch_testflight_crash_excerpt(tf_id):
    try:
        raw = run_json("asc", "testflight", "crashes", "log", "--submission-id", tf_id, "--output", "json")
    except Exception:
        return ""
    log_text = ""
    if isinstance(raw, dict):
        data = raw.get("data")
        if isinstance(data, dict):
            log_text = (data.get("attributes") or {}).get("log") or ""
        elif isinstance(raw.get("log"), str):
            log_text = raw["log"]
    if not log_text:
        return ""
    if len(log_text) > MAX_CRASH_LOG_CHARS:
        log_text = log_text[:MAX_CRASH_LOG_CHARS] + "\n... [truncated]"
    return log_text.strip()


def build_testflight_issue(repo, item, include_crash_log=True):
    kind_title = "Crash" if item["kind"] == "crash" else "Feedback"
    ver = item["version"]
    build = item["build"]
    ver_disp = f"v{ver} ({build})" if ver != "?" else f"build {build}"
    summary = item["comment"] or ("Crash report" if item["kind"] == "crash" else "TestFlight feedback")
    short_summary = summary.splitlines()[0][:80]
    title = f"[{kind_title}][{item['platform']}][TestFlight] {ver_disp} {short_summary}"

    meta = {
        "source": "testflight",
        "tf_id": item["id"],
        "kind": item["kind"],
        "platform": item["platform"],
        "app_version": ver,
        "build": build,
        "os_version": item["os_version"],
        "device_model": item["device"],
        "created_date": item["created_date"],
    }
    lines = [
        f"<!-- kong-tf-id:{item['id']} -->",
        f"<!-- kong-tf-meta {json.dumps(meta, ensure_ascii=False)} -->",
        "",
        "## Summary",
        summary,
        "",
        "## Environment",
        "| Field | Value |",
        "| --- | --- |",
        "| Source | `TestFlight` |",
        f"| Submission ID | `{item['id']}` |",
        f"| Kind | `{item['kind']}` |",
        f"| Platform | `{item['platform']}` |",
        f"| App Version | `{ver} ({build})` |",
        f"| OS Version | `{item['os_version'] or '-'}` |",
        f"| Device Model | `{item['device'] or '-'}` |",
        f"| Tester | `{item['tester']}` |",
        f"| Created At | `{item['created_date']}` |",
        "",
    ]

    shots = item.get("screenshots") or []
    if shots:
        lines.append("## Screenshots")
        for idx, sh in enumerate(shots, 1):
            shot_url = sh.get("url") if isinstance(sh, dict) else ""
            if not shot_url:
                continue
            archived = upload_testflight_screenshot(repo, item["id"], idx, shot_url)
            if archived:
                lines.append(f"### {idx}. `screenshot-{idx}`")
                lines.append(f"![screenshot-{idx}]({archived})")
                lines.append("")
            else:
                lines.append(f"- Screenshot {idx} (download unavailable at sync time)")
        lines.append("")

    if item["kind"] == "crash" and include_crash_log:
        excerpt = fetch_testflight_crash_excerpt(item["id"])
        if excerpt:
            lines.extend([
                "## Crash Log (TestFlight)",
                "<details>",
                "<summary>TestFlight crash log excerpt</summary>",
                "",
                "```text",
                excerpt,
                "```",
                "</details>",
                "",
            ])

    labels = [
        "source:testflight",
        f"type:{item['kind']}",
        f"platform:{item['platform']}",
    ]
    if ver and ver != "?":
        labels.append(f"ver:{ver}")
    return title, "\n".join(lines).strip() + "\n", labels


def sync_testflight_to_github(repo, app_id, limit, tf_index):
    tf_items = fetch_testflight(app_id, limit)
    missing = [it for it in tf_items if it["id"] not in tf_index]
    if not missing:
        return []

    known_labels = set()
    try:
        existing = run_json("gh", "label", "list", "-R", repo, "--limit", "100", "--json", "name")
        known_labels = {l.get("name", "") for l in existing}
    except Exception:
        pass

    created = []
    for it in missing:
        title, body, labels = build_testflight_issue(repo, it)
        ensure_labels(repo, labels, known_labels)
        cmd = ["gh", "issue", "create", "-R", repo, "--title", title, "--body-file", "-"]
        for lb in labels:
            cmd.extend(["--label", lb])
        url = run_cmd(*cmd, input_text=body).strip()
        created.append((it["id"], url))
    return created


def cmd_list(args, sync_only=False):
    app_id = args.app or DEFAULT_APP_ID
    repo = args.repo or DEFAULT_FEEDBACK_REPO
    warnings = []
    synced = []

    gh_items, tf_index, gh_err = fetch_github_issues(repo, max(args.limit, 200))
    if gh_err:
        warnings.append(f"GitHub ({repo}) fetch failed: {gh_err}")

    if not args.skip_testflight and not args.no_sync and not gh_err:
        try:
            synced = sync_testflight_to_github(repo, app_id, args.limit, tf_index)
            if synced:
                gh_items, tf_index, gh_err = fetch_github_issues(repo, max(args.limit, 200))
                if gh_err:
                    warnings.append(f"GitHub ({repo}) refresh failed: {gh_err}")
        except Exception as exc:
            warnings.append(f"TestFlight sync failed: {exc}")

    if sync_only:
        ts = datetime.now(timezone.utc).astimezone().strftime("%Y-%m-%d %H:%M:%S %z")
        if args.json:
            print(json.dumps({"synced": [{"tf_id": tid, "url": u} for tid, u in synced], "warnings": warnings}, ensure_ascii=False, indent=2))
            return 0
        for w in warnings:
            print(f"[{ts}] [WARN] {w}", file=sys.stderr)
        if not synced:
            if not args.quiet:
                print(f"[{ts}] All TestFlight items are already synced to {repo}.")
        else:
            for tid, u in synced:
                print(f"[{ts}] Synced TestFlight {tid} -> {u}")
        return 0

    unhandled = []
    handled = []
    for item in gh_items:
        if args.testflight_only and item["source"] != "testflight":
            continue
        if item["state"] == "CLOSED":
            item["status"] = "closed"
            item["resolution"] = item.get("last_note", "")
            handled.append(item)
        else:
            item["status"] = "open"
            unhandled.append(item)

    if args.json:
        payload = {
            "unhandled": unhandled,
            "synced": [{"tf_id": tid, "url": u} for tid, u in synced],
            "warnings": warnings,
        }
        if not args.unhandled_only:
            payload["handled"] = handled
        print(json.dumps(payload, ensure_ascii=False, indent=2))
        return 0

    for w in warnings:
        print(f"[WARN] {w}", file=sys.stderr)
    if synced:
        print(f"[SYNC] Created {len(synced)} new TestFlight issue(s) in {repo}:")
        for tid, u in synced:
            print(f"  - {tid} -> {u}")
        print()

    print(f"=== UNHANDLED ({len(unhandled)}) ===")
    if not unhandled:
        print("  (none - all TestFlight & GitHub feedback/crashes have been handled)")
    for it in unhandled:
        src = it["source"].upper()
        tf_extra = f" (tf:{it['tf_id']})" if it.get("tf_id") else ""
        print(
            f"- [{src}:{it['kind'].upper()}] {it['id']}{tf_extra} | {it['created_date']} | {it['platform']} | v{it['version']}"
        )
        if it.get("title"):
            print(f"    {it['title']}")

    if not args.unhandled_only:
        print(f"\n=== HANDLED ({len(handled)}) ===")
        for it in handled:
            src = it["source"].upper()
            tf_extra = f" (tf:{it['tf_id']})" if it.get("tf_id") else ""
            print(
                f"- [{src}:{it['kind'].upper()}:{it['status']}] {it['id']}{tf_extra} | {it['created_date']} | {it['platform']} | v{it['version']}"
            )
            if it.get("title"):
                print(f"    title: {it['title']}")
            if it.get("resolution"):
                print(f"    resolution: {it['resolution']}")
    return 0


def cmd_resolve(args):
    repo = args.repo or DEFAULT_FEEDBACK_REPO
    target = args.id.strip()
    m = re.fullmatch(r"(?:GH-|#)?([0-9]+)", target, re.IGNORECASE)
    if m:
        num = m.group(1)
    else:
        _, tf_index, gh_err = fetch_github_issues(repo, 200)
        if gh_err:
            raise RuntimeError(f"GitHub ({repo}) fetch failed: {gh_err}")
        rec = tf_index.get(target)
        if not rec:
            sync_testflight_to_github(repo, args.app or DEFAULT_APP_ID, 50, tf_index)
            _, tf_index, gh_err = fetch_github_issues(repo, 200)
            rec = tf_index.get(target)
        if not rec:
            raise RuntimeError(f"No GitHub issue found for TestFlight submission {target} in {repo}")
        num = str(rec["number"])

    cmd = ["gh", "issue", "close", num, "-R", repo]
    note = args.note.strip()
    if args.fixed_in:
        note = f"Fixed in {args.fixed_in}.\n\n{note}"
    if note:
        cmd.extend(["--comment", note])
    run_cmd(*cmd)
    print(f"Closed GitHub issue #{num} in {repo}")
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="cmd")

    def add_common_list_args(p):
        p.add_argument("--app", default=DEFAULT_APP_ID)
        p.add_argument("--repo", default=DEFAULT_FEEDBACK_REPO)
        p.add_argument("--limit", type=int, default=50)
        p.add_argument("--unhandled-only", action="store_true")
        p.add_argument("--skip-testflight", action="store_true")
        p.add_argument("--no-sync", action="store_true", help="Do not create new GitHub issues for unsynced TestFlight items")
        p.add_argument("--testflight-only", action="store_true", help="Filter output to TestFlight-synced issues only")
        p.add_argument("--quiet", action="store_true", help="Suppress output on sync when no new items were created")
        p.add_argument("--json", action="store_true")

    p_list = sub.add_parser("list", help="Sync TestFlight into GitHub Issues and list all open/closed feedback & crashes")
    add_common_list_args(p_list)

    p_sync = sub.add_parser("sync", help="Sync unsynced TestFlight feedback & crashes into GitHub Issues")
    add_common_list_args(p_sync)

    p_res = sub.add_parser("resolve", help="Close a GitHub feedback issue by GH-<num> or TestFlight submission ID")
    p_res.add_argument("id", help="GH-<number> (or #number) or TestFlight submission ID")
    p_res.add_argument("--app", default=DEFAULT_APP_ID)
    p_res.add_argument("--repo", default=DEFAULT_FEEDBACK_REPO)
    p_res.add_argument("--fixed-in")
    p_res.add_argument("--note", required=True)

    argv = sys.argv[1:]
    if not argv or (argv[0] not in ("list", "sync", "resolve", "-h", "--help")):
        argv = ["list", *argv]
    args = parser.parse_args(argv)
    if args.cmd == "resolve":
        return cmd_resolve(args)
    return cmd_list(args, sync_only=(args.cmd == "sync"))


if __name__ == "__main__":
    sys.exit(main())
