# One account had two readings

## What happened

The usage limits in the session details listed the same Claude account twice, with 15% and 16% of the week used. The first fix, made the same day, joined the two and kept the newest. A check of similar places found that this could still show the older number.

## Cause

Kong reads the limits of a login in two ways: through its agent, and by itself. While an agent works it also reports one limit at a time. Kong put that limit into the agent's reading and gave the whole reading the time of that moment, so a weekly number from yesterday looked newer than one read five minutes ago. The first fix trusted that time.

The same split hid in two more places. The notice about a used-up account and the automatic retry looked for the chat's login in the key of an account, which usually holds an email, and so counted every account of the computer.

## Why the tests missed it

Each test gave a reading one time for all its limits, as the full check does. No test sent a live report of one limit and then compared it with the other reading.

## Fix

- A limit that was read on its own carries its own time, and the reading keeps the time of the full check. Wherever readings meet, on the server, in the app, and between computers, each limit comes from the newest one.
- After a live report the server sends the joined account, so an app with an older Kong shows the right numbers as well.
- One rule, `AccountsOfLogin`, says which account a login uses.

## Guard

- `TestOneWindowReadLater`: a live report changes its own limit and leaves the newer rest, in every place where readings meet.
- `TestOneWindowKeptFromBefore`, `TestReportCodexRateLimitsKeepsMonthlySpendAcrossRollingNotifications`: Codex leaves its monthly limit out of most reports, and the one kept from before does not hide a newer one.
- `TestRateLimitEventDatesOnlyItsWindow`: the report dates only the limit it names.
- `TestPeerHubRateLimitsSyncOnConnectAndLateBootstrap`: another computer gets the joined account.
- `TestAccountsOfLogin`, `TestUsageLimitResetOfTheLoginOfTheChat`, `TestAgentClaudePoolCooldownBannerRemoteSync`: the notice and the retry follow the login of the chat.

## Not covered

Credits that Codex keeps from its last full check still count as new after a live report. They are right again after the next check, five minutes later at most while agents work.

A computer with an older Kong still dates its whole reading by the last live report. Its numbers are right again after its next full check.

## Lesson

A time belongs to what was read at that time. When part of a record is replaced, the rest keeps its age.
