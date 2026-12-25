# Windows never used the encoder of its graphics card

## What happened

The screen of a Windows computer with an NVIDIA card took more of the line than it had to: a full picture went out every second, up to 745 KB, whether anything had changed or not. A page that came coarse stayed so while nothing moved. With HDR on, remote control failed at every picture.

## Cause

The card's own encoder wants a version number in one of the structures it gets. That was missing, so it refused every time, and a slower way through Windows took over. The refusal was thrown away. The slower way had been told to make a full picture every second.

A second refusal was found while testing the fix. The driver keeps one version for the whole process, and Windows' own encoder, which Kong uses for light videos, changes it. After the first light video the card would have refused until Kong was started again.

## Why the tests missed it

No computer that runs them has such a card, and a second choice that works looks like success.

## Fix

The version is there, and Kong tells it again when the driver has forgotten it. Full pictures come only when somebody asks. HDR screens are shown in normal colors. The log names the encoder that makes the pictures, and why another one refused.

## Guard

None: it needs the card. After a change to the Windows encoder, run the crate's test `a_card_of_nvidia_makes_the_pictures_itself` on a computer that has one, and read `codec`, `hw` and `capture_error` in the log of a session.

## Not covered

Cards of other makers, and HDR in its own colors.

## Lesson

A second choice says why the first one failed. One that takes over in silence hides the fault for as long as it works.
