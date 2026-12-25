# Remote control ran seconds behind and stood still

## What happened

On a thin line, or on one that got thinner while a screen was shown, the picture was 2 to 7 seconds old and stood still in between. The first picture took 1 to 3.5 seconds. Where packets got lost it showed 12 pictures a second and was frozen half of the time.

## Cause

Pictures went out faster than the line took them, so old ones waited in front of new ones. That had several reasons, and each was enough:

- The rate was guessed from lost packets and round trips. A line with a long queue shows neither until it is seconds behind.
- The encoder of a Mac was taken to keep to the rate it is told. It makes the first picture and every new page 110 to 190 KB large whatever the rate.
- A session could begin without any rate control, for example when the server said its channel was open before it had noted that itself.
- A link that has just been made lets a whole picture out at once. Where little can wait on the way, most of the first one got lost.
- Lost packets could not be sent again once the link had switched to smaller packets.

## Why the tests missed it

The model of the encoder kept to its rate, and the line did not change while a test ran. Later the tests of the fix measured delay alone: the picture was in time, and the text on it stayed blurry after every scroll.

The first rules for the road a screen takes passed every simulation as well. Over the owner's three relays, two of which choke from where the host stood, they left the good one after a single late packet, and the picture stood still for up to 6 seconds. And they sent so much at once through a relay that it dropped hundreds of packets.

## Fix

The rate follows what the road was measured to carry, and pictures leave no faster than that. The encoder waits while pictures wait. Each picture gets a quality at which the road takes it in a moment, and Kong keeps note of how fine the viewer has every row, so a screen that holds still gets as fine as print. Packets have a size that fits every road. Through a relay little is on the way at any time. A road that chokes is left within 3 seconds, and only a look at the road itself can call it thin. The rules are in the [remote control spec](../specs/remote-desktop-and-permissions.md).

## Guard

- `TestPictureRateTrustsWhatArrivesMoreThanItsLink` and `TestTheRoadIsFoundAgainWhateverHappened`: the rate
- `TestTheFirstPictureGoesNoFasterThanTheRoadTakesIt`: the start of a session
- `TestAPageComesSoonAfterSomeoneElseFilledTheRoad`: a line that others use as well
- `TestLostPacketsStillFitWhenTheLinkTakesSmallerOnes`: lost packets can be sent again
- `TestRemoteHostEncoderStartsWithWhatTheRoadCarries`, `TestDatagramChannelCountsBeforeTheAppHearsOfIt` and `TestScreenComesBackWithDatagramsWhileTheLinkIsMade`: no session without rate control
- `TestAFirstSignIsNoProof` and `TestPictureRateLeavesLittleOnTheWayThroughARelay`: what counts as proof that a road is thin, and how much a relay gets
- `TestLinkLeavesAChokedRoadForTheScreen` in the network gate, and `a_screen_leaves_a_path_that_chokes_at_once` and `a_screen_that_no_path_carries_does_not_wander` in the crate: the road a screen takes
- `testAScrolledPageGetsFineOnceItStops` in the Swift package: the real encoder, seen through a decoder
- `testAPageIsTakenForTextWhateverCameBefore` in the same package: no page so large that a thin line stands still

## Not covered

Where every sixth packet gets lost, the link itself thinks too little of its road. A screen over SSH, the picture of a simulator and Apple's high performance mode have no such control.

## Lesson

Measure what the person sees: how old the newest picture is and how sharp, with the real encoder and a real decoder, on a line that gets worse in the middle. And try a rule about roads on the real ones, old and new version at the same moment and several times each, before it ships.
