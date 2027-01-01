# Turning from Cost to Tokens quit the app

## What happened

On a phone, a swipe between Cost and Tokens on the Usage tab quit Kong when there was usage to draw. It shipped in 0.2.69-beta.10, with the pages that turn under a finger. Nobody reported it: it was found while every phone screen was drawn at a larger interface scale to look for cut-off buttons.

## Cause

Both pages draw the same chart, and the chart kept its place on the screen in one field of the page's controller. While one page turns into the other both are drawn, so the field was bound to two charts in one build, which MyGo answers with a panic.

## Why the tests missed it

The test of the pages turned from Limits to Tokens and back, and never to Cost. Limits has no such chart, so there was only one at a time.

## Fix

The chart keeps its place in the chart itself (`ui.Local`), so each has its own.

## Guard

- `TestPhonePagesAndSearch` turns through all the pages of Usage, with usage to draw.

## Not covered

Other handles that live in a controller are safe only as long as their part is drawn once.

## Lesson

What is drawn for a page that turns is drawn twice. A handle belongs to the element it is bound to, not to the controller. A test of pages turns through all of them.
