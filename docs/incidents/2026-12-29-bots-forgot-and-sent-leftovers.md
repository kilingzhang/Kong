# Bots forgot the conversation, gave no quick answers, and sent leftovers

Found on 2026-12-29, when the real use of Bots on two computers was read back from their records.

## What happened

- On one computer no quick answer ever came: all 4, and all 22 summaries of conversations, ran out of time. A Bot there began every conversation without knowing what the last one was about.
- On Claude a Bot's conversation ended after almost every turn: 56 of 68 renewals on one computer and 22 of 22 on the other were for its size, although it was small.
- Users got messages nobody had decided on: a whole web page, an empty block, and "silence is my reply".
- Messages meant for the next break came while the user was away.

## Cause

- The small questions named no model, so the engine's default answered. Behind the user's gateway that model did not exist, and the call tried again until its time was over. The one try on the Bot's own model was slow as well: an effort in the user's own Claude settings wins over the one a call asks for, so a short question ran at the highest effort.
- The size of a conversation was compared with the tokens of the whole turn. Claude adds up every model call of a turn, Codex reports the last one.
- A conversation was put on record only when its first turn had ended. The timer took it for one from before Kong followed conversations, and gave it the date the chat was made.
- The rule was "speaking does not depend on the Bot calling `say`", so whatever text a turn ended with was sent.
- Being away counted as a break.

## Why the tests missed it

The fake engine reported the same number for a turn and for its last call, answered every model name at once, and always ended its unasked turns with a sentence worth sending. The live runs were on Codex, where the two numbers are the same.

## Fix

- Small questions go to the Bot's own model, with the effort set for the call itself.
- The size is that of the last model call, and a conversation begins with its first turn.
- A turn or helper nobody asked for that ends without `say` is asked once to decide. Without an answer nothing is sent, and the text stays in the record.
- A break needs the user there.

## Guard

- `TestSmallQuestionsUseTheBotsModel`
- `TestTextGenEffortWinsOverTheUsersSettings`
- `TestTalkerConversationEndsWhenLarge`
- `TestTalkerConversationBeginsWithItsFirstTurn`
- `TestUnaskedMessagesAreOnRecord`
- `TestSayLaterWaitsForItsMoment`

## Not covered

- That quick answers arrive in time through such a gateway on Claude is not tried in a test: it has to be read from the records after an update.
- A model that calls `say` with text not worth sending is still believed.

## Lesson

Read the records of real use after a release, not only the tests: every one of these had been running for days. And a number an engine reports means what that engine says it means, so a limit names which one it compares.
