# Devices: One List, One Rule

- **Status**: Built on `main` (2026-12-19): Groups 1 to 4 and the phone parts of Group 5 that share the desktop code. Not released; the real-device acceptance of section 8 is open. Replaces the trust part of device introduction: pairing credentials and their kinds, per-device grants, the Tailscale command trust list, Remote Desktop's own pairing stage, and the Devices & Network settings layout.
- **Domain**: Which devices are the user's, how a device is added and removed, what a device may do on another, and how the Devices settings present it on macOS, Windows, and iOS.
- **Product link**: "another device you own" in [PRODUCT.md](../../PRODUCT.md): tasks run on any of the user's devices, and coordinating several Macs and phones must not feel disjointed.
- **Related Specs**: [mesh-network.md](mesh-network.md) (identity, links, roads), [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md) (section 5 is replaced by this spec), [mobile-experience.md](mobile-experience.md), [bots.md](bots.md)

## 0. Summary

Kong keeps one list: **your devices**. A device is checked once, when it joins; after that nothing else asks. Every device in it can do everything on every other device in it: sessions, commands, files, and Remote Desktop. A device that is not in it can do nothing but ask to join. Devices on the same iCloud account or the same Tailscale account are added by themselves. Any other device is added once with a 6-digit code or a QR code, and from then on every one of your devices knows it. Removing a device removes it everywhere. The Devices page shows the list with one status line per device; network settings live under Advanced. There are no per-device switches, no second pairing for Remote Desktop, and no message that sends the user to a terminal.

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
- **The rule**: a device in the list may do on every other device in the list everything the person at that device may do through Kong. A device not in the list may do nothing, except join with a code (2.3). There is nothing in between (the user's decision, 2026-12-19): controlling a screen already lets anyone open a terminal, so partial grants protected little and cost a great deal of understanding.
- **Checked once, at joining.** Joining is the only verification (the user, 2026-12-19: "verify at the moment of joining the network"). Afterwards no feature asks again: there is no switch, no second code, and no per-feature check. What remains on each request is the link's own look-up of the caller's key in the list, which the user never sees and which is what makes Remove work.
- **Reachable is not joined.** Being on the same Wi-Fi, reaching a device through a relay, or sharing a tailnet with other people only shows that a device can reach another. Kong's relays are on the public internet and a café's Wi-Fi is shared, so reachability alone never joins a device. It joins when its account proves it is the user's, or when the user enters a code (2.3).
- Membership is symmetric. Adding a device lets it reach all of your devices and lets all of your devices reach it.
- What only the person at a device can do stays theirs because the operating system decides it, not Kong: macOS privacy permissions (Screen Recording, Accessibility) and the phone's own permissions.

### 2.2 One list on every device

- When a device in the list adds or removes a device, it sends the change to every device in the list it can reach. Whenever a link between two of your devices comes up, they exchange their lists, so a device that was off catches up.
- Each entry carries its device key, name, kind, how it was added, and its latest change: added or removed, the time, and the key of the device that made it. Two copies merge entry by entry, and the newest change wins; equal times are broken by the larger device key. The merge gives the same list in any order, any number of times.
- A removal stays in the list as a removed entry, so a device that missed the removal does not bring the device back when it next syncs.
- A device added by its account (2.3) or carried over by the upgrade (section 5) gets the oldest change time there is (1 ms). A change a person makes is always newer, so an account never brings back a device someone removed, and every device can repeat the same account add on every sync without changing anything.
- Any device in the list may add or remove devices. This grants nothing new: under the rule it could already run any command on any of your devices.
- Signing in to another iCloud or Tailscale account keeps the list. The new account only adds devices; removing one is the user's choice.

### 2.3 Adding a device

All three ways end in the same state: the new device is in the list on every one of your devices.

1. **Same iCloud account: automatic.** Each Apple device publishes its card, which carries its device key, to the account's private CloudKit zone; phones publish theirs too, so the computers list them. Every device of the account adds the keys it finds there. Nobody types anything. This replaces the shared iCloud credential.
2. **Same Tailscale account: automatic.** A device whose Tailscale node belongs to the same Tailscale login as this device's node is added. Tailscale has already proven both are the user's. A tagged node carries no login; it is added by itself when every person on the tailnet is the user (the tailnet's member list holds one login), because joining a tailnet only the user controls is the check. In a tailnet shared with other people, a tagged node is added with a code. A node shared into the tailnet from another one is never added by its account.
3. **Anything else: one code, once.** Add device on any of your devices shows a 6-digit code and a QR code, valid for 10 minutes and five wrong tries. On the new device the user picks that device from **Nearby** and types the code, or scans the QR code, or pastes the link it carries. The 6-digit code works only over a LAN or tailnet link (six digits alone cannot find a device across the internet, and are brute-forceable there); the QR code and the link carry the device key and its relays, and work over any road. Showing the code is the consent of one side, entering it the consent of the other. A join swaps cards both ways: the new device receives the list and the cards of the computers in it, and the device that showed the code keeps the new device's card, so each reaches the other at once. A device can only join as itself: the key it joins with is the key its link verified.

A computer reachable only over SSH, without Kong, is added with **Set up over SSH**: Kong installs itself there and joins with a code made for that run. The SSH login is the consent.

When a device in the list picks a not-yet-added device in **Nearby** and chooses Add, the Add device sheet opens naming that device ("Open Kong on {device}, choose Join with a Code, and enter this code."). Nothing is sent to the other device: a device not in the list is not let in, not even to show a prompt.

Phones join the computers. A phone has no server of its own; it presents the code or link to a computer over its link and dials the computers from then on. Nothing dials a phone.

### 2.4 Removing a device

- Remove is on the device's page and in `kong devices remove`. Within 5 s every one of your devices it can reach closes that device's link, ends its Remote Desktop streams, and refuses it.
- The removed device learns of its removal from the list it syncs, refuses every other device, and shows "Removed from your devices" with **Join with a Code…**. It keeps its copy of the list and keeps trying the devices in it, so it learns at once when one of them adds it back.
- A removed iCloud or Tailscale-account device is not added back automatically: its removed entry is newer than any account add (2.2), so the zone needs no removed records. It appears under **Nearby** with **Add back**, which needs no code because the account still shows it. A device accepts Add back (`devices.add`) only for a device its own iCloud or Tailscale view shows.
- A device that is reinstalled has a new device key and is a new device. The old entry shows Offline until it is removed.

### 2.5 Identity on every request

- Every request between devices arrives over the link (mesh-network.md: QUIC is the only device-to-device transport), and the link has already verified the caller's device key. Access is one question: is that key in this device's list. No bearer token travels between devices, there is nothing to refresh, and the "re-pair required" state is gone.
- A request forwarded through one of your devices runs on the target as the forwarding device. The forwarding device admitted the original caller under the same rule and against the same list, forwards one hop only, and never forwards a method that needs the person at that computer; the target checks the forwarding device's key.
- A browser reaching Kong through Tailscale Serve has no device key. It is admitted when its Tailscale login is the login of this device's node, or the one person on a tailnet whose only person is the user (the rule of 2.3), and refused otherwise.
- The local user on the same computer is admitted as today. Joining (`devices.join`) starts only from the device that joins; showing a code (`devices.code`) is for the person at that device and your devices.
- The peer hub dials only devices in the list. A refusal is not remembered: a device that was refused tries again on its normal schedule, so adding it anywhere takes effect without a restart.
- The command line on a computer reaches another of your devices through this computer's own server and link (`-S <device>`), so its requests carry this computer's device key.

### 2.6 Known limit

A removed device that can still reach one of your devices that has not heard about the removal (it was off) can act there until that device syncs, and could write a newer "added" entry there. Closing that gap needs an owner signing key that every add and remove carries, kept in iCloud Keychain and handed over at every code join. Today's shared iCloud credential has the same gap. The likelihood is a stolen device that stays online while another one of yours stays offline; this spec does not add the key unless the owner asks for it.

## 3. Interface

Words the interface uses: **your devices**, **Add device**, **Nearby**, **Remove**, **Connected**, **Connecting**, **Offline**, **Needs update**. Words it does not use outside Advanced: pair, paired, trust, credential, token, grant, node, ingress, mesh, P2P. No text in the app names a CLI command.

### 3.1 Devices page (Settings > Devices)

```
This Mac                                          [ Add Device… ]
● Connected · v0.2.69

Your devices              [ Import SSH Config ] [ Join with a Code… ] [ Connections ]
  game          ● Connected · LAN · 3 ms                       [ … ]
  studio-mac    ● Connected · Relay · 160 ms                   [ … ]
  tower-pc      ● Connected · Tailscale · 72 ms                [ … ]
  iPhone        iPhone · On your iCloud account                [ Remove ]

Nearby
  office-mac    On this network                       [ Add ]

Sharing this Mac                                               ›
Advanced                                                       ›
```

- One row per device, whatever introduced it. The status line is the device's link state from mesh-network.md, its road, and its delay. A device that cannot be used shows why in one plain sentence and, where there is one, one button: **Update** for Needs update, **Wake** when the device supports wake-up. A computer that refuses this one says "Not one of your devices yet" with **Add Device…**.
- A device that nothing dials, such as a phone, shows its kind and how it was added instead of a link state.
- **Nearby** lists Kong devices found on the LAN, on the tailnet, or in the iCloud zone that are not in the list, removed ones included. It is hidden when empty.
- **Sharing this Mac** holds the Remote Desktop host settings that exist today (privacy permissions, sharing status and Stop sharing, keep awake, automatic unlock, lock on disconnect). Only the Mac that shares shows it.

### 3.2 A device's page

Name, status with its sentence, how it was added (one line: "On your iCloud account", "On your Tailscale account", or "Added with a code on {date}"), labels for task placement (today's device attributes), **Open Remote Desktop**, **Connection** (the connection monitor for this pair: road, delay, loss), and **Remove from your devices**.

A device has one name. Naming a computer in its editor renames it in the list, and a rename made on any device, or with `kong devices rename`, relabels the computer on every device that keeps it. An SSH road keeps its own label.

### 3.3 Add device sheet

- Top line: "Devices on your iCloud or Tailscale account are added by themselves. Just open Kong on them."
- The 6-digit code, large, with its countdown and **New code**; the QR code; **Copy link**.
- One line on what to do on the other device: "Open Kong there, choose Join with a code, and enter this code."
- **Set up over SSH…** at the bottom, for a computer without Kong.
- When the new device joins, the sheet turns into "Added {device}" with **Done**.

### 3.4 Joining from the new device

- **Join with a Code…** sits on the Devices page of every device, and onboarding offers **Enter Code** and **Paste Link**. The Join sheet lists **Nearby** devices to pick, a code field, and **Paste Link**; a phone adds **Scan QR Code**. A removed device shows the same button in its banner.
- Opening a join link (`kong://join/…`) from anywhere opens the same sheet and joins at once.

### 3.5 Refusals

A device that is not in the list is refused with the typed error `not_in_devices`, naming this device. The app shows "{device} isn't one of your devices yet." with **Add device**, never a command and never a settings path. Remote Desktop to a device that is not in the list shows the same instead of a pairing stage.

### 3.6 Advanced

Everything below is kept and moved off the main page, in this order:

- **Kong Server**: status, Start, Stop, Restart. The main page keeps the version, update rows, and Start when the server is down.
- **iCloud**: status and Sync now.
- **Tailscale**: on or off, sign in and out, hostname, Serve, control server, and the small-MTU warning.
- **Relays**, **Private discovery**, **This device's address** (copy), **Network check**, then **Proxy**, and on a phone the background keep-alive.

### 3.7 Phone

The same structure: This iPhone, Your devices, Nearby, Add device (**Scan QR code**, **Enter code**), Advanced (background keep-alive and the rest). A phone on the user's iCloud account is added by itself; onboarding says "Open Kong on your Mac. If it uses the same iCloud account, you're done. Otherwise scan the code it shows."

### 3.8 Command line

```
kong devices [--all]                  your devices (--all adds removed ones)
kong devices add                      show a code and a link
kong devices add <device>             add back a device your account shows
kong devices join <code|link> [--via <device>]
kong devices remove <device>
kong devices rename <device> <name>
```

`join` runs on the device that joins: a link works alone, a code needs the nearby device that shows it (`--via` names it when more than one is nearby). `kong remote trust`, `kong remote untrust`, and the whole `kong hosts` group are deleted. `-S <device>` keeps naming a device and reaches it through this computer's server (2.5).

## 4. Code ownership

| Area | Owner |
| --- | --- |
| The list, merge, sync between devices, `devices.*` RPCs and events | new `internal/kongd/devices_*.go` |
| Storage and the upgrade migration | `internal/kongdb` |
| The one access rule | `internal/kongd/devices_access.go`, held by `devices_access_scan_test.go` |
| Codes, QR, links, SSH set-up join | `internal/kongd/devices_join.go`, replacing `pairing.go` and `pairing_remote_serve.go` |
| iCloud: device cards in the zone | `internal/kongd/mesh_registry.go`, `mesh_icloud.go`, `internal/applecloud` |
| Tailscale: same-login and tagged-node introduction | `internal/kongd/tailnet_mesh.go`, `tailnet_peers.go` |
| Devices page, device page, Add device sheet, join | `internal/ui/devices/` |
| Remote Desktop without its pairing stage | `internal/ui/remotedesktop/` |
| CLI | `internal/servercli/` |
| Text | `locales/en.json`, `locales/zh-Hans.json` |

## 5. Data model and upgrade

- One table, `devices`: `device_key` (primary), `name`, `kind`, `added_via` (`self`, `icloud`, `tailscale`, `code`, `ssh`, `upgrade`), `state` (`added`, `removed`), `changed_at`, `changed_by`. Host records keep roads, labels, and SSH settings, keyed by device key, and hold no token.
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
   - **Invariant**: No access decision reads a credential kind, a grant, a road, or a Tailscale identity, except the 6-digit code's LAN-or-tailnet rule and the Serve login check (both enforced by a test that scans `internal/kongd`).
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
| Locale keys of every removed text | Deleted in the same commits |

## 8. Hard invariants and acceptance

| Measure | 2026-12-19 | Required |
| --- | --- | --- |
| Ideas a user must understand to connect two devices | Seven ways in, four kinds of paired, three switches, a trust list | Your devices, Add device, one code |
| Pairings for five computers that are not all on one iCloud account to reach each other | Up to one per direction per pair | One code per device that is not added by its account |
| A Windows computer added to four Macs | A pairing on each Mac, then switches | One code |
| Remote Desktop to one of your devices | Sometimes a second PIN or code | Never |
| Refusal text naming a CLI command | Yes | Never |
| Added on one device to usable from all reachable ones | Never (per computer) | 5 s |
| Removed on one device to refused by all reachable ones | Per computer | 5 s, streams closed |

- **One rule**: for any two devices A and B, B reaches A if and only if B's key is in A's list, or B is A's local user.
- **Nothing waits on iCloud or Tailscale**: they introduce devices; no request depends on either being reachable.
- **Real devices**: on the user's Macs, the Windows PC, and the iPhone, every pair runs a command, starts a session, and opens Remote Desktop where the target supports it, in both directions, after the release and at most one code per device not added by its account.

## 9. Cutover

As in mesh-network.md section 8: the release is pushed to every device over the existing links while all still run the old version; each restarts into the new one and migrates once; a device that missed the push shows **Needs update** on the others and updates through its own updater, which does not depend on the mesh. The two models never run side by side.

## 10. Non-goals

- Access for other people. Kong is for the user's own devices (PRODUCT.md); a device of another person is not supported, and there is no guest mode.
- Roads, relays, link selection, and evidence: mesh-network.md.
- The rule that other devices reach only the folders of Kong's state directory that hold the user's work (remote-desktop-and-permissions.md section 5): it keeps keys out of file browsing and is not a permission.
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
- Nearby **Add** opens the Add device sheet naming that device; nothing is pushed to a device that is not in the list (2.3).
- Account adds and the upgrade use the oldest change time instead of removed records in the CloudKit zone (2.2, 2.4).
- A device has one name, shared by the list and the saved computer (3.2).

### 11.2 Needs the owner

Nothing open.

## Execution and Review Contract

- Implement the Intention Groups in order and verify each group's invariant before the next. One commit per group.
- A required change outside these groups, or to a shared contract not named here, becomes a new Intention Group. It is not folded into an existing one.
- Each group deletes what it replaces in the same commit, including fields, RPCs, locale keys, and retired tests.
