package kongproto

import "time"

// A whole file travels over /api/fs/download, /api/fs/image and
// /api/fs/upload. How long that takes depends on its size and the road, so no
// limit counts it: a download fails only when it goes silent
// (ReplyStallAfter), and an upload gets time for its size.

// FileReplyBudget is how long a request for a file may wait until its reply
// starts. The other computer may have to make a smaller copy of a large
// picture first.
const FileReplyBudget = 30 * time.Second

// slowestUpload is the slowest road, in bytes a second, that an upload is
// given time for.
const slowestUpload = 16 << 10

// FileSendBudget is how long an upload of size bytes may take until the other
// computer confirms it. The link takes megabytes from the sender at once and
// does not say how many of them have arrived, so the sender cannot tell a slow
// upload from a silent one. A road that died ends the upload without this.
func FileSendBudget(size int64) time.Duration {
	return FileReplyBudget + time.Duration(max(size, 0)/slowestUpload)*time.Second
}

// HeaderUploadOffset is a reply header of an upload that is not finished: how
// much of the file is there.
const HeaderUploadOffset = "X-Kong-Upload-Offset"

// HeaderFileSize is a reply header of a file request: the size of the whole
// file, also when the reply carries only a part of it. An older Kong leaves it
// out and sends the whole file, whatever part was asked for.
const HeaderFileSize = "Kong-File-Size"

// FileBeginning is how much of a long file to ask for in a request of its own,
// for a view that shows the beginning first: no more would travel ahead of
// whole files.
const FileBeginning = fileDataAtLane

// FileLane is the lane whose send priority a direct file reply of size bytes
// travels at: a small file, or the beginning of a large one, is something a
// person waits for, and a large one goes last.
func FileLane(size int64) Lane {
	if size > fileDataAtLane {
		return LaneBulk
	}
	return LaneNormal
}

// FSVideoPath serves a video of path in pieces lighter than the file: part
// names a playlist or a piece as the playlists do (internal/lightvideo), and
// without it the reply is a VideoLook. line, in bits per second, is what the
// caller found its line to carry.
const FSVideoPath = "/api/fs/video"

// VideoMasterPart is the part that a player opens.
const VideoMasterPart = "index.m3u8"

// VideoPieceExt ends the name of a part that is a piece of the video. The
// reply names the version of the video it is made from (ETag).
const VideoPieceExt = ".ts"

// VideoLook says what a video holds and which lighter sizes there are of it,
// the best first.
type VideoLook struct {
	DurationMs int64       `json:"duration_ms"`
	Width      int         `json:"width"`
	Height     int         `json:"height"`
	Light      []VideoSize `json:"light"`
}

// VideoSize is a lighter size of a video and the bits per second it takes.
type VideoSize struct {
	Name   string `json:"name"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bps    int    `json:"bps"`
}
