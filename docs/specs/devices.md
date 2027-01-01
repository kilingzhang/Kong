# Devices: One List, One Rule

- **Status**: Round 1 (one list, one rule) built on `main` 2026-12-19, not released. Round 2 (asking to join, device pages, one chat chip, the Network page, Groups 7 to 15) in progress: Groups 7 to 14 built 2026-12-19; Group 15 run on isolated instances 2026-12-19, real devices wait for the release. Replaces the trust part of device introduction: pairing credentials and their kinds, per-device grants, the Tailscale command trust list, Remote Desktop's own pairing stage, and the Devices & Network settings layout.
- **Domain**: Which devices are the user's, how a device is added and removed, what a device may do on another, and how the Devices settings present it on macOS, Windows, and iOS.
- **Product link**: "another device you own" in [PRODUCT.md](../../PRODUCT.md): tasks run on any of the user's devices, and coordinating several Macs and phones must not feel disjointed.
- **Related Specs**: [mesh-network.md](mesh-network.md) (identity, links, roads), [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md) (section 5 is replaced by this spec), [mobile-experience.md](mobile-experience.md), [bots.md](bots.md)

## 0. Summary

Kong keeps one list: **your devices**. A device is checked once, when it joins; after that nothing else asks. Every device in it can do everything on every other device in it: sessions, commands, files, and Remote Desktop. A device that is not in it can do nothing but ask to join. Devices on the same iCloud account or the same Tailscale account are added by themselves. Any other device is added once: pick it on one device and click Add on the other, checking that both show the same number, or open a link it made. From then on every one of your devices knows it. Removing a device removes it everywhere. The Devices page shows the list with one plain status per device, each device has one page, and a chat shows one chip that says where it works. The network needs no setup and appears only when something is wrong. There are no per-device switches, no second pairing for Remote Desktop, and no message that sends the user to a terminal.

## 1. Why

On 2026-12-19 a command from one of the user's computers to another was refused with `403: Remote command execution from this device is not allowed. Enable Run commands for it in Kong > Devices on this computer, or run: kong remote trust <device>`. The user could not tell which computer refused, why, or where that switch was, and said device pairing, networking, and trust are hard to understand and set up, for them and for users, and that the interface is hard to understand too.

What a user meets today:

| Area | Today | Where |
| --- | --- | --- |
| Ways a device is introduced | iCloud registry, QR code, 6-digit PIN (LAN and tailnet only), pasted pairing token, LAN discovery, Tailscale auto-mesh, SSH host with server install | `internal/kongd/pairing*.go`, `mesh_icloud_credentials.go`, `tailnet_mesh.go`, `internal/ui/devices/` |
| Kinds of "paired" | `paired` (by hand), `paired` with an `auto:` key ("Authorized on the Kong network"), `icloud` shared and per device, `tailscale`, desktop-purpose credentials | `pairedCredential` in `internal/kongd/pairing.go` |
| What a paired device may do | Three switches per credential (view screen, control screen, run commands), a grant ceiling on every pairing code, and a separate `remote_exec_trusted_hosts` list that decides commands for `tailscale` credentials | `access_policy.go`, `remote_exec.go` |
| Default for a Tailscale-introduced device | Connects, but holds no grant: no commands, no Remote Desktop, no new sessions. Command access reads the old trust list, which is empty | `ensureTailscalePeerToken`, `remoteExecAllowedForCredential` |
| Direction | A pairing lets the new device reach one computer. Reaching back takes a second pairing on the other side; a fifth computer pairs with each of the four | per-computer `paired_devices` |
| Remote Desktop | Its own "Desktop sharing access" stage asks for a PIN or a full pairing code when automatic authorization does not take effect | `internal/ui/remotedesktop/pairing.go` |
| Settings main page | Server start and stop, version popover, iCloud Mesh sync row, Tailscale mode and sign-in, MTU warnings, proxy, device labels, discovered hosts, saved hosts, then drill rows for Remote Desktop, Paired Devices (where the three switches live), and Advanced | `internal/ui/devices/settings.go` |
| Refusals | Name a CLI command and a settings path; the device that refused is not named | `remoteExecRefusedMessage` |

The confusion is structural. Who a device is, which road it took, and what it may do are mixed into one credential whose kind depends on the road, and each computer holds its own copy of those decisions.

## 2. The model

### 2.1 One list

- A device is one Kong installation, known by its device key (mesh-network.md 3.2): the Ed25519 key that is its Iroh endpoint ID. It has a name, a kind (Mac, Windows, Linux, iPhone, iPad), and a status.
- **Your devices** is the set of device keys the user has added. Every one of the user's devices keeps a copy.
- **The rule**: a device in the list may do on every other device in the list everything the person at that device may do through Kong. A device not in the list may do nothing, except ask to join or join with a link (2.3). There is nothing in between (the user's decision, 2026-12-19): controlling a screen already lets anyone open a terminal, so partial grants protected little and cost a great deal of understanding.
- **Checked once, at joining.** Joining is the only verification (the user, 2026-12-19: "verify at the moment of joining the network"). Afterwards no feature asks again: there is no switch, no second code, and no per-feature check. What remains on each request is the link's own look-up of the caller's key in the list, which the user never sees and which is what makes Remove work.
- **Reachable is not joined.** Being on the same Wi-Fi, reaching a device through a relay, or sharing a tailnet with other people only shows that a device can reach another. Kong's relays are on the public internet and a café's Wi-Fi is shared, so reachability alone never joins a device. It joins when its account proves it is the user's, or when the user clicks Add on the device it asked, or opens a link that device made (2.3).
- Membership is symmetric. Adding a device lets it reach all of your devices and lets all of your devices reach it.
- What only the person at a device can do stays theirs because the operating system decides it, not Kong: macOS privacy permissions (Screen Recording, Accessibility) and the phone's own permissions.

### 2.2 One list on every device

- When a device in the list adds or removes a device, it sends the change to every device in the list it can reach. Whenever a link between two of your devices comes up, they exchange their lists, so a device that was off catches up. At most one exchange with a device is under way, and it carries the list as it is when it starts: changes made meanwhile go together in the next one, instead of each waiting in line for the one before.
- The list travels with the cards of the computers in it that the sender keeps, and a device keeps the card of any computer in its list it has none for. So a computer that joined through one device is reachable from all of them, not only from the one it joined. A device that adds a newcomer sends the list again once it keeps the newcomer's card.
- Each entry carries its device key, name, kind, how it was added, and its latest change: added or removed, the time, and the key of the device that made it. Two copies merge entry by entry, and the newest change wins; equal times are broken by the larger device key. The merge gives the same list in any order, any number of times.
- A removal stays in the list as a removed entry, so a device that missed the removal does not bring the device back when it next syncs.
- A device added by its account (2.3) or carried over by the upgrade (section 5) gets the oldest change time there is (1 ms). A change a person makes is always newer, so an account never brings back a device someone removed, and every device can repeat the same account add on every sync without changing anything.
- A device's entry of itself carries no change time (0), so the entry of the device that added it wins everywhere and tells how it came in. When two devices join, each records the other: the one asked or whose link was used records the newcomer, and the newcomer records it too unless its list already says how it came in.
- Any device in the list may add or remove devices. This grants nothing new: under the rule it could already run any command on any of your devices.
- Signing in to another iCloud or Tailscale account keeps the list. The new account only adds devices; removing one is the user's choice.

### 2.3 Adding a device

Every way ends in the same state: the new device is in the list on every one of your devices. The user learns one sentence: **same account, it joins by itself; anything else, pick it on one device and click Add on the other.**

1. **Same iCloud account: automatic.** Each Apple device publishes its card, which carries its device key, to the account's private CloudKit zone; phones publish theirs too, so the computers list them. Every device of the account adds the keys it finds there. Nobody types anything.
2. **Same Tailscale account: automatic.** A device whose Tailscale node belongs to the same Tailscale login as this device's node is added. A tagged node carries no login; it is added by itself when every person on the tailnet is the user (the tailnet's member list holds one login). In a tailnet shared with other people, a tagged node is added by asking. A node shared into the tailnet from another one is never added by its account.
3. **On the same network: ask, and confirm one number.** On either device the user picks the other one under **Nearby** (Connect on a device with nothing yet, Add on one with devices). The device that was picked asks its user: "Add {device} to your devices?" (or "Join {device}'s devices?" when it has none yet), showing a 6-digit number that the asking device shows too. Clicking **Add** (or **Join**) on it adds both to each other. Picking is the consent of one side, clicking Add the consent of the other.
   - **Nearby** means a link over the LAN or the tailnet. An ask over a relay or the public internet is refused: across the internet a device cannot tell who is next to the user.
   - **The number** proves both screens talk to each other and not to a look-alike in between. The asking device commits to a random value before it sees the other side's; both then derive the number from both device keys, as the links verified them, and both random values (`SHA-256("kong-join-v1" | key A | key B | value A | value B)`, keys in sorted order, first 4 bytes mod 1,000,000). A device in the middle gets one guess in a million per ask.
   - **Limits**: a device holds one open ask at a time; a second one is told to try again in a moment. An ask expires after 2 minutes. After **Not Now** or expiry, the same device cannot ask again for 30 seconds, and a device answers at most 6 asks a minute. Nothing is added unless the person clicks Add or Join.
   - Kong in the background shows the question as a system notification; clicking it opens the same question.
   - A join swaps cards both ways: the asking device receives the list and the cards of the computers in it, and the answering device keeps the asking device's card, so each reaches the other at once. Their lists then merge through the normal sync (2.2). A device can only join as itself: the key it joins with is the key its link verified.
4. **Somewhere else: a link.** **Add Device** offers **Copy Link** and **Show QR Code**: a one-time `kong://join` link with what reaching this device needs (its key, name, kind, and roads; about 500 characters, so the QR code scans easily) and a 64-hex secret, valid for 10 minutes. Opening it on another device asks "Join {device}'s devices?" and joins on **Join**. It works over any road, and needs no number: only the user had the link. An iPhone scans the QR code with its camera.
5. **No Kong there yet: Set Up over SSH.** Kong installs itself on a computer reachable only over SSH and joins with a link made for that run. The SSH login is the consent. When the SSH session first comes up, this device makes a link for that computer's key alone and has the computer, as its local user, join with it, so cards travel both ways; a computer that cannot dial back is added all the same. A computer once removed is not added again by its SSH settings.

Phones join the computers. A phone has no server of its own; it asks a nearby computer, or presents a link, over its link, and dials the computers from then on. Nothing dials or asks a phone.

When a device joins anywhere, every one of your devices shows one notice: "{device} joined through your iCloud account" (or Tailscale account), or "{device} is one of your devices now", with **Show**.

### 2.4 Removing a device

- Remove is on the device's page and in `kong devices remove`. Within 5 s every one of your devices it can reach closes that device's link, ends its Remote Desktop streams, and refuses it.
- The removed device learns of its removal from the list it syncs, or, when it was off at the time, from the first device that turns it away: that refusal carries its removed entry, and a device takes only its own entry from it. It then refuses every other device, and shows "Removed from your devices" with **Connect** (the Connect panel of 3.4), where the devices of its old list show under Nearby again. It keeps its copy of the list and keeps trying the devices in it, so it learns at once when one of them adds it back. A request it sends through its own server says "This device was removed from your devices", and one a device turns away names that device.
- A removed iCloud or Tailscale-account device is not added back automatically: its removed entry is newer than any account add (2.2), so the zone needs no removed records. It appears under **Nearby** with **Add Back**, which asks nothing because the account still shows it. A device accepts Add back (`devices.add`) only for a device its own iCloud or Tailscale view shows.
- A device that is reinstalled has a new device key and is a new device. The old entry shows Offline until it is removed.

### 2.5 Identity on every request

- Every request between devices arrives over the link (mesh-network.md: QUIC is the only device-to-device transport), and the link has already verified the caller's device key. Access is one question: is that key in this device's list. No bearer token travels between devices, there is nothing to refresh, and the "re-pair required" state is gone.
- A request forwarded through one of your devices runs on the target as the forwarding device. The forwarding device admitted the original caller under the same rule and against the same list, forwards one hop only, and never forwards a method that needs the person at that computer; the target checks the forwarding device's key.
- A browser reaching Kong through Tailscale Serve has no device key. It is admitted when its Tailscale login is the login of this device's node, or the one person on a tailnet whose only person is the user (the rule of 2.3), and refused otherwise.
- The local user on the same computer is admitted as today. Joining (`devices.join`) and asking (`devices.ask.start`) start only from the person at that device; making a link (`devices.link`) and answering a question (`devices.ask.answer`) are for the person at that device and your devices. `kong_api` offers none of them, to a Bot or a chat.
- The peer hub dials only devices in the list. A refusal is not remembered: a device that was refused tries again on its normal schedule, so adding it anywhere takes effect without a restart.
- The command line on a computer reaches another of your devices through this computer's own server and link (`-S <device>`), so its requests carry this computer's device key.
- A device never connects without its own key, and never replaces a key it cannot read. iOS may start Kong in the background after a restart, before the phone's first unlock, when none of Kong's files can be read; Kong then connects nothing and saves nothing until the person opens it (`gateway.ClientDataLocked`). Until 2026-12-23 it went on with a made-up key, and every device refused the phone until Kong was closed and opened again.

### 2.6 Known limit

A removed device that can still reach one of your devices that has not heard about the removal (it was off) can act there until that device syncs, and could write a newer "added" entry there. Closing that gap needs an owner signing key that every add and remove carries, kept in iCloud Keychain and handed over at every join. Today's shared iCloud credential has the same gap. The likelihood is a stolen device that stays online while another one of yours stays offline; this spec does not add the key unless the owner asks for it.

## 3. Interface

### 3.1 Words

The interface says **device** and the device's name, nothing else: **your devices**, **This Mac** (This PC, This iPhone) as a small badge after this device's own name, **Add Device**, **Connect**, **Nearby**, **Remove**, **Network**. Status words: **Online**, **Slow link** (connected through a relay), **Offline** with the time last seen, **Connecting…**, **Needs update**. Words it does not use outside Network › Connection Details and Copy Report: pair, paired, trust, credential, token, grant, machine, host, node, local, ingress, mesh, P2P, Iroh, UDP, target device, execution device. No text in the app names a CLI command.

### 3.2 Devices page (Settings › Devices)

```
Devices                                                 [ Add Device… ]
  MacBook Pro  This Mac   ● Online             1 chat running   ›
  studio-mac              ● Online             2 chats running  ›
  build-box               ● Online · Slow link 1 chat running   ›
  tower-pc                ● Offline · last seen 2 h ago          ›
  iPhone                  ● Online                               ›
Every device here can do everything. Remove one and it loses access right away.

Nearby, not added yet
  studio-mac   On this network                                [ Add ]

Network   Connection details, accounts, relays                    ›
```

- One row per device, this device first. A row is its icon, name, status, and how many chats run there; clicking it opens its page. Nothing else on the row.
- Two computers with the same name are told apart by a short suffix: the one that had the name here first keeps it, and each later one shows "name (1a2b3c)", the start of its host ID. A removed device gives its name up to one still in the list. The suffix goes away as soon as no other computer shows that name, and it is never written into the list's name (hosts_labels.go).
- **Nearby** lists Kong devices found on the LAN, on the tailnet, or in the iCloud zone that are not in the list, removed ones included (**Add Back**, no question asked, for a device the account still shows). It is hidden when empty.
- A device with no other devices yet shows the Connect panel (3.4) instead of the list.

### 3.3 A device's page

Reached from its row, from the chat chip's hover card, from the status popover, and from the offline banner. Path: `Devices / {device}`.

- Header: icon, name (rename in place), status, and, when something is wrong, one sentence and one button:

| Status | Sentence | Button |
| --- | --- | --- |
| Offline | It's turned off, asleep, or not on the internet. | **Wake** when another of your computers can wake it, else none (section 3.12) |
| Slow link | A direct link is blocked, so Kong goes through a relay. Everything works, just slower. | **Check Network** |
| Too many open files | It has almost run out of files Kong may keep open, so new commands and chats may soon fail. Restarting Kong frees them. | **Restart Server…** on this device, else none |
| Needs update | It has an older Kong that can't work with this one. Update Kong on it. | None: a device that cannot talk to this one updates through its own updater (section 9) |
| Not one of its devices | It doesn't have this device in its list yet. | **Add Device…** |
| Kong isn't running (this device) | Kong isn't running on this device, so your other devices can't reach it. | **Start Server** |
| Paused (a saved computer paused before round 2) | Kong doesn't connect to it right now. | **Connect** |

- Hardware and labels (today's device attributes; labels are what tasks ask for).
- **New Chat Here**, **Open Desktop** (where Remote Desktop works), **Browse Files**.
- **Chats on {device}**: the latest three, and **Show All**, which filters the sidebar to that device.
- **{device}'s settings**: Agents, Tools, Scheduled tasks, and Sharing (on a Mac). Each opens the same settings page for that device, with the path `Devices / {device} / Agents` in the header. The main Settings sidebar is always this device's.
- **Connection Details** for this pair (the connection monitor), **Remove {device}…**. This device's own page shows **Sharing This Mac** instead of Remove. A computer reached over SSH before Kong runs there shows its SSH address with **Edit…**.
- A device nothing here dials, such as a phone, has no status (this device cannot tell whether it is online): its page is what it is, how it came in, and Remove.
- This device's page also offers the update its own server waits for.

### 3.4 Adding: the Connect panel and the Add Device sheet

- **Connect panel**: on a device with nothing yet (desktop onboarding, the Devices page, phone onboarding). "Connect to your devices", the account line ("Same iCloud account? Nothing to do. They show up here by themselves."; Windows and Linux say Tailscale), **Nearby** with **Connect** per device and a live "Looking…", then **Paste a Link** (**Scan QR Code** on a phone) and **Skip for Now**. After Connect it shows "Now click Add on {device}" and the number; then "You're connected" with the devices it found.
- **Add Device sheet**: the account line, **On this network** with **Add** per nearby device ("Don't see it? Open Kong on it, and it shows up here."), then **Somewhere else**: **Copy Link**, **Show QR Code**, **Set Up over SSH…**. After Add the row itself says "Click Join on {device}. It shows {number}" while it waits, then "Added".
- Failures say what happened in place of the waiting text: "{device} didn't add this device." or "{device} didn't answer. Is Kong open on it?", with **Try Again**.

### 3.5 Refusals

A device that is not in the list is refused with the typed error `not_in_devices`, naming this device. The app shows "{device} isn't one of your devices yet." with **Add Device**, never a command and never a settings path.

### 3.6 Network page (Devices › Network)

- A status line: "All your devices are connected · 3 directly, 1 through a relay" (or what isn't), **Check Network**, **Connection Details**.
- **Add devices by account**: iCloud (on or off, Sync Now), Tailscale (When Installed or Off; sign in, Serve, control server, and the small-MTU warning when they apply).
- **Relays**: public relays (on by default), your own relays (**Add Relay…**). "Used only when two devices can't link directly. They pass encrypted traffic and can't read it."
- **Privacy**: **Stay off public lookup** (was private discovery).
- **This Mac**: Kong's server (status, Restart; Start when it's down), **Proxy**, **Import SSH Hosts…**, this device's address (copy), and on a phone the background keep-alive and the computer it goes through (3.10).
- **Check Network** is a short checklist: Internet, This network, Relays, Direct links. Each line says what works and, when something doesn't, the cause and the fix (for a proxy app's fake addresses: its name and **Copy Rules**). **Copy Report** keeps the technical details for support.
  - Internet is checked on its own (Apple's captive-portal page, which answers everywhere), so a network that blocks only the relays says "Kong can't reach any relay", not that the internet is down. A probe that found nothing says the check didn't work this time.
  - The proxy app is named from the running processes it knows (ClashX, Clash Verge, Mihomo, Surge, Stash, sing-box, and others); Copy Rules gives Clash-format rules.
  - Public relays are named by where they are ("Kong's relay in Asia Pacific"), the user's own by the name they gave it.
  - The device page's **Check Network** and the Connection Details window's open this page and run the check.
- Public relays can be turned off only once the user has a relay of their own.

### 3.7 Status button (sidebar)

The arrows button keeps its dot: green when your devices are online, amber when one is on a slow link, none when none is online. It opens a compact popover anchored to it: **Your devices**, each with its dot, name, This Mac badge, and "2 running", "Idle", "Slow link", or "Offline"; clicking one opens its page. **Details** opens the connection monitor; **Add Device…** the sheet.

### 3.8 Devices in chats

A chat lives on the device that runs its agent, and the device with the project lends its folder ([chat-home.md](chat-home.md)). Unless the user picks another one, both are the same device.

- **One chip says where a chat works**: under the message box, `{device} › {project}`, the device's name left out when it is this device. A chat runs on the device that holds its project unless another is picked (scheduling-and-sessions.md, Device placement). The chip opens a picker with **Open a Folder…** and **Run on Another Device…** under its projects.
- **The picker opens on Recent**: the current project, then the ones used last on any device, 8 in all, each with its device's name; pinned projects always stay in it. Every row pins or unpins its project, with the button at its end under the pointer, where a pinned one shows its pin, or from its menu; one unpinned there stays listed until the picker closes. Using a project is picking it, sending a message in it (both remembered per device, in the device preferences), or starting a chat in it; work an agent does on its own never moves it. The current project's row is highlighted and bold; no other row is until the pointer or the arrow keys reach it. Picking a device on the left lists all of its projects, and Open a Folder… then opens one there. A search always covers every device and puts what can be opened first. Projects on an offline device show dimmed and cannot be picked. With a single device there is no left side: the picker lists every project, recent ones first. A phone shows Recent and the devices as pills above the list, and its New Task sheet lists projects in the same order.
- **Run on Another Device** is one level deeper and looks like the project and branch pickers: one line for each device, with its system's icon, its name, and at the line's end what tells it apart. First the project's device (default, "Has the files, fastest"), then every other online device with its chip and memory (all of its hardware is in the tooltip), and under a rule **Let Kong Pick**. The picked line is highlighted and bold. One press picks a device and closes the panel. It stays open only where there is more to do: a device that needs file access first has a **Set Up** button on its line, and Let Kong Pick unfolds the labels and hardware to ask for, with **Done**. The chip then reads `{device} › {project} · on {runner}`.
- An existing chat shows the same chip without the arrow; hovering it shows the device's status and hardware and **Open Device Page**.
- When the chat's device is offline, a banner above the message box says "{device} is offline. Your message sends when it's back." with **Device Page**. When only the device with its files is offline, the banner says "This chat's files are on {device}, which is offline. Send your message when it's back.", since nothing sends it by itself.
- The sidebar labels a chat with its device's name only when that is not this device, in the quiet metadata color. Its filter reads **Show chats from**: All devices, then each device. Chats of every device appear in Recents.
- On a phone, an open chat names its device in the title bar instead, where its chip would be hidden; a new chat names it only in the chip.
- Run on Another Device is offered when one more of your devices is known (two on a phone, whose projects live on the computer it goes through). A device that cannot open the files at all is listed but cannot be picked, and one with an older Kong says "Update Kong on it first"; one that needs file access shows **Set Up** beside it, and the warning under the list waits for its answer.
- A scheduled task picks its computer on the card of the agent that does its runs ([DESIGN.md](../../DESIGN.md) 5.1).
- The banner says "sends when it's back" only for a chat that exists: its messages wait in the outbox. A new chat for an offline device shows the connection notice instead, since nothing would send it.
- The hover card opens after the pointer rests on the chip for 350 ms and closes once it leaves both; a click keeps it open, and on touch a click opens it.

### 3.9 Another device's settings

Settings opened from the sidebar are this device's; a device page opens a category for that device with the path `Devices / {device} / {category}`, and leaving that path returns to this device. The pages themselves are unchanged. The path is the only place Settings switches devices.

- The device's step of the path carries its status dot and drops down the user's devices, as the Devices page orders and names them, and the current device's page; the sidebar marks Devices while the path is shown.
- Choosing a device there shows the same page for it. This device can be chosen too and keeps the path, so the step stays to switch back with. A device that is offline is dimmed.
- Back and forward remember whose page each step was. Up from the category, on the phone's back button too, is the device's page; a category picked in the sidebar is this device's.
- Settings opened again, from the sidebar, the menu, or the shortcut, show the device's page instead of its category.
- On a phone, and wherever one column fits, the Settings button always opens the list of settings. A link that names a page (Network, a device's page) opens that page, and does not change what the Settings button opens.
- On a phone, the settings of the computer it goes through have the path like any other device's, so Back leads to that computer's page.
- A button about an agent, a translation, or a simulator on another device opens that device's page for it, never this device's.
- A device page's settings open only while the device is online, since they are read from it; offline, they are dimmed with "These open when {device} is online."
- A phone has no agents or tools of its own: those pages are the computer it goes through, under the same path. The phone's header names the device under the page title, or on the back button at the category.
- Bots › Computer is one computer's page; its title is that computer's name.
- Opening another device's settings from a chat (the model picker, a scheduled task) uses the same path.

### 3.10 Phone

The same structure: the Connect panel in onboarding and when the phone has no devices yet, This iPhone badge, the same list and statuses, the device page, the same chip as a sheet. The phone goes through whichever of your computers is online (the one it used last first); it is not a choice on the main screens. Network › This iPhone names the computer it goes through and lets the user pin one.

- **Which computer**: the pinned one; else the one it went through last, or was just added to; else the one it last had a session with.
- **Moving on**: once the computer has been out of reach for 10 s (its link down, not a session error), the phone dials the user's other computers half a second apart, those whose card says online first, then the ones it used most recently, and moves to the first that answers within 8 s. A computer that said it stopped, sleeps, or went offline, and other phones, are not dialed. It moves only to a computer it reached, so a phone with no network keeps the one it has and what it shows. While none answers it looks again on a wait that doubles up to 5 minutes; the app coming to the front or the network changing starts the wait afresh. It does not move back when the first computer returns.
- **Pinning**: **Goes Through** on Network › This iPhone reads Automatic or the pinned computer, with the computer it goes through and its status under it, and Retry while that one is out of reach. A pinned computer is used even while it is offline, and the chat banner then offers only its Device Page. Picking Automatic again looks for another computer at once when the pinned one is out of reach. Removing a computer from the phone's list unpins it.
- **Main screens**: the Devices page has no Connected Computer section, the list a phone shows before it reaches any computer has no Switch, and the offline banner no "Switch to {computer}". The phone's home has no tab for the computers: the list, Network, and each computer's page are in Settings › Devices, and that page offers New Chat Here, Open Desktop, and Browse Files, also for the computer the phone goes through.

### 3.11 Command line

```
kong devices [--all]                  your devices (--all adds removed ones)
kong devices add                      print a link and its QR code
kong devices add <device>             add back a device your account shows
kong devices join <link>              join with a link
kong devices join <nearby device>     ask a nearby device; prints the number to check
kong devices asks                     questions waiting on this device
kong devices accept|decline [<number>]
kong devices remove <device>
kong devices rename <device> <name>
```

`asks`, `accept`, and `decline` answer the question on a device without a screen. `-S <device>` keeps naming a device and reaches it through this computer's server (2.5).

### 3.12 A computer that sleeps

A sleeping computer hears one thing: a wake-on-LAN packet from its own network. Every computer therefore tells the others, in its card, the hardware and broadcast addresses of its network interfaces while it is on. Another of the user's computers that is on and in the same network sends the packet (`mesh.wol.wake`, [wake.go](../../internal/client/gateway/wake.go)).

- **Wake** shows only when such a computer is there. It is on the device's page, in the banner over a chat that needs the computer, in the sheet that sends files to it, and for a computer whose screen the user opens Kong wakes it without being asked.
- Kong sends a few packets, because a network card that has just fallen asleep misses the first, and knocks until the computer is back. Then it connects and goes on by itself: the message is sent, the screen opens.
- A computer that is not back after 75 seconds counts as not woken, and the sentence says why that may be: it is turned off, or its own settings do not let it wake over the network. Kong does not change those settings.

## 4. Code ownership

| Area | Owner |
| --- | --- |
| The list, merge, sync between devices, `devices.*` RPCs and events | new `internal/kongd/devices_*.go` |
| Storage and the upgrade migration | `internal/kongdb` |
| The one access rule | `internal/kongd/devices_access.go`, held by `devices_access_scan_test.go` |
| Asking, the number, links, QR, SSH set-up join | `internal/kongd/devices_join.go`, `devices_ask.go` |
| Phone asking and joining | `internal/client/gateway` |
| iCloud: device cards in the zone | `internal/kongd/mesh_registry.go`, `mesh_icloud.go`, `internal/applecloud` |
| Tailscale: same-login and tagged-node introduction | `internal/kongd/tailnet_mesh.go`, `tailnet_peers.go` |
| Devices page, device page, Connect panel, Add Device sheet, the question, Network page, status popover | `internal/ui/devices/` |
| The chat chip, Run on Another Device, the offline banner, sidebar labels and filter | `internal/ui/chat/`, `internal/ui/kit/device_placement.go` |
| Another device's settings | `internal/ui/settings/` |
| Remote Desktop without its pairing stage | `internal/ui/remotedesktop/` |
| CLI | `internal/servercli/` |
| Text | `locales/en.json`, `locales/zh-Hans.json` |

## 5. Data model and upgrade

- One table, `devices`: `device_key` (primary), `name`, `kind`, `added_via` (`self`, `icloud`, `tailscale`, `nearby`, `link`, `ssh`, `upgrade`), `state` (`added`, `removed`), `changed_at`, `changed_by`. Host records keep roads, labels, and SSH settings, keyed by device key, and hold no token.
- The upgrade runs once, at the first start of the new build, in one migration, and stamps what it carries over with the oldest change time (2.2):
  - A device becomes a member when it holds a credential here with any grant on, is an iCloud device of this account, or this computer held a working credential for it.
  - A `tailscale` credential with no grant does not make a member: that device shows in **Nearby**, unless 2.3 adds it by its account.
  - Then the old tables and settings are dropped (section 7).
- After the upgrade the lists of all of the user's devices merge (2.2). A device that was paired with one computer becomes a member of all of them. This is the intended result, and the release notes say so.

## 6. Intention Groups

All groups land on `main` as separate commits and ship in one release. No release contains both the credential model and the list.

1. **[List: One list on every device]**
   - **Scope**: `devices` table, merge, removed entries, sync on link up and on change, `devices.list|add|remove|rename|sync` RPCs and events, the upgrade migration, `kong devices` list, remove, and rename.
   - **Invariant**: Any sequence of changes delivered in any order, any number of times, gives every device the same list; a removed entry is never overwritten by an older added one.
2. **[Access: One rule]**
   - **Scope**: `allows` becomes "local, or device key in the list" for every capability; forwarded requests run as the forwarding device (2.5); Tailscale Serve admits only the user's login (2.5); `not_in_devices` errors. Deletes the grants, the grant ceiling, `capDesktopView`, `capDesktopControl`, `capRemoteExec`, `capAutoPairDesktop`, `capManageDevice`, `agentMethodsRequiringRemoteExec`, the `remote_exec` file-read rule, the trust list, `remote.trust`, and `kong remote trust|untrust`.
   - **Invariant**: No access decision reads a credential kind, a grant, a road, or a Tailscale identity, except the ask's LAN-or-tailnet rule (round 1: the 6-digit code's) and the Serve login check (both enforced by a test that scans `internal/kongd`).
3. **[Adding: Automatic by account, one code otherwise]**
   - **Scope**: iCloud device keys and removed records in the zone; same-login and tagged-node Tailscale introduction; code, QR, and link join; the join prompt; Set up over SSH; `kong devices add|join`. Deletes the shared iCloud credential, `/api/pair/auto`, `hosts.auto_pair`, pairing sponsors, `ensureTailscalePeerToken`, `ensureTailnetTokens` and `RequestToken`, the separate pairing proof key, desktop-purpose credentials, and the iCloud and Tailscale opt-out sets (removed entries replace them).
   - **Invariant**: A device added on any one of your devices is usable from every reachable one of them within 5 s; a removed device is refused by every reachable one within 5 s.
4. **[Interface: Devices on the computer]**
   - **Scope**: Devices page, device page, Add device sheet, join, refusals, Advanced, onboarding text, both locales. Deletes the Paired Devices page and its switches, the Pair with PIN modal, Remote Desktop's pairing stage, source badges as the main information, the "Authorized on the Kong network" source, and the server, iCloud, and Tailscale rows of the main page (moved to Advanced).
   - **Invariant**: From the Devices page, every one of the user's devices and its status is visible without opening anything; adding a device takes one sheet on each side.
5. **[Interface: Devices on the phone]**
   - **Scope**: 3.7 on iPhone and iPad, Scan QR code and Enter code in onboarding and Devices.
   - **Invariant**: A new iPhone on the user's iCloud account reaches every computer without input; one on another account reaches them after one scan.
6. **[Documents and gate]**
   - **Scope**: remote-desktop-and-permissions.md section 5 points here; mesh-network.md 3.2 "Trust policy is unchanged" points here; README moves this spec to Domains; the real-device acceptance of section 8.
   - **Invariant**: Section 8 holds on the user's devices.

7. **[Adding: Ask and confirm one number]** (round 2, 2026-12-19)
   - **Scope**: `devices.ask.*` RPCs and `/api/devices/ask*` over the link, the commit-reveal number, limits, the question event and its answer, `kong devices join <nearby device>`, `asks`, `accept`, `decline`; `devices.link` replaces `devices.code`; `added_via` `nearby` and `link` replace `code`. Deletes the 6-digit code, `ValidJoinCode`, the code fields of the join request, and their texts and tests.
   - **Invariant**: Nothing joins without a person's Add or Join on the device that was asked, or a link it made; an ask over a relay or the public internet is refused; both sides show the same number.
8. **[Interface: Connect panel, Add Device sheet, the question]**
   - **Scope**: 3.4 on the computer and phone, the question dialog and system notification, the joined notices, the link confirmation. Deletes the Join with a Code sheet and its texts.
   - **Invariant**: Adding a nearby device takes one pick on one device and one click on the other.
9. **[Interface: Devices page, device page, status button]**
   - **Scope**: 3.2, 3.3, 3.7, the status words of 3.1. Deletes the row buttons (folder, Desktop, Configure, ⋯), the header buttons (Import Config, Join with a Code, Connections), the This Mac card and Device attributes card, and the Connections window as the status button's target.
   - **Invariant**: Every device and its plain status is visible on the Devices page and in the status popover; everything about one device is on its page.
10. **[Interface: Network page and Network Check]**
    - **Scope**: 3.6. Deletes Advanced and its jargon (Iroh, Device Link, Auto-Mesh, Private Discovery), and the P2P diagnostics dialog as a user-facing screen.
    - **Invariant**: No word from the list of 3.1 appears outside Connection Details and Copy Report.
11. **[Interface: Another device's settings]**
    - **Scope**: 3.9. Deletes the Settings device switcher, its offline banner, and its texts.
    - **Invariant**: The Settings header always says whose settings are shown.
12. **[Interface: Devices in chats]**
    - **Scope**: 3.8: the chip and its picker, Run on Another Device, the hover card, the offline banner, sidebar labels and filter, Recents. Deletes the Execution device pill and popover above the composer and its texts.
    - **Invariant**: A chat shows exactly one place that says where it works.
13. **[Interface: Phone]**
    - **Scope**: 3.10: the computer the phone goes through is picked automatically; the Connected Computer picker leaves the main screens.
    - **Invariant**: A phone with one reachable computer never asks which one to use.
14. **[Words]**
    - **Scope**: every remaining user-facing text in both locales says device and names it (3.1).
    - **Invariant**: A test scans both locales for the words of 3.1 outside the allowed keys (`locales/device_words_test.go`; each allowance names the other sense, such as model tokens, SSH hosts, or local files).
15. **[Acceptance on several devices]**
    - **Scope**: section 8 on real devices and isolated instances: joining by asking both ways, links, a removed device, Remote Desktop, and every edge case of 2.3.

## 7. Removed

| Old | New |
| --- | --- |
| `paired`, `auto:`, `icloud` (shared and per device), `tailscale`, and desktop-purpose credentials, and `paired_devices` | The `devices` list |
| `host_screen_view`, `host_desktop_control`, `remote_exec`, `authz_version`, grant ceilings | In the list or not |
| `remote_exec_trusted_hosts`, `remote.trust`, `kong remote trust|untrust` | Nothing |
| Bearer tokens between devices, token refresh over the tailnet, `AuthFailed` and "re-pair required" | The link's device key |
| Shared iCloud credential | Device keys in the zone |
| iCloud and Tailscale opt-out sets | Removed entries |
| Remote Desktop "Desktop sharing access" PIN and code | Nothing; a device in the list is let in |
| Paired Devices page, the three switches, the Pair with PIN modal | Device page, Add device sheet |
| `RestrictAccount` and `AllowTailnetMembers` | Fixed rule: Serve admits the user's login only (2.5) |
| `kong hosts` (every subcommand) | `kong devices` |
| `desktop_identity_required` | `not_in_devices` |
| Remote Desktop's own auto-pairing, stored desktop tokens, and the screen app's paired-host event | Nothing; the link's device key |
| The 6-digit code, Join with a Code | Ask a nearby device and confirm the number, or a link |
| Advanced, P2P diagnostics as a screen | Network page, Check Network |
| Settings device switcher ("Target Device") | A device page's settings, with the path in the header |
| Execution device pill and popover above the composer | The chat chip and Run on Another Device |
| Connected Computer picker on the phone's main screens | Picked automatically; Network › This iPhone |
| Locale keys of every removed text | Deleted in the same commits |

## 8. Hard invariants and acceptance

| Measure | 2026-12-19 | Required |
| --- | --- | --- |
| Ideas a user must understand to connect two devices | Seven ways in, four kinds of paired, three switches, a trust list | Same account joins by itself; otherwise pick it on one, click Add on the other |
| Typing needed to add a nearby device | A 6-digit code (round 1) | None |
| Places that say where a chat works | Two, in different words | One chip |
| Pairings for five computers that are not all on one iCloud account to reach each other | Up to one per direction per pair | One ask per device that is not added by its account |
| A Windows computer added to four Macs | A pairing on each Mac, then switches | One ask |
| Remote Desktop to one of your devices | Sometimes a second PIN or code | Never |
| Refusal text naming a CLI command | Yes | Never |
| Added on one device to usable from all reachable ones | Never (per computer) | 5 s |
| Removed on one device to refused by all reachable ones | Per computer | 5 s, streams closed |

- **One rule**: for any two devices A and B, B reaches A if and only if B's key is in A's list, or B is A's local user.
- **Nothing waits on iCloud or Tailscale**: they introduce devices; no request depends on either being reachable.
- **Real devices**: on the user's Macs, the Windows PC, and the iPhone, every pair runs a command, starts a session, and opens Remote Desktop where the target supports it, in both directions, after the release and at most one ask per device not added by its account.

## 9. Cutover

As in mesh-network.md section 8: the release is pushed to every device over the existing links while all still run the old version; each restarts into the new one and migrates once; a device that missed the push shows **Needs update** on the others and updates through its own updater, which does not depend on the mesh. The two models never run side by side.

## 10. Non-goals

- Access for other people. Kong is for the user's own devices (PRODUCT.md); a device of another person is not supported, and there is no guest mode.
- Roads, relays, link selection, and evidence: mesh-network.md.
- **Bots on this computer** (bots.md 10.3): a setting about bots, not devices.
- macOS and phone privacy permissions: the operating system's.

## 11. Decisions

### 11.1 Taken

- Full access or removed, nothing in between (the user, 2026-12-19).
- Membership is symmetric, and any member may add or remove: it follows from full access.
- The same iCloud account and the same Tailscale login add devices by themselves: the account has already proven the device is the user's.
- A device is checked once, when it joins, and never again (the user, 2026-12-19). On a tailnet whose only person is the user, joining the tailnet is that check, tagged nodes included; on a shared tailnet it is not.
- No owner signing key for now (2.6).
- Single cutover, no compatibility period: the owner asks for the final design without transitional stages (2026-12-08).
- Groups 2, 3, and 4 land as one commit: the old settings and Remote Desktop screens call the pairing RPCs Groups 2 and 3 delete, so no smaller step compiles (built 2026-12-19).
- Round 2 (the user, 2026-12-19, after reviewing mockups): a nearby device may ask; the person confirms one number and clicks Add. This replaces round 1's rule that nothing reaches a device that is not in the list, and the typed 6-digit code. The ask is limited to the LAN or tailnet, one at a time, and needs a click.
- Round 2: the interface says device and the device's name only; each device has one page; Settings has no device switcher; a chat has one chip; the phone picks its computer by itself.
- Account adds and the upgrade use the oldest change time instead of removed records in the CloudKit zone (2.2, 2.4).
- A device has one name, shared by the list and the saved computer (3.2). Names need not be unique: two computers both called "MacBook Pro" are two devices, told apart by their keys, and the later one shows a suffix (3.2).

### 11.2 Needs the owner

Nothing open.

## Execution and Review Contract

- Implement the Intention Groups in order and verify each group's invariant before the next. One commit per group.
- A required change outside these groups, or to a shared contract not named here, becomes a new Intention Group. It is not folded into an existing one.
- Each group deletes what it replaces in the same commit, including fields, RPCs, locale keys, and retired tests.
