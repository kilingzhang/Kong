# Open pages asked computers the same thing without end

## What happened

While some pages were open, Kong asked a connected computer the same question again as soon as its answer came in, for as long as the page stayed open. That cost energy on both computers and filled the line between them. Nobody saw anything wrong: the page looked as it should. It turned up twice while Kong moved to MyGo 1.0, first in the simulator panel and then in the card that adds somebody to a hive, where one test took 44 seconds instead of 2.

## Cause

Those pages asked while they were drawn, unless what they needed was there already. Every answer draws the page again. So where the answer could not fill the gap, the page asked again at once:

- a computer whose agent is not signed in, or has no models, answers, and there are still no models;
- a computer that cannot answer, for example with an older Kong, sends an error, and an error was not kept as an answer.

The first case was fixed in the simulator panel alone. The others with the same form were not looked for.

## Why the tests missed it

The stand-ins in the tests answer with what was asked for. No test counted how often a page asks, or answered with an error.

## Fix

What a page shows from a computer is asked for with `live.Ask`: once for what it names, at once when that changes, and for the same again only with a change at least five seconds later, so an error still heals. The pages for archived chats, the `kong` command, integrations, remote devices, screen sharing and simulator details use it. The card of a hive asks each computer once while it is open.

## Guard

- `TestAsk`
- `TestAddCardAsksAComputerOnce`

## Not covered

No check finds a new page that asks while it is drawn without `live.Ask`. Pages that keep the error of a question and do not ask while there is one (branches, hooks, the translation cache) do so on their own.

## Lesson

A question asked while drawing needs a brake for every answer, also for an error and for "there is nothing". When one place turns out to ask without end, look for the same form everywhere.
