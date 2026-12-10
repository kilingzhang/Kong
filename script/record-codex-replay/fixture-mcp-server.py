#!/usr/bin/env python3
"""Minimal MCP stdio server for Codex replay recordings.

The isolated recording Codex home configures it as its only MCP server, so
every recorded session carries the server's startup notifications. It lists
one tool that no scenario needs.
"""

import json
import sys

DEFAULT_PROTOCOL_VERSION = "2025-06-18"

TOOLS = [
    {
        "name": "fixture_echo",
        "description": "Echoes its text argument back. It exists only so the fixture server lists a tool; no task needs it.",
        "inputSchema": {
            "type": "object",
            "properties": {"text": {"type": "string"}},
            "required": ["text"],
        },
    }
]


def reply(message_id, result):
    return {"jsonrpc": "2.0", "id": message_id, "result": result}


def fail(message_id, code, message):
    return {"jsonrpc": "2.0", "id": message_id, "error": {"code": code, "message": message}}


def handle(message):
    method = message.get("method")
    message_id = message.get("id")
    params = message.get("params") or {}
    if method == "initialize":
        return reply(message_id, {
            "protocolVersion": params.get("protocolVersion") or DEFAULT_PROTOCOL_VERSION,
            "capabilities": {"tools": {"listChanged": False}},
            "serverInfo": {"name": "fixture", "version": "1.0.0"},
        })
    if method == "ping":
        return reply(message_id, {})
    if method == "tools/list":
        return reply(message_id, {"tools": TOOLS})
    if method == "tools/call":
        text = (params.get("arguments") or {}).get("text", "")
        return reply(message_id, {
            "content": [{"type": "text", "text": text}],
            "isError": False,
        })
    if message_id is None:
        return None
    return fail(message_id, -32601, "method not found: %s" % method)


def main():
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            response = handle(json.loads(line))
        except ValueError:
            response = fail(None, -32700, "parse error")
        if response is not None:
            sys.stdout.write(json.dumps(response) + "\n")
            sys.stdout.flush()


if __name__ == "__main__":
    main()
