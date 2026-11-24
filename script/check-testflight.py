#!/usr/bin/env python3
"""Compatibility wrapper: TestFlight feedback & crashes are tracked directly in GitHub Issues via check-feedback.py."""

import os
from pathlib import Path
import sys

SCRIPT = Path(__file__).resolve().parent / "check-feedback.py"


def main():
    argv = sys.argv[1:]
    if not argv or argv[0] in ("list", "sync") or argv[0].startswith("-"):
        if argv and argv[0] in ("list", "sync"):
            cmd = [sys.executable, str(SCRIPT), argv[0], "--testflight-only", *argv[1:]]
        else:
            cmd = [sys.executable, str(SCRIPT), "list", "--testflight-only", *argv]
    elif argv[0] in ("mark", "resolve"):
        # Legacy `mark <id> --resolution ...` -> `resolve <id> --note ...`
        rest = []
        i = 1
        while i < len(argv):
            if argv[i] == "--resolution":
                rest.append("--note")
            elif argv[i] in ("--status", "--kind", "--root-cause"):
                i += 2
                continue
            elif argv[i] == "--files":
                i += 1
                while i < len(argv) and not argv[i].startswith("--"):
                    i += 1
                continue
            else:
                rest.append(argv[i])
            i += 1
        cmd = [sys.executable, str(SCRIPT), "resolve", *rest]
    else:
        cmd = [sys.executable, str(SCRIPT), *argv]
    os.execv(sys.executable, cmd)


if __name__ == "__main__":
    main()
