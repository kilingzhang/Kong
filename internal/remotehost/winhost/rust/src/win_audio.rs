use crate::mygo::{Codec, Frame};
use crate::win_wic::ensure_com;
use std::mem::ManuallyDrop;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::mpsc::{self, SyncSender};
use std::sync::Arc;
use std::thread::JoinHandle;
use std::time::{Duration, Instant};

use windows::Win32::Media::Audio::{
    eConsole, eRender, IAudioCaptureClient, IAudioClient, IMMDeviceEnumerator, MMDeviceEnumerator,
    AUDCLNT_SHAREMODE_SHARED, AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM, AUDCLNT_STREAMFLAGS_LOOPBACK,
    AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY, WAVEFORMATEX,
};
use windows::Win32::Media::MediaFoundation::{
    IMFActivate, IMFSample, IMFTransform, MFCreateMediaType, MFCreateMemoryBuffer,
    MFCreateSample, MFMediaType_Audio, MFTEnumEx, MFAudioFormat_AAC, MFAudioFormat_PCM,
    MFT_CATEGORY_AUDIO_ENCODER, MFT_ENUM_FLAG_LOCALMFT, MFT_ENUM_FLAG_SORTANDFILTER,
    MFT_ENUM_FLAG_SYNCMFT, MFT_MESSAGE_COMMAND_FLUSH, MFT_MESSAGE_NOTIFY_BEGIN_STREAMING,
    MFT_MESSAGE_NOTIFY_START_OF_STREAM, MFT_OUTPUT_DATA_BUFFER,
    MFT_OUTPUT_STREAM_PROVIDES_SAMPLES, MFT_REGISTER_TYPE_INFO, MF_E_TRANSFORM_NEED_MORE_INPUT,
    MF_MT_AUDIO_AVG_BYTES_PER_SECOND, MF_MT_AUDIO_BITS_PER_SAMPLE, MF_MT_AUDIO_NUM_CHANNELS,
    MF_MT_AUDIO_SAMPLES_PER_SECOND, MF_MT_MAJOR_TYPE, MF_MT_SUBTYPE, MF_MT_AAC_PAYLOAD_TYPE,
};
use windows::Win32::System::Com::{
    CoCreateInstance, CoTaskMemFree, CoUninitialize, CLSCTX_INPROC_SERVER,
};

const WAVE_FORMAT_PCM: u16 = 1;

const SAMPLE_RATE: u32 = 48_000;
const CHANNELS: u16 = 2;
const BITS_PER_SAMPLE: u16 = 16;
const FRAMES_PER_AAC_PACKET: usize = 1024;
const BYTES_PER_FRAME: usize = (CHANNELS as usize) * 2;
const PACKET_PCM_BYTES: usize = FRAMES_PER_AAC_PACKET * BYTES_PER_FRAME;
const SILENCE_PEAK_I16: i16 = 4;

pub struct AudioCaptureHandle {
    join: Option<JoinHandle<()>>,
}

impl AudioCaptureHandle {
    pub fn start(stop: Arc<AtomicBool>, tx: SyncSender<Frame>, start_time: Instant) -> Self {
        let join = std::thread::Builder::new()
            .name("winhost-wasapi-aac".to_string())
            .spawn(move || {
                run_audio_loop(&stop, &tx, start_time);
            })
            .ok();
        Self { join }
    }

    pub fn stop(mut self) {
        if let Some(j) = self.join.take() {
            let _ = j.join();
        }
    }
}

impl Drop for AudioCaptureHandle {
    fn drop(&mut self) {
        if let Some(j) = self.join.take() {
            let _ = j.join();
        }
    }
}

unsafe fn create_aac_encoder() -> Option<(IMFTransform, bool)> {
    let in_info = MFT_REGISTER_TYPE_INFO {
        guidMajorType: MFMediaType_Audio,
        guidSubtype: MFAudioFormat_PCM,
    };
    let out_info = MFT_REGISTER_TYPE_INFO {
        guidMajorType: MFMediaType_Audio,
        guidSubtype: MFAudioFormat_AAC,
    };
    let mut ptrs: *mut Option<IMFActivate> = std::ptr::null_mut();
    let mut count = 0u32;
    let flags = MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_LOCALMFT | MFT_ENUM_FLAG_SORTANDFILTER;
    if MFTEnumEx(
        MFT_CATEGORY_AUDIO_ENCODER,
        flags,
        Some(&in_info),
        Some(&out_info),
        &mut ptrs,
        &mut count,
    )
    .is_err()
    {
        return None;
    }
    let mut activates = Vec::new();
    if !ptrs.is_null() && count > 0 {
        let slice = std::slice::from_raw_parts_mut(ptrs, count as usize);
        for slot in slice.iter_mut() {
            if let Some(a) = slot.take() {
                activates.push(a);
            }
        }
        CoTaskMemFree(Some(ptrs as *const std::ffi::c_void));
    }
    for act in activates {
        let Ok(mft) = act.ActivateObject::<IMFTransform>() else {
            continue;
        };
        let Ok(out_mt) = MFCreateMediaType() else {
            continue;
        };
        let _ = out_mt.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Audio);
        let _ = out_mt.SetGUID(&MF_MT_SUBTYPE, &MFAudioFormat_AAC);
        let _ = out_mt.SetUINT32(&MF_MT_AUDIO_BITS_PER_SAMPLE, BITS_PER_SAMPLE as u32);
        let _ = out_mt.SetUINT32(&MF_MT_AUDIO_SAMPLES_PER_SECOND, SAMPLE_RATE);
        let _ = out_mt.SetUINT32(&MF_MT_AUDIO_NUM_CHANNELS, CHANNELS as u32);
        let _ = out_mt.SetUINT32(&MF_MT_AUDIO_AVG_BYTES_PER_SECOND, 12_000); // 96 kbps
        let _ = out_mt.SetUINT32(&MF_MT_AAC_PAYLOAD_TYPE, 0); // raw AAC frames
        if mft.SetOutputType(0, &out_mt, 0).is_err() {
            continue;
        }
        let Ok(in_mt) = MFCreateMediaType() else {
            continue;
        };
        let _ = in_mt.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Audio);
        let _ = in_mt.SetGUID(&MF_MT_SUBTYPE, &MFAudioFormat_PCM);
        let _ = in_mt.SetUINT32(&MF_MT_AUDIO_BITS_PER_SAMPLE, BITS_PER_SAMPLE as u32);
        let _ = in_mt.SetUINT32(&MF_MT_AUDIO_SAMPLES_PER_SECOND, SAMPLE_RATE);
        let _ = in_mt.SetUINT32(&MF_MT_AUDIO_NUM_CHANNELS, CHANNELS as u32);
        if mft.SetInputType(0, &in_mt, 0).is_err() {
            continue;
        }
        let _ = mft.ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
        let _ = mft.ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
        let out_info_flags = mft
            .GetOutputStreamInfo(0)
            .map(|i| i.dwFlags)
            .unwrap_or(0);
        let provides = (out_info_flags & (MFT_OUTPUT_STREAM_PROVIDES_SAMPLES.0 as u32)) != 0;
        return Some((mft, provides));
    }
    None
}

unsafe fn encode_aac_chunk(
    mft: &IMFTransform,
    provides_samples: bool,
    pcm: &[u8],
    pts_micros: i64,
) -> Option<Vec<u8>> {
    let sample = MFCreateSample().ok()?;
    let buf = MFCreateMemoryBuffer(pcm.len() as u32).ok()?;
    let mut dst_ptr: *mut u8 = std::ptr::null_mut();
    buf.Lock(&mut dst_ptr, None, None).ok()?;
    std::ptr::copy_nonoverlapping(pcm.as_ptr(), dst_ptr, pcm.len());
    let _ = buf.Unlock();
    buf.SetCurrentLength(pcm.len() as u32).ok()?;
    sample.AddBuffer(&buf).ok()?;
    let _ = sample.SetSampleTime(pts_micros * 10);
    let _ = sample.SetSampleDuration((FRAMES_PER_AAC_PACKET as i64 * 10_000_000) / SAMPLE_RATE as i64);

    if mft.ProcessInput(0, &sample, 0).is_err() {
        return None;
    }

    let mut out_sample: Option<IMFSample> = if provides_samples {
        None
    } else {
        let s = MFCreateSample().ok()?;
        let ob = MFCreateMemoryBuffer(4096).ok()?;
        let _ = s.AddBuffer(&ob);
        Some(s)
    };
    let mut out_bufs = [MFT_OUTPUT_DATA_BUFFER {
        dwStreamID: 0,
        pSample: std::mem::ManuallyDrop::new(out_sample.take()),
        dwStatus: 0,
        pEvents: std::mem::ManuallyDrop::new(None),
    }];
    let mut status = 0u32;
    let res = mft.ProcessOutput(0, &mut out_bufs, &mut status);
    let emitted = ManuallyDrop::take(&mut out_bufs[0].pSample);
    if let Some(ev) = ManuallyDrop::take(&mut out_bufs[0].pEvents) {
        drop(ev);
    }
    if let Err(e) = res {
        if e.code() == MF_E_TRANSFORM_NEED_MORE_INPUT {
            return None;
        }
        return None;
    }
    let s = emitted?;
    let media_buf = s.ConvertToContiguousBuffer().ok()?;
    let mut ptr: *mut u8 = std::ptr::null_mut();
    let mut cur_len = 0u32;
    media_buf.Lock(&mut ptr, None, Some(&mut cur_len)).ok()?;
    let out = if !ptr.is_null() && cur_len > 0 {
        Some(std::slice::from_raw_parts(ptr, cur_len as usize).to_vec())
    } else {
        None
    };
    let _ = media_buf.Unlock();
    out
}

fn run_audio_loop(stop: &AtomicBool, tx: &SyncSender<Frame>, start_time: Instant) {
    ensure_com();
    unsafe {
        let Ok(enumerator) = CoCreateInstance::<_, IMMDeviceEnumerator>(
            &MMDeviceEnumerator,
            None,
            CLSCTX_INPROC_SERVER,
        ) else {
            return;
        };
        let Ok(device) = enumerator.GetDefaultAudioEndpoint(eRender, eConsole) else {
            return;
        };
        let Ok(client) = device.Activate::<IAudioClient>(CLSCTX_INPROC_SERVER, None) else {
            return;
        };
        let wfx = WAVEFORMATEX {
            wFormatTag: WAVE_FORMAT_PCM as u16,
            nChannels: CHANNELS,
            nSamplesPerSec: SAMPLE_RATE,
            nAvgBytesPerSec: SAMPLE_RATE * BYTES_PER_FRAME as u32,
            nBlockAlign: BYTES_PER_FRAME as u16,
            wBitsPerSample: BITS_PER_SAMPLE,
            cbSize: 0,
        };
        let flags = AUDCLNT_STREAMFLAGS_LOOPBACK
            | AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM
            | AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY;
        if client
            .Initialize(AUDCLNT_SHAREMODE_SHARED, flags, 200_000, 0, &wfx, None)
            .is_err()
        {
            return;
        }
        let Ok(capture) = client.GetService::<IAudioCaptureClient>() else {
            return;
        };
        let Some((aac_mft, provides_samples)) = create_aac_encoder() else {
            return;
        };
        if client.Start().is_err() {
            return;
        }

        let mut pcm_ring: Vec<u8> = Vec::with_capacity(PACKET_PCM_BYTES * 4);
        let mut silence_hangover = 0u8;
        while !stop.load(Ordering::Acquire) {
            std::thread::sleep(Duration::from_millis(8));
            loop {
                let Ok(pkt_frames) = capture.GetNextPacketSize() else {
                    break;
                };
                if pkt_frames == 0 {
                    break;
                }
                let mut data_ptr: *mut u8 = std::ptr::null_mut();
                let mut frames_read = 0u32;
                let mut buf_flags = 0u32;
                if capture
                    .GetBuffer(&mut data_ptr, &mut frames_read, &mut buf_flags, None, None)
                    .is_err()
                {
                    break;
                }
                let byte_len = (frames_read as usize) * BYTES_PER_FRAME;
                if (buf_flags & 2 /* AUDCLNT_BUFFERFLAGS_SILENT */) != 0 || data_ptr.is_null() {
                    pcm_ring.resize(pcm_ring.len() + byte_len, 0);
                } else {
                    pcm_ring.extend_from_slice(std::slice::from_raw_parts(data_ptr, byte_len));
                }
                let _ = capture.ReleaseBuffer(frames_read);
            }
            if pcm_ring.len() > PACKET_PCM_BYTES * 8 {
                let drop_bytes = pcm_ring.len() - PACKET_PCM_BYTES * 2;
                pcm_ring.drain(..drop_bytes);
            }
            while pcm_ring.len() >= PACKET_PCM_BYTES && !stop.load(Ordering::Acquire) {
                let chunk: Vec<u8> = pcm_ring.drain(..PACKET_PCM_BYTES).collect();
                let mut has_signal = false;
                for pair in chunk.chunks_exact(2) {
                    let s = i16::from_le_bytes([pair[0], pair[1]]);
                    if s.abs() >= SILENCE_PEAK_I16 {
                        has_signal = true;
                        break;
                    }
                }
                if has_signal {
                    silence_hangover = 3;
                } else if silence_hangover > 0 {
                    silence_hangover -= 1;
                } else {
                    continue;
                }
                let pts = start_time.elapsed().as_micros() as i64;
                if let Some(aac) = encode_aac_chunk(&aac_mft, provides_samples, &chunk, pts) {
                    let frame = Frame {
                        data: aac,
                        codec: Codec::CodecAAC,
                        keyframe: true,
                        width: SAMPLE_RATE as i64,
                        height: CHANNELS as i64,
                        pts_micros: pts,
                        avcc: Vec::new(),
                    };
                    match tx.try_send(frame) {
                        Ok(()) | Err(mpsc::TrySendError::Full(_)) => {}
                        Err(mpsc::TrySendError::Disconnected(_)) => {
                            let _ = client.Stop();
                            let _ = aac_mft.ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
                            CoUninitialize();
                            return;
                        }
                    }
                }
            }
        }
        let _ = client.Stop();
        let _ = aac_mft.ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
        CoUninitialize();
    }
}
