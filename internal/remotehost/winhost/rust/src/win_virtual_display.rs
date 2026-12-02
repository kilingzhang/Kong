//! Client for the Kong UMDF2 IddCx Virtual Display Driver (`KongVirtualDisplay`).
//! Matches `drivers/windows/kong-virtual-display/IoctlProtocol.h`.

use crate::mygo::{Display, Error};
use crate::win_displays::{enumerate_monitors, MonitorRecord};
use std::collections::HashSet;
use std::ffi::c_void;
use std::mem::size_of;
use std::sync::Mutex;
use std::time::{Duration, Instant};

use windows::core::{GUID, PCWSTR};
use windows::Win32::Devices::DeviceAndDriverInstallation::{
    CM_Get_Device_Interface_ListW, CM_Get_Device_Interface_List_SizeW,
    CM_GET_DEVICE_INTERFACE_LIST_PRESENT, CR_SUCCESS,
};
use windows::Win32::Foundation::{CloseHandle, GENERIC_READ, GENERIC_WRITE, HANDLE};
use windows::Win32::Storage::FileSystem::{
    CreateFileW, ReadFile, WriteFile, FILE_ATTRIBUTE_NORMAL, FILE_SHARE_READ, FILE_SHARE_WRITE,
    OPEN_EXISTING,
};
use windows::Win32::System::IO::DeviceIoControl;

pub const FILE_DEVICE_VIDEO: u32 = 0x0000_0023;
pub const METHOD_BUFFERED: u32 = 0;
pub const FILE_ANY_ACCESS: u32 = 0;

pub const fn ctl_code(device_type: u32, function: u32, method: u32, access: u32) -> u32 {
    (device_type << 16) | (access << 14) | (function << 2) | method
}

pub const KONG_VDD_MAGIC: u32 = 0x4444_564B; // 'KVDD'
pub const KONG_VDD_VERSION: u32 = 1;
pub const KONG_VDD_MAX_MONITORS: u32 = 4;
pub const KONG_VDD_REMOVE_ALL: u32 = 0xFFFF_FFFF;

pub const KONG_VDD_MIN_WIDTH: i64 = 640;
pub const KONG_VDD_MAX_WIDTH: i64 = 3840;
pub const KONG_VDD_MIN_HEIGHT: i64 = 480;
pub const KONG_VDD_MAX_HEIGHT: i64 = 2160;
pub const KONG_VDD_MIN_HZ: i64 = 30;
pub const KONG_VDD_MAX_HZ: i64 = 120;

pub const IOCTL_KONG_VDD_ENSURE_MONITOR: u32 =
    ctl_code(FILE_DEVICE_VIDEO, 0x800, METHOD_BUFFERED, FILE_ANY_ACCESS);
pub const IOCTL_KONG_VDD_REMOVE_MONITOR: u32 =
    ctl_code(FILE_DEVICE_VIDEO, 0x801, METHOD_BUFFERED, FILE_ANY_ACCESS);
#[allow(dead_code)]
pub const IOCTL_KONG_VDD_QUERY_STATE: u32 =
    ctl_code(FILE_DEVICE_VIDEO, 0x802, METHOD_BUFFERED, FILE_ANY_ACCESS);
pub const IOCTL_KONG_VDD_PING: u32 =
    ctl_code(FILE_DEVICE_VIDEO, 0x803, METHOD_BUFFERED, FILE_ANY_ACCESS);

pub const GUID_DEVINTERFACE_KONG_VIRTUAL_DISPLAY: GUID = GUID::from_values(
    0x7A6B_29E4,
    0x4C31,
    0x4B8F,
    [0x9D, 0x2A, 0x6E, 0x1F, 0x8A, 0x9C, 0x53, 0x01],
);

const KONG_VDD_SYMBOLIC_LINK: &str = r"\\.\KongVirtualDisplay";
const KONG_VDD_PIPE_PATH: &str = r"\\.\pipe\KongVirtualDisplay";

static ACTIVE_CONNECTOR: Mutex<Option<u32>> = Mutex::new(None);

#[repr(C)]
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct KongVddMonitorSpec {
    pub magic: u32,
    pub version: u32,
    pub connector_index: u32,
    pub width: u32,
    pub height: u32,
    pub refresh_hz: u32,
    pub hidpi: u32,
    pub flags: u32,
}

#[repr(C)]
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct KongVddRemoveSpec {
    pub magic: u32,
    pub version: u32,
    pub connector_index: u32,
    pub flags: u32,
}

#[repr(C)]
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct KongVddStateResponse {
    pub magic: u32,
    pub version: u32,
    pub active_count: u32,
    pub connector_index: u32,
    pub width: u32,
    pub height: u32,
    pub refresh_hz: u32,
    pub hidpi: u32,
}

impl KongVddStateResponse {
    pub fn from_bytes(bytes: &[u8]) -> Result<Self, Error> {
        if bytes.len() < size_of::<Self>() {
            return Err(Error::other("short virtual display state response"));
        }
        let resp = Self {
            magic: u32::from_le_bytes(bytes[0..4].try_into().unwrap()),
            version: u32::from_le_bytes(bytes[4..8].try_into().unwrap()),
            active_count: u32::from_le_bytes(bytes[8..12].try_into().unwrap()),
            connector_index: u32::from_le_bytes(bytes[12..16].try_into().unwrap()),
            width: u32::from_le_bytes(bytes[16..20].try_into().unwrap()),
            height: u32::from_le_bytes(bytes[20..24].try_into().unwrap()),
            refresh_hz: u32::from_le_bytes(bytes[24..28].try_into().unwrap()),
            hidpi: u32::from_le_bytes(bytes[28..32].try_into().unwrap()),
        };
        if resp.magic != KONG_VDD_MAGIC || resp.version != KONG_VDD_VERSION {
            return Err(Error::other("invalid virtual display response header"));
        }
        Ok(resp)
    }

    #[cfg(test)]
    pub fn to_bytes(&self) -> Vec<u8> {
        let mut out = Vec::with_capacity(size_of::<Self>());
        out.extend_from_slice(&self.magic.to_le_bytes());
        out.extend_from_slice(&self.version.to_le_bytes());
        out.extend_from_slice(&self.active_count.to_le_bytes());
        out.extend_from_slice(&self.connector_index.to_le_bytes());
        out.extend_from_slice(&self.width.to_le_bytes());
        out.extend_from_slice(&self.height.to_le_bytes());
        out.extend_from_slice(&self.refresh_hz.to_le_bytes());
        out.extend_from_slice(&self.hidpi.to_le_bytes());
        out
    }
}

impl KongVddMonitorSpec {
    pub fn to_bytes(&self) -> Vec<u8> {
        let mut out = Vec::with_capacity(size_of::<Self>());
        out.extend_from_slice(&self.magic.to_le_bytes());
        out.extend_from_slice(&self.version.to_le_bytes());
        out.extend_from_slice(&self.connector_index.to_le_bytes());
        out.extend_from_slice(&self.width.to_le_bytes());
        out.extend_from_slice(&self.height.to_le_bytes());
        out.extend_from_slice(&self.refresh_hz.to_le_bytes());
        out.extend_from_slice(&self.hidpi.to_le_bytes());
        out.extend_from_slice(&self.flags.to_le_bytes());
        out
    }
}

impl KongVddRemoveSpec {
    pub fn to_bytes(&self) -> Vec<u8> {
        let mut out = Vec::with_capacity(size_of::<Self>());
        out.extend_from_slice(&self.magic.to_le_bytes());
        out.extend_from_slice(&self.version.to_le_bytes());
        out.extend_from_slice(&self.connector_index.to_le_bytes());
        out.extend_from_slice(&self.flags.to_le_bytes());
        out
    }
}

pub(crate) fn validate_and_clamp_monitor_spec(
    connector_index: u32,
    width: i64,
    height: i64,
    refresh_hz: i64,
    hidpi: bool,
) -> Result<KongVddMonitorSpec, Error> {
    if connector_index >= KONG_VDD_MAX_MONITORS {
        return Err(Error::other("virtual display connector index out of range"));
    }
    let w_raw = if width <= 0 { 1920 } else { width };
    let h_raw = if height <= 0 { 1080 } else { height };
    let hz_raw = if refresh_hz <= 0 { 60 } else { refresh_hz };

    let w = ((w_raw.clamp(KONG_VDD_MIN_WIDTH, KONG_VDD_MAX_WIDTH) as u32) + 1) & !1;
    let h = ((h_raw.clamp(KONG_VDD_MIN_HEIGHT, KONG_VDD_MAX_HEIGHT) as u32) + 1) & !1;
    let w = w.min(KONG_VDD_MAX_WIDTH as u32);
    let h = h.min(KONG_VDD_MAX_HEIGHT as u32);
    let hz = hz_raw.clamp(KONG_VDD_MIN_HZ, KONG_VDD_MAX_HZ) as u32;

    Ok(KongVddMonitorSpec {
        magic: KONG_VDD_MAGIC,
        version: KONG_VDD_VERSION,
        connector_index,
        width: w,
        height: h,
        refresh_hz: hz,
        hidpi: if hidpi { 1 } else { 0 },
        flags: 0,
    })
}

pub(crate) fn encode_pipe_request(ioctl: u32, payload: &[u8]) -> Vec<u8> {
    let mut frame = Vec::with_capacity(16 + payload.len());
    frame.extend_from_slice(&KONG_VDD_MAGIC.to_le_bytes());
    frame.extend_from_slice(&KONG_VDD_VERSION.to_le_bytes());
    frame.extend_from_slice(&ioctl.to_le_bytes());
    frame.extend_from_slice(&(payload.len() as u32).to_le_bytes());
    frame.extend_from_slice(payload);
    frame
}

pub(crate) fn decode_multi_sz_utf16(buf: &[u16]) -> Vec<String> {
    let mut items = Vec::new();
    let mut start = 0usize;
    while start < buf.len() {
        let rel_end = buf[start..].iter().position(|&c| c == 0);
        let Some(len) = rel_end else {
            break;
        };
        if len == 0 {
            break;
        }
        items.push(String::from_utf16_lossy(&buf[start..start + len]));
        start += len + 1;
    }
    items
}

struct OwnedHandle(HANDLE);
impl Drop for OwnedHandle {
    fn drop(&mut self) {
        if !self.0.is_invalid() {
            unsafe {
                let _ = CloseHandle(self.0);
            }
        }
    }
}

enum VddEndpoint {
    Device(OwnedHandle),
    Pipe(OwnedHandle),
}

fn open_path(path: &str) -> Option<OwnedHandle> {
    let wide: Vec<u16> = path.encode_utf16().chain(std::iter::once(0)).collect();
    let handle = unsafe {
        CreateFileW(
            PCWSTR(wide.as_ptr()),
            GENERIC_READ.0 | GENERIC_WRITE.0,
            FILE_SHARE_READ | FILE_SHARE_WRITE,
            None,
            OPEN_EXISTING,
            FILE_ATTRIBUTE_NORMAL,
            None,
        )
    }
    .ok()?;
    if handle.is_invalid() {
        return None;
    }
    Some(OwnedHandle(handle))
}

fn enumerate_device_interfaces() -> Vec<String> {
    unsafe {
        let mut len = 0u32;
        if CM_Get_Device_Interface_List_SizeW(
            &mut len,
            &GUID_DEVINTERFACE_KONG_VIRTUAL_DISPLAY,
            PCWSTR::null(),
            CM_GET_DEVICE_INTERFACE_LIST_PRESENT,
        ) != CR_SUCCESS
            || len <= 1
        {
            return Vec::new();
        }
        let mut buf = vec![0u16; len as usize];
        if CM_Get_Device_Interface_ListW(
            &GUID_DEVINTERFACE_KONG_VIRTUAL_DISPLAY,
            PCWSTR::null(),
            &mut buf,
            CM_GET_DEVICE_INTERFACE_LIST_PRESENT,
        ) != CR_SUCCESS
        {
            return Vec::new();
        }
        decode_multi_sz_utf16(&buf)
    }
}

fn open_vdd_endpoint() -> Option<VddEndpoint> {
    for path in enumerate_device_interfaces() {
        if let Some(h) = open_path(&path) {
            return Some(VddEndpoint::Device(h));
        }
    }
    if let Some(h) = open_path(KONG_VDD_SYMBOLIC_LINK) {
        return Some(VddEndpoint::Device(h));
    }
    if let Some(h) = open_path(KONG_VDD_PIPE_PATH) {
        return Some(VddEndpoint::Pipe(h));
    }
    None
}

fn send_vdd_ioctl(
    endpoint: &VddEndpoint,
    ioctl: u32,
    input: &[u8],
) -> Result<KongVddStateResponse, Error> {
    match endpoint {
        VddEndpoint::Device(h) => {
            let mut out = [0u8; size_of::<KongVddStateResponse>()];
            let mut bytes_ret = 0u32;
            let in_ptr = if input.is_empty() {
                None
            } else {
                Some(input.as_ptr() as *const c_void)
            };
            unsafe {
                DeviceIoControl(
                    h.0,
                    ioctl,
                    in_ptr,
                    input.len() as u32,
                    Some(out.as_mut_ptr() as *mut c_void),
                    out.len() as u32,
                    Some(&mut bytes_ret),
                    None,
                )
            }
            .map_err(|e| Error::other(format!("KongVirtualDisplay DeviceIoControl({ioctl:#x}): {e}")))?;
            KongVddStateResponse::from_bytes(&out[..(bytes_ret as usize).min(out.len())])
        }
        VddEndpoint::Pipe(h) => {
            let frame = encode_pipe_request(ioctl, input);
            let mut written = 0u32;
            unsafe { WriteFile(h.0, Some(&frame), Some(&mut written), None) }
                .map_err(|e| Error::other(format!("KongVirtualDisplay WriteFile(pipe): {e}")))?;
            let mut resp_buf = [0u8; size_of::<KongVddStateResponse>()];
            let mut read = 0u32;
            unsafe { ReadFile(h.0, Some(&mut resp_buf), Some(&mut read), None) }
                .map_err(|e| Error::other(format!("KongVirtualDisplay ReadFile(pipe): {e}")))?;
            KongVddStateResponse::from_bytes(&resp_buf[..(read as usize).min(resp_buf.len())])
        }
    }
}

fn monitor_to_display(m: &MonitorRecord) -> Display {
    let name = if !m.friendly_name.is_empty() {
        m.friendly_name.clone()
    } else {
        format!("Display {}", m.id)
    };
    Display {
        id: m.id,
        width: m.logical_w,
        height: m.logical_h,
        scale: m.scale,
        x: (m.phys_x as f64) / m.scale,
        y: (m.phys_y as f64) / m.scale,
        is_main: m.is_main,
        name,
    }
}

fn find_attached_virtual_display(
    before_ids: &HashSet<u32>,
    mons: &[MonitorRecord],
    req_w: u32,
    req_h: u32,
) -> Option<Display> {
    if let Some(m) = mons
        .iter()
        .find(|m| !before_ids.contains(&m.id) && m.phys_w == req_w as i32 && m.phys_h == req_h as i32)
    {
        return Some(monitor_to_display(m));
    }
    if let Some(m) = mons.iter().find(|m| !before_ids.contains(&m.id)) {
        return Some(monitor_to_display(m));
    }
    if let Some(m) = mons.iter().find(|m| {
        m.friendly_name.contains("Kong Virtual")
            && m.phys_w == req_w as i32
            && m.phys_h == req_h as i32
    }) {
        return Some(monitor_to_display(m));
    }
    None
}

pub fn ensure_virtual_display(width: i64, height: i64, hidpi: bool) -> Result<Display, Error> {
    let ep = open_vdd_endpoint().ok_or(Error::Unsupported)?;
    if send_vdd_ioctl(&ep, IOCTL_KONG_VDD_PING, &[]).is_err() {
        return Err(Error::Unsupported);
    }

    let connector_index = { *ACTIVE_CONNECTOR.lock().unwrap() }.unwrap_or(0);
    let spec = validate_and_clamp_monitor_spec(connector_index, width, height, 60, hidpi)?;
    let before_ids: HashSet<u32> = enumerate_monitors().into_iter().map(|m| m.id).collect();

    let state = send_vdd_ioctl(&ep, IOCTL_KONG_VDD_ENSURE_MONITOR, &spec.to_bytes())?;
    *ACTIVE_CONNECTOR.lock().unwrap() = Some(state.connector_index);

    let deadline = Instant::now() + Duration::from_millis(1200);
    loop {
        let mons = enumerate_monitors();
        if let Some(disp) = find_attached_virtual_display(&before_ids, &mons, spec.width, spec.height)
        {
            return Ok(disp);
        }
        if Instant::now() >= deadline {
            break;
        }
        std::thread::sleep(Duration::from_millis(50));
    }

    let scale = if hidpi { 2.0 } else { 1.0 };
    Ok(Display {
        id: 0,
        width: ((spec.width as f64) / scale).round() as i64,
        height: ((spec.height as f64) / scale).round() as i64,
        scale,
        x: 0.0,
        y: 0.0,
        is_main: false,
        name: "Kong Virtual Display".to_string(),
    })
}

pub fn destroy_virtual_display() -> Result<(), Error> {
    let connector = { ACTIVE_CONNECTOR.lock().unwrap().take() }.unwrap_or(KONG_VDD_REMOVE_ALL);
    let Some(ep) = open_vdd_endpoint() else {
        return Ok(());
    };
    let req = KongVddRemoveSpec {
        magic: KONG_VDD_MAGIC,
        version: KONG_VDD_VERSION,
        connector_index: connector,
        flags: 0,
    };
    let _ = send_vdd_ioctl(&ep, IOCTL_KONG_VDD_REMOVE_MONITOR, &req.to_bytes());
    if connector != KONG_VDD_REMOVE_ALL {
        let clear_all = KongVddRemoveSpec {
            magic: KONG_VDD_MAGIC,
            version: KONG_VDD_VERSION,
            connector_index: KONG_VDD_REMOVE_ALL,
            flags: 0,
        };
        let _ = send_vdd_ioctl(&ep, IOCTL_KONG_VDD_REMOVE_MONITOR, &clear_all.to_bytes());
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn ioctl_codes_and_abi_sizes_match_c_header() {
        assert_eq!(IOCTL_KONG_VDD_ENSURE_MONITOR, 0x0023_2000);
        assert_eq!(IOCTL_KONG_VDD_REMOVE_MONITOR, 0x0023_2004);
        assert_eq!(IOCTL_KONG_VDD_QUERY_STATE, 0x0023_2008);
        assert_eq!(IOCTL_KONG_VDD_PING, 0x0023_200C);

        assert_eq!(size_of::<KongVddMonitorSpec>(), 32);
        assert_eq!(size_of::<KongVddRemoveSpec>(), 16);
        assert_eq!(size_of::<KongVddStateResponse>(), 32);
    }

    #[test]
    fn monitor_spec_validation_clamps_and_aligns() {
        let default_spec = validate_and_clamp_monitor_spec(0, 0, 0, 0, false).unwrap();
        assert_eq!(default_spec.width, 1920);
        assert_eq!(default_spec.height, 1080);
        assert_eq!(default_spec.refresh_hz, 60);
        assert_eq!(default_spec.hidpi, 0);

        let hi_spec = validate_and_clamp_monitor_spec(1, 5121, 3001, 240, true).unwrap();
        assert_eq!(hi_spec.width, 3840);
        assert_eq!(hi_spec.height, 2160);
        assert_eq!(hi_spec.refresh_hz, 120);
        assert_eq!(hi_spec.hidpi, 1);

        let odd_spec = validate_and_clamp_monitor_spec(0, 1281, 721, 15, false).unwrap();
        assert_eq!(odd_spec.width, 1282);
        assert_eq!(odd_spec.height, 722);
        assert_eq!(odd_spec.refresh_hz, 30);

        assert!(validate_and_clamp_monitor_spec(4, 1920, 1080, 60, false).is_err());
    }

    #[test]
    fn ioctl_framing_and_response_roundtrip() {
        let spec = validate_and_clamp_monitor_spec(0, 2560, 1440, 120, true).unwrap();
        let req_bytes = spec.to_bytes();
        assert_eq!(req_bytes.len(), 32);

        let pipe_frame = encode_pipe_request(IOCTL_KONG_VDD_ENSURE_MONITOR, &req_bytes);
        assert_eq!(pipe_frame.len(), 48);
        assert_eq!(&pipe_frame[0..4], &KONG_VDD_MAGIC.to_le_bytes());
        assert_eq!(&pipe_frame[8..12], &IOCTL_KONG_VDD_ENSURE_MONITOR.to_le_bytes());
        assert_eq!(&pipe_frame[12..16], &32u32.to_le_bytes());

        let resp = KongVddStateResponse {
            magic: KONG_VDD_MAGIC,
            version: KONG_VDD_VERSION,
            active_count: 1,
            connector_index: 0,
            width: 2560,
            height: 1440,
            refresh_hz: 120,
            hidpi: 1,
        };
        let encoded = resp.to_bytes();
        let decoded = KongVddStateResponse::from_bytes(&encoded).unwrap();
        assert_eq!(decoded, resp);

        assert!(KongVddStateResponse::from_bytes(&encoded[..16]).is_err());
        let mut bad_magic = encoded.clone();
        bad_magic[0] = 0x00;
        assert!(KongVddStateResponse::from_bytes(&bad_magic).is_err());
    }

    #[test]
    fn multi_sz_interface_list_parses_multiple_paths() {
        let mut buf: Vec<u16> = Vec::new();
        buf.extend(r"\\?\ROOT#DISPLAY#0000#{7a6b29e4}".encode_utf16());
        buf.push(0);
        buf.extend(r"\\?\ROOT#DISPLAY#0001#{7a6b29e4}".encode_utf16());
        buf.push(0);
        buf.push(0);

        let list = decode_multi_sz_utf16(&buf);
        assert_eq!(
            list,
            vec![
                r"\\?\ROOT#DISPLAY#0000#{7a6b29e4}".to_string(),
                r"\\?\ROOT#DISPLAY#0001#{7a6b29e4}".to_string(),
            ]
        );
    }
}
