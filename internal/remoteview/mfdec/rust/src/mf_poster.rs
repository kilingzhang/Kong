use crate::mf_windows::{ensure_com, ensure_mf};
use crate::mygo::{Error, MfdecError, PosterFrame};
use std::ptr;

use windows::core::{Interface, HSTRING};
use windows::Win32::Media::MediaFoundation::{
    IMF2DBuffer, IMFMediaBuffer, IMFSample, MFCreateAttributes, MFCreateMediaType,
    MFCreateSourceReaderFromURL, MFMediaType_Video, MFVideoFormat_RGB32,
    MF_MT_DEFAULT_STRIDE, MF_MT_FRAME_SIZE, MF_MT_MAJOR_TYPE, MF_MT_SUBTYPE,
    MF_SOURCE_READERF_ENDOFSTREAM, MF_SOURCE_READERF_ERROR,
    MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING, MF_SOURCE_READER_FIRST_VIDEO_STREAM,
};

pub fn extract_poster(source: &str, max_width: i64, max_height: i64) -> Result<PosterFrame, Error> {
    let clean = source.trim();
    if clean.is_empty() {
        return Err(MfdecError::InvalidConfig.into());
    }
    ensure_mf()?;
    let target_max_w = if max_width > 0 { max_width as usize } else { 352 };
    let target_max_h = if max_height > 0 { max_height as usize } else { 198 };

    unsafe {
        ensure_com();
        let mut attrs_opt = None;
        MFCreateAttributes(&mut attrs_opt, 1)
            .map_err(|e| Error::other(format!("MFCreateAttributes: {e}")))?;
        let attrs = attrs_opt.ok_or_else(|| Error::other("MFCreateAttributes returned nil"))?;
        attrs
            .SetUINT32(&MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING, 1)
            .map_err(|e| Error::other(format!("SetUINT32(video processing): {e}")))?;

        let url = HSTRING::from(clean);
        let reader = MFCreateSourceReaderFromURL(&url, &attrs)
            .map_err(|e| Error::other(format!("MFCreateSourceReaderFromURL: {e}")))?;

        let stream_index = MF_SOURCE_READER_FIRST_VIDEO_STREAM.0 as u32;
        let out_type = MFCreateMediaType()
            .map_err(|e| Error::other(format!("MFCreateMediaType: {e}")))?;
        out_type
            .SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)
            .map_err(|e| Error::other(format!("SetGUID(major): {e}")))?;
        out_type
            .SetGUID(&MF_MT_SUBTYPE, &MFVideoFormat_RGB32)
            .map_err(|e| Error::other(format!("SetGUID(RGB32): {e}")))?;
        reader
            .SetCurrentMediaType(stream_index, None, &out_type)
            .map_err(|e| Error::other(format!("SetCurrentMediaType(RGB32): {e}")))?;

        let mut sample_opt: Option<IMFSample> = None;
        for _ in 0..16 {
            let mut flags = 0u32;
            let mut candidate: Option<IMFSample> = None;
            reader
                .ReadSample(stream_index, 0, None, Some(&mut flags), None, Some(&mut candidate))
                .map_err(|e| Error::other(format!("ReadSample: {e}")))?;
            if let Some(sample) = candidate {
                sample_opt = Some(sample);
                break;
            }
            if (flags & (MF_SOURCE_READERF_ERROR.0 as u32 | MF_SOURCE_READERF_ENDOFSTREAM.0 as u32)) != 0 {
                break;
            }
        }
        let sample = sample_opt.ok_or_else(|| Error::other("no decoded video frame returned"))?;

        let media_type = reader
            .GetCurrentMediaType(stream_index)
            .map_err(|e| Error::other(format!("GetCurrentMediaType: {e}")))?;
        let packed_size = media_type
            .GetUINT64(&MF_MT_FRAME_SIZE)
            .map_err(|e| Error::other(format!("MF_MT_FRAME_SIZE: {e}")))?;
        let src_w = (packed_size >> 32) as usize;
        let src_h = (packed_size & 0xFFFF_FFFF) as usize;
        if src_w == 0 || src_h == 0 || src_w > 16384 || src_h > 16384 {
            return Err(Error::other("invalid video frame size"));
        }
        let default_stride = media_type
            .GetUINT32(&MF_MT_DEFAULT_STRIDE)
            .map(|v| v as i32)
            .unwrap_or((src_w * 4) as i32);

        let rgba = copy_rgb32_sample_to_rgba(&sample, src_w, src_h, default_stride)?;
        let (out_w, out_h, scaled) = downscale_rgba_fit(&rgba, src_w, src_h, target_max_w, target_max_h);
        Ok(PosterFrame {
            width: out_w as i64,
            height: out_h as i64,
            rgba: scaled,
        })
    }
}

unsafe fn copy_rgb32_sample_to_rgba(
    sample: &IMFSample,
    src_w: usize,
    src_h: usize,
    default_stride: i32,
) -> Result<Vec<u8>, Error> {
    let mut out = vec![0u8; src_w * src_h * 4];
    if let Ok(buf) = sample.GetBufferByIndex(0) {
        if let Ok(buf2d) = buf.cast::<IMF2DBuffer>() {
            let mut scanline0: *mut u8 = ptr::null_mut();
            let mut pitch: i32 = 0;
            if buf2d.Lock2D(&mut scanline0, &mut pitch).is_ok() {
                if !scanline0.is_null() && pitch.unsigned_abs() as usize >= src_w * 4 {
                    for y in 0..src_h {
                        let row_ptr = scanline0.offset(y as isize * pitch as isize);
                        bgrx_row_to_rgba(row_ptr, &mut out[y * src_w * 4..(y + 1) * src_w * 4], src_w);
                    }
                    let _ = buf2d.Unlock2D();
                    return Ok(out);
                }
                let _ = buf2d.Unlock2D();
            }
        }
    }

    let media_buf: IMFMediaBuffer = sample
        .ConvertToContiguousBuffer()
        .map_err(|e| Error::other(format!("ConvertToContiguousBuffer: {e}")))?;
    let mut raw_ptr: *mut u8 = ptr::null_mut();
    let mut cur_len = 0u32;
    media_buf
        .Lock(&mut raw_ptr, None, Some(&mut cur_len))
        .map_err(|e| Error::other(format!("IMFMediaBuffer::Lock: {e}")))?;
    let abs_stride = (default_stride.unsigned_abs() as usize).max(src_w * 4);
    let need = abs_stride * src_h;
    let res = if raw_ptr.is_null() || (cur_len as usize) < need {
        Err(Error::other("RGB32 buffer smaller than expected frame"))
    } else {
        for y in 0..src_h {
            let src_y = if default_stride < 0 { src_h - 1 - y } else { y };
            let row_ptr = raw_ptr.add(src_y * abs_stride);
            bgrx_row_to_rgba(row_ptr, &mut out[y * src_w * 4..(y + 1) * src_w * 4], src_w);
        }
        Ok(())
    };
    let _ = media_buf.Unlock();
    res?;
    Ok(out)
}

#[inline]
unsafe fn bgrx_row_to_rgba(src: *const u8, dst: &mut [u8], width: usize) {
    let row = std::slice::from_raw_parts(src, width * 4);
    for (sp, dp) in row.chunks_exact(4).zip(dst.chunks_exact_mut(4)) {
        dp[0] = sp[2]; // R
        dp[1] = sp[1]; // G
        dp[2] = sp[0]; // B
        dp[3] = 255;   // MFVideoFormat_RGB32 leaves alpha byte as 0
    }
}

fn downscale_rgba_fit(src: &[u8], src_w: usize, src_h: usize, max_w: usize, max_h: usize) -> (usize, usize, Vec<u8>) {
    if src_w <= max_w && src_h <= max_h {
        return (src_w, src_h, src.to_vec());
    }
    let scale = (max_w as f64 / src_w as f64).min(max_h as f64 / src_h as f64);
    let dst_w = ((src_w as f64 * scale).round() as usize).clamp(1, max_w);
    let dst_h = ((src_h as f64 * scale).round() as usize).clamp(1, max_h);
    let mut dst = vec![0u8; dst_w * dst_h * 4];
    for dy in 0..dst_h {
        let sy = (dy * src_h) / dst_h;
        let src_row = &src[sy * src_w * 4..(sy + 1) * src_w * 4];
        let dst_row = &mut dst[dy * dst_w * 4..(dy + 1) * dst_w * 4];
        for dx in 0..dst_w {
            let sx = (dx * src_w) / dst_w;
            let sp = &src_row[sx * 4..sx * 4 + 4];
            let dp = &mut dst_row[dx * 4..dx * 4 + 4];
            dp.copy_from_slice(sp);
        }
    }
    (dst_w, dst_h, dst)
}
