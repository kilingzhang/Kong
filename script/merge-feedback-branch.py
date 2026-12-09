#!/usr/bin/env python3
"""Merge a verified feedback worktree branch into a local target branch.

The script serializes merges with an exclusive file lock, refuses anything
other than a fast-forward, and checks dirty files before Git touches the
working tree. It never resets, checks out, or discards local changes.
"""

import argparse
import fcntl
import json
import os
from pathlib import Path
import subprocess
import sys
import time


DEFAULT_REPO = Path(__file__).resolve().parent.parent
DEFAULT_LOCK_PATH = Path("/tmp/kong-feedback-merge.lock")


class MergeError(RuntimeError):
    def __init__(self, reason, message, **details):
        super().__init__(message)
        self.reason = reason
        self.details = details


def run_git(repo, *args, check=True):
    proc = subprocess.run(
        ["git", "-C", str(repo), *args],
        capture_output=True,
        text=True,
    )
    if check and proc.returncode != 0:
        raise MergeError(
            "git_failed",
            f"git {' '.join(args)} failed: {proc.stderr.strip() or proc.stdout.strip()}",
        )
    return proc


def git_output(repo, *args):
    return run_git(repo, *args).stdout.strip()


def parse_status_paths(output):
    records = output.split("\0")
    paths = []
    index = 0
    while index < len(records):
        record = records[index]
        index += 1
        if not record:
            continue
        status = record[:2]
        if len(record) > 3:
            paths.append(record[3:])
        if "R" in status or "C" in status:
            index += 1
    return sorted(set(paths))


def dirty_paths(repo):
    proc = run_git(repo, "status", "--porcelain=v1", "-z", "--untracked-files=all")
    return parse_status_paths(proc.stdout)


def changed_paths(repo, old_head, new_head):
    proc = run_git(repo, "diff", "--name-only", "--no-renames", "-z", f"{old_head}..{new_head}")
    return sorted(set(path for path in proc.stdout.split("\0") if path))


def resolve_commit(repo, ref):
    return git_output(repo, "rev-parse", "--verify", f"{ref}^{{commit}}")


def is_ancestor(repo, ancestor, descendant):
    proc = run_git(repo, "merge-base", "--is-ancestor", ancestor, descendant, check=False)
    if proc.returncode not in (0, 1):
        raise MergeError(
            "git_failed",
            f"git merge-base failed: {proc.stderr.strip() or proc.stdout.strip()}",
        )
    return proc.returncode == 0


def exclusive_lock(lock_path, wait_seconds):
    path = Path(lock_path)
    path.parent.mkdir(parents=True, exist_ok=True)
    fd = os.open(str(path), os.O_CREAT | os.O_RDWR, 0o600)
    deadline = time.monotonic() + max(0.0, float(wait_seconds))
    try:
        while True:
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                return fd
            except BlockingIOError:
                if time.monotonic() >= deadline:
                    raise MergeError("lock_busy", f"merge lock is busy: {path}")
                time.sleep(0.2)
    except Exception:
        os.close(fd)
        raise


def merge_feedback_branch(
    repo=DEFAULT_REPO,
    source_ref="",
    *,
    target="main",
    lock_path=DEFAULT_LOCK_PATH,
    wait_seconds=120.0,
    verify_command="",
):
    repo = Path(repo).expanduser().resolve()
    if not (repo / ".git").exists():
        raise MergeError("not_a_git_repository", f"not a Git worktree root: {repo}")
    if not source_ref:
        raise MergeError("source_required", "a source branch or commit is required")
    target = str(target or "").strip()
    if not target:
        raise MergeError("target_required", "a target branch is required")

    lock_fd = exclusive_lock(lock_path, wait_seconds)
    try:
        branch_proc = run_git(repo, "symbolic-ref", "--quiet", "--short", "HEAD", check=False)
        current_branch = branch_proc.stdout.strip()
        if branch_proc.returncode != 0 or current_branch != target:
            raise MergeError(
                "target_not_checked_out",
                f"{repo} is on {current_branch or 'detached HEAD'}, not {target}",
            )
        if (repo / ".git" / "MERGE_HEAD").exists():
            raise MergeError("merge_in_progress", f"{repo} already has an unfinished merge")

        previous_head = resolve_commit(repo, target)
        source_head = resolve_commit(repo, source_ref)
        if source_head == previous_head:
            return {
                "ok": True,
                "status": "up_to_date",
                "repo": str(repo),
                "target": target,
                "previous_head": previous_head,
                "head": previous_head,
                "source_head": source_head,
            }
        if not is_ancestor(repo, previous_head, source_head):
            raise MergeError(
                "not_fast_forward",
                f"{source_ref} is not a fast-forward of {target}; merge {target} into the source branch first",
                previous_head=previous_head,
                source_head=source_head,
            )

        touched = changed_paths(repo, previous_head, source_head)
        overlaps = sorted(set(touched) & set(dirty_paths(repo)))
        if overlaps:
            raise MergeError(
                "dirty_overlap",
                "local changes overlap files touched by the merge: " + ", ".join(overlaps),
                paths=overlaps,
            )

        merge = run_git(repo, "merge", "--ff-only", source_head, check=False)
        if merge.returncode != 0:
            raise MergeError(
                "merge_failed",
                merge.stderr.strip() or merge.stdout.strip() or "git merge --ff-only failed",
            )
        merged_head = resolve_commit(repo, "HEAD")
        result = {
            "ok": True,
            "status": "merged",
            "repo": str(repo),
            "target": target,
            "previous_head": previous_head,
            "head": merged_head,
            "source_head": source_head,
            "changed_paths": touched,
        }

        if verify_command.strip():
            verify = subprocess.run(
                verify_command,
                cwd=repo,
                shell=True,
                capture_output=True,
                text=True,
            )
            output = (verify.stdout + verify.stderr).strip()
            result["verification"] = {
                "ok": verify.returncode == 0,
                "exit_code": verify.returncode,
                "output": output[-12000:],
            }
            if verify.returncode != 0:
                result["ok"] = False
                result["status"] = "verification_failed"
        return result
    finally:
        try:
            fcntl.flock(lock_fd, fcntl.LOCK_UN)
        finally:
            os.close(lock_fd)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", help="Source branch or commit to merge")
    parser.add_argument("--repo", default=str(DEFAULT_REPO), help="Git worktree root")
    parser.add_argument("--target", default="main", help="Checked-out target branch")
    parser.add_argument("--lock-file", default=str(DEFAULT_LOCK_PATH))
    parser.add_argument("--wait-seconds", type=float, default=120.0)
    parser.add_argument(
        "--verify",
        default="",
        help="Optional verification command to run after the fast-forward merge",
    )
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()

    try:
        result = merge_feedback_branch(
            args.repo,
            args.source,
            target=args.target,
            lock_path=args.lock_file,
            wait_seconds=args.wait_seconds,
            verify_command=args.verify,
        )
    except MergeError as exc:
        result = {
            "ok": False,
            "status": exc.reason,
            "error": str(exc),
            **exc.details,
        }
        if args.json:
            print(json.dumps(result, ensure_ascii=False, indent=2))
        else:
            print(f"[FAIL] {exc.reason}: {exc}", file=sys.stderr)
        return 1

    if args.json:
        print(json.dumps(result, ensure_ascii=False, indent=2))
    elif result["status"] == "up_to_date":
        print(f"[OK] {args.target} is already at {result['head']}.")
    else:
        print(f"[OK] {args.target}: {result['previous_head'][:12]} -> {result['head'][:12]}")
        verification = result.get("verification")
        if verification:
            label = "OK" if verification["ok"] else "FAIL"
            print(f"[{label}] verification exited {verification['exit_code']}")
    return 0 if result.get("ok") else 1


if __name__ == "__main__":
    sys.exit(main())
