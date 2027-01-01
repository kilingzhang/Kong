# Interface engine

Status: Active

Kong's interface is drawn by MyGo 1.0. A view runs once, when it appears. After that, only what reads a changed value is drawn again. This page says how Kong's state reaches the screen, and which rules every view follows.

## Why

Before 1.0, every change built the whole window again: a switch, a letter typed, a word of a streaming reply. In the trial of 2026-12-31 the same page took 25 to 40 times less work per action on 1.0, with the same pixels.

## How state reaches the screen

State stays where it is: plain Go fields in the controllers, changed on the interface thread. There are three ways from there to the screen, and each value takes exactly one.

1. **The look of a window** is what rarely changes and touches everything: theme, light or dark, language, text size, contrast, motion, phone or desktop layout, touch or pointer, glass. It is one value, `kit.Look`. The window's content is made anew in place when its look changes ([window_look.go](../../window_look.go), `inWindowLook`, `kit.InLook`). Inside a view these are plain values: a palette color is a color, a text is a string, `if phone` is an `if`. A theme that did not change must be the same pointer, or the window is made anew without end.
2. **Ordinary state** is read through package [live](../../internal/ui/live/live.go): `live.Of(func() T)` is a reading that follows state. Every handler of the interface announces a change by itself. Work that comes from elsewhere calls `live.Changed()` on the interface thread, and a handler that runs with every move of the pointer says `live.Quiet()`. What a reading feeds is drawn again only if the value differs.
3. **Hot state**, which changes many times a second, has a signal of its own and wakes nothing else: a streaming reply, a terminal, a drag, a progress, the position of a video.

## The parts of `live`

- `Of`, `Memo` (for what takes work to tell and is asked for in many places), and `Style` are readings.
- `Show`, `Each`, `Rows`, and `List` make what comes and goes, by key.
- `View`, `From`, `Read`, and `Which` are for a part that is easier to write with plain `if` and `switch`. It is made anew, in place, when something it read with `Read` changed. Values that are read must compare: no pointer, time or map order that is new each time. A test fails on one that never settles.
- `Sync` keeps state in step with other state while a view shows. All Syncs run before any view hears of a change, in the order they were made, and a Sync in a row sees the row's new item. A Sync does nothing when all is as it should be: one that posts or announces each time never ends. What a view that was made anew left behind runs no more.
- `Keep` is state that belongs to a view and outlives its being made anew. It is gone once the window has shown a frame without the view, and state with a `Close` is closed 100 ms after.
- `Field` binds a control to a plain field. `Every` and `Again` are for what goes by the time.

## Rules for views

- A view reads state only inside a reading. A plain read in a view's body is a mistake, as it is never updated.
- Styles that depend on the pointer or the keyboard are states (`s.Hover`, `s.Pressed`, `s.Focused`, `s.Checked`), never code. `kit.Hovered` is a hover that a finger does not cause. `kit.Holds` is a look that stays under the pointer too, and takes no states itself.
- A handler changes state. A view never does.
- A part made anew in place keeps its scrolling, its press, its colors on their way, the focus with the caret, open menus and dialogs. It waits while a finger or the mouse drags something in it. It does not keep selected text, the progress of a `ui.Animated`, or signals made in it: an open state that has to last is `kit.KeptOpen` or `live.Keep`.
- An element exists as soon as its constructor is called. One that is made and not used takes room.
- Long lists are `ui.List`, or `kit.NearRows` inside another view that scrolls. A list scrolls by its own `OnScroll`: to hear of it, listen on a box around the list. What changes often is no part of a row's item, as the row is made anew with it.
- A view that follows its end uses `kit.FollowsEnd`, or the list's `FollowEnd`. `ScrollState.Active` says that the user or an animation moves the view.
- Opening and closing goes through `kit.Reveal`. It moves only through the part that the view around it shows, so that a thousand steps open as ten do.
- A finger's drag is claimed with `DragAxis`, `DragWhere`, or `Draggable`. An unclaimed `OnPointer` loses the finger to whatever scrolls around it.
- `ui.Shortcut` with the Back key takes a phone's swipe from the left edge, so Kong registers it only where there is no touch.
- A `markdown.View` inside a button needs `ShareSelection`, or it takes the button's click.
- `kit.Space` tells the exact room of the box it is called in. `Element.Size` is a frame late, unless it was asked for before the first frame that needs it.

## Windows

The main window ([main_window.go](../../main_window.go)) keeps the workspace as it is, hidden, under what covers it whole: the guide, the screensaver, the overview. What covers it comes and goes. The settings window has a look of its own and never the main window's phone controls.

## Boundaries

- Kong's engine is the fork `kilingzhang/mygo`, line `kong-1.0`: upstream 1.0 plus what Kong needs and upstream does not have. What upstream has in its own way is used in its own way.
- Desktop and phone share the views. The look says which layout they take.
- The tests of a view play it with `ui.Tester`. `Frame` is one frame of 16 ms. `Advance` ends with a frame of its own.
