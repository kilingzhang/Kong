use crate::mygo::{ClipboardSnapshot, Error};
use crate::win_wic::{decode_image_to_bgra, encode_bgra_to_png};
use std::sync::atomic::{AtomicI64, Ordering};
use std::time::Duration;

use windows::core::w;
use windows::Win32::Foundation::{HANDLE, HGLOBAL};
use windows::Win32::Graphics::Gdi::{BITMAPINFOHEADER, BI_RGB};
use windows::Win32::System::DataExchange::{
    CloseClipboard, EmptyClipboard, GetClipboardData, GetClipboardSequenceNumber,
    IsClipboardFormatAvailable, OpenClipboard, RegisterClipboardFormatW, SetClipboardData,
};
use windows::Win32::System::Memory::{
    GlobalAlloc, GlobalLock, GlobalSize, GlobalUnlock, GMEM_MOVEABLE,
};

const CF_DIB: u32 = 8;
const CF_UNICODETEXT: u32 = 13;
const MAX_CLIP_TEXT_BYTES: usize = 262_144;
const MAX_CLIP_IMAGE_BYTES: usize = 4_194_304;

pub struct ClipboardManager {
    last_written_seq: AtomicI64,
}

impl Default for ClipboardManager {
    fn default() -> Self {
        Self {
            last_written_seq: AtomicI64::new(-1),
        }
    }
}

fn open_clipboard_retry() -> bool {
    for attempt in 0..6 {
        if unsafe { OpenClipboard(None) }.is_ok() {
            return true;
        }
        if attempt < 5 {
            std::thread::sleep(Duration::from_millis(10));
        }
    }
    false
}

unsafe fn alloc_global_copy(bytes: &[u8]) -> Result<HANDLE, Error> {
    let hglobal: HGLOBAL = GlobalAlloc(GMEM_MOVEABLE, bytes.len())
        .map_err(|e| Error::other(format!("GlobalAlloc: {e}")))?;
    let ptr = GlobalLock(hglobal) as *mut u8;
    if ptr.is_null() {
        return Err(Error::other("GlobalLock failed"));
    }
    std::ptr::copy_nonoverlapping(bytes.as_ptr(), ptr, bytes.len());
    let _ = GlobalUnlock(hglobal);
    Ok(HANDLE(hglobal.0))
}

unsafe fn dib_to_png(dib: &[u8]) -> Option<Vec<u8>> {
    if dib.len() < std::mem::size_of::<BITMAPINFOHEADER>() {
        return None;
    }
    let hdr = std::ptr::read_unaligned(dib.as_ptr() as *const BITMAPINFOHEADER);
    let hdr_size = hdr.biSize as usize;
    if hdr_size < std::mem::size_of::<BITMAPINFOHEADER>() || hdr_size > dib.len() {
        return None;
    }
    let w = hdr.biWidth;
    let h_signed = hdr.biHeight;
    if w <= 0 || h_signed == 0 || hdr.biBitCount != 32 && hdr.biBitCount != 24 {
        return None;
    }
    if hdr.biCompression != BI_RGB.0 && hdr.biCompression != 3 /* BI_BITFIELDS */ {
        return None;
    }
    let w_u = w as u32;
    let h_u = h_signed.unsigned_abs();
    if w_u > 8192 || h_u > 8192 {
        return None;
    }
    let mask_bytes = if hdr.biCompression == 3 && hdr_size == 40 { 12 } else { 0 };
    let px_offset = hdr_size + mask_bytes;
    let bpp = (hdr.biBitCount / 8) as usize;
    let src_stride = ((w_u as usize * bpp + 3) / 4) * 4;
    if dib.len() < px_offset + src_stride * h_u as usize {
        return None;
    }
    let src = &dib[px_offset..];
    let dst_stride = (w_u as usize) * 4;
    let mut bgra = vec![0u8; dst_stride * h_u as usize];
    let bottom_up = h_signed > 0;
    for y in 0..h_u as usize {
        let src_y = if bottom_up { h_u as usize - 1 - y } else { y };
        let src_row = &src[src_y * src_stride..src_y * src_stride + (w_u as usize) * bpp];
        let dst_row = &mut bgra[y * dst_stride..(y + 1) * dst_stride];
        if bpp == 4 {
            dst_row.copy_from_slice(src_row);
            for px in dst_row.chunks_exact_mut(4) {
                if px[3] == 0 {
                    px[3] = 255;
                }
            }
        } else {
            for x in 0..w_u as usize {
                dst_row[x * 4] = src_row[x * 3];
                dst_row[x * 4 + 1] = src_row[x * 3 + 1];
                dst_row[x * 4 + 2] = src_row[x * 3 + 2];
                dst_row[x * 4 + 3] = 255;
            }
        }
    }
    encode_bgra_to_png(&bgra, w_u, h_u, dst_stride as u32).ok()
}

fn truncate_utf8_bytes(mut s: String, limit: usize) -> String {
    if s.len() <= limit {
        return s;
    }
    let mut end = limit;
    while end > 0 && !s.is_char_boundary(end) {
        end -= 1;
    }
    s.truncate(end);
    s
}

impl ClipboardManager {
    pub fn get(&self, last_change_count: i64) -> Result<ClipboardSnapshot, Error> {
        let count = unsafe { GetClipboardSequenceNumber() } as i64;
        if last_change_count >= 0
            && (count == last_change_count || count == self.last_written_seq.load(Ordering::Relaxed))
        {
            return Ok(ClipboardSnapshot {
                change_count: count,
                changed: false,
                text: String::new(),
                image_png: Vec::new(),
            });
        }
        if !open_clipboard_retry() {
            return Ok(ClipboardSnapshot {
                change_count: count,
                changed: false,
                text: String::new(),
                image_png: Vec::new(),
            });
        }

        let mut text = String::new();
        let mut image_png = Vec::new();
        unsafe {
            if IsClipboardFormatAvailable(CF_UNICODETEXT).is_ok() {
                if let Ok(h) = GetClipboardData(CF_UNICODETEXT) {
                    let hg = HGLOBAL(h.0);
                    let size = GlobalSize(hg);
                    let ptr = GlobalLock(hg) as *const u16;
                    if !ptr.is_null() && size >= 2 {
                        let u16_slice = std::slice::from_raw_parts(ptr, size / 2);
                        let end = u16_slice.iter().position(|&c| c == 0).unwrap_or(u16_slice.len());
                        text = truncate_utf8_bytes(
                            String::from_utf16_lossy(&u16_slice[..end]),
                            MAX_CLIP_TEXT_BYTES,
                        );
                        let _ = GlobalUnlock(hg);
                    }
                }
            }
            if text.is_empty() {
                let png_fmt = RegisterClipboardFormatW(w!("PNG"));
                if png_fmt != 0 && IsClipboardFormatAvailable(png_fmt).is_ok() {
                    if let Ok(h) = GetClipboardData(png_fmt) {
                        let hg = HGLOBAL(h.0);
                        let size = GlobalSize(hg);
                        let ptr = GlobalLock(hg) as *const u8;
                        if !ptr.is_null() && size > 0 && size <= MAX_CLIP_IMAGE_BYTES {
                            image_png = std::slice::from_raw_parts(ptr, size).to_vec();
                        }
                        if !ptr.is_null() {
                            let _ = GlobalUnlock(hg);
                        }
                    }
                }
                if image_png.is_empty() && IsClipboardFormatAvailable(CF_DIB).is_ok() {
                    if let Ok(h) = GetClipboardData(CF_DIB) {
                        let hg = HGLOBAL(h.0);
                        let size = GlobalSize(hg);
                        let ptr = GlobalLock(hg) as *const u8;
                        if !ptr.is_null() && size > 0 && size <= 32 * 1024 * 1024 {
                            let dib = std::slice::from_raw_parts(ptr, size);
                            if let Some(png) = dib_to_png(dib) {
                                if png.len() <= MAX_CLIP_IMAGE_BYTES {
                                    image_png = png;
                                }
                            }
                        }
                        if !ptr.is_null() {
                            let _ = GlobalUnlock(hg);
                        }
                    }
                }
            }
            let _ = CloseClipboard();
        }
        Ok(ClipboardSnapshot {
            change_count: count,
            changed: true,
            text,
            image_png,
        })
    }

    pub fn set_text(&self, text: String) -> Result<(), Error> {
        let bounded = truncate_utf8_bytes(text, MAX_CLIP_TEXT_BYTES);
        let mut utf16: Vec<u16> = bounded.encode_utf16().collect();
        utf16.push(0);
        let bytes = unsafe {
            std::slice::from_raw_parts(utf16.as_ptr() as *const u8, utf16.len() * 2)
        };
        if !open_clipboard_retry() {
            return Err(Error::other("OpenClipboard failed"));
        }
        unsafe {
            let _ = EmptyClipboard();
            let handle = match alloc_global_copy(bytes) {
                Ok(h) => h,
                Err(e) => {
                    let _ = CloseClipboard();
                    return Err(e);
                }
            };
            let res = SetClipboardData(CF_UNICODETEXT, Some(handle));
            let _ = CloseClipboard();
            if res.is_err() {
                return Err(Error::other("SetClipboardData CF_UNICODETEXT failed"));
            }
            self.last_written_seq
                .store(GetClipboardSequenceNumber() as i64, Ordering::Relaxed);
        }
        Ok(())
    }

    pub fn set_image(&self, png: Vec<u8>) -> Result<(), Error> {
        if png.is_empty() || png.len() > MAX_CLIP_IMAGE_BYTES {
            return Ok(());
        }
        let (bgra, w, h) = decode_image_to_bgra(&png)?;
        let hdr_size = std::mem::size_of::<BITMAPINFOHEADER>();
        let row_bytes = (w as usize) * 4;
        let mut dib = vec![0u8; hdr_size + row_bytes * h as usize];
        let hdr = BITMAPINFOHEADER {
            biSize: hdr_size as u32,
            biWidth: w as i32,
            biHeight: h as i32, // bottom-up
            biPlanes: 1,
            biBitCount: 32,
            biCompression: BI_RGB.0,
            biSizeImage: (row_bytes * h as usize) as u32,
            ..Default::default()
        };
        unsafe {
            std::ptr::write_unaligned(dib.as_mut_ptr() as *mut BITMAPINFOHEADER, hdr);
        }
        for y in 0..h as usize {
            let src_y = h as usize - 1 - y;
            let dst_off = hdr_size + y * row_bytes;
            let src_off = src_y * row_bytes;
            dib[dst_off..dst_off + row_bytes].copy_from_slice(&bgra[src_off..src_off + row_bytes]);
        }

        if !open_clipboard_retry() {
            return Err(Error::other("OpenClipboard failed"));
        }
        unsafe {
            let _ = EmptyClipboard();
            let dib_h = alloc_global_copy(&dib);
            if let Ok(h_dib) = dib_h {
                let _ = SetClipboardData(CF_DIB, Some(h_dib));
            }
            let png_fmt = RegisterClipboardFormatW(w!("PNG"));
            if png_fmt != 0 {
                if let Ok(h_png) = alloc_global_copy(&png) {
                    let _ = SetClipboardData(png_fmt, Some(h_png));
                }
            }
            let _ = CloseClipboard();
            self.last_written_seq
                .store(GetClipboardSequenceNumber() as i64, Ordering::Relaxed);
        }
        Ok(())
    }
}
