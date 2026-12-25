# Network changes passed every simulation and were worse on the real line

## What happened

Three versions of the rules that pick a road between two computers passed all simulations. On the real line they were worse than what was installed. That was found before a release.

## Cause

The rules had been fitted to a simulator that did not know how real relays behave: they send nothing for up to 600 ms and then a lot at once, drop what comes on top of a full queue, and can be fast one way and very slow the other.

## Why the tests missed it

They could only show what the simulator knew. Runs with small requests alone looked fine on the real line as well; files in both directions brought the trouble out.

## Fix

Each side judges only its own way out. Small requests take the road that answers soonest, large ones the road that carries most. On the real line, small requests that took over 1 s went from 7% to at most 0.5%. The rules are in the [mesh network spec](../specs/mesh-network.md).

## Guard

None: a simulation shows only what someone already knew about the line. Before a change to roads, speed control or priorities is called done, run old and new at the same time between two real computers, two links each, for 15 minutes, with small requests and 2 MB files in both directions.

## Not covered

Lines and relays other than the ones measured.

## Lesson

A simulation can refute a network change, not approve it. Compare side by side at the same time: one after the other mostly measures the time of day.
