# Antigravity refused every message because of a tool nobody used

## What happened

Every message in an Antigravity chat with a Gemini model got no answer, only `INVALID_ARGUMENT (code 400)` and the name of a tool's argument. The messages had nothing to do with that tool. Sending one again did not help, because the same tools go along with every message.

It happened twice within days: first for `priority` of the `task` tool, then for `service_tier` of `schedule_save`.

## Cause

Both tools offered an empty text as one of the choices, to mean "none" or "the default". Kong asks Antigravity to give the model its tools directly, and Gemini then checks all of them before it reads the message. One empty choice is enough to refuse the whole turn. Other agents accept it.

After the first time the choice was removed from `task` and a test was written. That test looked at the tools that `ctrlmcp` declares itself. The tools for schedules, for a Bot's life and `kong_api` are registered by `kongd`, so nothing checked them.

## Why the tests missed it

The test went through one list of tools and its name said all of them. No test looked at the tools as a running server offers them.

## Fix

`schedule_save` offers `standard` and `fast`, like the other tools with a speed. `standard` turns the fast speed off, so the empty choice was not needed.

All 56 tools were then given to the real Antigravity in two groups, the ones of an ordinary chat and the rest. Both were accepted, and each group was refused with the same error once the empty choice was put back.

## Guard

- `TestRegisteredToolsOfferNoEmptyChoice` (every tool of a running server, and it fails when a place that declares tools is left out)
- `TestToolsOfferNoEmptyChoice`

## Not covered

Gemini may have rules that no test here knows. To try the tools for real, give Antigravity the list of a real chat, load it with `eagerMcpServers`, and put the empty choice back once to see the refusal. With all 56 tools in one session, or with tools that load on demand, the empty choice was accepted, so a test like that proves nothing.

## Lesson

A check on everything of a kind starts from where it all comes together, not from one of the places that declare it. A test against the real service counts only after it has failed for the known mistake.
