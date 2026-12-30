# Servers stayed in the card when they were off

## What happened

The servers in the session details were to be off by default, and 0.2.69-beta.9 shipped that. A day later the card of a chat still listed five of them, all stopped or failed, while Servers was not ticked in the menu.

## Cause

The card had two lists for what a person sees as one thing: Servers, which Kong finds listening, and Services, which the agent starts through `service_start`. Only the first had a switch. The first fix turned that switch off and did not look at what else in the card shows a server.

## Why the tests missed it

The test of the default looked at the found servers only. Another test turned every item off and expected the services to stay.

## Fix

One list, one name and one switch for both. The count and the notice about an agent kept warm follow it too.

## Guard

- `TestThreadDetailsServicesFollowTheServersSwitch`: with every item off, nothing about services is drawn or asked for.
- `TestThreadDetailsServersAreTheOnesOfTheChat`: a managed service is not listed a second time.

## Not covered

While Servers is off, nothing in the card says that a service of the chat still runs or has failed.

## Lesson

To hide something, look at the screen for everything that looks like it, not at the code for the one list with that name.
