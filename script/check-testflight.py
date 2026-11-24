#!/usr/bin/env python3
"""Pull TestFlight feedback & crash reports and join against docs/testflight-triage.json."""

import argparse
from datetime import datetime, timezone
import json
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parent.parent
TRIAGE_PATH = ROOT / "docs" / "testflight-triage.json"
DEFAULT_APP_ID = "6836250287"


def run_asc(*args):
    res = subprocess.run(["asc", *args, "--output", "json"], capture_output=True, text=True)
    if res.returncode != 0:
        raise RuntimeError(f"asc {' '.join(args[:3])} failed (exit {res.returncode}): {res.stderr.strip()}")
    return json.loads(res.stdout)


def load_triage():
    if not TRIAGE_PATH.exists():
        return {"app_id": DEFAULT_APP_ID, "bundle_id": "app.kong", "items": {}}
    return json.loads(TRIAGE_PATH.read_text())


def save_triage(doc):
    TRIAGE_PATH.parent.mkdir(parents=True, exist_ok=True)
    TRIAGE_PATH.write_text(json.dumps(doc, ensure_ascii=False, indent=2) + "\n")


def fetch_items(app_id, limit):
    builds_resp = run_asc(
        "builds", "list", "--app", app_id, "--sort", "-uploadedDate",
        "--limit", "30", "--include", "preReleaseVersion",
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
        mver = prv_by_id.get(pr_id, "?")
        build_ver_map[bid] = (mver, bnum)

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
                "created_date": a.get("createdDate", ""),
                "version": mver,
                "build": bnum,
                "tester": t_attr.get("email") or a.get("email") or tid or "-",
                "device": a.get("deviceModel", ""),
                "os_version": a.get("osVersion", ""),
                "comment": a.get("comment") or "",
                "screenshots": len(a.get("screenshots") or []),
            })
        return out

    fb = run_asc(
        "testflight", "feedback", "list", "--app", app_id,
        "--sort", "-createdDate", "--limit", str(limit),
        "--include", "build,tester", "--include-screenshots",
    )
    cr = run_asc(
        "testflight", "crashes", "list", "--app", app_id,
        "--sort", "-createdDate", "--limit", str(limit),
        "--include", "build,tester",
    )
    return normalize("feedback", fb), normalize("crash", cr)


def cmd_list(args):
    triage = load_triage()
    app_id = args.app or triage.get("app_id") or DEFAULT_APP_ID
    handled_map = triage.get("items", {})
    feedback, crashes = fetch_items(app_id, args.limit)
    all_items = feedback + crashes

    unhandled = []
    handled = []
    for item in all_items:
        rec = handled_map.get(item["id"])
        merged = dict(item)
        if rec:
            merged["triage"] = rec
            handled.append(merged)
        else:
            merged["triage"] = None
            unhandled.append(merged)

    if args.json:
        payload = {"unhandled": unhandled}
        if not args.unhandled_only:
            payload["handled"] = handled
        print(json.dumps(payload, ensure_ascii=False, indent=2))
        return 0

    print(f"=== UNHANDLED ({len(unhandled)}) ===")
    if not unhandled:
        print("  (none - all fetched TestFlight feedback & crashes have been triaged)")
    for it in unhandled:
        tag = f"[{it['kind'].upper()}]"
        extra = f" screenshots={it['screenshots']}" if it["kind"] == "feedback" else ""
        print(
            f"- {tag} {it['id']} | {it['created_date']} | v{it['version']} ({it['build']}) "
            f"| {it['device']} iOS {it['os_version']} | {it['tester']}{extra}"
        )
        if it["comment"]:
            print(f"    comment: {it['comment']}")

    if not args.unhandled_only:
        print(f"\n=== HANDLED ({len(handled)}) ===")
        for it in handled:
            tr = it["triage"]
            tag = f"[{it['kind'].upper()}:{tr.get('status', 'handled')}]"
            print(
                f"- {tag} {it['id']} | {it['created_date']} | v{it['version']} ({it['build']}) "
                f"| {it['tester']} | fixed_in={tr.get('fixed_in', '-')}"
            )
            if it["comment"]:
                print(f"    comment: {it['comment']}")
            if tr.get("resolution"):
                print(f"    resolution: {tr['resolution']}")
    return 0


def cmd_mark(args):
    triage = load_triage()
    items = triage.setdefault("items", {})
    now = datetime.now(timezone.utc).astimezone().isoformat(timespec="seconds")
    entry = items.get(args.submission_id, {})
    entry.update({
        "kind": args.kind or entry.get("kind", "feedback"),
        "status": args.status,
        "handled_at": now,
    })
    if args.fixed_in:
        entry["fixed_in"] = args.fixed_in
    if args.root_cause:
        entry["root_cause"] = args.root_cause
    if args.resolution:
        entry["resolution"] = args.resolution
    if args.files:
        entry["files"] = args.files
    items[args.submission_id] = entry
    save_triage(triage)
    print(f"Marked {args.submission_id} as {args.status} in {TRIAGE_PATH}")
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="cmd")

    p_list = sub.add_parser("list", help="Fetch and compare TestFlight feedback & crashes against triage ledger")
    p_list.add_argument("--app", default=DEFAULT_APP_ID)
    p_list.add_argument("--limit", type=int, default=50)
    p_list.add_argument("--unhandled-only", action="store_true")
    p_list.add_argument("--json", action="store_true")

    p_mark = sub.add_parser("mark", help="Record triage status for a TestFlight submission ID")
    p_mark.add_argument("submission_id")
    p_mark.add_argument("--kind", choices=["feedback", "crash"])
    p_mark.add_argument("--status", required=True, choices=["fixed", "investigated", "wontfix", "open"])
    p_mark.add_argument("--fixed-in")
    p_mark.add_argument("--root-cause")
    p_mark.add_argument("--resolution")
    p_mark.add_argument("--files", nargs="*")

    args = parser.parse_args()
    if args.cmd == "mark":
        return cmd_mark(args)
    if args.cmd is None:
        args = p_list.parse_args([])
    return cmd_list(args)


if __name__ == "__main__":
    sys.exit(main())
