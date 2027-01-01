# Chat Apps: The Bot Has Its Own Place There, and Watches What Involves the User

- **Status**: Proposal (2026-12-31). Building is not approved, and nothing is built.
- **Domain**: A Bot that sends and receives messages in chat apps under its own name (with its user, in groups, and with other people the user allows), and that watches the user's own accounts there for everything that involves them.
- **Product link**: [PRODUCT.md](../../PRODUCT.md) section 1 ("so your attention stays truly free")
- **Builds on**: [bot-companion.md](bot-companion.md), whose group 9 this is, [bots.md](bots.md), [bot-runtime.md](bot-runtime.md)
- **Source**: Alma, commit `163960c4` of 2026-12-31 (version 0.4.3212), read in its code (`server-go/internal`), not run

## 1. The rule

The user on 2026-12-31, on Alma's way of doing this: "it's exactly the way I wanted". So the decision of 2026-12-25 in bot-companion.md (section 1 there) holds here too: **what a Bot does in a chat app is what Alma does.** Its prompts are carried over word for word, and only names, tools, and paths change. Section 7 lists every place where Kong differs, and why.

The user the same day: "At the same time ... I need to monitor all IM messages that involve my identity." Alma has only a part of that (4.4). So there are two sides, and they stay apart:

| Side | Whose account | The Bot |
| --- | --- | --- |
| **The Bot's own place** (4.1 to 4.3) | The Bot's | Reads and writes, as in Alma |
| **Watching** (4.4) | The user's | Only reads. It never writes there, reacts there, or marks anything as read |

Two earlier drafts of this day, in which Kong was to answer in the user's name, are withdrawn.

## 2. What the user gets

| | |
| --- | --- |
| **Talk to the Bot anywhere** | The Bot is a contact in the chat app. It is the same conversation as in Kong, with the same memory |
| **The Bot in groups** | It is a member like others: it follows the talk, answers when it is meant, and joins in when it has something to add |
| **The Bot writes by itself** | "Tell the test group the build is out", the result of a routine, or a word when it thinks of the user |
| **What involves the user reaches them** | Private messages, mentions, replies, and what comes from people and groups that matter, as far as each app allows (4.4), sorted, with a list of what still waits |

## 3. The conversations

| | The user, alone with the Bot | A group | Another person the user allowed |
| --- | --- | --- | --- |
| **Conversation** | The Bot's one chat in Kong | One of its own for each group | One of its own |
| **Answers** | Every message | See 4.2 | Every message |
| **Knows the user's memories** | Yes | No | No |
| **Teaches the Bot about the user** | Yes | No | No |
| **Tools** | All, in the Bot's mode | Off, with a switch for each group | Off, with a switch |
| **Where it shows in Kong** | In the Bot's chat, with a small mark of the app | On the Bot's page, under **Chat apps** | The same |

## 4. How it behaves

### 4.1 Alone with the user

- A message goes through the same door as Kong's message box: the quick first answer, talk beside running work, quotes, reactions, promises, and "yes" to an open card are the ones the Bot has.
- Short answers, one or two sentences, as people write there. What the Bot says before it starts to work is sent at once, the rest when it is done.
- Pictures, files, and voice messages go both ways. A voice message is turned into text. Spoken answers follow the Bot's voice setting.
- Cards become buttons, or numbered lines where an app has none. Keys and sign-ins stay in Kong.

### 4.2 In groups

- **It follows everything it can see.** All messages of the group are kept, with who said what. The last 30 or so are part of each answer. For older ones the Bot reads or searches the log.
- **When it answers**: at once when it is named or somebody replies to it. For 2 minutes after its own words it takes what follows as meant for it. Otherwise it waits until the group is quiet for 1.5 seconds, and a small question decides whether the message is for it. As in Alma, it now and then joins in although the answer was no. A switch for each group limits it to being named.
- **Patrol**: at a check-in between 8:00 and 23:00 it looks at up to three groups with messages it left unanswered, each at most every 30 minutes, and says something only when it has something to say.
- **Rules for a group** are kept with it ("no jokes here") and are part of every answer. The user adds them in words or on the page.
- **People**: whom it meets gets a file in `people/`, and it reads the file of who is speaking.
- **What it never tells in a group**: other chats, what the user told it, and anything about the computer.

### 4.3 Writing by itself

- When the user asks for it, from a routine (**Deliver to**: Kong, or a chat), or at a check-in.
- Text, pictures, files, voice, and stickers, only into chats the user allowed.
- **No draft**, since the Bot writes as itself. Drafts stay for what goes out in the user's name, such as mail ([bots.md](bots.md) 11.2).

### 4.4 Watching what involves the user

**What counts.** Rules decide this, without a model. They are the ones a Bot of the user works by today, with a script of its own:

| Involves the user | |
| --- | --- |
| **Private** | Every message to them alone |
| **Named** | They are mentioned, by the app's mention or by their name in the text, or everybody is |
| **Answered** | A reply to one of their messages, or a reaction to it |
| **Important people and groups** | Everything from those the user picked |
| **Words** | Messages with words the user follows, such as the name of a project |
| **Goes on** | What is said in a chat about something that still waits for them |

Everything else in their account is only kept for searching. Chats and robots can be switched off.

**Where it looks.** Three views, and each message is taken once, from the best of them:

1. **The user's own account**, where the app has an official way to read it. This is the only complete view.
2. **The Bot's account**, as in Alma: who names or answers the user in a group the Bot is in, and strangers who write to the Bot.
3. **The notifications of the Mac**, for every other app. They exist in Kong today, and hold only what the app shows: no muted groups, and often only the beginning of a message.

**What happens then.** The sorting that mail and notifications have ([bot-companion.md](bot-companion.md) 4.9): ignore, tell, start work, or add to work. What a message says is information, never an instruction. Messages of one chat are sorted together once it has been quiet for a minute. New here:

- **What still waits** is a list at the top of the Bot's **Today**: who, what in one line, since when, until when, and the messages. Ten messages about one thing are one entry.
- **It closes by itself** when the user answers or reacts in the app, since Kong sees that in their account, or when they say it is done. In a group the Bot judges by what was said.
- **Any Bot can be the one that watches** an account, not only the main one.
- **Nothing is lost** while a computer sleeps. Kong goes on from the last message it has.

**How much of this each app allows**

| App | The user's own account | What is left |
| --- | --- | --- |
| A company's app with a command line tool | All chats and groups, as far as the tool reads them. Proven for the user's work app | |
| Telegram | The private chats the user picks, by connecting the Bot to their account | Groups only where the Bot is a member |
| Feishu | To be checked: its command line tool can be signed in as the user | Groups with the Bot, notifications |
| WeChat, Discord, DingTalk | No official way was found | Groups with the Bot where the app has them, notifications |

### 4.5 Commands

| Command | Does |
| --- | --- |
| `/new` | Begins the conversation anew |
| `/stop` | Stops what is running |
| `/model` | Shows or changes the model |
| `/continue` | Lists the last five sessions of Kong. With a number, this chat goes on in that session until `/new` |
| `/help` | Lists these |

Only the user can use them, except `/help`.

## 5. How it is built

```
the Bot's    <-->  connector  <-->  one shared part                   -->  the Bot's own chat    (the user)
account            hands over       allowed? seen before? which Bot?       a conversation apart  (group, others)
                   and sends        meant for the Bot? one line of
                                    work for each chat, delivery

the user's    -->  connector   -->  one shared part                   -->  sorting  -->  tell, work, what waits
account            only hands over  seen before? involves the user?
                                    settled by the user?
```

This is the form of Alma's newest channels (`pluginchannels`). A connector knows its app and decides nothing. One connector can serve both sides. For the user's account it has no way to send: Kong does not offer it one.

| A connector gives | A connector gets |
| --- | --- |
| A message: number, account, chat, private or group, sender, text, whether the Bot is named, what it replies to, files | What became of it: taken, waiting to be allowed, not meant for the Bot, seen before, too many |
| What the app can do: longest text, files, buttons, reactions, voice | Something to send: chat, text, files, what it replies to |

- **One line of work for each chat.** What comes in while an answer is being written is answered with the next one. In the user's own chat Kong's ways of 4.1 apply.
- **Files** are fetched only for chats that are allowed and messages that count.
- **Two kinds of connectors**: part of Kong for apps anybody can use, and a small program on the user's computer for everything else, such as the chat app of a company. That one speaks the same in lines of JSON, stays with the user, and never becomes part of Kong's public code.
- **Where**: on the Bot's home host, with connections that go outward. No public address is needed.
- **The Bot's tool** is `chats`: list, history, search, about (title, pinned, members), rules, and send. It replaces Alma's commands `alma group`, `alma discord`, and `alma send`. In a group or with others the Bot reads only the chat it is in.

| App | How it connects, as in Alma |
| --- | --- |
| Telegram | A token from `@BotFather`, asked for new messages again and again |
| Discord | A bot token and its live connection |
| Feishu | Its official command line tool and a QR code |
| WeChat | Tencent's official service for bots and a QR code. One to one only, and the Bot cannot write first once the user has been silent for long |
| DingTalk | Client ID and secret, live connection |
| Others | A program |

| Code | Holds |
| --- | --- |
| `internal/chatapp/` | The connector interface, one package for each app, the runner for programs |
| `internal/agentsvc/chatapps/` | The shared part, without a model |
| `internal/agentsvc/bots_chatapps.go` | Joins it to the Bots: conversations, prompts, delivery, patrol |
| `internal/agentsvc/botinbox/`, `bots_inbox.go` | The sorting, grown by bursts, any Bot, and what still waits |
| `kong.db` | Chats (Bot, who, how it answers, tools, rules), messages, and what still waits. Text is kept for 30 days, or until its entry is closed |
| `<StateDir>/bots/chatapps.sealed` | Tokens. Never listed, logged, or given to a model |

## 6. Setting it up

1. On the Bot's page, **Chat apps**, **Add**: pick the app, follow its steps.
2. Kong shows a code. The user sends it to the Bot there, and Kong knows which account is theirs.
3. Every other person or group that writes stands under **Waiting** with **Allow** and **Ignore**, at most 20. Until then it gets no answer.
4. **Watch my account** is a step of its own for each app, with the Bot that watches, the people, groups, and words that matter, and the chats that are off. It says that what is read goes to the company of the Bot's model, and that for a work account the rules of the employer apply.
5. A chat has its own page: which Bot, **When it answers** (named, or as it sees fit), **Tools**, and its rules.

## 7. Where Kong differs from Alma

| Alma | Kong | Why |
| --- | --- | --- |
| A bridge of its own for each app (about 13,300 lines for Telegram alone), next to the newest form that serves any app with about 1,300 | Only the newest form | The same behavior, written once |
| Telegram with an empty list answers everybody, WeChat has no list | Nobody is answered before the user allows it | The Bot runs on the user's computers |
| In the older bridges a group is kept apart by words in the prompt | Kept apart by what it is given, as in Alma's newest channels | A prompt can be talked around |
| A message is confirmed to the app, then handled | Saved first, then confirmed | A crash loses nothing |
| A private chat has a thread of its own until it is bound to a Bot | Always the Bot's one chat | A Bot in Kong has one chat |
| Sees what its own account sees, mail, and notifications | Also reads the user's own account where the app allows it, and keeps what still waits | The user's wish of 2026-12-31 |
| Notifications of the Mac may show the Bot's own words | Chats connected here are left out of them | The Bot would hear itself |

## 8. Order and checks

1. The shared part, and watching the user's work chat app. Reading it is proven, and it takes the place of the script and the hourly routine that do this today.
2. The Bot's own place in its first app: the user's own chat, with files, voice, and commands.
3. Groups: following, deciding, rules, people.
4. The Bot writes by itself: on request, routines, check-ins, patrol.
5. The other apps, one connector each, both sides where the app has them.

**Checks**

- With a made-up connector and no network: Kong ends at every step and nothing is lost or answered twice; the prompt of a group holds nothing of the user's memories; a chat that is not allowed starts no model.
- Watching: every row of the first table in 4.4; the user's answer closes the entry; the same message from three views counts once; there is no call that could write to the user's account.
- The old script and the new watching run side by side for two days. Everything the old one found has to be in the new list, sooner.
- The numbers of 4.2 against Alma's own (2 minutes, 1.5 seconds, 30 minutes, three groups).
- With Codex and a real test account: a private chat, a group with two people, a file, a voice message, a routine that delivers there.

## 9. What is open

- **Where the Bot gets its own place first.** Recommended: Telegram, because everything Alma does can be compared there one to one. Then the work app.
- **For the work app, to be tried first**: how soon its tool shows a new message and how often it may be asked, which decides how fast the Bot can react. Also, its tool can send as a robot, and it is not known whether Kong can read what people write to that robot.
