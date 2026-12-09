#!/usr/bin/env python3
"""Unified feedback & crash triage CLI backed exclusively by GitHub Issues.

TestFlight feedback & crash submissions (iOS/iPadOS via `asc`) are automatically
synced into `kilingzhang/kong-feedback` as GitHub Issues tagged with
`source:testflight` and `<!-- kong-tf-id:<id> -->` so every platform and source
shares one issue tracker with zero local triage files.

Unclaimed open issues can be dispatched directly to Kong's local Unix-socket
Webhook Scheduled Task (`dispatch` / `run`) using a GitHub-label state machine
(`status:queued` -> `status:in-progress` -> `status:done` / `status:needs-human`)
with concurrency backpressure and stale-queue protection.

Dispatch credentials come from `feedback-dispatch.json` when present; if that
file is gone, they are rebuilt from the local `kong.db` scheduled-task record.
"""

import argparse
import base64
from contextlib import contextmanager
from datetime import datetime, timezone
import fcntl
import hashlib
import hmac
import http.client
import json
import os
from pathlib import Path
import re
import socket
import sqlite3
import subprocess
import sys
import time
import urllib.request

DEFAULT_APP_ID = "6836250287"
DEFAULT_FEEDBACK_REPO = "kilingzhang/kong-feedback"
DEFAULT_DISPATCH_CONFIG = Path.home() / "Library/Application Support/Kong/feedback-dispatch.json"
DEFAULT_KONG_DB = Path.home() / "Library/Application Support/Kong/kong.db"
DEFAULT_DISPATCH_TASK_ID = "scheduled-task:kong-feedback-auto-fix"
DEFAULT_KONG_SOCKET = Path.home() / "Library/Application Support/Kong/server.sock"
DEFAULT_KONG_CLI = Path("/Applications/Kong.app/Contents/Helpers/kong")
DEFAULT_LOCK_PATH = Path.home() / "Library/Logs/Kong/feedback-dispatch.lock"
DEFAULT_MAX_INFLIGHT = 3
DEFAULT_STALE_QUEUED_MINUTES = 30
DEFAULT_DISPATCH_SPACING_SECONDS = 3.0
DISPATCH_WEBHOOK_ROUTE_PREFIX = "/api/hooks"

TF_MARKER_RE = re.compile(r"<!--\s*kong-tf-id:([A-Za-z0-9_\-]+)\s*-->")
DISPATCH_MARKER_RE = re.compile(r"<!--\s*kong-dispatch\s+(\{.*?\})\s*-->")
MAX_CRASH_LOG_CHARS = 16000

STATUS_QUEUED = "status:queued"
STATUS_IN_PROGRESS = "status:in-progress"
STATUS_NEEDS_HUMAN = "status:needs-human"
STATUS_DONE = "status:done"
WORKFLOW_STATUS_LABELS = (
    STATUS_QUEUED,
    STATUS_IN_PROGRESS,
    STATUS_NEEDS_HUMAN,
    STATUS_DONE,
)
CLAIMED_OR_SKIP_LABELS = frozenset(WORKFLOW_STATUS_LABELS)
INFLIGHT_LABELS = frozenset({STATUS_QUEUED, STATUS_IN_PROGRESS})

LABEL_STYLES = {
    "source:testflight": ("0052cc", "Synced from Apple TestFlight"),
    "type:feedback": ("1d76db", "User feedback or feature request"),
    "type:bug": ("d93f0b", "Bug report"),
    "type:crash": ("b60205", "Application crash report"),
    "platform:macos": ("5319e7", "macOS client"),
    "platform:ios": ("0e8a16", "iOS client"),
    "platform:ipados": ("006b75", "iPadOS client"),
    STATUS_QUEUED: ("fbca04", "Dispatched to Kong webhook, waiting for agent claim"),
    STATUS_IN_PROGRESS: ("1d76db", "Actively being fixed by a Kong agent session"),
    STATUS_NEEDS_HUMAN: ("d93f0b", "Needs human triage, decision, or manual merge"),
    STATUS_DONE: ("0e8a16", "Fix verified and merged to main"),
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


def parse_iso_utc(raw):
    text = (raw or "").strip()
    if not text:
        return None
    if text.endswith("Z"):
        text = text[:-1] + "+00:00"
    try:
        dt = datetime.fromisoformat(text)
    except ValueError:
        return None
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=timezone.utc)
    return dt.astimezone(timezone.utc)


def format_iso_utc(dt):
    return dt.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def extract_dispatch_history(comments):
    """Return all parsed `<!-- kong-dispatch {...} -->` entries from issue comments."""
    entries = []
    for c in comments or []:
        body = c.get("body") or "" if isinstance(c, dict) else str(c or "")
        for m in DISPATCH_MARKER_RE.finditer(body):
            try:
                parsed = json.loads(m.group(1))
                if isinstance(parsed, dict):
                    entries.append(parsed)
            except Exception:
                continue
    return entries


def next_dispatch_attempt(comments):
    history = extract_dispatch_history(comments)
    max_attempt = len(history)
    for entry in history:
        try:
            max_attempt = max(max_attempt, int(entry.get("attempt", 0)))
        except (TypeError, ValueError):
            pass
    return max_attempt + 1


def latest_queued_timestamp(issue):
    """Return the UTC datetime when this issue was most recently queued."""
    history = extract_dispatch_history(issue.get("comments"))
    for entry in reversed(history):
        dt = parse_iso_utc(entry.get("dispatched_at"))
        if dt is not None:
            return dt
    return parse_iso_utc(issue.get("updated_at")) or parse_iso_utc(issue.get("created_date"))


def workflow_status_tag(labels):
    lset = set(labels or [])
    if STATUS_IN_PROGRESS in lset:
        return "in-progress"
    if STATUS_QUEUED in lset:
        return "queued"
    if STATUS_NEEDS_HUMAN in lset:
        return "needs-human"
    if STATUS_DONE in lset:
        return "done"
    return "unclaimed"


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
            "--json", "number,title,state,labels,createdAt,updatedAt,closedAt,comments,url,body",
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
            "updated_at": it.get("updatedAt") or "",
            "closed_at": it.get("closedAt") or "",
            "state": (it.get("state") or "OPEN").upper(),
            "version": version,
            "title": it.get("title") or "",
            "last_note": last_note,
            "comments": comments,
            "url": it.get("url") or "",
            "labels": labels,
            "workflow_status": workflow_status_tag(labels),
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


# --- Local Kong Webhook Dispatch (GitHub-Label State Machine) ---


@contextmanager
def single_instance_lock(lock_path=DEFAULT_LOCK_PATH):
    path = Path(lock_path)
    path.parent.mkdir(parents=True, exist_ok=True)
    fd = os.open(str(path), os.O_CREAT | os.O_RDWR, 0o600)
    acquired = False
    try:
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            acquired = True
        except BlockingIOError:
            acquired = False
        yield acquired
    finally:
        if acquired:
            try:
                fcntl.flock(fd, fcntl.LOCK_UN)
            except OSError:
                pass
        os.close(fd)


class UnixHTTPConnection(http.client.HTTPConnection):
    """HTTP/1.1 connection over a local Unix domain socket."""

    def __init__(self, socket_path, timeout=15.0):
        super().__init__("localhost", timeout=timeout)
        self.socket_path = str(socket_path)

    def connect(self):
        sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        sock.settimeout(self.timeout)
        sock.connect(self.socket_path)
        self.sock = sock


def compute_hmac_signature(secret, raw_body, prefix="sha256="):
    digest = hmac.new(secret.encode("utf-8"), raw_body, hashlib.sha256).hexdigest()
    return f"{prefix}{digest}"


def finalize_dispatch_config(data, source):
    if not data.get("webhook_path"):
        raise ValueError(f"Missing webhook_path in {source}")
    if not data.get("hmac_secret"):
        raise ValueError(f"Missing hmac_secret in {source}")
    data.setdefault("socket_path", str(DEFAULT_KONG_SOCKET))
    data.setdefault("max_inflight", DEFAULT_MAX_INFLIGHT)
    data.setdefault("stale_queued_minutes", DEFAULT_STALE_QUEUED_MINUTES)
    data.setdefault("dispatch_spacing_seconds", DEFAULT_DISPATCH_SPACING_SECONDS)
    return data


def load_dispatch_config_from_kong_db(task_id=DEFAULT_DISPATCH_TASK_ID, db_path=DEFAULT_KONG_DB):
    """Rebuild the dispatch config from Kong's SQLite scheduled-task record.

    The webhook token and HMAC secret live in kong.db, so a state-directory
    cleanup cannot permanently break the feedback pipeline.
    """
    path = Path(db_path)
    if not path.exists():
        raise FileNotFoundError(f"Kong database not found at {path}")
    try:
        conn = sqlite3.connect(f"file:{path}?mode=ro", uri=True, timeout=2.0)
    except sqlite3.Error as exc:
        raise RuntimeError(f"Cannot open Kong database {path} read-only: {exc}") from exc
    try:
        rows = conn.execute("SELECT id, data_json FROM scheduled_tasks").fetchall()
    except sqlite3.Error as exc:
        raise RuntimeError(f"Cannot read scheduled tasks from {path}: {exc}") from exc
    finally:
        conn.close()

    candidates = []
    for _, raw in rows:
        try:
            record = json.loads(raw or "{}")
        except (TypeError, ValueError):
            continue
        task = record.get("task") or {}
        if (task.get("schedule") or {}).get("type") != "webhook" or not task.get("enabled", True):
            continue
        candidate_id = str(task.get("id") or "").strip()
        token = str(record.get("webhook_token") or "").strip()
        secret = str(record.get("webhook_secret") or "").strip()
        if not candidate_id or not token or not secret:
            continue
        search_text = " ".join(
            str(task.get(key) or "") for key in ("id", "title", "prompt")
        ).lower()
        candidates.append((candidate_id, search_text, {
            "task_id": candidate_id,
            "webhook_path": f"{DISPATCH_WEBHOOK_ROUTE_PREFIX}/{candidate_id}/{token}",
            "hmac_secret": secret,
        }))

    if task_id:
        for candidate_id, _, config in candidates:
            if candidate_id == task_id:
                return finalize_dispatch_config(config, f"{path} ({candidate_id})")
    matching = [config for _, search_text, config in candidates if "kong-feedback" in search_text]
    if len(matching) == 1:
        return finalize_dispatch_config(matching[0], path)
    if len(candidates) == 1:
        return finalize_dispatch_config(candidates[0][2], path)
    if not candidates:
        raise RuntimeError(f"No enabled webhook scheduled task with a token and secret in {path}")
    names = ", ".join(candidate_id for candidate_id, _, _ in candidates)
    raise RuntimeError(f"Multiple webhook scheduled tasks in {path}; cannot choose one: {names}")


def load_dispatch_config(
    config_path=DEFAULT_DISPATCH_CONFIG,
    db_path=DEFAULT_KONG_DB,
    allow_db_fallback=None,
):
    path = Path(config_path)
    if path.exists():
        return finalize_dispatch_config(json.loads(path.read_text(encoding="utf-8")), path)
    if allow_db_fallback is None:
        allow_db_fallback = path == Path(DEFAULT_DISPATCH_CONFIG)
    if not allow_db_fallback:
        raise FileNotFoundError(f"Dispatch config not found at {path}")
    try:
        return load_dispatch_config_from_kong_db(db_path=db_path)
    except Exception as exc:
        raise FileNotFoundError(
            f"Dispatch config not found at {path}, and the Kong database fallback failed: {exc}"
        ) from exc


def post_kong_webhook(socket_path, webhook_path, hmac_secret, payload, timeout=15.0):
    raw_body = json.dumps(payload, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    sig = compute_hmac_signature(hmac_secret, raw_body, prefix="sha256=")
    headers = {
        "Host": "localhost",
        "Content-Type": "application/json",
        "Content-Length": str(len(raw_body)),
        "X-Hub-Signature-256": sig,
        "User-Agent": "Kong-Feedback-Dispatcher/1.0",
    }
    conn = UnixHTTPConnection(socket_path, timeout=timeout)
    try:
        conn.request("POST", webhook_path, body=raw_body, headers=headers)
        resp = conn.getresponse()
        body_bytes = resp.read()
        outcome_hdr = (resp.getheader("X-Kong-Hook-Outcome") or "").strip()
        try:
            body_json = json.loads(body_bytes.decode("utf-8")) if body_bytes else {}
        except Exception:
            body_json = {"raw": body_bytes.decode("utf-8", errors="replace")}
        return resp.status, outcome_hdr, body_json
    finally:
        conn.close()


def wait_for_kong_delivery_settle(task_id, delivery_id, timeout_sec=12.0, poll_interval=0.5, kong_cli=DEFAULT_KONG_CLI):
    """Wait briefly for Kong's async webhook launcher to finish starting the session.

    Returns (ok, error_message). Prevents back-to-back multi-issue dispatches from
    colliding on Kong's `activeRuns[taskID]` launch guard and immediately detects
    asynchronous `dispatch_failed` outcomes so `status:queued` can be rolled back.
    """
    if not task_id or not delivery_id or not Path(kong_cli).exists():
        return True, ""

    deadline = time.monotonic() + timeout_sec
    while time.monotonic() < deadline:
        try:
            delivery_res = run_json(
                str(kong_cli), "api", "call",
                "--input", json.dumps({"id": task_id, "delivery_id": delivery_id}),
                "agent.scheduled_tasks.webhook_deliveries.get",
            )
            delivery = delivery_res.get("delivery") or {}
            outcome = (delivery.get("outcome") or "").strip()
            if outcome == "dispatch_failed":
                return False, delivery.get("error") or "Kong webhook dispatch_failed"

            tasks_res = run_json(str(kong_cli), "api", "call", "agent.scheduled_tasks.list")
            task_row = next((t for t in tasks_res.get("tasks") or [] if t.get("id") == task_id), None)
            if task_row and task_row.get("last_run_status") != "running":
                # Re-check delivery once after launch settles.
                delivery_res2 = run_json(
                    str(kong_cli), "api", "call",
                    "--input", json.dumps({"id": task_id, "delivery_id": delivery_id}),
                    "agent.scheduled_tasks.webhook_deliveries.get",
                )
                d2 = delivery_res2.get("delivery") or {}
                if (d2.get("outcome") or "").strip() == "dispatch_failed":
                    return False, d2.get("error") or "Kong webhook dispatch_failed"
                return True, ""
        except Exception:
            return True, ""
        time.sleep(poll_interval)
    return True, ""


def edit_issue_labels(repo, number, add_labels=(), remove_labels=()):
    cmd = ["gh", "issue", "edit", str(number), "-R", repo]
    for lb in add_labels:
        cmd.extend(["--add-label", lb])
    for lb in remove_labels:
        cmd.extend(["--remove-label", lb])
    if len(cmd) == 5:
        return
    run_cmd(*cmd)


def comment_issue(repo, number, body):
    run_cmd("gh", "issue", "comment", str(number), "-R", repo, "--body", body)


def build_dispatch_payload(repo, issue, attempt, dispatched_at_iso):
    return {
        "event": "feedback_issue.dispatched",
        "dispatch_key": f"gh-issue-{issue['number']}-r{attempt}",
        "attempt": attempt,
        "repo": repo,
        "dispatched_at": dispatched_at_iso,
        "issue": {
            "id": issue["id"],
            "number": issue["number"],
            "title": issue.get("title") or "",
            "url": issue.get("url") or "",
            "source": issue.get("source") or "github",
            "kind": issue.get("kind") or "feedback",
            "platform": issue.get("platform") or "unknown",
            "version": issue.get("version") or "?",
            "tf_id": issue.get("tf_id") or "",
            "created_at": issue.get("created_date") or "",
            "labels": list(issue.get("labels") or []),
        },
    }


def dispatch_open_issues(
    repo,
    gh_items,
    config,
    *,
    now=None,
    dry_run=False,
    max_inflight=None,
    stale_minutes=None,
    ensure_labels_fn=ensure_labels,
    edit_labels_fn=edit_issue_labels,
    comment_fn=comment_issue,
    post_webhook_fn=post_kong_webhook,
    wait_settle_fn=wait_for_kong_delivery_settle,
    sleep_fn=time.sleep,
):
    """Run one state-machine dispatch cycle over GitHub issues.

    Guarantees:
    - Never re-claims `status:in-progress` (even if an agent runs for hours).
    - Never touches `status:needs-human` or `status:done` or `CLOSED` issues.
    - Escalates stale `status:queued` (> stale_minutes without agent claim) to `status:needs-human`.
    - Caps combined (`status:queued` + `status:in-progress`) at `max_inflight`.
    - Pre-claims `status:queued` before webhook POST, and rolls back on failure.
    """
    now_utc = (now or datetime.now(timezone.utc)).astimezone(timezone.utc)
    cap = int(max_inflight if max_inflight is not None else config.get("max_inflight", DEFAULT_MAX_INFLIGHT))
    stale_min = int(stale_minutes if stale_minutes is not None else config.get("stale_queued_minutes", DEFAULT_STALE_QUEUED_MINUTES))
    spacing_sec = float(config.get("dispatch_spacing_seconds", DEFAULT_DISPATCH_SPACING_SECONDS))

    open_issues = [it for it in gh_items if (it.get("state") or "").upper() == "OPEN"]
    escalated_stale = []
    inflight = []
    candidates = []
    warnings = []
    known_labels = set()

    def ensure_workflow_labels():
        if not dry_run:
            ensure_labels_fn(repo, WORKFLOW_STATUS_LABELS, known_labels)

    for it in open_issues:
        lset = set(it.get("labels") or [])
        if STATUS_IN_PROGRESS in lset:
            inflight.append(it)
            continue
        if STATUS_QUEUED in lset:
            queued_at = latest_queued_timestamp(it)
            age_min = ((now_utc - queued_at).total_seconds() / 60.0) if queued_at else 0.0
            if queued_at is not None and age_min >= stale_min:
                if not dry_run:
                    try:
                        ensure_workflow_labels()
                        edit_labels_fn(repo, it["number"], add_labels=(STATUS_NEEDS_HUMAN,), remove_labels=(STATUS_QUEUED,))
                        comment_fn(
                            repo,
                            it["number"],
                            (
                                f"⚠️ Auto-dispatch escalation: issue stayed in `{STATUS_QUEUED}` for "
                                f"{int(age_min)} min (threshold: {stale_min} min) without an agent claiming "
                                f"`{STATUS_IN_PROGRESS}`. Marked `{STATUS_NEEDS_HUMAN}` to prevent duplicate loops; "
                                f"remove `{STATUS_NEEDS_HUMAN}` when ready to retry."
                            ),
                        )
                    except Exception as exc:
                        warnings.append(f"Failed escalating stale {it['id']}: {exc}")
                        inflight.append(it)
                        continue
                escalated_stale.append({"id": it["id"], "number": it["number"], "age_minutes": round(age_min, 1)})
            else:
                inflight.append(it)
            continue
        if lset & CLAIMED_OR_SKIP_LABELS:
            continue
        candidates.append(it)

    # Oldest unclaimed issues first for FIFO fairness.
    candidates.sort(key=lambda x: (x.get("created_date") or "", int(x.get("number") or 0)))

    slots = max(0, cap - len(inflight))
    selected = candidates[:slots]
    dispatched = []
    failed = []

    if selected and not dry_run:
        ensure_workflow_labels()

    for idx, it in enumerate(selected):
        num = it["number"]
        attempt = next_dispatch_attempt(it.get("comments"))
        dispatched_at_iso = format_iso_utc(now_utc)
        payload = build_dispatch_payload(repo, it, attempt, dispatched_at_iso)

        if dry_run:
            dispatched.append({
                "id": it["id"],
                "number": num,
                "dispatch_key": payload["dispatch_key"],
                "dry_run": True,
            })
            continue

        # Step 1: Pre-claim on GitHub before POSTing so no concurrent poller can race.
        try:
            edit_labels_fn(repo, num, add_labels=(STATUS_QUEUED,))
        except Exception as exc:
            err = f"Pre-claim failed for {it['id']}: {exc}"
            warnings.append(err)
            failed.append({"id": it["id"], "number": num, "error": err})
            continue

        # Step 2: Deliver HMAC-signed webhook directly over local Kong Unix socket.
        ok = False
        err_msg = ""
        delivery_id = ""
        outcome = ""
        try:
            status_code, outcome_hdr, body_json = post_webhook_fn(
                config["socket_path"],
                config["webhook_path"],
                config["hmac_secret"],
                payload,
            )
            outcome = (body_json.get("outcome") or outcome_hdr or "").strip()
            delivery_id = (body_json.get("delivery_id") or "").strip()
            if status_code == 202 and outcome in ("accepted", "duplicate"):
                ok = True
            else:
                err_msg = f"HTTP {status_code} ({outcome or body_json.get('error') or 'rejected'})"
        except Exception as exc:
            err_msg = f"Webhook request error: {exc}"

        # Step 3: Verify async launch did not fail immediately & let activeRuns settle before next issue.
        if ok and outcome == "accepted" and wait_settle_fn is not None:
            settled_ok, settle_err = wait_settle_fn(config.get("task_id", ""), delivery_id)
            if not settled_ok:
                ok = False
                err_msg = settle_err or "Kong async webhook dispatch_failed"

        if not ok:
            try:
                edit_labels_fn(repo, num, remove_labels=(STATUS_QUEUED,))
            except Exception as rb_exc:
                warnings.append(f"Rollback failed for {it['id']}: {rb_exc}")
            warnings.append(f"Dispatch failed for {it['id']}: {err_msg}")
            failed.append({"id": it["id"], "number": num, "error": err_msg})
            continue

        # Step 4: Record machine-readable dispatch marker on the issue.
        marker_meta = {
            "delivery_id": delivery_id,
            "dispatch_key": payload["dispatch_key"],
            "dispatched_at": dispatched_at_iso,
            "attempt": attempt,
        }
        try:
            comment_fn(
                repo,
                num,
                (
                    f"🤖 Dispatched to Kong auto-fix worker (`{delivery_id or 'accepted'}`, "
                    f"key `{payload['dispatch_key']}`).\n"
                    f"<!-- kong-dispatch {json.dumps(marker_meta, separators=(',', ':'))} -->"
                ),
            )
        except Exception as c_exc:
            warnings.append(f"Dispatched {it['id']} but marker comment failed: {c_exc}")

        dispatched.append({
            "id": it["id"],
            "number": num,
            "dispatch_key": payload["dispatch_key"],
            "delivery_id": delivery_id,
            "outcome": outcome,
        })

        if idx + 1 < len(selected) and spacing_sec > 0 and wait_settle_fn is None:
            sleep_fn(spacing_sec)

    return {
        "inflight": [it["id"] for it in inflight],
        "max_inflight": cap,
        "available_slots": slots,
        "unclaimed_candidates": [it["id"] for it in candidates],
        "escalated_stale": escalated_stale,
        "dispatched": dispatched,
        "failed": failed,
        "warnings": warnings,
    }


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
        wf = it.get("workflow_status", "unclaimed").upper()
        tf_extra = f" (tf:{it['tf_id']})" if it.get("tf_id") else ""
        print(
            f"- [{src}:{it['kind'].upper()}:{wf}] {it['id']}{tf_extra} | {it['created_date']} | {it['platform']} | v{it['version']}"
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


def cmd_dispatch(args, do_sync=False):
    app_id = args.app or DEFAULT_APP_ID
    repo = args.repo or DEFAULT_FEEDBACK_REPO
    ts = datetime.now(timezone.utc).astimezone().strftime("%Y-%m-%d %H:%M:%S %z")

    with single_instance_lock(args.lock_file) as acquired:
        if not acquired:
            if args.json:
                print(json.dumps({"skipped": "lock_busy"}, ensure_ascii=False, indent=2))
            elif not args.quiet:
                print(f"[{ts}] Another feedback sync/dispatch run is already active; skipping.")
            return 0

        warnings = []
        synced = []

        gh_items, tf_index, gh_err = fetch_github_issues(repo, max(args.limit, 200))
        if gh_err:
            warnings.append(f"GitHub ({repo}) fetch failed: {gh_err}")

        if do_sync and not args.skip_testflight and not args.no_sync and not gh_err:
            try:
                synced = sync_testflight_to_github(repo, app_id, args.limit, tf_index)
                if synced:
                    gh_items, tf_index, gh_err = fetch_github_issues(repo, max(args.limit, 200))
                    if gh_err:
                        warnings.append(f"GitHub ({repo}) refresh failed: {gh_err}")
            except Exception as exc:
                warnings.append(f"TestFlight sync failed: {exc}")

        dispatch_res = {
            "inflight": [],
            "max_inflight": args.max_inflight or DEFAULT_MAX_INFLIGHT,
            "available_slots": 0,
            "unclaimed_candidates": [],
            "escalated_stale": [],
            "dispatched": [],
            "failed": [],
            "warnings": [],
        }

        if not gh_err:
            try:
                cfg = load_dispatch_config(args.config)
                dispatch_res = dispatch_open_issues(
                    repo,
                    gh_items,
                    cfg,
                    dry_run=args.dry_run,
                    max_inflight=args.max_inflight,
                    stale_minutes=args.stale_minutes,
                )
            except Exception as exc:
                warnings.append(f"Dispatch setup failed: {exc}")

        all_warnings = warnings + dispatch_res.get("warnings", [])
        summary = {
            "synced": [{"tf_id": tid, "url": u} for tid, u in synced],
            "dispatch": {k: v for k, v in dispatch_res.items() if k != "warnings"},
            "warnings": all_warnings,
        }

        if args.json:
            print(json.dumps(summary, ensure_ascii=False, indent=2))
            return 0

        for w in all_warnings:
            print(f"[{ts}] [WARN] {w}", file=sys.stderr)

        did_activity = bool(synced or dispatch_res["dispatched"] or dispatch_res["escalated_stale"] or dispatch_res["failed"])
        if not did_activity:
            if not args.quiet:
                print(
                    f"[{ts}] Idle: inflight={len(dispatch_res['inflight'])}/{dispatch_res['max_inflight']}, "
                    f"unclaimed={len(dispatch_res['unclaimed_candidates'])}, synced=0."
                )
            return 0

        for tid, u in synced:
            print(f"[{ts}] [SYNC] TestFlight {tid} -> {u}")
        for st in dispatch_res["escalated_stale"]:
            print(f"[{ts}] [STALE] {st['id']} queued {st['age_minutes']}m -> {STATUS_NEEDS_HUMAN}")
        for d in dispatch_res["dispatched"]:
            mode = "DRY-RUN " if d.get("dry_run") else ""
            print(f"[{ts}] [{mode}DISPATCH] {d['id']} ({d['dispatch_key']}) -> {d.get('delivery_id') or 'ok'}")
        for f in dispatch_res["failed"]:
            print(f"[{ts}] [FAIL] {f['id']}: {f['error']}", file=sys.stderr)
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

    # Clean up workflow labels and mark status:done before closing.
    ensure_labels(repo, (STATUS_DONE,), set())
    subprocess.run(
        [
            "gh", "issue", "edit", num, "-R", repo,
            "--add-label", STATUS_DONE,
            "--remove-label", STATUS_IN_PROGRESS,
            "--remove-label", STATUS_QUEUED,
        ],
        capture_output=True, text=True,
    )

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
        p.add_argument("--quiet", action="store_true", help="Suppress output when idle")
        p.add_argument("--json", action="store_true")

    def add_dispatch_args(p):
        add_common_list_args(p)
        p.add_argument("--config", default=str(DEFAULT_DISPATCH_CONFIG), help="Path to local webhook dispatch config JSON")
        p.add_argument("--lock-file", default=str(DEFAULT_LOCK_PATH), help="Single-instance flock path")
        p.add_argument("--max-inflight", type=int, default=None, help="Override max concurrent queued+in-progress issues")
        p.add_argument("--stale-minutes", type=int, default=None, help="Override stale status:queued escalation threshold")
        p.add_argument("--dry-run", action="store_true", help="Evaluate state machine without editing labels or sending webhooks")

    p_list = sub.add_parser("list", help="Sync TestFlight into GitHub Issues and list all open/closed feedback & crashes")
    add_common_list_args(p_list)

    p_sync = sub.add_parser("sync", help="Sync unsynced TestFlight feedback & crashes into GitHub Issues")
    add_common_list_args(p_sync)

    p_dispatch = sub.add_parser("dispatch", help="Dispatch unclaimed open GitHub feedback issues to Kong local webhook")
    add_dispatch_args(p_dispatch)

    p_run = sub.add_parser("run", help="Sync TestFlight -> GitHub Issues, then dispatch unclaimed issues to Kong local webhook")
    add_dispatch_args(p_run)

    p_res = sub.add_parser("resolve", help="Close a GitHub feedback issue by GH-<num> or TestFlight submission ID")
    p_res.add_argument("id", help="GH-<number> (or #number) or TestFlight submission ID")
    p_res.add_argument("--app", default=DEFAULT_APP_ID)
    p_res.add_argument("--repo", default=DEFAULT_FEEDBACK_REPO)
    p_res.add_argument("--fixed-in")
    p_res.add_argument("--note", required=True)

    argv = sys.argv[1:]
    if not argv or (argv[0] not in ("list", "sync", "dispatch", "run", "resolve", "-h", "--help")):
        argv = ["list", *argv]
    args = parser.parse_args(argv)
    if args.cmd == "resolve":
        return cmd_resolve(args)
    if args.cmd == "dispatch":
        return cmd_dispatch(args, do_sync=False)
    if args.cmd == "run":
        return cmd_dispatch(args, do_sync=True)
    return cmd_list(args, sync_only=(args.cmd == "sync"))


if __name__ == "__main__":
    sys.exit(main())
