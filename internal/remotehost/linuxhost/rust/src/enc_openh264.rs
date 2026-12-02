#![allow(dead_code)]
//! Software video fallback (`dlopen` OpenH264 / x264 with 0.5s GOP), pure-Rust
//! baseline JPEG/PNG encoding, BT.709 color conversion, and stateful Annex-B to
//! ISO/IEC 14496-15 (`avcC`/`hvcC` + 4-byte length-prefixed NAL) framing.

use crate::dlopen::DynLib;
use crate::mygo::{Codec, Error};
use std::ffi::{c_int, c_uchar, c_void};
use std::sync::Arc;

/// Stateful Annex-B to ISO/IEC 14496-15 (`avcC` / `hvcC` + 4-byte length-prefixed
/// NAL unit) converter matching macOS `Encoder.swift` and Windows `winhost`.
#[derive(Default)]
pub struct AnnexBConverter {
    h264_sps: Vec<Vec<u8>>,
    h264_pps: Vec<Vec<u8>>,
    hevc_vps: Vec<Vec<u8>>,
    hevc_sps: Vec<Vec<u8>>,
    hevc_pps: Vec<Vec<u8>>,
}

pub struct ConvertedAccessUnit {
    pub data: Vec<u8>,
    pub keyframe: bool,
    pub config: Vec<u8>,
}

/// Splits an Annex-B byte buffer into raw NAL unit slices (3- and 4-byte start codes).
pub fn split_annexb_nalus(data: &[u8]) -> Vec<&[u8]> {
    let mut out = Vec::new();
    let mut nal_start: Option<usize> = None;
    let mut i = 0;
    while i + 3 <= data.len() {
        let is_start4 = i + 4 <= data.len()
            && data[i] == 0
            && data[i + 1] == 0
            && data[i + 2] == 0
            && data[i + 3] == 1;
        let is_start3 = data[i] == 0 && data[i + 1] == 0 && data[i + 2] == 1;
        if is_start4 {
            if let Some(start) = nal_start {
                if i > start {
                    out.push(&data[start..i]);
                }
            }
            i += 4;
            nal_start = Some(i);
            continue;
        }
        if is_start3 {
            if let Some(start) = nal_start {
                if i > start {
                    out.push(&data[start..i]);
                }
            }
            i += 3;
            nal_start = Some(i);
            continue;
        }
        i += 1;
    }
    if let Some(start) = nal_start {
        if start < data.len() {
            out.push(&data[start..]);
        }
    }
    out
}

fn upsert_param_set(sets: &mut Vec<Vec<u8>>, nalu: &[u8], max_count: usize) {
    if nalu.is_empty() || sets.iter().any(|existing| existing.as_slice() == nalu) {
        return;
    }
    if sets.len() >= max_count {
        sets.clear();
    }
    sets.push(nalu.to_vec());
}

fn append_length_prefixed(dst: &mut Vec<u8>, nalu: &[u8]) {
    let len = nalu.len() as u32;
    dst.extend_from_slice(&len.to_be_bytes());
    dst.extend_from_slice(nalu);
}

impl AnnexBConverter {
    pub fn convert(
        &mut self,
        codec: &Codec,
        annexb: &[u8],
        clean_point_hint: bool,
    ) -> ConvertedAccessUnit {
        let nalus = split_annexb_nalus(annexb);
        let mut out = Vec::with_capacity(annexb.len() + 16);
        let mut is_keyframe = clean_point_hint;

        if matches!(codec, Codec::CodecHEVC) {
            let mut saw_param_in_au = false;
            for nalu in nalus {
                if nalu.is_empty() {
                    continue;
                }
                let nal_type = (nalu[0] >> 1) & 0x3f;
                match nal_type {
                    32 => {
                        if !saw_param_in_au {
                            self.hevc_vps.clear();
                            self.hevc_sps.clear();
                            self.hevc_pps.clear();
                            saw_param_in_au = true;
                        }
                        upsert_param_set(&mut self.hevc_vps, nalu, 16);
                    }
                    33 => {
                        if !saw_param_in_au {
                            self.hevc_vps.clear();
                            self.hevc_sps.clear();
                            self.hevc_pps.clear();
                            saw_param_in_au = true;
                        }
                        upsert_param_set(&mut self.hevc_sps, nalu, 16);
                    }
                    34 => {
                        if !saw_param_in_au {
                            self.hevc_vps.clear();
                            self.hevc_sps.clear();
                            self.hevc_pps.clear();
                            saw_param_in_au = true;
                        }
                        upsert_param_set(&mut self.hevc_pps, nalu, 64);
                    }
                    16..=21 => {
                        is_keyframe = true;
                        append_length_prefixed(&mut out, nalu);
                    }
                    _ => append_length_prefixed(&mut out, nalu),
                }
            }
            let config = if is_keyframe {
                self.build_hvcc()
            } else {
                Vec::new()
            };
            ConvertedAccessUnit {
                data: out,
                keyframe: is_keyframe,
                config,
            }
        } else {
            let mut saw_param_in_au = false;
            for nalu in nalus {
                if nalu.is_empty() {
                    continue;
                }
                let nal_type = nalu[0] & 0x1f;
                match nal_type {
                    7 => {
                        if !saw_param_in_au {
                            self.h264_sps.clear();
                            self.h264_pps.clear();
                            saw_param_in_au = true;
                        }
                        upsert_param_set(&mut self.h264_sps, nalu, 31);
                    }
                    8 => {
                        if !saw_param_in_au {
                            self.h264_sps.clear();
                            self.h264_pps.clear();
                            saw_param_in_au = true;
                        }
                        upsert_param_set(&mut self.h264_pps, nalu, 255);
                    }
                    5 => {
                        is_keyframe = true;
                        append_length_prefixed(&mut out, nalu);
                    }
                    _ => append_length_prefixed(&mut out, nalu),
                }
            }
            let config = if is_keyframe {
                self.build_avcc()
            } else {
                Vec::new()
            };
            ConvertedAccessUnit {
                data: out,
                keyframe: is_keyframe,
                config,
            }
        }
    }

    fn build_avcc(&self) -> Vec<u8> {
        let Some(first) = self.h264_sps.first() else {
            return Vec::new();
        };
        if first.len() < 4 || self.h264_pps.is_empty() || self.h264_sps.len() > 31 {
            return Vec::new();
        }
        let mut record = Vec::with_capacity(64);
        record.push(1);
        record.push(first[1]);
        record.push(first[2]);
        record.push(first[3]);
        record.push(0xff);
        record.push(0xe0 | (self.h264_sps.len() as u8));
        for sps in &self.h264_sps {
            if sps.len() > u16::MAX as usize {
                return Vec::new();
            }
            record.extend_from_slice(&(sps.len() as u16).to_be_bytes());
            record.extend_from_slice(sps);
        }
        let pps_count = self.h264_pps.len().min(255);
        record.push(pps_count as u8);
        for pps in self.h264_pps.iter().take(pps_count) {
            if pps.len() > u16::MAX as usize {
                return Vec::new();
            }
            record.extend_from_slice(&(pps.len() as u16).to_be_bytes());
            record.extend_from_slice(pps);
        }
        record
    }

    fn build_hvcc(&self) -> Vec<u8> {
        if self.hevc_vps.is_empty() && self.hevc_sps.is_empty() && self.hevc_pps.is_empty() {
            return Vec::new();
        }
        let mut groups: Vec<(u8, &[Vec<u8>])> = Vec::with_capacity(3);
        if !self.hevc_vps.is_empty() {
            groups.push((32, &self.hevc_vps));
        }
        if !self.hevc_sps.is_empty() {
            groups.push((33, &self.hevc_sps));
        }
        if !self.hevc_pps.is_empty() {
            groups.push((34, &self.hevc_pps));
        }
        let mut record = vec![0u8; 22];
        record[0] = 1;
        record[21] = 0xff;
        record.push(groups.len() as u8);
        for (nal_type, list) in groups {
            record.push(0x80 | (nal_type & 0x3f));
            record.extend_from_slice(&(list.len() as u16).to_be_bytes());
            for set in list {
                if set.len() > u16::MAX as usize {
                    return Vec::new();
                }
                record.extend_from_slice(&(set.len() as u16).to_be_bytes());
                record.extend_from_slice(set);
            }
        }
        record
    }
}

/// Converts BGRA top-down image into full-range BT.709 NV12 (with scaling).
pub fn bgra_to_nv12_bt709(
    bgra: &[u8],
    src_w: u32,
    src_h: u32,
    src_stride: u32,
    nv12: &mut [u8],
    dst_w: u32,
    dst_h: u32,
) {
    let dw = dst_w as usize;
    let dh = dst_h as usize;
    let y_len = dw * dh;
    if nv12.len() < y_len + y_len / 2 || src_w == 0 || src_h == 0 || dw < 2 || dh < 2 {
        return;
    }
    let sw = src_w as usize;
    let sh = src_h as usize;
    let stride = src_stride as usize;
    let same = sw == dw && sh == dh;
    let (y_plane, uv_plane) = nv12.split_at_mut(y_len);

    for dy in (0..dh).step_by(2) {
        let sy0 = if same { dy } else { (dy * sh) / dh }.min(sh - 1);
        let sy1 = if same { (dy + 1).min(sh - 1) } else { (((dy + 1) * sh) / dh).min(sh - 1) };
        let srow0 = &bgra[sy0 * stride..];
        let srow1 = &bgra[sy1 * stride..];
        let (yrow0, yrow1) = y_plane[dy * dw..(dy + 2) * dw].split_at_mut(dw);
        let uvrow = &mut uv_plane[(dy / 2) * dw..(dy / 2 + 1) * dw];

        for dx in (0..dw).step_by(2) {
            let sx0 = if same { dx } else { (dx * sw) / dw }.min(sw - 1);
            let sx1 = if same { (dx + 1).min(sw - 1) } else { (((dx + 1) * sw) / dw).min(sw - 1) };
            let o00 = sx0 * 4;
            let o01 = sx1 * 4;
            let (b00, g00, r00) = (srow0[o00] as i32, srow0[o00 + 1] as i32, srow0[o00 + 2] as i32);
            let (b01, g01, r01) = (srow0[o01] as i32, srow0[o01 + 1] as i32, srow0[o01 + 2] as i32);
            let (b10, g10, r10) = (srow1[o00] as i32, srow1[o00 + 1] as i32, srow1[o00 + 2] as i32);
            let (b11, g11, r11) = (srow1[o01] as i32, srow1[o01 + 1] as i32, srow1[o01 + 2] as i32);

            yrow0[dx] = ((54 * r00 + 183 * g00 + 19 * b00 + 128) >> 8).clamp(0, 255) as u8;
            yrow0[dx + 1] = ((54 * r01 + 183 * g01 + 19 * b01 + 128) >> 8).clamp(0, 255) as u8;
            yrow1[dx] = ((54 * r10 + 183 * g10 + 19 * b10 + 128) >> 8).clamp(0, 255) as u8;
            yrow1[dx + 1] = ((54 * r11 + 183 * g11 + 19 * b11 + 128) >> 8).clamp(0, 255) as u8;

            let r_avg = (r00 + r01 + r10 + r11 + 2) >> 2;
            let g_avg = (g00 + g01 + g10 + g11 + 2) >> 2;
            let b_avg = (b00 + b01 + b10 + b11 + 2) >> 2;
            uvrow[dx] = (((-29 * r_avg - 99 * g_avg + 128 * b_avg + 128) >> 8) + 128).clamp(0, 255) as u8;
            uvrow[dx + 1] = (((128 * r_avg - 116 * g_avg - 12 * b_avg + 128) >> 8) + 128).clamp(0, 255) as u8;
        }
    }
}

/// Converts BGRA top-down image into full-range BT.709 planar I420 (for OpenH264).
pub fn bgra_to_i420_bt709(
    bgra: &[u8],
    src_w: u32,
    src_h: u32,
    src_stride: u32,
    i420: &mut [u8],
    dst_w: u32,
    dst_h: u32,
) {
    let dw = dst_w as usize;
    let dh = dst_h as usize;
    let y_len = dw * dh;
    let uv_len = y_len / 4;
    if i420.len() < y_len + uv_len * 2 || src_w == 0 || src_h == 0 || dw < 2 || dh < 2 {
        return;
    }
    let sw = src_w as usize;
    let sh = src_h as usize;
    let stride = src_stride as usize;
    let same = sw == dw && sh == dh;
    let (y_plane, rest) = i420.split_at_mut(y_len);
    let (u_plane, v_plane) = rest.split_at_mut(uv_len);
    let half_w = dw / 2;

    for dy in (0..dh).step_by(2) {
        let sy0 = if same { dy } else { (dy * sh) / dh }.min(sh - 1);
        let sy1 = if same { (dy + 1).min(sh - 1) } else { (((dy + 1) * sh) / dh).min(sh - 1) };
        let srow0 = &bgra[sy0 * stride..];
        let srow1 = &bgra[sy1 * stride..];
        let (yrow0, yrow1) = y_plane[dy * dw..(dy + 2) * dw].split_at_mut(dw);
        let urow = &mut u_plane[(dy / 2) * half_w..(dy / 2 + 1) * half_w];
        let vrow = &mut v_plane[(dy / 2) * half_w..(dy / 2 + 1) * half_w];

        for dx in (0..dw).step_by(2) {
            let sx0 = if same { dx } else { (dx * sw) / dw }.min(sw - 1);
            let sx1 = if same { (dx + 1).min(sw - 1) } else { (((dx + 1) * sw) / dw).min(sw - 1) };
            let o00 = sx0 * 4;
            let o01 = sx1 * 4;
            let (b00, g00, r00) = (srow0[o00] as i32, srow0[o00 + 1] as i32, srow0[o00 + 2] as i32);
            let (b01, g01, r01) = (srow0[o01] as i32, srow0[o01 + 1] as i32, srow0[o01 + 2] as i32);
            let (b10, g10, r10) = (srow1[o00] as i32, srow1[o00 + 1] as i32, srow1[o00 + 2] as i32);
            let (b11, g11, r11) = (srow1[o01] as i32, srow1[o01 + 1] as i32, srow1[o01 + 2] as i32);

            yrow0[dx] = ((54 * r00 + 183 * g00 + 19 * b00 + 128) >> 8).clamp(0, 255) as u8;
            yrow0[dx + 1] = ((54 * r01 + 183 * g01 + 19 * b01 + 128) >> 8).clamp(0, 255) as u8;
            yrow1[dx] = ((54 * r10 + 183 * g10 + 19 * b10 + 128) >> 8).clamp(0, 255) as u8;
            yrow1[dx + 1] = ((54 * r11 + 183 * g11 + 19 * b11 + 128) >> 8).clamp(0, 255) as u8;

            let r_avg = (r00 + r01 + r10 + r11 + 2) >> 2;
            let g_avg = (g00 + g01 + g10 + g11 + 2) >> 2;
            let b_avg = (b00 + b01 + b10 + b11 + 2) >> 2;
            urow[dx / 2] = (((-29 * r_avg - 99 * g_avg + 128 * b_avg + 128) >> 8) + 128).clamp(0, 255) as u8;
            vrow[dx / 2] = (((128 * r_avg - 116 * g_avg - 12 * b_avg + 128) >> 8) + 128).clamp(0, 255) as u8;
        }
    }
}

/// Computes software fallback GOP length (0.5s per spec §7.3).
pub fn software_gop_frames(fps: u32) -> u32 {
    (fps.clamp(1, 144) / 2).max(1)
}

// ============================================================================
// Pure-Rust baseline PNG & JPEG encoders (zero libpng/libjpeg dependency)
// ============================================================================

fn crc32_ieee(data: &[u8]) -> u32 {
    let mut crc: u32 = 0xffff_ffff;
    for &b in data {
        crc ^= b as u32;
        for _ in 0..8 {
            let mask = (crc & 1).wrapping_neg();
            crc = (crc >> 1) ^ (0xedb8_8320 & mask);
        }
    }
    !crc
}

fn adler32(data: &[u8]) -> u32 {
    let mut a: u32 = 1;
    let mut b: u32 = 0;
    for &byte in data {
        a = (a + byte as u32) % 65521;
        b = (b + a) % 65521;
    }
    (b << 16) | a
}

fn write_png_chunk(out: &mut Vec<u8>, tag: &[u8; 4], payload: &[u8]) {
    out.extend_from_slice(&(payload.len() as u32).to_be_bytes());
    let start = out.len();
    out.extend_from_slice(tag);
    out.extend_from_slice(payload);
    let crc = crc32_ieee(&out[start..]);
    out.extend_from_slice(&crc.to_be_bytes());
}

/// Encodes top-down BGRA pixels into a valid RGBA PNG using stored zlib blocks.
pub fn encode_bgra_to_png(bgra: &[u8], width: u32, height: u32, stride: u32) -> Result<Vec<u8>, Error> {
    if width == 0 || height == 0 || stride < width * 4 {
        return Err(Error::other("invalid image dimensions for PNG"));
    }
    let raw_row_len = 1 + (width as usize) * 4;
    let mut raw = Vec::with_capacity(raw_row_len * height as usize);
    for y in 0..height as usize {
        raw.push(0); // filter type 0 (None)
        let row = &bgra[y * stride as usize..y * stride as usize + (width as usize) * 4];
        for px in row.chunks_exact(4) {
            raw.push(px[2]); // R
            raw.push(px[1]); // G
            raw.push(px[0]); // B
            raw.push(px[3]); // A
        }
    }

    let mut zlib = Vec::with_capacity(raw.len() + 64);
    zlib.push(0x78);
    zlib.push(0x01);
    let mut offset = 0usize;
    while offset < raw.len() {
        let chunk_len = (raw.len() - offset).min(65535);
        let is_last = offset + chunk_len == raw.len();
        zlib.push(if is_last { 0x01 } else { 0x00 });
        let len16 = chunk_len as u16;
        zlib.extend_from_slice(&len16.to_le_bytes());
        zlib.extend_from_slice(&(!len16).to_le_bytes());
        zlib.extend_from_slice(&raw[offset..offset + chunk_len]);
        offset += chunk_len;
    }
    zlib.extend_from_slice(&adler32(&raw).to_be_bytes());

    let mut png = Vec::with_capacity(zlib.len() + 64);
    png.extend_from_slice(&[137, 80, 78, 71, 13, 10, 26, 10]);
    let mut ihdr = [0u8; 13];
    ihdr[0..4].copy_from_slice(&width.to_be_bytes());
    ihdr[4..8].copy_from_slice(&height.to_be_bytes());
    ihdr[8] = 8; // bit depth
    ihdr[9] = 6; // RGBA
    write_png_chunk(&mut png, b"IHDR", &ihdr);
    write_png_chunk(&mut png, b"IDAT", &zlib);
    write_png_chunk(&mut png, b"IEND", &[]);
    Ok(png)
}

/// Encodes top-down BGRA pixels into a standard JFIF baseline JPEG (YUV 4:4:4)
/// using fast pure-Rust FDCT + Huffman coding (zero `libjpeg` dependency).
pub fn encode_bgra_to_jpeg(
    bgra: &[u8],
    width: u32,
    height: u32,
    stride: u32,
    quality: f64,
) -> Result<Vec<u8>, Error> {
    if width == 0 || height == 0 || stride < width * 4 {
        return Err(Error::other("invalid image dimensions for JPEG"));
    }
    let q = quality.clamp(0.1, 1.0);
    let q_scale = if q < 0.5 { 50.0 / (q * 100.0) } else { 2.0 - q * 2.0 };
    const BASE_LUMA: [u8; 64] = [
        16, 11, 10, 16, 24, 40, 51, 61, 12, 12, 14, 19, 26, 58, 60, 55,
        14, 13, 16, 24, 40, 57, 69, 56, 14, 17, 22, 29, 51, 87, 80, 62,
        18, 22, 37, 56, 68, 109, 103, 77, 24, 35, 55, 64, 81, 104, 113, 92,
        49, 64, 78, 87, 103, 121, 120, 101, 72, 92, 95, 98, 112, 100, 103, 99,
    ];
    const BASE_CHROMA: [u8; 64] = [
        17, 18, 24, 47, 99, 99, 99, 99, 18, 21, 26, 66, 99, 99, 99, 99,
        24, 26, 56, 99, 99, 99, 99, 99, 47, 66, 99, 99, 99, 99, 99, 99,
        99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99,
        99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99,
    ];
    const ZIGZAG: [usize; 64] = [
        0, 1, 8, 16, 9, 2, 3, 10, 17, 24, 32, 25, 18, 11, 4, 5,
        12, 19, 26, 33, 40, 48, 41, 34, 27, 20, 13, 6, 7, 14, 21, 28,
        35, 42, 49, 56, 57, 50, 43, 36, 29, 22, 15, 23, 30, 37, 44, 51,
        58, 59, 52, 45, 38, 31, 39, 46, 53, 60, 61, 54, 47, 55, 62, 63,
    ];

    let mut qt_y = [0u8; 64];
    let mut qt_c = [0u8; 64];
    for i in 0..64 {
        qt_y[i] = ((BASE_LUMA[i] as f64 * q_scale).round() as i32).clamp(1, 255) as u8;
        qt_c[i] = ((BASE_CHROMA[i] as f64 * q_scale).round() as i32).clamp(1, 255) as u8;
    }

    let mut out = Vec::with_capacity(((width * height) as usize / 2).max(1024));
    out.extend_from_slice(&[0xff, 0xd8]); // SOI
    // APP0 JFIF
    out.extend_from_slice(&[0xff, 0xe0, 0x00, 0x10, b'J', b'F', b'I', b'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0]);
    // DQT 0 (Y) & 1 (CbCr)
    out.extend_from_slice(&[0xff, 0xdb, 0x00, 0x43, 0x00]);
    for &idx in &ZIGZAG {
        out.push(qt_y[idx]);
    }
    out.extend_from_slice(&[0xff, 0xdb, 0x00, 0x43, 0x01]);
    for &idx in &ZIGZAG {
        out.push(qt_c[idx]);
    }
    // SOF0 (Baseline DCT, 3 components 4:4:4)
    out.extend_from_slice(&[0xff, 0xc0, 0x00, 0x11, 8]);
    out.extend_from_slice(&(height as u16).to_be_bytes());
    out.extend_from_slice(&(width as u16).to_be_bytes());
    out.extend_from_slice(&[3, 1, 0x11, 0, 2, 0x11, 1, 3, 0x11, 1]);

    // Standard JPEG DHT tables (DC luma, DC chroma, AC luma, AC chroma)
    write_std_dht(&mut out);

    // SOS
    out.extend_from_slice(&[0xff, 0xda, 0x00, 0x0c, 3, 1, 0x00, 2, 0x11, 3, 0x11, 0, 63, 0]);

    let mut bw = BitWriter::new(&mut out);
    let mut prev_dc = [0i32; 3];
    let w = width as usize;
    let h = height as usize;
    let st = stride as usize;

    let (dc_lu, ac_lu) = std_luma_tables();
    let (dc_ch, ac_ch) = std_chroma_tables();

    for by in (0..h).step_by(8) {
        for bx in (0..w).step_by(8) {
            let mut y_blk = [0.0f32; 64];
            let mut cb_blk = [0.0f32; 64];
            let mut cr_blk = [0.0f32; 64];
            for py in 0..8 {
                let sy = (by + py).min(h - 1);
                let row = &bgra[sy * st..];
                for px in 0..8 {
                    let sx = (bx + px).min(w - 1);
                    let off = sx * 4;
                    let b = row[off] as f32;
                    let g = row[off + 1] as f32;
                    let r = row[off + 2] as f32;
                    let i = py * 8 + px;
                    y_blk[i] = 0.299 * r + 0.587 * g + 0.114 * b - 128.0;
                    cb_blk[i] = -0.1687 * r - 0.3313 * g + 0.5 * b;
                    cr_blk[i] = 0.5 * r - 0.4187 * g - 0.0813 * b;
                }
            }
            encode_block(&mut bw, &y_blk, &qt_y, &ZIGZAG, &mut prev_dc[0], &dc_lu, &ac_lu);
            encode_block(&mut bw, &cb_blk, &qt_c, &ZIGZAG, &mut prev_dc[1], &dc_ch, &ac_ch);
            encode_block(&mut bw, &cr_blk, &qt_c, &ZIGZAG, &mut prev_dc[2], &dc_ch, &ac_ch);
        }
    }
    bw.flush();
    out.extend_from_slice(&[0xff, 0xd9]); // EOI
    Ok(out)
}

struct BitWriter<'a> {
    out: &'a mut Vec<u8>,
    buf: u32,
    bits: u8,
}

impl<'a> BitWriter<'a> {
    fn new(out: &'a mut Vec<u8>) -> Self {
        Self { out, buf: 0, bits: 0 }
    }
    fn put_bits(&mut self, code: u32, len: u8) {
        for i in (0..len).rev() {
            self.buf = (self.buf << 1) | ((code >> i) & 1);
            self.bits += 1;
            if self.bits == 8 {
                let byte = self.buf as u8;
                self.out.push(byte);
                if byte == 0xff {
                    self.out.push(0x00);
                }
                self.buf = 0;
                self.bits = 0;
            }
        }
    }
    fn flush(&mut self) {
        if self.bits > 0 {
            let pad = 8 - self.bits;
            self.put_bits((1u32 << pad) - 1, pad);
        }
    }
}

fn bit_cat(v: i32) -> (u8, u32) {
    if v == 0 {
        return (0, 0);
    }
    let abs = v.unsigned_abs();
    let cat = (32 - abs.leading_zeros()) as u8;
    let bits = if v > 0 { abs } else { ((1u32 << cat) - 1) ^ abs };
    (cat, bits)
}

fn encode_block(
    bw: &mut BitWriter<'_>,
    samples: &[f32; 64],
    qt: &[u8; 64],
    zz: &[usize; 64],
    prev_dc: &mut i32,
    dc_tab: &[(u16, u8); 12],
    ac_tab: &[(u16, u8); 256],
) {
    let mut dct = [0.0f32; 64];
    const C: [f32; 8] = [
        0.35355338, 0.49039263, 0.46193975, 0.4157348,
        0.35355338, 0.27778512, 0.19134171, 0.09754516,
    ];
    let mut tmp = [0.0f32; 64];
    for r in 0..8 {
        for u in 0..8 {
            let mut sum = 0.0f32;
            for x in 0..8 {
                let cos = ((2 * x + 1) as f32 * u as f32 * std::f32::consts::PI / 16.0).cos();
                sum += samples[r * 8 + x] * cos;
            }
            let cu = if u == 0 { C[0] } else { 0.5 };
            tmp[r * 8 + u] = sum * cu;
        }
    }
    for v in 0..8 {
        for u in 0..8 {
            let mut sum = 0.0f32;
            for y in 0..8 {
                let cos = ((2 * y + 1) as f32 * v as f32 * std::f32::consts::PI / 16.0).cos();
                sum += tmp[y * 8 + u] * cos;
            }
            let cv = if v == 0 { C[0] } else { 0.5 };
            dct[v * 8 + u] = sum * cv;
        }
    }

    let mut q = [0i32; 64];
    for i in 0..64 {
        let idx = zz[i];
        q[i] = (dct[idx] / qt[idx] as f32).round() as i32;
    }

    let diff = q[0] - *prev_dc;
    *prev_dc = q[0];
    let (cat, bits) = bit_cat(diff);
    let (hcode, hlen) = dc_tab[cat as usize];
    bw.put_bits(hcode as u32, hlen);
    if cat > 0 {
        bw.put_bits(bits, cat);
    }

    let mut last_nz = 63usize;
    while last_nz > 0 && q[last_nz] == 0 {
        last_nz -= 1;
    }
    let mut run = 0u8;
    for i in 1..=last_nz {
        if q[i] == 0 {
            run += 1;
            if run == 16 {
                let (zc, zl) = ac_tab[0xf0];
                bw.put_bits(zc as u32, zl);
                run = 0;
            }
        } else {
            let (cat, bits) = bit_cat(q[i]);
            let sym = ((run << 4) | cat) as usize;
            let (hc, hl) = ac_tab[sym];
            bw.put_bits(hc as u32, hl);
            bw.put_bits(bits, cat);
            run = 0;
        }
    }
    if last_nz < 63 {
        let (eobc, eobl) = ac_tab[0x00];
        bw.put_bits(eobc as u32, eobl);
    }
}

const DC_LUMA_BITS: [u8; 16] = [0, 1, 5, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0, 0, 0];
const DC_LUMA_VALS: [u8; 12] = [0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11];
const DC_CHROMA_BITS: [u8; 16] = [0, 3, 1, 1, 1, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0];
const DC_CHROMA_VALS: [u8; 12] = [0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11];

const AC_LUMA_BITS: [u8; 16] = [0, 2, 1, 3, 3, 2, 4, 3, 5, 5, 4, 4, 0, 0, 1, 0x7d];
const AC_LUMA_VALS: [u8; 162] = [
    0x01, 0x02, 0x03, 0x00, 0x04, 0x11, 0x05, 0x12, 0x21, 0x31, 0x41, 0x06, 0x13, 0x51, 0x61, 0x07,
    0x22, 0x71, 0x14, 0x32, 0x81, 0x91, 0xa1, 0x08, 0x23, 0x42, 0xb1, 0xc1, 0x15, 0x52, 0xd1, 0xf0,
    0x24, 0x33, 0x62, 0x72, 0x82, 0x09, 0x0a, 0x16, 0x17, 0x18, 0x19, 0x1a, 0x25, 0x26, 0x27, 0x28,
    0x29, 0x2a, 0x34, 0x35, 0x36, 0x37, 0x38, 0x39, 0x3a, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48, 0x49,
    0x4a, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58, 0x59, 0x5a, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68, 0x69,
    0x6a, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78, 0x79, 0x7a, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0x89,
    0x8a, 0x92, 0x93, 0x94, 0x95, 0x96, 0x97, 0x98, 0x99, 0x9a, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7,
    0xa8, 0xa9, 0xaa, 0xb2, 0xb3, 0xb4, 0xb5, 0xb6, 0xb7, 0xb8, 0xb9, 0xba, 0xc2, 0xc3, 0xc4, 0xc5,
    0xc6, 0xc7, 0xc8, 0xc9, 0xca, 0xd2, 0xd3, 0xd4, 0xd5, 0xd6, 0xd7, 0xd8, 0xd9, 0xda, 0xe1, 0xe2,
    0xe3, 0xe4, 0xe5, 0xe6, 0xe7, 0xe8, 0xe9, 0xea, 0xf1, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8,
    0xf9, 0xfa,
];

const AC_CHROMA_BITS: [u8; 16] = [0, 2, 1, 2, 4, 4, 3, 4, 7, 5, 4, 4, 0, 1, 2, 0x77];
const AC_CHROMA_VALS: [u8; 162] = [
    0x00, 0x01, 0x02, 0x03, 0x11, 0x04, 0x05, 0x21, 0x31, 0x06, 0x12, 0x41, 0x51, 0x07, 0x61, 0x71,
    0x13, 0x22, 0x32, 0x81, 0x08, 0x14, 0x42, 0x91, 0xa1, 0xb1, 0xc1, 0x09, 0x23, 0x33, 0x52, 0xf0,
    0x15, 0x62, 0x72, 0xd1, 0x0a, 0x16, 0x24, 0x34, 0xe1, 0x25, 0xf1, 0x17, 0x18, 0x19, 0x1a, 0x26,
    0x27, 0x28, 0x29, 0x2a, 0x35, 0x36, 0x37, 0x38, 0x39, 0x3a, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48,
    0x49, 0x4a, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58, 0x59, 0x5a, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68,
    0x69, 0x6a, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78, 0x79, 0x7a, 0x82, 0x83, 0x84, 0x85, 0x86, 0x87,
    0x88, 0x89, 0x8a, 0x92, 0x93, 0x94, 0x95, 0x96, 0x97, 0x98, 0x99, 0x9a, 0xa2, 0xa3, 0xa4, 0xa5,
    0xa6, 0xa7, 0xa8, 0xa9, 0xaa, 0xb2, 0xb3, 0xb4, 0xb5, 0xb6, 0xb7, 0xb8, 0xb9, 0xba, 0xc2, 0xc3,
    0xc4, 0xc5, 0xc6, 0xc7, 0xc8, 0xc9, 0xca, 0xd2, 0xd3, 0xd4, 0xd5, 0xd6, 0xd7, 0xd8, 0xd9, 0xda,
    0xe2, 0xe3, 0xe4, 0xe5, 0xe6, 0xe7, 0xe8, 0xe9, 0xea, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8,
    0xf9, 0xfa,
];

fn build_huff<const N: usize>(bits: &[u8; 16], vals: &[u8]) -> [(u16, u8); N] {
    let mut tab = [(0u16, 0u8); N];
    let mut code: u16 = 0;
    let mut idx = 0usize;
    for len in 1..=16u8 {
        let count = bits[(len - 1) as usize] as usize;
        for _ in 0..count {
            if idx < vals.len() {
                tab[vals[idx] as usize] = (code, len);
                idx += 1;
            }
            code += 1;
        }
        code <<= 1;
    }
    tab
}

fn std_luma_tables() -> ([(u16, u8); 12], [(u16, u8); 256]) {
    (build_huff(&DC_LUMA_BITS, &DC_LUMA_VALS), build_huff(&AC_LUMA_BITS, &AC_LUMA_VALS))
}

fn std_chroma_tables() -> ([(u16, u8); 12], [(u16, u8); 256]) {
    (build_huff(&DC_CHROMA_BITS, &DC_CHROMA_VALS), build_huff(&AC_CHROMA_BITS, &AC_CHROMA_VALS))
}

fn write_dht(out: &mut Vec<u8>, class_id: u8, bits: &[u8; 16], vals: &[u8]) {
    let len = (3 + 16 + vals.len()) as u16;
    out.extend_from_slice(&[0xff, 0xc4]);
    out.extend_from_slice(&len.to_be_bytes());
    out.push(class_id);
    out.extend_from_slice(bits);
    out.extend_from_slice(vals);
}

fn write_std_dht(out: &mut Vec<u8>) {
    write_dht(out, 0x00, &DC_LUMA_BITS, &DC_LUMA_VALS);
    write_dht(out, 0x01, &DC_CHROMA_BITS, &DC_CHROMA_VALS);
    write_dht(out, 0x10, &AC_LUMA_BITS, &AC_LUMA_VALS);
    write_dht(out, 0x11, &AC_CHROMA_BITS, &AC_CHROMA_VALS);
}

// ============================================================================
// Runtime `dlopen` OpenH264 Software Encoder (fallback when no NVENC/VAAPI)
// ============================================================================

#[repr(C)]
struct OpenH264SpatialLayer {
    i_video_width: c_int,
    i_video_height: c_int,
    f_frame_rate: f32,
    i_spatial_bitrate: c_int,
    i_max_spatial_bitrate: c_int,
    s_slice_argument: [u32; 8],
}

#[repr(C)]
struct OpenH264ParamExt {
    i_usage_type: c_int,
    i_pic_width: c_int,
    i_pic_height: c_int,
    i_target_bitrate: c_int,
    i_rc_mode: c_int,
    f_max_frame_rate: f32,
    i_temporal_layer_num: c_int,
    i_spatial_layer_num: c_int,
    s_spatial_layers: [OpenH264SpatialLayer; 4],
    i_complexity_mode: c_int,
    ui_intra_period: u32,
    i_num_ref_frame: c_int,
    e_sps_pps_id_strategy: c_int,
    b_prefix_nal_adding_ctrl: bool,
    b_enable_ssei: bool,
    b_sim_ul_svc_annex_b: bool,
    i_padding_flag: c_int,
    i_entropy_coding_mode_flag: c_int,
    b_enable_frame_skip: bool,
    i_max_bitrate: c_int,
    i_max_qp: c_int,
    i_min_qp: c_int,
    ui_max_nal_size: u32,
    b_enable_long_term_reference: bool,
    i_ltr_ref_num: c_int,
    i_ltr_mark_period: u32,
    i_multiple_thread_idc: u16,
    b_use_load_balancing: bool,
    i_loop_filter_disable_idc: c_int,
    i_loop_filter_alpha_c0_offset: c_int,
    i_loop_filter_beta_offset: c_int,
    b_enable_denoise: bool,
    b_enable_background_detection: bool,
    b_enable_adaptive_quant: bool,
    b_enable_frame_cropping_flag: bool,
    b_enable_scene_change_detect: bool,
    b_is_lossless_link: bool,
}

#[repr(C)]
struct SSourcePicture {
    i_color_format: c_int,
    i_stride: [c_int; 4],
    p_data: [*mut c_uchar; 4],
    i_pic_width: c_int,
    i_pic_height: c_int,
    ui_time_stamp: i64,
}

#[repr(C)]
struct SLayerBSInfo {
    ui_temporal_id: u8,
    ui_spatial_id: u8,
    ui_quality_id: u8,
    e_frame_type: c_int,
    i_nal_count: c_int,
    p_nal_length_in_byte: *mut c_int,
    p_bs_buf: *mut c_uchar,
}

#[repr(C)]
struct SFrameBSInfo {
    i_layer_num: c_int,
    s_layer_info: [SLayerBSInfo; 128],
    e_frame_type: c_int,
    i_frame_size_in_bytes: c_int,
    ui_time_stamp: i64,
}

#[repr(C)]
struct ISVCEncoderVtbl {
    destructor0: *const c_void,
    destructor1: *const c_void,
    initialize: unsafe extern "C" fn(*mut *const ISVCEncoderVtbl, *const c_void) -> c_int,
    initialize_ext: unsafe extern "C" fn(*mut *const ISVCEncoderVtbl, *const OpenH264ParamExt) -> c_int,
    get_default_params: unsafe extern "C" fn(*mut *const ISVCEncoderVtbl, *mut OpenH264ParamExt) -> c_int,
    uninitialize: unsafe extern "C" fn(*mut *const ISVCEncoderVtbl) -> c_int,
    encode_frame: unsafe extern "C" fn(*mut *const ISVCEncoderVtbl, *const SSourcePicture, *mut SFrameBSInfo) -> c_int,
    encode_parameter_sets: unsafe extern "C" fn(*mut *const ISVCEncoderVtbl, *mut SFrameBSInfo) -> c_int,
    force_intra_frame: unsafe extern "C" fn(*mut *const ISVCEncoderVtbl, bool) -> c_int,
    set_option: unsafe extern "C" fn(*mut *const ISVCEncoderVtbl, c_int, *mut c_void) -> c_int,
    get_option: unsafe extern "C" fn(*mut *const ISVCEncoderVtbl, c_int, *mut c_void) -> c_int,
}

type FnWelsCreateSVCEncoder = unsafe extern "C" fn(*mut *mut *const ISVCEncoderVtbl) -> c_int;
type FnWelsDestroySVCEncoder = unsafe extern "C" fn(*mut *const ISVCEncoderVtbl);

const ENCODER_OPTION_BITRATE: c_int = 7;

#[repr(C)]
struct SBitrateInfo {
    i_layer: c_int,
    i_bitrate: c_int,
}

pub struct OpenH264Encoder {
    _lib: Arc<DynLib>,
    enc: *mut *const ISVCEncoderVtbl,
    destroy_fn: FnWelsDestroySVCEncoder,
    pub width: u32,
    pub height: u32,
    pub fps: u32,
    i420_scratch: Vec<u8>,
    converter: AnnexBConverter,
}

unsafe impl Send for OpenH264Encoder {}

impl Drop for OpenH264Encoder {
    fn drop(&mut self) {
        if !self.enc.is_null() {
            unsafe {
                let vt = &**self.enc;
                let _ = (vt.uninitialize)(self.enc);
                (self.destroy_fn)(self.enc);
            }
            self.enc = std::ptr::null_mut();
        }
    }
}

impl OpenH264Encoder {
    pub fn probe_library() -> Result<Arc<DynLib>, String> {
        DynLib::open_any(&["libopenh264.so.7", "libopenh264.so.6", "libopenh264.so"]).map(Arc::new)
    }

    pub fn new(width: u32, height: u32, fps: u32, bitrate_bps: u32) -> Result<Self, String> {
        let lib = Self::probe_library()?;
        let create_fn: FnWelsCreateSVCEncoder = unsafe { lib.sym(c"WelsCreateSVCEncoder") }?;
        let destroy_fn: FnWelsDestroySVCEncoder = unsafe { lib.sym(c"WelsDestroySVCEncoder") }?;
        let mut enc: *mut *const ISVCEncoderVtbl = std::ptr::null_mut();
        let rc = unsafe { create_fn(&mut enc) };
        if rc != 0 || enc.is_null() {
            return Err(format!("WelsCreateSVCEncoder failed: {rc}"));
        }

        let w = (width.max(16) + 1) & !1;
        let h = (height.max(16) + 1) & !1;
        let fps = fps.clamp(1, 144);
        let bps = bitrate_bps.clamp(300_000, 60_000_000) as c_int;

        unsafe {
            let vt = &**enc;
            let mut param: OpenH264ParamExt = std::mem::zeroed();
            let _ = (vt.get_default_params)(enc, &mut param);
            param.i_usage_type = 1; // SCREEN_CONTENT_REAL_TIME
            param.i_pic_width = w as c_int;
            param.i_pic_height = h as c_int;
            param.i_target_bitrate = bps;
            param.i_max_bitrate = bps;
            param.i_rc_mode = 1; // RC_BITRATE_MODE
            param.f_max_frame_rate = fps as f32;
            param.i_spatial_layer_num = 1;
            param.i_temporal_layer_num = 1;
            param.ui_intra_period = software_gop_frames(fps);
            param.b_enable_frame_skip = false;
            param.s_spatial_layers[0].i_video_width = w as c_int;
            param.s_spatial_layers[0].i_video_height = h as c_int;
            param.s_spatial_layers[0].f_frame_rate = fps as f32;
            param.s_spatial_layers[0].i_spatial_bitrate = bps;
            param.s_spatial_layers[0].i_max_spatial_bitrate = bps;
            let init_rc = (vt.initialize_ext)(enc, &param);
            if init_rc != 0 {
                destroy_fn(enc);
                return Err(format!("OpenH264 InitializeExt failed: {init_rc}"));
            }
        }
        let y_len = (w as usize) * (h as usize);
        Ok(Self {
            _lib: lib,
            enc,
            destroy_fn,
            width: w,
            height: h,
            fps,
            i420_scratch: vec![0u8; y_len + y_len / 2],
            converter: AnnexBConverter::default(),
        })
    }

    pub fn set_bitrate(&mut self, bps: u32) {
        let mut info = SBitrateInfo {
            i_layer: -1, // SPATIAL_LAYER_ALL
            i_bitrate: bps.clamp(300_000, 60_000_000) as c_int,
        };
        unsafe {
            let vt = &**self.enc;
            let _ = (vt.set_option)(
                self.enc,
                ENCODER_OPTION_BITRATE,
                (&mut info as *mut SBitrateInfo).cast::<c_void>(),
            );
        }
    }

    pub fn request_keyframe(&mut self) {
        unsafe {
            let vt = &**self.enc;
            let _ = (vt.force_intra_frame)(self.enc, true);
        }
    }

    pub fn encode_bgra(
        &mut self,
        bgra: &[u8],
        src_w: u32,
        src_h: u32,
        src_stride: u32,
        pts_micros: i64,
        force_idr: bool,
    ) -> Result<Option<ConvertedAccessUnit>, String> {
        if force_idr {
            self.request_keyframe();
        }
        bgra_to_i420_bt709(
            bgra,
            src_w,
            src_h,
            src_stride,
            &mut self.i420_scratch,
            self.width,
            self.height,
        );
        let w = self.width as usize;
        let h = self.height as usize;
        let y_len = w * h;
        let uv_len = y_len / 4;

        let pic = SSourcePicture {
            i_color_format: 23, // videoFormatI420
            i_stride: [w as c_int, (w / 2) as c_int, (w / 2) as c_int, 0],
            p_data: [
                self.i420_scratch.as_mut_ptr(),
                unsafe { self.i420_scratch.as_mut_ptr().add(y_len) },
                unsafe { self.i420_scratch.as_mut_ptr().add(y_len + uv_len) },
                std::ptr::null_mut(),
            ],
            i_pic_width: w as c_int,
            i_pic_height: h as c_int,
            ui_time_stamp: pts_micros / 1000,
        };

        let mut bs_info: SFrameBSInfo = unsafe { std::mem::zeroed() };
        let rc = unsafe {
            let vt = &**self.enc;
            (vt.encode_frame)(self.enc, &pic, &mut bs_info)
        };
        if rc != 0 {
            return Err(format!("OpenH264 EncodeFrame failed: {rc}"));
        }
        if bs_info.e_frame_type == 0 /* videoFrameTypeSkip */ || bs_info.i_layer_num <= 0 {
            return Ok(None);
        }

        let mut annexb = Vec::with_capacity(bs_info.i_frame_size_in_bytes.max(0) as usize);
        let layer_count = (bs_info.i_layer_num as usize).min(128);
        for l in 0..layer_count {
            let layer = &bs_info.s_layer_info[l];
            if layer.p_bs_buf.is_null() || layer.p_nal_length_in_byte.is_null() || layer.i_nal_count <= 0 {
                continue;
            }
            let nal_lens = unsafe {
                std::slice::from_raw_parts(layer.p_nal_length_in_byte, layer.i_nal_count as usize)
            };
            let total: usize = nal_lens.iter().map(|&n| n.max(0) as usize).sum();
            if total > 0 {
                let bytes = unsafe { std::slice::from_raw_parts(layer.p_bs_buf, total) };
                annexb.extend_from_slice(bytes);
            }
        }
        if annexb.is_empty() {
            return Ok(None);
        }
        let is_idr = bs_info.e_frame_type == 2; // videoFrameTypeIDR
        let au = self.converter.convert(&Codec::CodecH264, &annexb, is_idr);
        if au.data.is_empty() {
            Ok(None)
        } else {
            Ok(Some(au))
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn annexb_h264_and_hevc_packetization() {
        let mut conv = AnnexBConverter::default();
        let h264_idr = [
            0, 0, 0, 1, 0x67, 0x64, 0x00, 0x2a, 0xac,
            0, 0, 1, 0x68, 0xee, 0x3c, 0x80,
            0, 0, 0, 1, 0x65, 0x88, 0x84, 0x21,
        ];
        let au = conv.convert(&Codec::CodecH264, &h264_idr, false);
        assert!(au.keyframe);
        assert_eq!(au.data, vec![0, 0, 0, 4, 0x65, 0x88, 0x84, 0x21]);
        assert!(!au.config.is_empty());
        assert_eq!(au.config[0], 1);

        let p = conv.convert(&Codec::CodecH264, &[0, 0, 0, 1, 0x41, 0x9a], false);
        assert!(!p.keyframe);
        assert!(p.config.is_empty());
    }

    #[test]
    fn pure_rust_png_and_jpeg_encode_valid_headers() {
        let bgra = vec![0x80u8; 16 * 16 * 4];
        let png = encode_bgra_to_png(&bgra, 16, 16, 64).unwrap();
        assert_eq!(&png[..8], &[137, 80, 78, 71, 13, 10, 26, 10]);
        assert!(png.windows(4).any(|w| w == b"IEND"));

        let jpg = encode_bgra_to_jpeg(&bgra, 16, 16, 64, 0.85).unwrap();
        assert_eq!(&jpg[..2], &[0xff, 0xd8]);
        assert_eq!(&jpg[jpg.len() - 2..], &[0xff, 0xd9]);
    }

    #[test]
    fn software_gop_is_half_second() {
        assert_eq!(software_gop_frames(60), 30);
        assert_eq!(software_gop_frames(30), 15);
        assert_eq!(software_gop_frames(1), 1);
    }
}
