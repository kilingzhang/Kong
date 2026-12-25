# Incidents

Problems that hurt someone using Kong, or that came back, and what they taught. A spec says how Kong works; an incident says how it broke and what keeps it from breaking that way again.

## Before you change an area

Search here first, by feature, symptom, package or test name:

```sh
rg -il 'stream|deadline' docs/incidents
```

When a problem looks like one of these, link the earlier note and look for the cause both share. A second workaround for the same cause means the cause is still there: fix that.

## When to write one

- Work, messages or files were lost, repeated or stopped, or Kong crashed, froze or let someone in.
- A problem came back, or the fix for it was wrong the first time.
- The tests were green while the real thing was broken.

An ordinary bug needs a test and a good commit message, not a note.

## How to write one

One file per incident, `YYYY-MM-DD-what-happened.md`, dated by the day it was found, in the same change as the fix. Name what people saw, not the function. Under a page, in plain words, with these sections:

| Section | Says |
| :--- | :--- |
| `## What happened` | What the person saw, and what it cost |
| `## Cause` | Why, down to the decision or assumption that was wrong |
| `## Why the tests missed it` | What no test did |
| `## Fix` | What changed, and what was tried and dropped |
| `## Guard` | The tests that fail if it comes back, by name in backticks. When no test can: `None:` and why, and what to do instead |
| `## Not covered` | What can still go wrong |
| `## Lesson` | The rule to take to the next change |

- `archlint` checks the name, the sections, and that every test named under `## Guard` exists. Whoever renames or deletes such a test updates the note.
- A lesson that holds for a whole area becomes an invariant in its [spec](../specs/README.md), or a check in `internal/archlint`.
- A note that turns out wrong gets a dated correction. The first version stays readable.
- This repository is public: no names of people or their computers, addresses, keys, or chat content.
