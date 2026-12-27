# Files, Pictures & Git State of Every Computer

- **Status**: Active
- **Domain**: How the file tree, the file view, pictures in a chat and the Git views read what another computer has, what the app keeps of it, and what shows while a computer is away
- **Related Specs**: [mesh-network.md](mesh-network.md) (requests, lanes, limits), [remote-attached-workspaces.md](remote-attached-workspaces.md) (folders mounted for an agent), [DESIGN.md](../../DESIGN.md) (waits and problems over content)

## 1. Code Ownership

- **File routes and RPCs of the computer that has the files**: [fs_binary.go](../../internal/kongd/fs_binary.go) (versions and parts), [fs_methods.go](../../internal/kongd/fs_methods.go), [fs_ahead.go](../../internal/kongd/fs_ahead.go) (closed folders), [fs_image_small.go](../../internal/kongd/fs_image_small.go) and [fs_image_preview.go](../../internal/kongd/fs_image_preview.go) (small pictures)
- **Git looks**: [git_run.go](../../internal/kongd/git_run.go), [git_summary.go](../../internal/kongd/git_summary.go), [git_lines.go](../../internal/kongd/git_lines.go), [shared_looks.go](../../internal/kongd/shared_looks.go)
- **Client calls**: [client_fs.go](../../internal/kongrpc/client_fs.go); resuming, copies and gathered path questions in [file_reads.go](../../internal/client/gateway/file_reads.go) and [path_asks.go](../../internal/client/gateway/path_asks.go)
- **What a device keeps of other computers' files**: `internal/client/filestore` (parts on the disk, limits), [kept_files.go](../../internal/client/gateway/kept_files.go) (where, how much, who reads through it), [serve_file.go](../../internal/nodebridge/serve_file.go) (players and web views)
- **File tree and file view**: `internal/ui/explorer` ([folders.go](../../internal/ui/explorer/folders.go), [seen.go](../../internal/ui/explorer/seen.go), [preview_load.go](../../internal/ui/explorer/preview_load.go), [preview_remote.go](../../internal/ui/explorer/preview_remote.go), [preview_edit.go](../../internal/ui/explorer/preview_edit.go))
- **Lighter videos**: `internal/lightvideo` (sizes, playlists, pieces), `VideoMaker` of [remotehost](../../internal/remotehost/videomaker.go) and [winhost](../../internal/remotehost/winhost/videomaker.go) (the system's decoder and encoder), [fs_video.go](../../internal/kongd/fs_video.go), [media.go](../../internal/nodebridge/media.go) (local addresses for players, speed of the line), [preview_video_stream.go](../../internal/ui/explorer/preview_video_stream.go) (which version plays)
- **Pictures and paths in a chat**: `internal/ui/chat/toolcards`, `internal/pathfmt`
- **Saving a file to the device in hand**: [savefile](../../internal/client/savefile/savefile.go) (makes the copy), [save_file_host.go](../../save_file_host.go) (which ways there are, where the copy goes, what is said about it), [photosave](../../internal/photosave/photosave.go) (the photo library of an iPhone)

## 2. Invariants

A request to another computer costs one trip there and back, 80 to 300 ms between countries, however little it asks. So every rule below removes trips or bytes, and nothing waits for the network that is known already.

1. **What is known shows at once.** The app keeps what it last saw of files (96 MB on a computer, 32 MB on a phone) and folders (20,000 entries), the least recently used go first. A file or folder that is opened again shows from there, and its computer is only asked whether it changed. What shows stays until the newer answer is there, at the same place in the text.
2. **What a file needs is asked for at once.** The name tells what sort of file it is, so `fs.stat` and the content leave together. If a look into the file shows it to be something else, only then does a second trip follow.
3. **A file has a version.** `/api/fs/download` and `/api/fs/image` name it in `ETag` (size and time of change). A caller that names the version it has gets `304` and no content; a caller that reads the next part names the version of the part before and gets `412` if the file changed meanwhile, so two versions never mix. A write returns the new version (`tag`), and the view that saved does not load its own text again.
4. **The beginning comes first.** A text over 64 KB is asked for in two requests: its first 64 KB, a small reply that travels ahead of file content (mesh-network.md 3.7), and the rest. The beginning shows after 50 ms if the rest is not there yet. A view reads at most 2 MB of a text, 8 MB when it goes to a line.
5. **A file goes on where the road broke.** The client asks for the part behind what it has, with its version. What arrived before it broke is kept (rule 12).
6. **Pictures of another computer come small.** The view asks for a version of at most 1,440 points on its long side, made by the computer that has the picture and kept there (160 of them). The original loads once somebody looks closer than that, and in the full screen viewer. A file up to 160 KB, SVG, ICO and an animated GIF come as they are. An original over 16 MB that cannot be made smaller is refused (`413`) before it is sent in vain. A small version stands upright however the camera was held.
7. **Closed folders on screen are known before they are opened** (`fs.list_ahead`, in the background lane): up to 100 at a time, each up to 300 entries. Looking ahead never reads a folder that macOS asks the person about (Desktop, Documents, Downloads, Library, media folders, removable volumes), and never follows a link.
8. **Questions about paths travel together.** The paths a frame draws are gathered for 4 ms and asked about in one `fs.stat` (`paths`, up to 1,000). A Kong from before this answers for the first path only and is then asked for each. A path that cannot exist on that computer, such as a Windows path on a Mac, comes back as missing without a `path`, and is not asked for again; a file that is only missing is.
9. **Passing by loads nothing.** Holding an arrow key opens the file it comes to rest on.
10. **A computer that is away changes nothing on screen.** The file or folder stays, a notice over it says that it could not be refreshed, and it loads by itself once the computer is back. Only the computer itself can say that a file is gone: a lost link never reads as a deleted file. If a second computer is named for a file (the one that runs the chat), it is asked when the first one says it has none.
11. **A video plays while it loads, also over a thin line.** The file as it is plays when the line carries it. Otherwise the computer that has the video makes a lighter version while it plays, and the player goes on with that at the same place. See section 6.
12. **What arrived once is not asked for again.** Every part of another computer's file that reaches this device stays on its disk, also when the file was closed, the road broke or the app ended before the rest came. See section 7.

## 3. Editing

- Text that is typed while a save is on its way stays unsaved, and the save goes on when the reader leaves the file; a failure then shows as a toast.
- A file that changed on disk under unsaved text keeps the text and offers to reload. A file without unsaved text shows the new version at the place the reader was.
- Rendered views (Markdown, tables, notebooks) show the unsaved text, and the saved one again after the edit is dropped.
- A folder that shows the file refreshes after a save, on the computer the file is of.

## 4. Git State

- One overview (`fs.git_summary`) runs its Git commands side by side and shares one look between all who ask at the same time. An answer is never older than the question: whoever asks while a look runs gets the next one.
- Counting changed lines is the slowest part, since Git reads and hashes every changed asset. Counts are remembered by file, size and time of change, so a look counts only what changed since the last one. A file that Git LFS keeps counts as binary and is not read.
- What changes a repository (stage, commit, push, pull, discard, switch) takes turns on the computer that has it, whoever asks, instead of failing on Git's own lock halfway through. The next one waits for as long as the person who asked does. Looks do not wait.
- An answer that ran out of time is an error, never "no repository" and never a state without changes. The app does not remember a failed question.

## 5. Measured (2026-12-24)

Middle values in ms, two servers in one process with a simulated line between them. "Shows" is the time until the reader sees the file for the first time; a file seen before shows without any request.

| | same LAN | 90 ms away | the same, losing 1% | relay, 210 ms, 4 Mbit/s | 1.5 Mbit/s |
| :--- | ---: | ---: | ---: | ---: | ---: |
| Text of 4 MB shows, before | 160 | 588 | 874 | 3,252 | 8,214 |
| Text of 4 MB shows, now | 9 | 94 | 108 | 255 | 250 |
| Picture of 5.7 MB shows, before | 577 | 1,857 | 2,406 | 12,529 | 34,029 |
| Picture of 5.7 MB shows, now | 16 | 120 | 141 | 463 | 918 |
| 20 paths of a chat, before | 17 | 447 | 598 | 1,058 | |
| 20 paths of a chat, now | 4 | 98 | 103 | 221 | |

The Git overview of a game project with 1,853 changed files on a Windows PC took 1.7 to 2.9 s before, and takes 0.5 to 0.7 s the first time and 0.22 to 0.35 s after that.

## 6. Videos While They Load

- **A video plays with 3 s of it loaded**, and again after each stop. The system player on its own waits until it could play to the end without a stop, which over a line slower than the video is once nearly all of it loaded. The app starts it instead (MyGo, `ui/video` and the `videoplayer` plugin). The size of the file does not matter.
- The seek bar marks the parts of the file that are on this device.

### Lighter versions

- **Which version plays** (`Auto`, `Light` or `Original` in the player). `Auto` starts with the file and changes to the lighter version once playing the rest would keep the viewer waiting for more than 2 s in all, by the measured speed of the line and what is loaded. A speed measured within the last 10 minutes decides before the first picture. `Auto` never changes back while the video plays, because the viewer sees every change. If the lighter version fails, the file plays.
- **The speed of a line** counts only the time a player waits for data, since a player that has enough stops reading.
- **Pieces, not copies.** `/api/fs/video` offers playlists (HLS) and pieces of 4 s. Each piece is made from its part of the file alone when a player asks for it, so a jump to any place costs one piece. Three pieces are made ahead, two at a time, and 64 MB are kept in memory. The computer that makes them writes nothing to disk, and the file is never changed. The device that plays them keeps them (section 7).
- **Sizes**: 720p at about 1.07 Mbit/s and 360p at about 0.42 Mbit/s, sound included. A size is offered only where the file needs 1.3 times as much. Nothing is made larger, and an upright video stays upright.
- **Seams**: the sound sits on one grid of 1,024 samples through all pieces, and each piece starts its encoder a little early and drops that part. The packet counters of the stream end where the next piece starts.
- **Which computers make them**: macOS and Windows, for what their own decoders read. Another computer, or one with an older Kong, answers that it makes none, and the file plays as it is.

## 7. What a Device Keeps

- **What**: whole files and parts of text, pictures, sound, video, PDF, databases, model files and the files of an HTML page, the small versions of pictures, and the pieces of lighter videos. Not files of the computer the app runs on.
- **By part**: a request takes what is here from the disk and asks only for what is missing. A jump to the end of a film leaves a gap that is filled when somebody watches it.
- **Always the current version**: the request for the missing part names the version of what is here. When nothing is missing, one short question asks whether the file still is that version. A file that changed is fetched anew, and the old content goes. A player asks once in 15 s, since it opens a file with many requests.
- **A computer that is away** cannot say whether its file changed, so the file view does not open files from the disk alone. Pictures of a chat do show.
- **How much**: 2 GB on every device, phone or computer, until the user picks another amount (1 to 50 GB) under Settings, General, "Files from other computers". The choice counts for that device alone and takes effect at once. The same place shows how much is in use and clears it. There may be 2,500 files for each GB, at most 20,000. What was used longest ago goes first, and one file takes at most half. The folder is the app's cache folder, which the system may empty when it needs room.
- **Never wrong rather than fast**: the note of what is here is written after the content is safely on the disk, up to a second late. Content that was deleted or cut short is dropped as a whole.
- **An older Kong** on the other computer names no version of its files. Its files play and open, and only whole copies are kept.

## 8. Saving to the Device in Hand

- **Where from**: a long press or a right click on a picture (in the file view and in the full screen viewer, whether a file, a chat, a task or feedback opened it) and on a file of the tree, the search, the overview and the changes. The viewer's bar and the file view's bar have it too, and so does a file that the view cannot show. Files only, no folders.
- **Where to**: a computer copies into its Downloads folder. A phone offers the Files app and its share sheet, and an iPhone its photo library for pictures and videos.
- **The original**: what is saved is the file as it is on its computer, never the small version on screen. It goes through what the device keeps (section 7), so what arrived already is not asked for again, and a road that breaks is gone on from where it broke.
- **Nothing is replaced or left half done**: a copy is made under another name and gets its own once it is whole. A name that is taken gets a number. What a copy that failed or was canceled left behind is removed.
- **No limit on time**: a copy that takes over a second says how far it is, and can be canceled.
- **A file of the computer in hand** is not offered in lists; it shows in its folder. The viewer does offer it, since a picture on screen may have no folder that a person knows.
- **The photo library** is only added to. The system asks once, and a refusal is said with the way to the settings.
