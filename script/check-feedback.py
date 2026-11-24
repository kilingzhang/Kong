#!/usr/bin/env python3
"""Unified feedback & crash triage CLI across TestFlight (iOS/iPadOS) and GitHub Issues (macOS/iOS/iPadOS)."""

import argparse
from datetime import datetime, timezone
import json
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parent.parent
TRIAGE_PATH = ROOT / "docs" / "testflight-triage.json"
DEFAULT_APP_ID = "6836250287"
DEFAULT_FEEDBACK_REPO = "kilingzhang/kong-feedback"


def run_json(*cmd):
    res = subprocess.run(cmd, capture_output=True, text=True)
    if res.returncode != 0:
        raise RuntimeError(f"{' '.join(cmd[:4])} failed (exit {res.returncode}): {res.stderr.strip()}")
    return json.loads(res.stdout)


def load_triage():
    if not TRIAGE_PATH.exists():
        return {"app_id": DEFAULT_APP_ID, "bundle_id": "app.kong", "items": {}}
    return json.loads(TRIAGE_PATH.read_text())


def save_triage(doc):
    TRIAGE_PATH.parent.mkdir(parents=True, exist_ok=True)
    TRIAGE_PATH.write_text(json.dumps(doc, ensure_ascii=False, indent=2) + "\n")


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
                "source": "testflight",
                "id": item["id"],
                "kind": kind,
                "platform": (a.get("deviceFamily") or "ios").lower(),
                "created_date": a.get("createdDate", ""),
                "version": f"{mver} ({bnum})",
                "tester": t_attr.get("email") or a.get("email") or tid or "-",
                "device": a.get("deviceModel", ""),
                "os_version": a.get("osVersion", ""),
                "title": a.get("comment") or "",
                "screenshots": len(a.get("screenshots") or []),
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
    return normalize("feedback", fb) + normalize("crash", cr)


def fetch_github_issues(repo, limit):
    try:
        issues = run_json(
            "gh", "issue", "list", "-R", repo, "--state", "all", "--limit", str(limit),
            "--json", "number,title,state,labels,createdAt,closedAt,comments,url",
        )
    except Exception as exc:
        return [], str(exc)

    out = []
    for it in issues:
        labels = [l.get("name", "") for l in (it.get("labels") or [])]
        kind = "feedback"
        platform = "unknown"
        version = "?"
        for lb in labels:
            if lb.startswith("type:"):
                kind = lb.split(":", 1)[1]
            elif lb.startswith("platform:"):
                platform = lb.split(":", 1)[1]
            elif lb.startswith("ver:"):
                version = lb.split(":", 1)[1]
        comments = it.get("comments") or []
        last_note = comments[-1].get("body", "").splitlines()[0] if comments else ""
        out.append({
            "source": "github",
            "id": f"GH-{it['number']}",
            "number": it["number"],
            "kind": kind,
            "platform": platform,
            "created_date": it.get("createdAt", ""),
            "closed_at": it.get("closedAt") or "",
            "state": (it.get("state") or "OPEN").upper(),
            "version": version,
            "title": it.get("title") or "",
            "last_note": last_note,
            "url": it.get("url") or "",
        })
    return out, None


def cmd_list(args):
    triage = load_triage()
    handled_tf = triage.get("items", {})
    app_id = args.app or triage.get("app_id") or DEFAULT_APP_ID
    repo = args.repo or DEFAULT_FEEDBACK_REPO

    unhandled = []
    handled = []
    warnings = []

    if not args.skip_testflight:
        try:
            for item in fetch_testflight(app_id, args.limit):
                rec = handled_tf.get(item["id"])
                if rec:
                    item["status"] = rec.get("status", "handled")
                    item["resolution"] = rec.get("resolution", "")
                    item["fixed_in"] = rec.get("fixed_in", "")
                    handled.append(item)
                else:
                    item["status"] = "open"
                    unhandled.append(item)
        except Exception as exc:
            warnings.append(f"TestFlight fetch failed: {exc}")

    if not args.skip_github:
        gh_items, gh_err = fetch_github_issues(repo, args.limit)
        if gh_err:
            warnings.append(f"GitHub ({repo}) fetch skipped/failed: {gh_err}")
        for item in gh_items:
            if item["state"] == "CLOSED":
                item["status"] = "closed"
                item["resolution"] = item.get("last_note", "")
                handled.append(item)
            else:
                item["status"] = "open"
                unhandled.append(item)

    if args.json:
        payload = {"unhandled": unhandled, "warnings": warnings}
        if not args.unhandled_only:
            payload["handled"] = handled
        print(json.dumps(payload, ensure_ascii=False, indent=2))
        return 0

    for w in warnings:
        print(f"[WARN] {w}", file=sys.stderr)

    print(f"=== UNHANDLED ({len(unhandled)}) ===")
    if not unhandled:
        print("  (none - all TestFlight & GitHub feedback/crashes have been handled)")
    for it in unhandled:
        src = it["source"].upper()
        print(
            f"- [{src}:{it['kind'].upper()}] {it['id']} | {it['created_date']} | {it['platform']} | v{it['version']}"
        )
        if it.get("title"):
            print(f"    {it['title']}")

    if not args.unhandled_only:
        print(f"\n=== HANDLED ({len(handled)}) ===")
        for it in handled:
            src = it["source"].upper()
            extra = f" | fixed_in={it['fixed_in']}" if it.get("fixed_in") else ""
            print(
                f"- [{src}:{it['kind'].upper()}:{it['status']}] {it['id']} | {it['created_date']} | {it['platform']} | v{it['version']}{extra}"
            )
            if it.get("title"):
                print(f"    title: {it['title']}")
            if it.get("resolution"):
                print(f"    resolution: {it['resolution']}")
    return 0


def cmd_resolve(args):
    target = args.id.strip()
    m = re.fullmatch(r"(?:GH-|#)?([0-9]+)", target, re.IGNORECASE)
    if m:
        num = m.group(1)
        repo = args.repo or DEFAULT_FEEDBACK_REPO
        cmd = ["gh", "issue", "close", num, "-R", repo]
        if args.note:
            cmd.extend(["--comment", args.note])
        res = subprocess.run(cmd, capture_output=True, text=True)
        if res.returncode != 0:
            raise RuntimeError(f"gh issue close #{num} failed: {res.stderr.strip()}")
        print(f"Closed GitHub issue #{num} in {repo}")
        return 0

    triage = load_triage()
    items = triage.setdefault("items", {})
    now = datetime.now(timezone.utc).astimezone().isoformat(timespec="seconds")
    entry = items.get(target, {})
    entry.update({
        "kind": args.kind or entry.get("kind", "feedback"),
        "status": args.status,
        "handled_at": now,
    })
    if args.fixed_in:
        entry["fixed_in"] = args.fixed_in
    if args.note:
        entry["resolution"] = args.note
    items[target] = entry
    save_triage(triage)
    print(f"Marked TestFlight submission {target} as {args.status} in {TRIAGE_PATH}")
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="cmd")

    p_list = sub.add_parser("list", help="Pull and summarize TestFlight + GitHub feedback & crashes")
    p_list.add_argument("--app", default=DEFAULT_APP_ID)
    p_list.add_argument("--repo", default=DEFAULT_FEEDBACK_REPO)
    p_list.add_argument("--limit", type=int, default=50)
    p_list.add_argument("--unhandled-only", action="store_true")
    p_list.add_argument("--skip-testflight", action="store_true")
    p_list.add_argument("--skip-github", action="store_true")
    p_list.add_argument("--json", action="store_true")

    p_res = sub.add_parser("resolve", help="Close a GitHub feedback issue (GH-123) or mark a TestFlight submission ID")
    p_res.add_argument("id", help="GH-<number> (or #number) for GitHub issues, or TestFlight submission ID")
    p_res.add_argument("--repo", default=DEFAULT_FEEDBACK_REPO)
    p_res.add_argument("--kind", choices=["feedback", "crash"])
    p_res.add_argument("--status", default="fixed", choices=["fixed", "investigated", "wontfix", "open"])
    p_res.add_argument("--fixed-in")
    p_res.add_argument("--note", required=True)

    argv = sys.argv[1:]
    if not argv or (argv[0] not in ("list", "resolve", "-h", "--help")):
        argv = ["list", *argv]
    args = parser.parse_args(argv)
    if args.cmd == "resolve":
        return cmd_resolve(args)
    return cmd_list(args)


if __name__ == "__main__":
    sys.exit(main())
