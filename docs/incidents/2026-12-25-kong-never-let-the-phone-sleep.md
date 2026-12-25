# Kong never let the phone sleep

## What happened

An iPhone with Kong in the background, locked and in a pocket, stayed awake for as long as Kong was connected to a computer, which was always, also when no agent worked and nothing was left to do. The processor and the radio stayed on for nothing, day and night. On computers the same kind of work went on unseen: a new chat page drew its star map 30 times a second for hours, one search kept the search index reading and rewriting its whole database until the server stopped, and the quotas of every provider were checked every 5 minutes although no agent had worked.

## Cause

Each began for a good reason and had no end.

- The app plays silence so that iOS does not suspend it, meant for as long as a remote connection needs it. The ordinary link of the phone to its computer counted as one.
- The star map stopped when another app came to the front, but not when nobody was there.
- The search index refreshed itself after the first search, for good.
- The quota check asked what the interval was, never whether anything could have changed.

## Why the tests missed it

They checked that the work starts, and that it stops when it is switched off. None let time pass with nobody there. The test of the phone asked for exactly what was wrong: connected means awake.

## Fix

Work that goes on by itself ends by itself. The app sleeps 3 minutes after it left the screen when there is no task at all, the star map comes to rest after 30 s, the index rests 10 minutes after the last search and saves at most every 5 minutes, and the quota check makes most of its rounds only while agents work.

Tried and dropped: sleeping while an agent works, since push tells the phone the result. A task is what the person has the app for, and a phone that sleeps through it looks broken. Also dropped: a cursor that blinks without building the view again. It saved nothing that could be measured, and it stops after 30 s anyway.

## Guard

- `TestPhoneSleepsSoonAfterItIsPutAway`: the phone with nothing to do
- `TestPhoneNeverSleepsOverATask` and `TestWhatKeepsAPhoneAwake`: the phone with a task
- `TestSkyComesToRestWhenLeftAlone` and `TestNewChatPageComesToRest`: the star map, alone and on the real page
- `TestIndexRestsBetweenSearches`: the search index
- `TestUsageLimitsRefreshRestsWhileNoAgentWorks`: the quota check

## Not covered

No test runs on a real iPhone, so what it saves in battery is not measured. A terminal does not count as a task, so its bell does not reach a phone that sleeps. An agent used outside Kong moves the quota numbers without Kong knowing, so they can be 25 minutes old.

## Lesson

A timer, a poll or an animation needs an answer to "who is this for, and when does it stop". A test for it lets an hour pass with nobody there and counts what still happened.
