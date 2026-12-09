#!/usr/bin/env python3
"""Focused tests for the deterministic feedback worktree merge helper."""

import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest


def load_merge_script():
    path = Path(__file__).resolve().parent / "merge-feedback-branch.py"
    spec = importlib.util.spec_from_file_location("merge_feedback_branch", path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


MERGE = load_merge_script()


def git(repo, *args, check=True):
    return subprocess.run(
        ["git", "-C", str(repo), *args],
        capture_output=True,
        text=True,
        check=check,
    )


class TestMergeFeedbackBranch(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.repo = Path(self.tmp.name) / "repo"
        self.repo.mkdir()
        git(self.repo, "init", "-b", "main")
        git(self.repo, "config", "user.email", "test@example.com")
        git(self.repo, "config", "user.name", "Test")
        (self.repo / "base.txt").write_text("base\n", encoding="utf-8")
        git(self.repo, "add", "base.txt")
        git(self.repo, "commit", "-m", "base")
        self.lock = Path(self.tmp.name) / "merge.lock"

    def commit_branch(self, branch, filename, content):
        git(self.repo, "checkout", "-B", branch, "main")
        (self.repo / filename).write_text(content, encoding="utf-8")
        git(self.repo, "add", filename)
        git(self.repo, "commit", "-m", f"{branch}: {filename}")
        head = git(self.repo, "rev-parse", "HEAD").stdout.strip()
        git(self.repo, "checkout", "main")
        return head

    def test_fast_forward_merge_updates_main(self):
        source_head = self.commit_branch("fix/test", "fix.txt", "fixed\n")
        result = MERGE.merge_feedback_branch(
            self.repo,
            "fix/test",
            lock_path=self.lock,
            wait_seconds=1,
        )
        self.assertEqual(result["status"], "merged")
        self.assertTrue(result["ok"])
        self.assertEqual(result["head"], source_head)
        self.assertEqual((self.repo / "fix.txt").read_text(encoding="utf-8"), "fixed\n")

    def test_diverged_branch_is_rejected_without_moving_main(self):
        source_head = self.commit_branch("fix/test", "fix.txt", "fixed\n")
        (self.repo / "main.txt").write_text("main\n", encoding="utf-8")
        git(self.repo, "add", "main.txt")
        git(self.repo, "commit", "-m", "main moved")
        main_head = git(self.repo, "rev-parse", "HEAD").stdout.strip()

        with self.assertRaises(MERGE.MergeError) as ctx:
            MERGE.merge_feedback_branch(
                self.repo,
                "fix/test",
                lock_path=self.lock,
                wait_seconds=1,
            )
        self.assertEqual(ctx.exception.reason, "not_fast_forward")
        self.assertEqual(ctx.exception.details["source_head"], source_head)
        self.assertEqual(git(self.repo, "rev-parse", "HEAD").stdout.strip(), main_head)

    def test_dirty_overlap_is_rejected_without_touching_files(self):
        self.commit_branch("fix/test", "fix.txt", "from source\n")
        (self.repo / "fix.txt").write_text("local draft\n", encoding="utf-8")

        with self.assertRaises(MERGE.MergeError) as ctx:
            MERGE.merge_feedback_branch(
                self.repo,
                "fix/test",
                lock_path=self.lock,
                wait_seconds=1,
            )
        self.assertEqual(ctx.exception.reason, "dirty_overlap")
        self.assertEqual(ctx.exception.details["paths"], ["fix.txt"])
        self.assertEqual((self.repo / "fix.txt").read_text(encoding="utf-8"), "local draft\n")

    def test_unrelated_dirty_file_does_not_block_fast_forward(self):
        self.commit_branch("fix/test", "fix.txt", "from source\n")
        (self.repo / "notes.txt").write_text("unrelated\n", encoding="utf-8")
        result = MERGE.merge_feedback_branch(
            self.repo,
            "fix/test",
            lock_path=self.lock,
            wait_seconds=1,
        )
        self.assertEqual(result["status"], "merged")
        self.assertEqual((self.repo / "notes.txt").read_text(encoding="utf-8"), "unrelated\n")

    def test_verification_runs_against_source_before_merge(self):
        source_head = self.commit_branch("fix/test", "fix.txt", "from source\n")
        result = MERGE.merge_feedback_branch(
            self.repo,
            "fix/test",
            lock_path=self.lock,
            wait_seconds=1,
            verify_command="test \"$(cat fix.txt)\" = 'from source'",
        )
        self.assertTrue(result["ok"])
        self.assertEqual(result["status"], "merged")
        self.assertEqual(result["head"], source_head)
        self.assertEqual(result["verification"]["phase"], "pre_merge")
        self.assertTrue(result["verification"]["ok"])
        self.assertFalse(Path(result["verification"]["worktree"]).exists())

    def test_verification_failure_leaves_main_untouched(self):
        self.commit_branch("fix/test", "fix.txt", "from source\n")
        main_head = git(self.repo, "rev-parse", "HEAD").stdout.strip()
        result = MERGE.merge_feedback_branch(
            self.repo,
            "fix/test",
            lock_path=self.lock,
            wait_seconds=1,
            verify_command="printf 'verification failed\\n' >&2; exit 7",
        )
        self.assertFalse(result["ok"])
        self.assertEqual(result["status"], "verification_failed")
        self.assertEqual(result["head"], main_head)
        self.assertEqual(git(self.repo, "rev-parse", "HEAD").stdout.strip(), main_head)
        self.assertFalse((self.repo / "fix.txt").exists())
        self.assertEqual(result["verification"]["exit_code"], 7)
        self.assertIn("verification failed", result["verification"]["output"])
        self.assertFalse(Path(result["verification"]["worktree"]).exists())

    def test_merge_error_serializes_as_json(self):
        error = MERGE.MergeError("dirty_overlap", "overlap", paths=["fix.txt"])
        payload = {"ok": False, "status": error.reason, "error": str(error), **error.details}
        decoded = json.loads(json.dumps(payload))
        self.assertEqual(decoded["status"], "dirty_overlap")
        self.assertEqual(decoded["paths"], ["fix.txt"])


if __name__ == "__main__":
    unittest.main()
