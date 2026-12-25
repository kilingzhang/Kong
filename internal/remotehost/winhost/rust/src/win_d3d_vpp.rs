//! D3D11 VideoProcessor GPU zero-copy color-space conversion and scaling.
//! Converts DXGI desktop textures (`B8G8R8A8_UNORM`, `R10G10B10A2_UNORM`,
//! `R16G16B16A16_FLOAT`) in GPU VRAM directly to `NV12`, `AYUV`, `BGRA`, or
//! `P010` without CPU staging readbacks.

use crate::mygo::Error;
use std::ffi::c_void;
use std::mem::ManuallyDrop;

use windows::core::Interface;
use windows::Win32::Foundation::RECT;
use windows::Win32::Graphics::Direct3D::{
    D3D_DRIVER_TYPE_HARDWARE, D3D_FEATURE_LEVEL_10_0, D3D_FEATURE_LEVEL_10_1,
    D3D_FEATURE_LEVEL_11_0, D3D_FEATURE_LEVEL_11_1,
};
use windows::Win32::Graphics::Direct3D10::ID3D10Multithread;
use windows::Win32::Graphics::Direct3D11::{
    D3D11CreateDevice, ID3D11Device, ID3D11DeviceContext, ID3D11Resource, ID3D11Texture2D,
    ID3D11VideoContext, ID3D11VideoContext1, ID3D11VideoDevice, ID3D11VideoProcessor,
    ID3D11VideoProcessorEnumerator, ID3D11VideoProcessorEnumerator1, ID3D11VideoProcessorInputView,
    ID3D11VideoProcessorOutputView, D3D11_BIND_RENDER_TARGET, D3D11_BIND_SHADER_RESOURCE,
    D3D11_BIND_VIDEO_ENCODER, D3D11_CREATE_DEVICE_BGRA_SUPPORT,
    D3D11_CREATE_DEVICE_VIDEO_SUPPORT, D3D11_SDK_VERSION, D3D11_TEX2D_VPIV, D3D11_TEX2D_VPOV,
    D3D11_TEXTURE2D_DESC, D3D11_USAGE_DEFAULT, D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE,
    D3D11_VIDEO_PROCESSOR_COLOR_SPACE, D3D11_VIDEO_PROCESSOR_CONTENT_DESC,
    D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC, D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC_0,
    D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC, D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC_0,
    D3D11_VIDEO_PROCESSOR_STREAM, D3D11_VIDEO_USAGE_OPTIMAL_SPEED,
    D3D11_VPIV_DIMENSION_TEXTURE2D, D3D11_VPOV_DIMENSION_TEXTURE2D,
};
use windows::Win32::Graphics::Dxgi::Common::{
    DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709, DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020,
    DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709, DXGI_COLOR_SPACE_TYPE,
    DXGI_COLOR_SPACE_YCBCR_FULL_G22_LEFT_P709, DXGI_COLOR_SPACE_YCBCR_STUDIO_G2084_LEFT_P2020,
    DXGI_FORMAT, DXGI_FORMAT_AYUV, DXGI_FORMAT_B8G8R8A8_UNORM, DXGI_FORMAT_NV12,
    DXGI_FORMAT_P010, DXGI_FORMAT_R10G10B10A2_UNORM, DXGI_FORMAT_R16G16B16A16_FLOAT,
    DXGI_RATIONAL, DXGI_SAMPLE_DESC,
};
use windows::Win32::Graphics::Dxgi::IDXGIAdapter;
use windows::Win32::Media::MediaFoundation::{IMFDXGIDeviceManager, MFCreateDXGIDeviceManager};

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum VppOutputFormat {
    Nv12,
    Ayuv,
    Bgra,
    P010,
}

impl VppOutputFormat {
    pub fn dxgi_format(self) -> DXGI_FORMAT {
        match self {
            VppOutputFormat::Nv12 => DXGI_FORMAT_NV12,
            VppOutputFormat::Ayuv => DXGI_FORMAT_AYUV,
            VppOutputFormat::Bgra => DXGI_FORMAT_B8G8R8A8_UNORM,
            VppOutputFormat::P010 => DXGI_FORMAT_P010,
        }
    }

    pub fn color_space(self) -> DXGI_COLOR_SPACE_TYPE {
        match self {
            VppOutputFormat::Nv12 | VppOutputFormat::Ayuv => DXGI_COLOR_SPACE_YCBCR_FULL_G22_LEFT_P709,
            VppOutputFormat::Bgra => DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709,
            VppOutputFormat::P010 => DXGI_COLOR_SPACE_YCBCR_STUDIO_G2084_LEFT_P2020,
        }
    }
}

/// Selects the GPU VPP output format from requested options and source state.
pub fn select_vpp_output_format(
    chroma444: bool,
    hdr: bool,
    source_is_hdr: bool,
    prefer_bgra_for_444: bool,
) -> VppOutputFormat {
    if hdr && source_is_hdr {
        VppOutputFormat::P010
    } else if chroma444 {
        if prefer_bgra_for_444 {
            VppOutputFormat::Bgra
        } else {
            VppOutputFormat::Ayuv
        }
    } else {
        VppOutputFormat::Nv12
    }
}

/// Maps an input DXGI surface format to its D3D11 VideoProcessor stream color space.
pub fn input_color_space_for_format(
    src_fmt: DXGI_FORMAT,
    source_is_hdr: bool,
) -> DXGI_COLOR_SPACE_TYPE {
    if src_fmt == DXGI_FORMAT_R16G16B16A16_FLOAT {
        DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709
    } else if src_fmt == DXGI_FORMAT_R10G10B10A2_UNORM && source_is_hdr {
        DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020
    } else {
        DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709
    }
}

/// Reports whether the card turns pictures of the format and colours `from` into
/// `to`. Those of an HDR desktop are beyond NVIDIA's.
pub fn converts(device: &ID3D11Device, from: (DXGI_FORMAT, DXGI_COLOR_SPACE_TYPE), to: VppOutputFormat) -> bool {
    let rate = DXGI_RATIONAL { Numerator: 60, Denominator: 1 };
    let desc = D3D11_VIDEO_PROCESSOR_CONTENT_DESC {
        InputFrameFormat: D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE,
        InputFrameRate: rate,
        InputWidth: 1280,
        InputHeight: 720,
        OutputFrameRate: rate,
        OutputWidth: 1280,
        OutputHeight: 720,
        Usage: D3D11_VIDEO_USAGE_OPTIMAL_SPEED,
    };
    let check = || unsafe {
        device
            .cast::<ID3D11VideoDevice>()?
            .CreateVideoProcessorEnumerator(&desc)?
            .cast::<ID3D11VideoProcessorEnumerator1>()?
            .CheckVideoProcessorFormatConversion(from.0, from.1, to.dxgi_format(), to.color_space())
    };
    check().is_ok_and(|yes| yes.as_bool())
}

/// Enables D3D11 multithread protection required for shared MF/DXGI/NVENC access.
pub fn enable_multithread_protection(device: &ID3D11Device) {
    unsafe {
        if let Ok(mt) = device.cast::<ID3D10Multithread>() {
            let _ = mt.SetMultithreadProtected(true);
        }
    }
}

/// Creates a Media Foundation DXGI device manager bound to `device`.
pub fn create_dxgi_device_manager(
    device: &ID3D11Device,
) -> Result<(IMFDXGIDeviceManager, u32), Error> {
    enable_multithread_protection(device);
    unsafe {
        let mut reset_token = 0u32;
        let mut mgr: Option<IMFDXGIDeviceManager> = None;
        MFCreateDXGIDeviceManager(&mut reset_token, &mut mgr)
            .map_err(|e| Error::other(format!("MFCreateDXGIDeviceManager: {e}")))?;
        let mgr = mgr.ok_or_else(|| Error::other("MFCreateDXGIDeviceManager returned null"))?;
        let dev_unk: windows::core::IUnknown = device
            .cast()
            .map_err(|e| Error::other(format!("device cast IUnknown: {e}")))?;
        mgr.ResetDevice(&dev_unk, reset_token)
            .map_err(|e| Error::other(format!("IMFDXGIDeviceManager::ResetDevice: {e}")))?;
        Ok((mgr, reset_token))
    }
}

/// Creates a standalone hardware D3D11 device with video and BGRA support.
pub fn create_video_d3d11_device() -> Result<(ID3D11Device, ID3D11DeviceContext), Error> {
    let levels = [
        D3D_FEATURE_LEVEL_11_1,
        D3D_FEATURE_LEVEL_11_0,
        D3D_FEATURE_LEVEL_10_1,
        D3D_FEATURE_LEVEL_10_0,
    ];
    for flags in [
        D3D11_CREATE_DEVICE_VIDEO_SUPPORT | D3D11_CREATE_DEVICE_BGRA_SUPPORT,
        D3D11_CREATE_DEVICE_BGRA_SUPPORT,
    ] {
        let mut dev: Option<ID3D11Device> = None;
        let mut ctx: Option<ID3D11DeviceContext> = None;
        let hr = unsafe {
            D3D11CreateDevice(
                None::<&IDXGIAdapter>,
                D3D_DRIVER_TYPE_HARDWARE,
                Default::default(),
                flags,
                Some(&levels),
                D3D11_SDK_VERSION,
                Some(&mut dev),
                None,
                Some(&mut ctx),
            )
        };
        if hr.is_ok() {
            if let (Some(d), Some(c)) = (dev, ctx) {
                enable_multithread_protection(&d);
                return Ok((d, c));
            }
        }
    }
    Err(Error::other("D3D11CreateDevice hardware device unavailable"))
}

pub struct D3dVideoProcessor {
    device: ID3D11Device,
    context: ID3D11DeviceContext,
    video_device: ID3D11VideoDevice,
    video_context: ID3D11VideoContext,
    video_context1: Option<ID3D11VideoContext1>,
    enumerator: ID3D11VideoProcessorEnumerator,
    processor: ID3D11VideoProcessor,
    output_tex: ID3D11Texture2D,
    output_view: ID3D11VideoProcessorOutputView,
    gpu_copy_input: Option<(ID3D11Texture2D, ID3D11VideoProcessorInputView, u32, u32, DXGI_FORMAT)>,
    cpu_upload_tex: Option<(ID3D11Texture2D, u32, u32)>,
    src_w: u32,
    src_h: u32,
    dst_w: u32,
    dst_h: u32,
    fps: u32,
    src_fmt: DXGI_FORMAT,
    out_fmt: VppOutputFormat,
}

unsafe impl Send for D3dVideoProcessor {}

impl D3dVideoProcessor {
    pub fn new(
        device: ID3D11Device,
        context: ID3D11DeviceContext,
        src_w: u32,
        src_h: u32,
        dst_w: u32,
        dst_h: u32,
        fps: u32,
        src_fmt: DXGI_FORMAT,
        out_fmt: VppOutputFormat,
    ) -> Result<Self, Error> {
        enable_multithread_protection(&device);
        let video_device: ID3D11VideoDevice = device
            .cast()
            .map_err(|e| Error::other(format!("ID3D11VideoDevice unavailable: {e}")))?;
        let video_context: ID3D11VideoContext = context
            .cast()
            .map_err(|e| Error::other(format!("ID3D11VideoContext unavailable: {e}")))?;
        let video_context1 = video_context.cast::<ID3D11VideoContext1>().ok();

        let (enumerator, processor, output_tex, output_view) = unsafe {
            Self::build_pipeline(
                &device,
                &video_device,
                src_w,
                src_h,
                dst_w,
                dst_h,
                fps.clamp(1, 144),
                out_fmt.dxgi_format(),
            )?
        };

        Ok(Self {
            device,
            context,
            video_device,
            video_context,
            video_context1,
            enumerator,
            processor,
            output_tex,
            output_view,
            gpu_copy_input: None,
            cpu_upload_tex: None,
            src_w,
            src_h,
            dst_w,
            dst_h,
            fps: fps.clamp(1, 144),
            src_fmt,
            out_fmt,
        })
    }

    pub fn output_format(&self) -> VppOutputFormat {
        self.out_fmt
    }

    unsafe fn build_pipeline(
        device: &ID3D11Device,
        video_device: &ID3D11VideoDevice,
        src_w: u32,
        src_h: u32,
        dst_w: u32,
        dst_h: u32,
        fps: u32,
        out_dxgi: DXGI_FORMAT,
    ) -> Result<
        (
            ID3D11VideoProcessorEnumerator,
            ID3D11VideoProcessor,
            ID3D11Texture2D,
            ID3D11VideoProcessorOutputView,
        ),
        Error,
    > {
        let content_desc = D3D11_VIDEO_PROCESSOR_CONTENT_DESC {
            InputFrameFormat: D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE,
            InputFrameRate: DXGI_RATIONAL {
                Numerator: fps,
                Denominator: 1,
            },
            InputWidth: src_w.max(16),
            InputHeight: src_h.max(16),
            OutputFrameRate: DXGI_RATIONAL {
                Numerator: fps,
                Denominator: 1,
            },
            OutputWidth: dst_w.max(16),
            OutputHeight: dst_h.max(16),
            Usage: D3D11_VIDEO_USAGE_OPTIMAL_SPEED,
        };
        let enumerator = video_device
            .CreateVideoProcessorEnumerator(&content_desc)
            .map_err(|e| Error::other(format!("CreateVideoProcessorEnumerator: {e}")))?;
        let processor = video_device
            .CreateVideoProcessor(&enumerator, 0)
            .map_err(|e| Error::other(format!("CreateVideoProcessor: {e}")))?;

        let out_tex = Self::create_output_texture(device, dst_w, dst_h, out_dxgi)?;
        let ov_desc = D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC {
            ViewDimension: D3D11_VPOV_DIMENSION_TEXTURE2D,
            Anonymous: D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC_0 {
                Texture2D: D3D11_TEX2D_VPOV { MipSlice: 0 },
            },
        };
        let mut output_view: Option<ID3D11VideoProcessorOutputView> = None;
        video_device
            .CreateVideoProcessorOutputView(&out_tex, &enumerator, &ov_desc, Some(&mut output_view))
            .map_err(|e| Error::other(format!("CreateVideoProcessorOutputView: {e}")))?;
        let output_view =
            output_view.ok_or_else(|| Error::other("CreateVideoProcessorOutputView returned null"))?;
        Ok((enumerator, processor, out_tex, output_view))
    }

    unsafe fn create_output_texture(
        device: &ID3D11Device,
        width: u32,
        height: u32,
        format: DXGI_FORMAT,
    ) -> Result<ID3D11Texture2D, Error> {
        let primary_flags = (D3D11_BIND_RENDER_TARGET.0 | D3D11_BIND_VIDEO_ENCODER.0) as u32;
        let fallback_flags = D3D11_BIND_RENDER_TARGET.0 as u32;
        let mut last_err = None;
        for bind_flags in [primary_flags, fallback_flags] {
            let desc = D3D11_TEXTURE2D_DESC {
                Width: width.max(16),
                Height: height.max(16),
                MipLevels: 1,
                ArraySize: 1,
                Format: format,
                SampleDesc: DXGI_SAMPLE_DESC {
                    Count: 1,
                    Quality: 0,
                },
                Usage: D3D11_USAGE_DEFAULT,
                BindFlags: bind_flags,
                CPUAccessFlags: 0,
                MiscFlags: 0,
            };
            let mut tex: Option<ID3D11Texture2D> = None;
            match device.CreateTexture2D(&desc, None, Some(&mut tex)) {
                Ok(()) => {
                    if let Some(t) = tex {
                        return Ok(t);
                    }
                }
                Err(e) => last_err = Some(e),
            }
        }
        Err(Error::other(format!(
            "CreateTexture2D(VPP out {format:?}): {:?}",
            last_err
        )))
    }

    pub fn ensure_geometry(
        &mut self,
        src_w: u32,
        src_h: u32,
        dst_w: u32,
        dst_h: u32,
        src_fmt: DXGI_FORMAT,
        out_fmt: VppOutputFormat,
    ) -> Result<(), Error> {
        if self.src_w == src_w
            && self.src_h == src_h
            && self.dst_w == dst_w
            && self.dst_h == dst_h
            && self.src_fmt == src_fmt
            && self.out_fmt == out_fmt
        {
            return Ok(());
        }
        let (enumerator, processor, output_tex, output_view) = unsafe {
            Self::build_pipeline(
                &self.device,
                &self.video_device,
                src_w,
                src_h,
                dst_w,
                dst_h,
                self.fps,
                out_fmt.dxgi_format(),
            )?
        };
        self.enumerator = enumerator;
        self.processor = processor;
        self.output_tex = output_tex;
        self.output_view = output_view;
        self.gpu_copy_input = None;
        self.src_w = src_w;
        self.src_h = src_h;
        self.dst_w = dst_w;
        self.dst_h = dst_h;
        self.src_fmt = src_fmt;
        self.out_fmt = out_fmt;
        Ok(())
    }

    unsafe fn input_view_for_texture(
        &mut self,
        src_tex: &ID3D11Texture2D,
        src_w: u32,
        src_h: u32,
        src_fmt: DXGI_FORMAT,
    ) -> Result<ID3D11VideoProcessorInputView, Error> {
        let iv_desc = D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC {
            FourCC: 0,
            ViewDimension: D3D11_VPIV_DIMENSION_TEXTURE2D,
            Anonymous: D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC_0 {
                Texture2D: D3D11_TEX2D_VPIV {
                    MipSlice: 0,
                    ArraySlice: 0,
                },
            },
        };
        let mut direct_view: Option<ID3D11VideoProcessorInputView> = None;
        if self
            .video_device
            .CreateVideoProcessorInputView(src_tex, &self.enumerator, &iv_desc, Some(&mut direct_view))
            .is_ok()
        {
            if let Some(view) = direct_view {
                return Ok(view);
            }
        }

        // Some DXGI duplication surfaces reject direct VideoProcessorInputView binding;
        // copy in GPU VRAM to a reusable default texture and bind the cached input view.
        let need_copy_tex = match &self.gpu_copy_input {
            Some((_, _, w, h, f)) => *w != src_w || *h != src_h || *f != src_fmt,
            None => true,
        };
        if need_copy_tex {
            let desc = D3D11_TEXTURE2D_DESC {
                Width: src_w,
                Height: src_h,
                MipLevels: 1,
                ArraySize: 1,
                Format: src_fmt,
                SampleDesc: DXGI_SAMPLE_DESC {
                    Count: 1,
                    Quality: 0,
                },
                Usage: D3D11_USAGE_DEFAULT,
                BindFlags: (D3D11_BIND_SHADER_RESOURCE.0 | D3D11_BIND_RENDER_TARGET.0) as u32,
                CPUAccessFlags: 0,
                MiscFlags: 0,
            };
            let mut copy_tex: Option<ID3D11Texture2D> = None;
            self.device
                .CreateTexture2D(&desc, None, Some(&mut copy_tex))
                .map_err(|e| Error::other(format!("CreateTexture2D(VPP in copy): {e}")))?;
            let copy_tex =
                copy_tex.ok_or_else(|| Error::other("CreateTexture2D(VPP in copy) returned null"))?;
            let mut iv: Option<ID3D11VideoProcessorInputView> = None;
            self.video_device
                .CreateVideoProcessorInputView(&copy_tex, &self.enumerator, &iv_desc, Some(&mut iv))
                .map_err(|e| Error::other(format!("CreateVideoProcessorInputView(copy): {e}")))?;
            let iv = iv.ok_or_else(|| Error::other("CreateVideoProcessorInputView returned null"))?;
            self.gpu_copy_input = Some((copy_tex, iv, src_w, src_h, src_fmt));
        }

        let (copy_tex, cached_view, _, _, _) = self.gpu_copy_input.as_ref().unwrap();
        let dst_res: ID3D11Resource = copy_tex
            .cast()
            .map_err(|e| Error::other(format!("cast dst ID3D11Resource: {e}")))?;
        let src_res: ID3D11Resource = src_tex
            .cast()
            .map_err(|e| Error::other(format!("cast src ID3D11Resource: {e}")))?;
        self.context.CopyResource(&dst_res, &src_res);
        Ok(cached_view.clone())
    }

    /// Converts and scales `src_tex` in GPU VRAM and returns the converted GPU texture.
    pub fn process_texture(
        &mut self,
        src_tex: &ID3D11Texture2D,
        src_w: u32,
        src_h: u32,
        src_fmt: DXGI_FORMAT,
        src_cs: DXGI_COLOR_SPACE_TYPE,
    ) -> Result<ID3D11Texture2D, Error> {
        self.ensure_geometry(src_w, src_h, self.dst_w, self.dst_h, src_fmt, self.out_fmt)?;
        unsafe {
            let input_view = self.input_view_for_texture(src_tex, src_w, src_h, src_fmt)?;
            let src_rect = RECT {
                left: 0,
                top: 0,
                right: src_w as i32,
                bottom: src_h as i32,
            };
            let dst_rect = RECT {
                left: 0,
                top: 0,
                right: self.dst_w as i32,
                bottom: self.dst_h as i32,
            };
            self.video_context.VideoProcessorSetStreamFrameFormat(
                &self.processor,
                0,
                D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE,
            );
            self.video_context.VideoProcessorSetStreamAutoProcessingMode(
                &self.processor,
                0,
                false,
            );
            self.video_context.VideoProcessorSetStreamSourceRect(
                &self.processor,
                0,
                true,
                Some(&src_rect),
            );
            self.video_context.VideoProcessorSetStreamDestRect(
                &self.processor,
                0,
                true,
                Some(&dst_rect),
            );
            self.video_context
                .VideoProcessorSetOutputTargetRect(&self.processor, true, Some(&dst_rect));

            if let Some(ref vc1) = self.video_context1 {
                vc1.VideoProcessorSetStreamColorSpace1(&self.processor, 0, src_cs);
                vc1.VideoProcessorSetOutputColorSpace1(
                    &self.processor,
                    self.out_fmt.color_space(),
                );
            } else {
                let in_cs = D3D11_VIDEO_PROCESSOR_COLOR_SPACE {
                    _bitfield: 0x20, // Full-range RGB (0-255)
                };
                let out_cs = D3D11_VIDEO_PROCESSOR_COLOR_SPACE {
                    _bitfield: match self.out_fmt {
                        VppOutputFormat::Bgra => 0x20,
                        _ => 0x24, // BT.709 full-range YCbCr
                    },
                };
                self.video_context
                    .VideoProcessorSetStreamColorSpace(&self.processor, 0, &in_cs);
                self.video_context
                    .VideoProcessorSetOutputColorSpace(&self.processor, &out_cs);
            }

            let mut stream = D3D11_VIDEO_PROCESSOR_STREAM {
                Enable: true.into(),
                OutputIndex: 0,
                InputFrameOrField: 0,
                PastFrames: 0,
                FutureFrames: 0,
                ppPastSurfaces: std::ptr::null_mut(),
                pInputSurface: ManuallyDrop::new(Some(input_view)),
                ppFutureSurfaces: std::ptr::null_mut(),
                ppPastSurfacesRight: std::ptr::null_mut(),
                pInputSurfaceRight: ManuallyDrop::new(None),
                ppFutureSurfacesRight: std::ptr::null_mut(),
            };
            let blt_res = self.video_context.VideoProcessorBlt(
                &self.processor,
                &self.output_view,
                0,
                std::slice::from_ref(&stream),
            );
            let _ = ManuallyDrop::take(&mut stream.pInputSurface);
            blt_res.map_err(|e| Error::other(format!("VideoProcessorBlt: {e}")))?;
            Ok(self.output_tex.clone())
        }
    }

    /// Uploads CPU BGRA pixels into a GPU texture for hardware VPP/NVENC encoding.
    pub fn upload_bgra_texture(
        &mut self,
        bgra: &[u8],
        w: u32,
        h: u32,
        stride: u32,
    ) -> Result<ID3D11Texture2D, Error> {
        if w == 0 || h == 0 || stride < w * 4 || bgra.len() < (stride as usize) * (h as usize) {
            return Err(Error::other("invalid CPU BGRA upload buffer"));
        }
        let need_new = match &self.cpu_upload_tex {
            Some((_, tw, th)) => *tw != w || *th != h,
            None => true,
        };
        if need_new {
            let desc = D3D11_TEXTURE2D_DESC {
                Width: w,
                Height: h,
                MipLevels: 1,
                ArraySize: 1,
                Format: DXGI_FORMAT_B8G8R8A8_UNORM,
                SampleDesc: DXGI_SAMPLE_DESC {
                    Count: 1,
                    Quality: 0,
                },
                Usage: D3D11_USAGE_DEFAULT,
                BindFlags: D3D11_BIND_SHADER_RESOURCE.0 as u32,
                CPUAccessFlags: 0,
                MiscFlags: 0,
            };
            let mut tex: Option<ID3D11Texture2D> = None;
            unsafe {
                self.device
                    .CreateTexture2D(&desc, None, Some(&mut tex))
                    .map_err(|e| Error::other(format!("CreateTexture2D(upload): {e}")))?;
            }
            let tex = tex.ok_or_else(|| Error::other("CreateTexture2D(upload) returned null"))?;
            self.cpu_upload_tex = Some((tex, w, h));
        }
        let tex = self.cpu_upload_tex.as_ref().unwrap().0.clone();
        unsafe {
            let res: ID3D11Resource = tex
                .cast()
                .map_err(|e| Error::other(format!("cast upload ID3D11Resource: {e}")))?;
            self.context.UpdateSubresource(
                &res,
                0,
                None,
                bgra.as_ptr() as *const c_void,
                stride,
                stride * h,
            );
        }
        Ok(tex)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn vpp_output_format_selection_matrix() {
        assert_eq!(
            select_vpp_output_format(false, false, false, true),
            VppOutputFormat::Nv12
        );
        assert_eq!(
            select_vpp_output_format(true, false, false, true),
            VppOutputFormat::Bgra
        );
        assert_eq!(
            select_vpp_output_format(true, false, false, false),
            VppOutputFormat::Ayuv
        );
        assert_eq!(
            select_vpp_output_format(false, true, true, true),
            VppOutputFormat::P010
        );
        // HDR requested on an SDR desktop stays SDR rather than emitting bogus PQ tags.
        assert_eq!(
            select_vpp_output_format(false, true, false, true),
            VppOutputFormat::Nv12
        );
    }

    #[test]
    fn hdr_input_color_spaces_map_correctly() {
        assert_eq!(
            input_color_space_for_format(DXGI_FORMAT_R16G16B16A16_FLOAT, true),
            DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709
        );
        assert_eq!(
            input_color_space_for_format(DXGI_FORMAT_R10G10B10A2_UNORM, true),
            DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020
        );
        assert_eq!(
            input_color_space_for_format(DXGI_FORMAT_B8G8R8A8_UNORM, false),
            DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709
        );
    }
}
