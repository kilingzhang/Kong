#!/usr/bin/env python3
"""Unit tests for the GitHub-label state machine & Unix-socket webhook dispatcher in check-feedback.py."""

from datetime import datetime, timedelta, timezone
import hashlib
import hmac
import http.server
import importlib.util
import json
from pathlib import Path
import socket
import socketserver
import sqlite3
import tempfile
import threading
import unittest


def load_check_feedback():
    script_path = Path(__file__).resolve().parent / "check-feedback.py"
    spec = importlib.util.spec_from_file_location("check_feedback", script_path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


CF = load_check_feedback()


def make_issue(
    number,
    *,
    state="OPEN",
    labels=(),
    created_date="2026-11-24T01:00:00Z",
    updated_at="2026-11-24T01:00:00Z",
    comments=(),
    title="Sample issue",
    source="github",
):
    return {
        "source": source,
        "id": f"GH-{number}",
        "number": number,
        "tf_id": "",
        "kind": "bug",
        "platform": "ios",
        "created_date": created_date,
        "updated_at": updated_at,
        "closed_at": "",
        "state": state,
        "version": "1.2.3",
        "title": title,
        "last_note": "",
        "comments": list(comments),
        "url": f"https://github.com/kilingzhang/kong-feedback/issues/{number}",
        "labels": list(labels),
        "workflow_status": CF.workflow_status_tag(labels),
    }


class TestFeedbackDispatchStateMachine(unittest.TestCase):
    def setUp(self):
        self.now = datetime(2026, 11, 24, 8, 0, 0, tzinfo=timezone.utc)
        self.cfg = {
            "task_id": "scheduled-task:kong-feedback-auto-fix",
            "webhook_path": "/api/hooks/test/token",
            "socket_path": "/tmp/fake.sock",
            "hmac_secret": "supersecretkey",
            "max_inflight": 3,
            "stale_queued_minutes": 30,
            "dispatch_spacing_seconds": 0.0,
        }

    def test_unclaimed_issue_preclaims_dispatches_and_posts_marker(self):
        edits = []
        comments = []
        sent = []

        def fake_edit(repo, num, add_labels=(), remove_labels=()):
            edits.append((num, tuple(add_labels), tuple(remove_labels)))

        def fake_comment(repo, num, body):
            comments.append((num, body))

        def fake_post(sock, path, secret, payload):
            sent.append(payload)
            return 202, "accepted", {"delivery_id": "delivery:abc123", "outcome": "accepted"}

        issues = [make_issue(21, created_date="2026-11-24T07:00:00Z")]
        res = CF.dispatch_open_issues(
            "kilingzhang/kong-feedback",
            issues,
            self.cfg,
            now=self.now,
            ensure_labels_fn=lambda *a, **kw: None,
            edit_labels_fn=fake_edit,
            comment_fn=fake_comment,
            post_webhook_fn=fake_post,
            wait_settle_fn=lambda tid, did: (True, ""),
        )

        self.assertEqual(len(res["dispatched"]), 1)
        self.assertEqual(res["dispatched"][0]["id"], "GH-21")
        self.assertEqual(res["dispatched"][0]["dispatch_key"], "gh-issue-21-r1")
        self.assertEqual(edits, [(21, (CF.STATUS_QUEUED,), ())])
        self.assertEqual(len(sent), 1)
        self.assertEqual(sent[0]["issue"]["number"], 21)
        self.assertEqual(len(comments), 1)
        self.assertIn("<!-- kong-dispatch", comments[0][1])

    def test_webhook_failure_rolls_back_queued_label(self):
        edits = []

        def fake_edit(repo, num, add_labels=(), remove_labels=()):
            edits.append((num, tuple(add_labels), tuple(remove_labels)))

        def failing_post(sock, path, secret, payload):
            raise ConnectionRefusedError("kong server down")

        issues = [make_issue(22)]
        res = CF.dispatch_open_issues(
            "kilingzhang/kong-feedback",
            issues,
            self.cfg,
            now=self.now,
            ensure_labels_fn=lambda *a, **kw: None,
            edit_labels_fn=fake_edit,
            comment_fn=lambda *a: self.fail("should not comment on failed dispatch"),
            post_webhook_fn=failing_post,
            wait_settle_fn=lambda tid, did: (True, ""),
        )

        self.assertEqual(res["dispatched"], [])
        self.assertEqual(len(res["failed"]), 1)
        self.assertEqual(
            edits,
            [
                (22, (CF.STATUS_QUEUED,), ()),
                (22, (), (CF.STATUS_QUEUED,)),
            ],
        )

    def test_async_dispatch_failed_rolls_back_queued_label(self):
        edits = []

        def fake_edit(repo, num, add_labels=(), remove_labels=()):
            edits.append((num, tuple(add_labels), tuple(remove_labels)))

        issues = [make_issue(23)]
        res = CF.dispatch_open_issues(
            "kilingzhang/kong-feedback",
            issues,
            self.cfg,
            now=self.now,
            ensure_labels_fn=lambda *a, **kw: None,
            edit_labels_fn=fake_edit,
            comment_fn=lambda *a: self.fail("should not comment when async dispatch failed"),
            post_webhook_fn=lambda *a: (202, "accepted", {"delivery_id": "delivery:bad", "outcome": "accepted"}),
            wait_settle_fn=lambda tid, did: (False, "worktree acquire failed"),
        )

        self.assertEqual(res["dispatched"], [])
        self.assertEqual(len(res["failed"]), 1)
        self.assertEqual(edits, [(23, (CF.STATUS_QUEUED,), ()), (23, (), (CF.STATUS_QUEUED,))])

    def test_long_running_in_progress_never_reclaimed_and_respects_max_inflight_3(self):
        # Issue 10 & 11 have been running for 3 hours (> 15 min interval, > 30 min stale threshold)
        # Issue 12 was queued 10 minutes ago (fresh)
        # Issue 13 is needs-human (must be skipped)
        # Issue 14 & 15 are unclaimed -> 0 slots left (3/3 inflight)
        long_ago = CF.format_iso_utc(self.now - timedelta(hours=3))
        ten_min_ago = CF.format_iso_utc(self.now - timedelta(minutes=10))
        issues = [
            make_issue(10, labels=[CF.STATUS_IN_PROGRESS], updated_at=long_ago),
            make_issue(11, labels=[CF.STATUS_IN_PROGRESS], updated_at=long_ago),
            make_issue(
                12,
                labels=[CF.STATUS_QUEUED],
                comments=[{"body": f'<!-- kong-dispatch {{"dispatched_at":"{ten_min_ago}","attempt":1}} -->'}],
            ),
            make_issue(13, labels=[CF.STATUS_NEEDS_HUMAN]),
            make_issue(14, created_date="2026-11-24T05:00:00Z"),
            make_issue(15, created_date="2026-11-24T06:00:00Z"),
        ]

        res = CF.dispatch_open_issues(
            "kilingzhang/kong-feedback",
            issues,
            self.cfg,
            now=self.now,
            ensure_labels_fn=lambda *a, **kw: None,
            edit_labels_fn=lambda *a, **kw: self.fail("no edits expected when at max_inflight"),
            comment_fn=lambda *a: self.fail("no comments expected when at max_inflight"),
            post_webhook_fn=lambda *a: self.fail("no webhooks expected when at max_inflight"),
            wait_settle_fn=lambda tid, did: (True, ""),
        )

        self.assertEqual(res["inflight"], ["GH-10", "GH-11", "GH-12"])
        self.assertEqual(res["available_slots"], 0)
        self.assertEqual(res["dispatched"], [])
        self.assertEqual(res["escalated_stale"], [])
        self.assertEqual(res["unclaimed_candidates"], ["GH-14", "GH-15"])

        # Now close GH-10 -> 1 slot opens -> oldest unclaimed GH-14 (and ONLY GH-14) dispatches!
        issues[0]["state"] = "CLOSED"
        dispatched_nums = []
        res2 = CF.dispatch_open_issues(
            "kilingzhang/kong-feedback",
            issues,
            self.cfg,
            now=self.now,
            ensure_labels_fn=lambda *a, **kw: None,
            edit_labels_fn=lambda *a, **kw: None,
            comment_fn=lambda *a: None,
            post_webhook_fn=lambda s, p, sec, payload: (
                dispatched_nums.append(payload["issue"]["number"])
                or (202, "accepted", {"delivery_id": "delivery:ok", "outcome": "accepted"})
            ),
            wait_settle_fn=lambda tid, did: (True, ""),
        )
        self.assertEqual(res2["available_slots"], 1)
        self.assertEqual(dispatched_nums, [14])

    def test_stale_queued_escalates_to_needs_human_and_frees_slot(self):
        stale_ts = CF.format_iso_utc(self.now - timedelta(minutes=45))
        edits = []
        comments = []
        issues = [
            make_issue(
                30,
                labels=[CF.STATUS_QUEUED],
                comments=[{"body": f'<!-- kong-dispatch {{"dispatched_at":"{stale_ts}","attempt":1}} -->'}],
            ),
            make_issue(31, created_date="2026-11-24T07:30:00Z"),
        ]
        res = CF.dispatch_open_issues(
            "kilingzhang/kong-feedback",
            issues,
            self.cfg,
            now=self.now,
            ensure_labels_fn=lambda *a, **kw: None,
            edit_labels_fn=lambda repo, num, add_labels=(), remove_labels=(): edits.append(
                (num, tuple(add_labels), tuple(remove_labels))
            ),
            comment_fn=lambda repo, num, body: comments.append((num, body)),
            post_webhook_fn=lambda *a: (202, "accepted", {"delivery_id": "delivery:31", "outcome": "accepted"}),
            wait_settle_fn=lambda tid, did: (True, ""),
        )

        self.assertEqual(len(res["escalated_stale"]), 1)
        self.assertEqual(res["escalated_stale"][0]["id"], "GH-30")
        self.assertEqual(edits[0], (30, (CF.STATUS_NEEDS_HUMAN,), (CF.STATUS_QUEUED,)))
        self.assertIn(CF.STATUS_NEEDS_HUMAN, comments[0][1])
        # Slot was freed so GH-31 dispatched cleanly, and GH-30 was NOT retried.
        self.assertEqual([d["id"] for d in res["dispatched"]], ["GH-31"])

    def test_retry_after_human_clears_needs_human_increments_attempt(self):
        prior = '<!-- kong-dispatch {"delivery_id":"d1","dispatch_key":"gh-issue-40-r1","dispatched_at":"2026-11-24T04:00:00Z","attempt":1} -->'
        issues = [make_issue(40, labels=[], comments=[{"body": prior}])]
        sent = []
        res = CF.dispatch_open_issues(
            "kilingzhang/kong-feedback",
            issues,
            self.cfg,
            now=self.now,
            ensure_labels_fn=lambda *a, **kw: None,
            edit_labels_fn=lambda *a, **kw: None,
            comment_fn=lambda *a: None,
            post_webhook_fn=lambda s, p, sec, payload: (
                sent.append(payload) or (202, "accepted", {"delivery_id": "d2", "outcome": "accepted"})
            ),
            wait_settle_fn=lambda tid, did: (True, ""),
        )
        self.assertEqual(res["dispatched"][0]["dispatch_key"], "gh-issue-40-r2")
        self.assertEqual(sent[0]["attempt"], 2)

    def test_unix_socket_hmac_signing_roundtrip(self):
        received = {}
        secret = "0123456789abcdef"

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                length = int(self.headers.get("Content-Length", "0"))
                raw = self.rfile.read(length)
                received["path"] = self.path
                received["sig"] = self.headers.get("X-Hub-Signature-256")
                received["raw"] = raw
                expected = "sha256=" + hmac.new(secret.encode(), raw, hashlib.sha256).hexdigest()
                if hmac.compare_digest(received["sig"] or "", expected):
                    resp = json.dumps({"delivery_id": "delivery:unix1", "outcome": "accepted"}).encode()
                    self.send_response(202)
                    self.send_header("X-Kong-Hook-Outcome", "accepted")
                else:
                    resp = json.dumps({"error": "invalid_signature"}).encode()
                    self.send_response(401)
                    self.send_header("X-Kong-Hook-Outcome", "rejected_signature")
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(resp)))
                self.end_headers()
                self.wfile.write(resp)

            def log_message(self, format, *args):
                return

        class UnixHTTPServer(socketserver.UnixStreamServer):
            allow_reuse_address = True

            def server_bind(self):
                self.socket.bind(self.server_address)
                self.server_address = self.socket.getsockname()

        with tempfile.TemporaryDirectory(dir="/tmp", prefix="kfb-") as td:
            sock_path = str(Path(td) / "k.sock")
            srv = UnixHTTPServer(sock_path, Handler)
            t = threading.Thread(target=srv.serve_forever, daemon=True)
            t.start()
            try:
                status, outcome, body = CF.post_kong_webhook(
                    sock_path,
                    "/api/hooks/stask/tok123",
                    secret,
                    {"dispatch_key": "gh-issue-99-r1", "issue": {"number": 99}},
                )
            finally:
                srv.shutdown()
                srv.server_close()

        self.assertEqual(status, 202)
        self.assertEqual(outcome, "accepted")
        self.assertEqual(body["delivery_id"], "delivery:unix1")
        self.assertEqual(received["path"], "/api/hooks/stask/tok123")

    def test_single_instance_lock_prevents_overlap(self):
        with tempfile.TemporaryDirectory() as td:
            lock_file = Path(td) / "dispatch.lock"
            with CF.single_instance_lock(lock_file) as first:
                self.assertTrue(first)
                with CF.single_instance_lock(lock_file) as second:
                    self.assertFalse(second)
            with CF.single_instance_lock(lock_file) as third:
                self.assertTrue(third)


class TestDispatchConfigFallback(unittest.TestCase):
    def make_kong_db(self, path, tasks):
        conn = sqlite3.connect(path)
        try:
            conn.execute(
                """
                CREATE TABLE scheduled_tasks (
                    id            TEXT PRIMARY KEY,
                    project_id    TEXT NOT NULL DEFAULT '',
                    enabled       INTEGER NOT NULL DEFAULT 1,
                    data_json     TEXT NOT NULL,
                    updated_at_ms INTEGER NOT NULL
                )
                """
            )
            for record in tasks:
                conn.execute(
                    "INSERT INTO scheduled_tasks VALUES (?, ?, ?, ?, ?)",
                    (
                        record["task"]["id"],
                        record["task"].get("project_id", ""),
                        1,
                        json.dumps(record),
                        0,
                    ),
                )
            conn.commit()
        finally:
            conn.close()

    def webhook_record(self, task_id, title, token, secret, enabled=True):
        return {
            "task": {
                "id": task_id,
                "title": title,
                "enabled": enabled,
                "schedule": {"type": "webhook"},
            },
            "webhook_token": token,
            "webhook_secret": secret,
        }

    def test_missing_file_rebuilds_config_from_kong_db(self):
        with tempfile.TemporaryDirectory() as td:
            db_path = Path(td) / "kong.db"
            self.make_kong_db(db_path, [
                self.webhook_record(
                    "scheduled-task:kong-feedback-auto-fix",
                    "Feedback Auto-Fix (kong-feedback)",
                    "token-123",
                    "secret-456",
                ),
            ])
            cfg = CF.load_dispatch_config(
                Path(td) / "missing.json",
                db_path=db_path,
                allow_db_fallback=True,
            )

        self.assertEqual(cfg["task_id"], "scheduled-task:kong-feedback-auto-fix")
        self.assertEqual(
            cfg["webhook_path"],
            "/api/hooks/scheduled-task:kong-feedback-auto-fix/token-123",
        )
        self.assertEqual(cfg["hmac_secret"], "secret-456")
        self.assertEqual(cfg["socket_path"], str(CF.DEFAULT_KONG_SOCKET))

    def test_db_fallback_ignores_disabled_and_non_webhook_tasks(self):
        with tempfile.TemporaryDirectory() as td:
            db_path = Path(td) / "kong.db"
            disabled = self.webhook_record(
                "scheduled-task:kong-feedback-auto-fix",
                "Feedback Auto-Fix (kong-feedback)",
                "token-disabled",
                "secret-disabled",
                enabled=False,
            )
            cron = {
                "task": {
                    "id": "scheduled-task:nightly",
                    "title": "Nightly",
                    "enabled": True,
                    "schedule": {"type": "cron"},
                },
                "webhook_token": "token-cron",
                "webhook_secret": "cron-secret",
            }
            self.make_kong_db(db_path, [disabled, cron])
            with self.assertRaises(RuntimeError):
                CF.load_dispatch_config_from_kong_db(db_path=db_path)


if __name__ == "__main__":
    unittest.main()
