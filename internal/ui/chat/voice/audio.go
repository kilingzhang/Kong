package voice

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/audio"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func decoderDuration(dec audio.Decoder) time.Duration {
	if dec == nil {
		return 0
	}
	sr := dec.SampleRate()
	frames := dec.Len()
	if sr <= 0 || frames <= 0 {
		return 0
	}
	return time.Duration(float64(frames) * float64(time.Second) / float64(sr))
}

func (c *Controller) getCachedAudioMeta(key string) (AudioMeta, bool) {
	if c == nil {
		return AudioMeta{}, false
	}
	c.AudioCache.mu.Lock()
	defer c.AudioCache.mu.Unlock()
	if c.AudioCache.entries == nil {
		return AudioMeta{}, false
	}
	m, ok := c.AudioCache.entries[key]
	return m, ok
}

func (c *Controller) putCachedAudioMeta(key string, meta AudioMeta) {
	if c == nil || key == "" {
		return
	}
	c.AudioCache.mu.Lock()
	defer c.AudioCache.mu.Unlock()
	if c.AudioCache.entries == nil {
		c.AudioCache.entries = make(map[string]AudioMeta)
	}
	if len(c.AudioCache.entries) >= audioMetaCacheLimit {
		for k := range c.AudioCache.entries {
			if k != key {
				delete(c.AudioCache.entries, k)
				delete(c.AudioCache.checkedAt, k)
				break
			}
		}
	}
	c.AudioCache.entries[key] = meta
}

// audioMetaFreshFor is how long a readable file is taken as unchanged. Drawing
// asks on every frame, and a file in a shared folder can be slow to look at.
const audioMetaFreshFor = 2 * time.Second

func (c *Controller) freshAudioMeta(key string) (AudioMeta, bool) {
	if c == nil {
		return AudioMeta{}, false
	}
	c.AudioCache.mu.Lock()
	defer c.AudioCache.mu.Unlock()
	if at, ok := c.AudioCache.checkedAt[key]; !ok || time.Since(at) >= audioMetaFreshFor {
		return AudioMeta{}, false
	}
	m, ok := c.AudioCache.entries[key]
	return m, ok
}

func (c *Controller) noteAudioChecked(key string) {
	if c == nil {
		return
	}
	c.AudioCache.mu.Lock()
	defer c.AudioCache.mu.Unlock()
	if c.AudioCache.checkedAt == nil {
		c.AudioCache.checkedAt = make(map[string]time.Time)
	}
	c.AudioCache.checkedAt[key] = time.Now()
}

// ProbeAudioMeta inspects audio metadata for a local file path or data:audio/ URI.
func (c *Controller) ProbeAudioMeta(path string) AudioMeta {
	key := strings.TrimSpace(path)
	if key == "" {
		return AudioMeta{Err: "empty audio path"}
	}

	if len(key) >= 11 && strings.EqualFold(key[:11], "data:audio/") {
		if cached, ok := c.getCachedAudioMeta(key); ok {
			return cached
		}
		_, _, _, isAudio, raw, ok := kit.DecodeDataURI(key)
		if !ok || !isAudio {
			meta := AudioMeta{SizeBytes: -1, Err: "invalid audio data URI"}
			c.putCachedAudioMeta(key, meta)
			return meta
		}
		dec, format, err := audio.NewDecoder(bytes.NewReader(raw))
		if err != nil {
			meta := AudioMeta{SizeBytes: int64(len(raw)), Err: err.Error()}
			c.putCachedAudioMeta(key, meta)
			return meta
		}
		meta := AudioMeta{
			Duration:   decoderDuration(dec),
			SampleRate: dec.SampleRate(),
			Channels:   dec.Channels(),
			Format:     format,
			SizeBytes:  int64(len(raw)),
		}
		c.putCachedAudioMeta(key, meta)
		return meta
	}

	if fresh, ok := c.freshAudioMeta(key); ok {
		return fresh
	}
	st, err := os.Stat(key)
	if err != nil {
		if cached, ok := c.getCachedAudioMeta(key); ok && cached.SizeBytes == -1 && cached.Err == err.Error() {
			return cached
		}
		meta := AudioMeta{SizeBytes: -1, Err: err.Error()}
		c.putCachedAudioMeta(key, meta)
		return meta
	}

	size := st.Size()
	modTime := st.ModTime().UnixNano()
	if cached, ok := c.getCachedAudioMeta(key); ok && cached.SizeBytes == size && cached.ModTime == modTime {
		c.noteAudioChecked(key)
		return cached
	}

	f, err := os.Open(key)
	if err != nil {
		meta := AudioMeta{SizeBytes: size, ModTime: modTime, Err: err.Error()}
		c.putCachedAudioMeta(key, meta)
		return meta
	}
	defer f.Close()

	dec, format, err := audio.NewDecoder(f)
	if err != nil {
		meta := AudioMeta{SizeBytes: size, ModTime: modTime, Err: err.Error()}
		c.putCachedAudioMeta(key, meta)
		return meta
	}

	meta := AudioMeta{
		Duration:   decoderDuration(dec),
		SampleRate: dec.SampleRate(),
		Channels:   dec.Channels(),
		Format:     format,
		SizeBytes:  size,
		ModTime:    modTime,
	}
	c.putCachedAudioMeta(key, meta)
	c.noteAudioChecked(key)
	return meta
}

// StopAudioPlayback stops and closes any active inline audio player.
func (c *Controller) StopAudioPlayback() {
	if c == nil {
		return
	}
	pb := &c.Playback
	pb.mu.Lock()
	oldPlayer := pb.player
	oldOff := pb.offEnd
	hadState := oldPlayer != nil || pb.source != "" || pb.playing || pb.errMsg != ""
	pb.player = nil
	pb.offEnd = nil
	pb.source = ""
	pb.playing = false
	pb.ended = false
	pb.pos = 0
	pb.dur = 0
	pb.errMsg = ""
	pb.mu.Unlock()

	if oldOff != nil {
		oldOff()
	}
	if oldPlayer != nil {
		oldPlayer.Stop()
		oldPlayer.Close()
	}
	if hadState {
		c.invalidateWindows()
	}
}

// CacheRemoteAudioPath stores a resolved local path for a remote audio key.
func (c *Controller) CacheRemoteAudioPath(key, localPath string) {
	if c == nil || key == "" || localPath == "" {
		return
	}
	c.RemoteCache.mu.Lock()
	if c.RemoteCache.paths == nil {
		c.RemoteCache.paths = make(map[string]string)
	}
	c.RemoteCache.paths[key] = localPath
	c.RemoteCache.mu.Unlock()
}

func (c *Controller) isLocalAudioSource(sid, source string) bool {
	if c == nil || c.host == nil {
		return false
	}
	if !c.host.UsesGatewayFS(sid) || c.host.CanOpenInLocalHostShell(sid) {
		return true
	}
	return pathfmt.IsClientLocalAttachmentPath(c.host.StateDir(), source) && kit.FileExistsOnDisk(source)
}

// ResolvedAudioSource returns a cached local path when a remote audio clip has been fetched.
func (c *Controller) ResolvedAudioSource(serverID, pathOrURI string) string {
	source := strings.TrimSpace(pathOrURI)
	if c == nil || c.host == nil || source == "" {
		return source
	}
	if len(source) >= 11 && strings.EqualFold(source[:11], "data:audio/") {
		return source
	}
	sid := kit.NormalizeServerID(serverID)
	if c.isLocalAudioSource(sid, source) {
		return source
	}
	key := kit.QualifyServerEntityID(sid, source)
	c.RemoteCache.mu.Lock()
	cached := c.RemoteCache.paths[key]
	c.RemoteCache.mu.Unlock()
	if cached != "" && kit.FileExistsOnDisk(cached) {
		return cached
	}
	return source
}

// RemoteAudioLoading reports whether a remote audio clip is currently downloading.
func (c *Controller) RemoteAudioLoading(serverID, pathOrURI string) bool {
	source := strings.TrimSpace(pathOrURI)
	if c == nil || c.host == nil || source == "" {
		return false
	}
	sid := kit.NormalizeServerID(serverID)
	if c.isLocalAudioSource(sid, source) {
		return false
	}
	key := kit.QualifyServerEntityID(sid, source)
	c.RemoteCache.mu.Lock()
	loading := c.RemoteCache.loading[key]
	c.RemoteCache.mu.Unlock()
	return loading
}

// ToggleAudioPlaybackForServer downloads remote audio if needed and toggles playback.
func (c *Controller) ToggleAudioPlaybackForServer(serverID, pathOrURI string) {
	if c == nil || c.host == nil {
		return
	}
	source := strings.TrimSpace(pathOrURI)
	if source == "" {
		return
	}
	if len(source) >= 11 && strings.EqualFold(source[:11], "data:audio/") {
		c.ToggleAudioPlayback(source)
		return
	}
	sid := kit.NormalizeServerID(serverID)
	if c.isLocalAudioSource(sid, source) {
		c.ToggleAudioPlayback(source)
		return
	}
	key := kit.QualifyServerEntityID(sid, source)
	c.RemoteCache.mu.Lock()
	cached := c.RemoteCache.paths[key]
	loading := c.RemoteCache.loading[key]
	c.RemoteCache.mu.Unlock()
	if cached != "" && kit.FileExistsOnDisk(cached) {
		c.ToggleAudioPlayback(cached)
		return
	}
	if loading {
		return
	}
	if !c.host.HasControlBackendFor(sid) {
		if kit.FileExistsOnDisk(source) {
			c.ToggleAudioPlayback(source)
		}
		return
	}
	c.RemoteCache.mu.Lock()
	if c.RemoteCache.loading == nil {
		c.RemoteCache.loading = make(map[string]bool)
	}
	c.RemoteCache.loading[key] = true
	c.RemoteCache.mu.Unlock()
	c.invalidateWindows()

	fetchAndPlay := func() {
		ctx := context.Background()
		var st kongrpc.FSStatOutput
		err := c.host.CallServerNode(ctx, sid, "fs.stat", kongrpc.FSStatInput{Path: source}, &st)
		var localPath string
		if err == nil {
			if !st.Exists || st.IsDir {
				if kit.FileExistsOnDisk(source) {
					localPath = source
				} else {
					err = fmt.Errorf("audio file not found")
				}
			} else if st.Size > kit.FilePreviewMaxRemoteAudioSize {
				err = fmt.Errorf("audio exceeds %d MiB limit", kit.FilePreviewMaxRemoteAudioSize>>20)
			} else {
				var modTime time.Time
				if st.ModTime != "" {
					if parsed, pErr := time.Parse(time.RFC3339, st.ModTime); pErr == nil {
						modTime = parsed
					}
				}
				localPath, err = c.host.FetchNodeMediaToCache(ctx, pathfmt.MediaFile{
					ServerID: sid, Path: source, Size: st.Size, ModTime: modTime, MaxBytes: kit.FilePreviewMaxRemoteAudioSize, FallbackExt: ".wav",
				})
			}
		} else if kit.FileExistsOnDisk(source) {
			localPath = source
			err = nil
		}
		c.runOnMain(func() {
			c.RemoteCache.mu.Lock()
			delete(c.RemoteCache.loading, key)
			if err == nil && localPath != "" && localPath != source {
				if c.RemoteCache.paths == nil {
					c.RemoteCache.paths = make(map[string]string)
				}
				c.RemoteCache.paths[key] = localPath
			}
			c.RemoteCache.mu.Unlock()
			if err != nil {
				// Record the failure against this clip only; the currently
				// playing clip keeps its source, progress, and controls.
				c.setPlaybackError(source, err.Error())
				return
			}
			c.ToggleAudioPlayback(localPath)
		})
	}
	if !c.runtimeReady() {
		fetchAndPlay()
		return
	}
	go fetchAndPlay()
}
