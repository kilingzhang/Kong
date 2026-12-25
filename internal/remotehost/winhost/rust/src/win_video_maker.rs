//! Makes light pieces of a video file: Media Foundation's source reader decodes
//! the piece, turns and shrinks its pictures, and its sink writer encodes them,
//! on the graphics card where that can.

use crate::mygo::{Context, Error, VideoLook, VideoMade, VideoMaker, VideoPiece};
use crate::win_encoder::ensure_mf;
use crate::win_wic::ensure_com;
use std::path::PathBuf;
use std::sync::atomic::{AtomicU64, Ordering};

use windows::core::{Error as WinError, GUID, HSTRING};
use windows::Win32::Media::MediaFoundation::*;
use windows::Win32::System::Com::StructuredStorage::PROPVARIANT;

const VIDEO: u32 = MF_SOURCE_READER_FIRST_VIDEO_STREAM.0 as u32;
const AUDIO: u32 = MF_SOURCE_READER_FIRST_AUDIO_STREAM.0 as u32;
const ALL: u32 = MF_SOURCE_READER_ALL_STREAMS.0 as u32;
const FILE: u32 = MF_SOURCE_READER_MEDIASOURCE.0 as u32;

/// Media Foundation counts time in units of 100 ns.
const TICKS: i64 = 10_000_000;
const SAMPLE_RATE: i64 = 48_000;
/// Two channels of 16 bits.
const SAMPLE_BYTES: usize = 4;

pub struct FileVideoMaker;

impl VideoMaker for FileVideoMaker {
    fn look(&self, _ctx: &Context, path: String) -> Result<VideoLook, Error> {
        prepare()?;
        unsafe { look(&path) }.map_err(failed("read the video"))
    }

    fn make(&self, ctx: &Context, path: String, piece: VideoPiece) -> Result<VideoMade, Error> {
        prepare()?;
        let out = TempFile::new();
        let first = unsafe { make(ctx, &path, &piece, &out) }.map_err(failed("make a piece of the video"))?;
        let mp4 = std::fs::read(&out.0).map_err(|e| Error::other(format!("read the piece: {e}")))?;
        Ok(VideoMade {
            mp4,
            first_us: first.map_or(piece.from_us, |ticks| ticks / 10),
            audio_delay: AAC_DELAY,
        })
    }
}

/// What the system's AAC encoder puts before the sound: measured, nothing.
const AAC_DELAY: i64 = 0;

fn prepare() -> Result<(), Error> {
    ensure_com();
    ensure_mf()
}

fn failed(what: &'static str) -> impl Fn(WinError) -> Error {
    move |e| Error::other(format!("{what}: {e}"))
}

struct TempFile(PathBuf);

impl TempFile {
    fn new() -> Self {
        static NEXT: AtomicU64 = AtomicU64::new(0);
        let n = NEXT.fetch_add(1, Ordering::Relaxed);
        Self(std::env::temp_dir().join(format!("kong-video-{}-{n}.mp4", std::process::id())))
    }
}

impl Drop for TempFile {
    fn drop(&mut self) {
        let _ = std::fs::remove_file(&self.0);
    }
}

unsafe fn attributes() -> windows::core::Result<IMFAttributes> {
    let mut attrs = None;
    MFCreateAttributes(&mut attrs, 4)?;
    attrs.ok_or_else(|| WinError::from(MF_E_NOT_INITIALIZED))
}

/// Opens a file and selects one of its streams.
unsafe fn open(path: &str, stream: u32) -> windows::core::Result<IMFSourceReader> {
    let attrs = attributes()?;
    attrs.SetUINT32(&MF_SOURCE_READER_ENABLE_ADVANCED_VIDEO_PROCESSING, 1)?;
    attrs.SetUINT32(&MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS, 1)?;
    let reader = MFCreateSourceReaderFromURL(&HSTRING::from(path), &attrs)?;
    reader.SetStreamSelection(ALL, false)?;
    reader.SetStreamSelection(stream, true)?;
    Ok(reader)
}

fn pair(v: u64) -> (u32, u32) {
    ((v >> 32) as u32, v as u32)
}

fn packed(a: i64, b: i64) -> u64 {
    ((a as u64) << 32) | (b as u64 & 0xffff_ffff)
}

unsafe fn rate(media: &IMFMediaType) -> f64 {
    match media.GetUINT64(&MF_MT_FRAME_RATE).map(pair) {
        Ok((n, d)) if d > 0 => n as f64 / d as f64,
        _ => 0.0,
    }
}

unsafe fn look(path: &str) -> windows::core::Result<VideoLook> {
    let reader = open(path, VIDEO)?;
    let media = reader.GetNativeMediaType(VIDEO, 0)?;
    // Fails where the system has no decoder for the video.
    reader.SetCurrentMediaType(VIDEO, None, &picture_type(None)?)?;

    let (mut width, mut height) = pair(media.GetUINT64(&MF_MT_FRAME_SIZE)?);
    if let Ok((across, down)) = media.GetUINT64(&MF_MT_PIXEL_ASPECT_RATIO).map(pair) {
        if across > 0 && down > 0 {
            width = (width as u64 * across as u64 / down as u64) as u32;
        }
    }
    if matches!(media.GetUINT32(&MF_MT_VIDEO_ROTATION), Ok(90 | 270)) {
        std::mem::swap(&mut width, &mut height);
    }
    let duration = reader.GetPresentationAttribute(FILE, &MF_PD_DURATION)?;
    Ok(VideoLook {
        duration_us: u64::try_from(&duration)? as i64 / 10,
        width: width as i64,
        height: height as i64,
        fps: rate(&media),
        audio: reader.GetNativeMediaType(AUDIO, 0).is_ok(),
    })
}

/// The pictures between decoder and encoder, of a size or of the file's own.
unsafe fn picture_type(size: Option<(i64, i64)>) -> windows::core::Result<IMFMediaType> {
    let media = MFCreateMediaType()?;
    media.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)?;
    media.SetGUID(&MF_MT_SUBTYPE, &MFVideoFormat_NV12)?;
    if let Some((width, height)) = size {
        media.SetUINT64(&MF_MT_FRAME_SIZE, packed(width, height))?;
        media.SetUINT64(&MF_MT_PIXEL_ASPECT_RATIO, packed(1, 1))?;
        media.SetUINT32(&MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive.0 as u32)?;
        media.SetUINT32(&MF_MT_VIDEO_NOMINAL_RANGE, MFNominalRange_16_235.0 as u32)?;
        media.SetUINT32(&MF_MT_YUV_MATRIX, MFVideoTransferMatrix_BT709.0 as u32)?;
        media.SetUINT32(&MF_MT_VIDEO_ROTATION, MFVideoRotationFormat_0.0 as u32)?;
    }
    Ok(media)
}

unsafe fn sound_type() -> windows::core::Result<IMFMediaType> {
    let media = MFCreateMediaType()?;
    media.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Audio)?;
    media.SetGUID(&MF_MT_SUBTYPE, &MFAudioFormat_PCM)?;
    media.SetUINT32(&MF_MT_AUDIO_SAMPLES_PER_SECOND, SAMPLE_RATE as u32)?;
    media.SetUINT32(&MF_MT_AUDIO_NUM_CHANNELS, 2)?;
    media.SetUINT32(&MF_MT_AUDIO_BITS_PER_SAMPLE, 16)?;
    media.SetUINT32(&MF_MT_AUDIO_BLOCK_ALIGNMENT, SAMPLE_BYTES as u32)?;
    media.SetUINT32(&MF_MT_AUDIO_AVG_BYTES_PER_SECOND, (SAMPLE_RATE as usize * SAMPLE_BYTES) as u32)?;
    Ok(media)
}

/// Writes a piece to out and returns when its first picture shows in the video.
unsafe fn make(ctx: &Context, path: &str, piece: &VideoPiece, out: &TempFile) -> windows::core::Result<Option<i64>> {
    let pictures = open(path, VIDEO)?;
    let own_rate = rate(&pictures.GetNativeMediaType(VIDEO, 0)?);
    let picture = picture_type(Some((piece.width, piece.height)))?;
    pictures.SetCurrentMediaType(VIDEO, None, &picture)?;

    let attrs = attributes()?;
    attrs.SetUINT32(&MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS, 1)?;
    // Without this the writer holds back whoever writes faster than playback.
    attrs.SetUINT32(&MF_SINK_WRITER_DISABLE_THROTTLING, 1)?;
    let writer = MFCreateSinkWriterFromURL(&HSTRING::from(out.0.as_os_str()), None, &attrs)?;

    let video = MFCreateMediaType()?;
    video.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)?;
    video.SetGUID(&MF_MT_SUBTYPE, &MFVideoFormat_H264)?;
    video.SetUINT32(&MF_MT_MPEG2_PROFILE, eAVEncH264VProfile_High.0 as u32)?;
    video.SetUINT32(&MF_MT_AVG_BITRATE, piece.video_bps as u32)?;
    video.SetUINT32(&MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive.0 as u32)?;
    video.SetUINT64(&MF_MT_FRAME_SIZE, packed(piece.width, piece.height))?;
    video.SetUINT64(&MF_MT_FRAME_RATE, packed(piece.fps, 1))?;
    video.SetUINT64(&MF_MT_PIXEL_ASPECT_RATIO, packed(1, 1))?;
    let video_out = writer.AddStream(&video)?;
    picture.SetUINT64(&MF_MT_FRAME_RATE, packed(piece.fps, 1))?;
    let how = attributes()?;
    how.SetUINT32(&CODECAPI_AVEncCommonRateControlMode, eAVEncCommonRateControlMode_CBR.0 as u32)?;
    how.SetUINT32(&CODECAPI_AVEncCommonMeanBitRate, piece.video_bps as u32)?;
    // No picture may borrow more than half a second's worth of the line: a
    // piece that starts with a rich one would come too late.
    how.SetUINT32(&CODECAPI_AVEncCommonBufferSize, piece.video_bps as u32 / 2 / 8)?; // in bytes
    how.SetUINT32(&CODECAPI_AVEncMPVDefaultBPictureCount, 0)?;
    // One picture of the piece stands for itself, the first.
    how.SetUINT32(&CODECAPI_AVEncMPVGOPSize, 3000)?;
    writer.SetInputMediaType(video_out, &picture, &how)?;

    let mut sound = None;
    if piece.audio_to > piece.audio_from {
        let reader = open(path, AUDIO)?;
        let pcm = sound_type()?;
        reader.SetCurrentMediaType(AUDIO, None, &pcm)?;
        let aac = MFCreateMediaType()?;
        aac.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Audio)?;
        aac.SetGUID(&MF_MT_SUBTYPE, &MFAudioFormat_AAC)?;
        aac.SetUINT32(&MF_MT_AUDIO_SAMPLES_PER_SECOND, SAMPLE_RATE as u32)?;
        aac.SetUINT32(&MF_MT_AUDIO_NUM_CHANNELS, 2)?;
        aac.SetUINT32(&MF_MT_AUDIO_BITS_PER_SAMPLE, 16)?;
        aac.SetUINT32(&MF_MT_AUDIO_AVG_BYTES_PER_SECOND, piece.audio_bps as u32 / 8)?;
        let stream = writer.AddStream(&aac)?;
        writer.SetInputMediaType(stream, &pcm, None)?;
        sound = Some((reader, stream));
    }

    writer.BeginWriting()?;
    let first = write_pictures(ctx, &pictures, &writer, video_out, piece, own_rate)?;
    if let Some((reader, stream)) = sound {
        write_sound(ctx, &reader, &writer, stream, piece)?;
    }
    writer.Finalize()?;
    Ok(first)
}

/// Reads on from about `from`, in ticks, until take has enough.
unsafe fn read(
    ctx: &Context,
    reader: &IMFSourceReader,
    stream: u32,
    from: i64,
    mut take: impl FnMut(i64, IMFSample) -> windows::core::Result<bool>,
) -> windows::core::Result<()> {
    if from > 0 {
        reader.SetCurrentPosition(&GUID::zeroed(), &PROPVARIANT::from(from))?;
    }
    loop {
        let (mut flags, mut at, mut sample) = (0u32, 0i64, None);
        reader.ReadSample(stream, 0, None, Some(&mut flags), Some(&mut at), Some(&mut sample))?;
        if let Some(sample) = sample {
            if !take(at, sample)? {
                return Ok(());
            }
        }
        if flags & (MF_SOURCE_READERF_ENDOFSTREAM.0 as u32 | MF_SOURCE_READERF_ERROR.0 as u32) != 0 {
            return Ok(());
        }
        if ctx.is_canceled() {
            return Err(MF_E_OPERATION_CANCELLED.into());
        }
    }
}

unsafe fn write_pictures(
    ctx: &Context,
    reader: &IMFSourceReader,
    writer: &IMFSinkWriter,
    stream: u32,
    piece: &VideoPiece,
    own_rate: f64,
) -> windows::core::Result<Option<i64>> {
    let (from, to) = (piece.from_us * 10, piece.to_us * 10);
    let every = TICKS / piece.fps.max(1);
    let too_many = own_rate > piece.fps as f64 + 0.5;
    let (mut first, mut last_slot) = (None, -1);
    read(ctx, reader, VIDEO, from, |at, sample| {
        if at < from {
            return Ok(true); // since the picture that stands for itself
        }
        if at >= to {
            return Ok(false);
        }
        // A little more, since times are cut to whole ticks.
        let slot = (at + 100) / every;
        if too_many && slot == last_slot {
            return Ok(true);
        }
        last_slot = slot;
        sample.SetSampleTime(at - *first.get_or_insert(at))?;
        sample.SetSampleDuration(every)?;
        writer.WriteSample(stream, &sample)?;
        Ok(true)
    })?;
    Ok(first)
}

unsafe fn write_sound(
    ctx: &Context,
    reader: &IMFSourceReader,
    writer: &IMFSinkWriter,
    stream: u32,
    piece: &VideoPiece,
) -> windows::core::Result<()> {
    let count = |ticks: i64| (ticks as i128 * SAMPLE_RATE as i128 + TICKS as i128 / 2).div_euclid(TICKS as i128) as i64;
    let ticks = |samples: i64| samples * TICKS / SAMPLE_RATE;
    // The next sample to write, which the file's next ones join without a gap.
    let mut next = piece.audio_from;
    let mut started = None;
    read(ctx, reader, AUDIO, (ticks(piece.audio_from) - TICKS / 5).max(0), |at, sample| {
        let buffer = sample.ConvertToContiguousBuffer()?;
        let mut data = std::ptr::null_mut();
        let mut size = 0u32;
        buffer.Lock(&mut data, None, Some(&mut size))?;
        let all = std::slice::from_raw_parts(data, size as usize);
        // Counted on from the first buffer: the times of the others are rounded.
        let begins = *started.get_or_insert_with(|| count(at));
        let ends = begins + (size as usize / SAMPLE_BYTES) as i64;
        started = Some(ends);
        let mut out = Vec::new();
        if ends > next {
            if begins > next {
                out.resize((begins - next) as usize * SAMPLE_BYTES, 0);
            }
            let skip = (next - begins).max(0) as usize * SAMPLE_BYTES;
            let keep = (ends.min(piece.audio_to) - begins).max(0) as usize * SAMPLE_BYTES;
            if keep > skip {
                out.extend_from_slice(&all[skip..keep]);
            }
        }
        buffer.Unlock()?;
        if !out.is_empty() {
            let samples = (out.len() / SAMPLE_BYTES) as i64;
            let buffer = MFCreateMemoryBuffer(out.len() as u32)?;
            let mut into = std::ptr::null_mut();
            buffer.Lock(&mut into, None, None)?;
            std::ptr::copy_nonoverlapping(out.as_ptr(), into, out.len());
            buffer.Unlock()?;
            buffer.SetCurrentLength(out.len() as u32)?;
            let made = MFCreateSample()?;
            made.AddBuffer(&buffer)?;
            made.SetSampleTime(ticks(next - piece.audio_from))?;
            made.SetSampleDuration(ticks(samples))?;
            writer.WriteSample(stream, &made)?;
            next += samples;
        }
        Ok(next < piece.audio_to)
    })
}
