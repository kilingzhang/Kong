# Bot notifications never reached the phone

## What happened

For ten days no message of a Bot rang on the iPhone while Kong was closed. Two computers tried about a thousand times. Nothing in the app said so. It was found by reading the logs in a health check.

## Cause

Alerts go through the push relay, a small service that is deployed by hand. The route for alerts was added to its source on 2026-12-16 and shipped with the apps, but the relay itself was never deployed again. It answered `404 not_found`. Live Activities use an older route of the same relay and kept working, so the relay looked healthy.

## Why the tests missed it

They run the relay's source from the same checkout. No test and no release step asked the deployed relay whether it knows the routes the apps use.

## Fix

The relay was deployed from the unchanged source. Its alert route now answers `400 invalid_token` to an empty request, as the Live Activity route does.

## Guard

None: a test cannot see what is deployed without calling a live service. After any change under `services/apns-relay-worker/src`, deploy it before the release and send an empty `POST` to every route in its README. A `404` means that the deployed relay is older than the source.

## Not covered

A failed alert is only in the server's log (`bots.alert_failed`). The user is not told.

## Lesson

A service deployed by hand is part of the release that needs it.
