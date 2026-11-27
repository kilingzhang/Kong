use crate::mygo::Error;
use std::sync::atomic::AtomicBool;
use windows::core::Interface;
use windows::Win32::Foundation::{GlobalFree, HGLOBAL, RPC_E_CHANGED_MODE, S_FALSE, S_OK};
use windows::Win32::Graphics::Imaging::{
    CLSID_WICImagingFactory, GUID_ContainerFormatJpeg, GUID_ContainerFormatPng,
    GUID_WICPixelFormat32bppBGRA, IWICBitmapFrameEncode, IWICImagingFactory,
    WICBitmapDitherTypeNone, WICBitmapEncoderNoCache, WICBitmapPaletteTypeCustom,
    WICDecodeMetadataCacheOnDemand,
};
use windows::Win32::System::Com::StructuredStorage::{CreateStreamOnHGlobal, GetHGlobalFromStream};
use windows::Win32::System::Com::{
    CoCreateInstance, CoInitializeEx, IStream, CLSCTX_INPROC_SERVER, COINIT_MULTITHREADED,
};
use windows::Win32::System::Memory::{GlobalLock, GlobalSize, GlobalUnlock};

pub fn ensure_com() {
    unsafe {
        let hr = CoInitializeEx(None, COINIT_MULTITHREADED);
        if hr != S_OK && hr != S_FALSE && hr != RPC_E_CHANGED_MODE {
            let _ = hr;
        }
    }
}

unsafe fn wic_factory() -> Result<IWICImagingFactory, Error> {
    ensure_com();
    CoCreateInstance(&CLSID_WICImagingFactory, None, CLSCTX_INPROC_SERVER)
        .map_err(|e| Error::other(format!("WIC factory: {e}")))
}

unsafe fn read_stream_bytes(stream: &IStream) -> Result<Vec<u8>, Error> {
    let hglobal: HGLOBAL =
        GetHGlobalFromStream(stream).map_err(|e| Error::other(format!("GetHGlobalFromStream: {e}")))?;
    let size = GlobalSize(hglobal);
    if size == 0 {
        return Ok(Vec::new());
    }
    let ptr = GlobalLock(hglobal) as *const u8;
    if ptr.is_null() {
        return Err(Error::other("GlobalLock failed"));
    }
    let bytes = std::slice::from_raw_parts(ptr, size).to_vec();
    let _ = GlobalUnlock(hglobal);
    let _ = GlobalFree; // Owned by CreateStreamOnHGlobal(..., true)
    Ok(bytes)
}

pub fn encode_bgra(
    bgra: &[u8],
    width: u32,
    height: u32,
    stride: u32,
    container: windows::core::GUID,
) -> Result<Vec<u8>, Error> {
    if width == 0 || height == 0 || bgra.len() < (stride as usize) * (height as usize) {
        return Err(Error::other("invalid image dimensions for WIC encode"));
    }
    static _WARNED: AtomicBool = AtomicBool::new(false);
    unsafe {
        let factory = wic_factory()?;
        let stream = CreateStreamOnHGlobal(HGLOBAL::default(), true)
            .map_err(|e| Error::other(format!("CreateStreamOnHGlobal: {e}")))?;
        let encoder = factory
            .CreateEncoder(&container, std::ptr::null())
            .map_err(|e| Error::other(format!("CreateEncoder: {e}")))?;
        encoder
            .Initialize(&stream, WICBitmapEncoderNoCache)
            .map_err(|e| Error::other(format!("Encoder::Initialize: {e}")))?;
        let mut frame: Option<IWICBitmapFrameEncode> = None;
        let mut props = None;
        encoder
            .CreateNewFrame(&mut frame, &mut props)
            .map_err(|e| Error::other(format!("CreateNewFrame: {e}")))?;
        let frame = frame.ok_or_else(|| Error::other("CreateNewFrame returned null"))?;
        frame
            .Initialize(props.as_ref())
            .map_err(|e| Error::other(format!("Frame::Initialize: {e}")))?;
        frame
            .SetSize(width, height)
            .map_err(|e| Error::other(format!("SetSize: {e}")))?;
        let mut fmt = GUID_WICPixelFormat32bppBGRA;
        frame
            .SetPixelFormat(&mut fmt)
            .map_err(|e| Error::other(format!("SetPixelFormat: {e}")))?;
        if fmt != GUID_WICPixelFormat32bppBGRA {
            let src = factory
                .CreateBitmapFromMemory(width, height, &GUID_WICPixelFormat32bppBGRA, stride, bgra)
                .map_err(|e| Error::other(format!("CreateBitmapFromMemory: {e}")))?;
            let conv = factory
                .CreateFormatConverter()
                .map_err(|e| Error::other(format!("CreateFormatConverter: {e}")))?;
            conv.Initialize(
                &src,
                &fmt,
                WICBitmapDitherTypeNone,
                None,
                0.0,
                WICBitmapPaletteTypeCustom,
            )
            .map_err(|e| Error::other(format!("FormatConverter::Initialize: {e}")))?;
            frame
                .WriteSource(&conv, std::ptr::null())
                .map_err(|e| Error::other(format!("WriteSource: {e}")))?;
        } else {
            let row_bytes = (width * 4) as usize;
            if stride as usize == row_bytes {
                frame
                    .WritePixels(height, stride, &bgra[..(row_bytes * height as usize)])
                    .map_err(|e| Error::other(format!("WritePixels: {e}")))?;
            } else {
                let mut tight = Vec::with_capacity(row_bytes * height as usize);
                for y in 0..height as usize {
                    let off = y * stride as usize;
                    tight.extend_from_slice(&bgra[off..off + row_bytes]);
                }
                frame
                    .WritePixels(height, row_bytes as u32, &tight)
                    .map_err(|e| Error::other(format!("WritePixels: {e}")))?;
            }
        }
        frame
            .Commit()
            .map_err(|e| Error::other(format!("Frame::Commit: {e}")))?;
        encoder
            .Commit()
            .map_err(|e| Error::other(format!("Encoder::Commit: {e}")))?;
        read_stream_bytes(&stream)
    }
}

pub fn encode_bgra_to_jpeg(
    bgra: &[u8],
    width: u32,
    height: u32,
    stride: u32,
) -> Result<Vec<u8>, Error> {
    encode_bgra(bgra, width, height, stride, GUID_ContainerFormatJpeg)
}

pub fn encode_bgra_to_png(
    bgra: &[u8],
    width: u32,
    height: u32,
    stride: u32,
) -> Result<Vec<u8>, Error> {
    encode_bgra(bgra, width, height, stride, GUID_ContainerFormatPng)
}

pub fn decode_image_to_bgra(bytes: &[u8]) -> Result<(Vec<u8>, u32, u32), Error> {
    if bytes.is_empty() {
        return Err(Error::other("empty image payload"));
    }
    unsafe {
        let factory = wic_factory()?;
        let wic_stream = factory
            .CreateStream()
            .map_err(|e| Error::other(format!("CreateStream: {e}")))?;
        wic_stream
            .InitializeFromMemory(bytes)
            .map_err(|e| Error::other(format!("InitializeFromMemory: {e}")))?;
        let base_stream: IStream = wic_stream
            .cast()
            .map_err(|e| Error::other(format!("IStream cast: {e}")))?;
        let decoder = factory
            .CreateDecoderFromStream(&base_stream, std::ptr::null(), WICDecodeMetadataCacheOnDemand)
            .map_err(|e| Error::other(format!("CreateDecoderFromStream: {e}")))?;
        let frame = decoder
            .GetFrame(0)
            .map_err(|e| Error::other(format!("GetFrame: {e}")))?;
        let mut w = 0u32;
        let mut h = 0u32;
        frame
            .GetSize(&mut w, &mut h)
            .map_err(|e| Error::other(format!("GetSize: {e}")))?;
        if w == 0 || h == 0 || w > 16384 || h > 16384 {
            return Err(Error::other("decoded image dimensions out of range"));
        }
        let conv = factory
            .CreateFormatConverter()
            .map_err(|e| Error::other(format!("CreateFormatConverter: {e}")))?;
        conv.Initialize(
            &frame,
            &GUID_WICPixelFormat32bppBGRA,
            WICBitmapDitherTypeNone,
            None,
            0.0,
            WICBitmapPaletteTypeCustom,
        )
        .map_err(|e| Error::other(format!("FormatConverter::Initialize: {e}")))?;
        let stride = w * 4;
        let mut out = vec![0u8; (stride as usize) * (h as usize)];
        conv.CopyPixels(std::ptr::null(), stride, &mut out)
            .map_err(|e| Error::other(format!("CopyPixels: {e}")))?;
        Ok((out, w, h))
    }
}
