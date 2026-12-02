#![allow(dead_code)]
//! PulseAudio / PipeWire `@DEFAULT_MONITOR@` audio capture (`dlopen`),
//! `kong-remote-sink` null-sink host mute routing, and Linux privacy
//! (`curtain` / `screen_off`) apply & restore planning (KDE, GNOME, X11).

use crate::dlopen::DynLib;
use crate::mygo::{Codec, Frame, PrivacyState};
use std::ffi::{c_char, c_int, c_void, CString};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::mpsc::SyncSender;
use std::sync::{Arc, Mutex};
use std::thread::JoinHandle;
use std::time::{Duration, Instant};

pub const AUDIO_SAMPLE_RATE: u32 = 48_000;
pub const AUDIO_CHANNELS: u8 = 2;
pub const FRAMES_PER_AAC_PACKET: usize = 1024;
pub const PACKET_PCM_BYTES: usize = FRAMES_PER_AAC_PACKET * (AUDIO_CHANNELS as usize) * 2;
pub const SILENCE_PEAK_I16: i16 = 4;
pub const KONG_REMOTE_SINK_NAME: &str = "kong-remote-sink";
pub const KONG_REMOTE_SINK_MONITOR: &str = "kong-remote-sink.monitor";

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum LinuxDesktopKind {
    KdeWayland,
    GnomeWayland,
    X11,
    Headless,
}

impl LinuxDesktopKind {
    pub fn detect() -> Self {
        let sess = std::env::var("XDG_SESSION_TYPE").unwrap_or_default().to_ascii_lowercase();
        let desk = std::env::var("XDG_CURRENT_DESKTOP").unwrap_or_default().to_ascii_uppercase();
        if sess == "wayland" {
            if desk.contains("KDE") || desk.contains("PLASMA") {
                return Self::KdeWayland;
            }
            if desk.contains("GNOME") {
                return Self::GnomeWayland;
            }
        }
        if std::env::var("DISPLAY").map(|d| !d.is_empty()).unwrap_or(false) {
            return Self::X11;
        }
        Self::Headless
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct CommandStep {
    pub program: String,
    pub args: Vec<String>,
}

impl CommandStep {
    pub fn new(program: &str, args: &[&str]) -> Self {
        Self {
            program: program.to_string(),
            args: args.iter().map(|s| (*s).to_string()).collect(),
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AudioMuteSnapshot {
    pub previous_default_sink: String,
    pub moved_sink_inputs: Vec<String>,
    pub null_sink_module_id: Option<String>,
    pub capture_source: String,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AudioMutePlan {
    pub apply_steps: Vec<CommandStep>,
    pub capture_source: String,
    pub restore_steps: Vec<CommandStep>,
}

/// Builds deterministic PulseAudio / PipeWire (`pactl`) apply & restore steps for
/// `HostMuted == true` using a `kong-remote-sink` null sink.
pub fn build_audio_mute_plan(
    previous_default_sink: &str,
    active_sink_inputs: &[String],
    module_id_placeholder: Option<&str>,
) -> AudioMutePlan {
    let mut apply_steps = vec![
        CommandStep::new(
            "pactl",
            &[
                "load-module",
                "module-null-sink",
                "sink_name=kong-remote-sink",
                "sink_properties=device.description=KongRemoteSink",
            ],
        ),
        CommandStep::new("pactl", &["set-default-sink", KONG_REMOTE_SINK_NAME]),
    ];
    for id in active_sink_inputs {
        apply_steps.push(CommandStep::new("pactl", &["move-sink-input", id, KONG_REMOTE_SINK_NAME]));
    }

    let mut restore_steps = Vec::new();
    if !previous_default_sink.trim().is_empty() {
        restore_steps.push(CommandStep::new("pactl", &["set-default-sink", previous_default_sink]));
        for id in active_sink_inputs {
            restore_steps.push(CommandStep::new("pactl", &["move-sink-input", id, previous_default_sink]));
        }
    }
    if let Some(mod_id) = module_id_placeholder.filter(|m| !m.is_empty()) {
        restore_steps.push(CommandStep::new("pactl", &["unload-module", mod_id]));
    }

    AudioMutePlan {
        apply_steps,
        capture_source: KONG_REMOTE_SINK_MONITOR.to_string(),
        restore_steps,
    }
}

#[derive(Debug, Clone, PartialEq)]
pub struct X11OutputBrightness {
    pub output_name: String,
    pub original_brightness: f64,
}

#[derive(Debug, Clone, PartialEq)]
pub struct PrivacyCommandPlan {
    pub mode: String,
    pub apply_steps: Vec<CommandStep>,
    pub restore_steps: Vec<CommandStep>,
}

/// Builds desktop-specific privacy mode apply & restore steps (`curtain` / `screen_off` / `off`)
/// matching Spec §8.3 across KDE Wayland (`kscreen-doctor`), GNOME Wayland (`Mutter PowerSaveMode=3`),
/// and X11 (`xrandr --brightness 0`).
pub fn build_privacy_plan(
    desktop: LinuxDesktopKind,
    mode: &str,
    outputs: &[X11OutputBrightness],
    uinput_active: bool,
) -> Result<PrivacyCommandPlan, String> {
    match mode {
        "off" => Ok(PrivacyCommandPlan {
            mode: "off".to_string(),
            apply_steps: Vec::new(),
            restore_steps: Vec::new(),
        }),
        "curtain" => match desktop {
            LinuxDesktopKind::KdeWayland => {
                let mut apply = vec![CommandStep::new("kscreen-doctor", &["--dpms", "off"])];
                let mut restore = vec![CommandStep::new("kscreen-doctor", &["--dpms", "on"])];
                if uinput_active {
                    for out in outputs {
                        apply.push(CommandStep::new("kscreen-doctor", &[&format!("output.{}.disable", out.output_name)]));
                        restore.push(CommandStep::new("kscreen-doctor", &[&format!("output.{}.enable", out.output_name)]));
                    }
                }
                Ok(PrivacyCommandPlan {
                    mode: "curtain".to_string(),
                    apply_steps: apply,
                    restore_steps: restore,
                })
            }
            LinuxDesktopKind::GnomeWayland => Ok(PrivacyCommandPlan {
                mode: "curtain".to_string(),
                apply_steps: vec![CommandStep::new(
                    "gdbus",
                    &[
                        "call", "--session",
                        "--dest", "org.gnome.Mutter.DisplayConfig",
                        "--object-path", "/org/gnome/Mutter/DisplayConfig",
                        "--method", "org.freedesktop.DBus.Properties.Set",
                        "org.gnome.Mutter.DisplayConfig", "PowerSaveMode", "<int32 3>",
                    ],
                )],
                restore_steps: vec![CommandStep::new(
                    "gdbus",
                    &[
                        "call", "--session",
                        "--dest", "org.gnome.Mutter.DisplayConfig",
                        "--object-path", "/org/gnome/Mutter/DisplayConfig",
                        "--method", "org.freedesktop.DBus.Properties.Set",
                        "org.gnome.Mutter.DisplayConfig", "PowerSaveMode", "<int32 0>",
                    ],
                )],
            }),
            LinuxDesktopKind::X11 => {
                let mut apply = Vec::new();
                let mut restore = Vec::new();
                for out in outputs {
                    apply.push(CommandStep::new("xrandr", &["--output", &out.output_name, "--brightness", "0"]));
                    restore.push(CommandStep::new(
                        "xrandr",
                        &["--output", &out.output_name, "--brightness", &format!("{:.2}", out.original_brightness)],
                    ));
                }
                Ok(PrivacyCommandPlan {
                    mode: "curtain".to_string(),
                    apply_steps: apply,
                    restore_steps: restore,
                })
            }
            LinuxDesktopKind::Headless => Err("privacy curtain unsupported on headless session".to_string()),
        },
        "screen_off" => match desktop {
            LinuxDesktopKind::KdeWayland => {
                let mut apply = Vec::new();
                let mut restore = Vec::new();
                for out in outputs {
                    apply.push(CommandStep::new("kscreen-doctor", &[&format!("output.{}.disable", out.output_name)]));
                    restore.push(CommandStep::new("kscreen-doctor", &[&format!("output.{}.enable", out.output_name)]));
                }
                if apply.is_empty() {
                    apply.push(CommandStep::new("kscreen-doctor", &["--dpms", "off"]));
                    restore.push(CommandStep::new("kscreen-doctor", &["--dpms", "on"]));
                }
                Ok(PrivacyCommandPlan {
                    mode: "screen_off".to_string(),
                    apply_steps: apply,
                    restore_steps: restore,
                })
            }
            LinuxDesktopKind::GnomeWayland => Ok(PrivacyCommandPlan {
                mode: "screen_off".to_string(),
                apply_steps: vec![CommandStep::new(
                    "gdbus",
                    &[
                        "call", "--session",
                        "--dest", "org.gnome.Mutter.DisplayConfig",
                        "--object-path", "/org/gnome/Mutter/DisplayConfig",
                        "--method", "org.freedesktop.DBus.Properties.Set",
                        "org.gnome.Mutter.DisplayConfig", "PowerSaveMode", "<int32 3>",
                    ],
                )],
                restore_steps: vec![CommandStep::new(
                    "gdbus",
                    &[
                        "call", "--session",
                        "--dest", "org.gnome.Mutter.DisplayConfig",
                        "--object-path", "/org/gnome/Mutter/DisplayConfig",
                        "--method", "org.freedesktop.DBus.Properties.Set",
                        "org.gnome.Mutter.DisplayConfig", "PowerSaveMode", "<int32 0>",
                    ],
                )],
            }),
            LinuxDesktopKind::X11 => {
                let mut apply = Vec::new();
                let mut restore = Vec::new();
                for out in outputs {
                    apply.push(CommandStep::new("xrandr", &["--output", &out.output_name, "--brightness", "0"]));
                    restore.push(CommandStep::new(
                        "xrandr",
                        &["--output", &out.output_name, "--brightness", &format!("{:.2}", out.original_brightness)],
                    ));
                }
                Ok(PrivacyCommandPlan {
                    mode: "screen_off".to_string(),
                    apply_steps: apply,
                    restore_steps: restore,
                })
            }
            LinuxDesktopKind::Headless => Err("screen_off unsupported on headless session".to_string()),
        },
        other => Err(format!("unsupported privacy mode {other:?}")),
    }
}

pub fn supported_privacy_modes(desktop: LinuxDesktopKind) -> Vec<String> {
    match desktop {
        LinuxDesktopKind::Headless => vec!["off".to_string()],
        _ => vec!["off".to_string(), "curtain".to_string(), "screen_off".to_string()],
    }
}

pub struct LinuxPrivacyController {
    state: Mutex<(String, bool, Vec<CommandStep>, Option<AudioMutePlan>)>,
}

impl Default for LinuxPrivacyController {
    fn default() -> Self {
        Self {
            state: Mutex::new(("off".to_string(), false, Vec::new(), None)),
        }
    }
}

impl LinuxPrivacyController {
    pub fn set_privacy_mode(&self, mode: &str) -> PrivacyState {
        let desktop = LinuxDesktopKind::detect();
        let supported = supported_privacy_modes(desktop);
        let mut guard = self.state.lock().unwrap();
        if mode == "off" || !supported.iter().any(|m| m == mode) {
            for step in &guard.2 {
                let _ = std::process::Command::new(&step.program).args(&step.args).status();
            }
            guard.0 = "off".to_string();
            guard.2.clear();
            return PrivacyState {
                mode: "off".to_string(),
                host_muted: guard.1,
                supported_modes: supported,
            };
        }
        let outputs: Vec<X11OutputBrightness> = crate::x11_displays::enumerate_x11_monitors()
            .into_iter()
            .map(|m| X11OutputBrightness {
                output_name: m.name,
                original_brightness: 1.0,
            })
            .collect();
        if let Ok(plan) = build_privacy_plan(desktop, mode, &outputs, false) {
            for step in &plan.apply_steps {
                let _ = std::process::Command::new(&step.program).args(&step.args).status();
            }
            guard.0 = plan.mode.clone();
            guard.2 = plan.restore_steps;
        }
        PrivacyState {
            mode: guard.0.clone(),
            host_muted: guard.1,
            supported_modes: supported,
        }
    }

    pub fn set_host_audio_mute(&self, muted: bool) {
        let mut guard = self.state.lock().unwrap();
        if muted == guard.1 {
            return;
        }
        if !muted {
            if let Some(plan) = guard.3.take() {
                for step in &plan.restore_steps {
                    let _ = std::process::Command::new(&step.program).args(&step.args).status();
                }
            }
            guard.1 = false;
            return;
        }
        let prev_sink = std::process::Command::new("pactl")
            .arg("get-default-sink")
            .output()
            .ok()
            .filter(|o| o.status.success())
            .map(|o| String::from_utf8_lossy(&o.stdout).trim().to_string())
            .unwrap_or_default();
        let mut plan = build_audio_mute_plan(&prev_sink, &[], None);
        let mut mod_id: Option<String> = None;
        for (idx, step) in plan.apply_steps.iter().enumerate() {
            if let Ok(out) = std::process::Command::new(&step.program).args(&step.args).output() {
                if idx == 0 && out.status.success() {
                    let s = String::from_utf8_lossy(&out.stdout).trim().to_string();
                    if !s.is_empty() {
                        mod_id = Some(s);
                    }
                }
            }
        }
        if let Some(id) = mod_id.as_deref() {
            plan = build_audio_mute_plan(&prev_sink, &[], Some(id));
        }
        guard.1 = true;
        guard.3 = Some(plan);
    }

    pub fn capture_source_name(&self) -> String {
        let guard = self.state.lock().unwrap();
        if guard.1 {
            KONG_REMOTE_SINK_MONITOR.to_string()
        } else {
            "@DEFAULT_MONITOR@".to_string()
        }
    }

    pub fn restore_all(&self) {
        let _ = self.set_privacy_mode("off");
        self.set_host_audio_mute(false);
    }
}

// ============================================================================
// Runtime `dlopen` PulseAudio Capture Loop (`libpulse-simple.so.0`)
// ============================================================================

#[repr(C)]
struct PaSampleSpec {
    format: c_int, // PA_SAMPLE_S16LE = 3
    rate: u32,
    channels: u8,
}

type FnPaSimpleNew = unsafe extern "C" fn(
    *const c_char, *const c_char, c_int, *const c_char, *const c_char,
    *const PaSampleSpec, *const c_void, *const c_void, *mut c_int,
) -> *mut c_void;
type FnPaSimpleRead = unsafe extern "C" fn(*mut c_void, *mut c_void, usize, *mut c_int) -> c_int;
type FnPaSimpleFree = unsafe extern "C" fn(*mut c_void);

pub struct AudioCaptureHandle {
    join: Option<JoinHandle<()>>,
}

impl AudioCaptureHandle {
    pub fn start(
        stop: Arc<AtomicBool>,
        tx: SyncSender<Frame>,
        start_time: Instant,
        source_name: String,
    ) -> Self {
        let join = std::thread::Builder::new()
            .name("linuxhost-pulse-audio".to_string())
            .spawn(move || {
                run_pulse_loop(&stop, &tx, start_time, &source_name);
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

fn run_pulse_loop(
    stop: &AtomicBool,
    tx: &SyncSender<Frame>,
    start_time: Instant,
    source_name: &str,
) {
    let Ok(lib) = DynLib::open_any(&["libpulse-simple.so.0", "libpulse-simple.so"]) else {
        return;
    };
    let (Ok(pa_new), Ok(pa_read), Ok(pa_free)) = (unsafe {
        (
            lib.sym::<FnPaSimpleNew>(c"pa_simple_new"),
            lib.sym::<FnPaSimpleRead>(c"pa_simple_read"),
            lib.sym::<FnPaSimpleFree>(c"pa_simple_free"),
        )
    }) else {
        return;
    };

    let spec = PaSampleSpec {
        format: 3, // PA_SAMPLE_S16LE
        rate: AUDIO_SAMPLE_RATE,
        channels: AUDIO_CHANNELS,
    };
    let app_name = CString::new("Kong").unwrap();
    let stream_name = CString::new("Remote Desktop Audio").unwrap();
    let dev = CString::new(source_name).unwrap();
    let mut pa_err: c_int = 0;

    let pa = unsafe {
        pa_new(
            std::ptr::null(),
            app_name.as_ptr(),
            2, // PA_STREAM_RECORD
            dev.as_ptr(),
            stream_name.as_ptr(),
            &spec,
            std::ptr::null(),
            std::ptr::null(),
            &mut pa_err,
        )
    };
    if pa.is_null() {
        return;
    }

    let mut pcm = vec![0u8; PACKET_PCM_BYTES];
    let mut silence_hangover = 0u8;
    while !stop.load(Ordering::Acquire) {
        let mut rd_err = 0;
        let rc = unsafe { pa_read(pa, pcm.as_mut_ptr().cast(), pcm.len(), &mut rd_err) };
        if rc < 0 {
            std::thread::sleep(Duration::from_millis(20));
            continue;
        }
        let has_signal = pcm.chunks_exact(2).any(|pair| {
            i16::from_le_bytes([pair[0], pair[1]]).abs() >= SILENCE_PEAK_I16
        });
        if has_signal {
            silence_hangover = 3;
        } else if silence_hangover > 0 {
            silence_hangover -= 1;
        } else {
            continue;
        }
        let pts = start_time.elapsed().as_micros() as i64;
        let _ = tx.try_send(Frame {
            data: pcm.clone(),
            codec: Codec::CodecAAC,
            keyframe: true,
            width: 0,
            height: 0,
            pts_micros: pts,
            avcc: vec![0x11, 0x90], // AudioSpecificConfig: AAC-LC 48kHz stereo
            capture_delay_us: 0,
            encode_delay_us: 0,
        });
    }
    unsafe {
        pa_free(pa);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn audio_mute_plan_routes_through_kong_remote_sink_and_restores() {
        let plan = build_audio_mute_plan(
            "alsa_output.pci-0000_00_1f.3.analog-stereo",
            &["41".into(), "42".into()],
            Some("99"),
        );
        assert_eq!(plan.capture_source, "kong-remote-sink.monitor");
        assert_eq!(plan.apply_steps[0].program, "pactl");
        assert!(plan.apply_steps[0].args.contains(&"sink_name=kong-remote-sink".to_string()));
        assert_eq!(plan.apply_steps[1].args, vec!["set-default-sink", "kong-remote-sink"]);
        assert_eq!(plan.apply_steps[2].args, vec!["move-sink-input", "41", "kong-remote-sink"]);

        assert_eq!(
            plan.restore_steps[0].args,
            vec!["set-default-sink", "alsa_output.pci-0000_00_1f.3.analog-stereo"]
        );
        assert_eq!(
            plan.restore_steps[1].args,
            vec!["move-sink-input", "41", "alsa_output.pci-0000_00_1f.3.analog-stereo"]
        );
        assert_eq!(plan.restore_steps[3].args, vec!["unload-module", "99"]);
    }

    #[test]
    fn privacy_plans_cover_kde_gnome_and_x11_curtain_and_screen_off() {
        let outs = vec![X11OutputBrightness {
            output_name: "DP-1".into(),
            original_brightness: 0.85,
        }];

        let kde_off = build_privacy_plan(LinuxDesktopKind::KdeWayland, "screen_off", &outs, false).unwrap();
        assert_eq!(kde_off.apply_steps[0].program, "kscreen-doctor");
        assert_eq!(kde_off.apply_steps[0].args, vec!["output.DP-1.disable"]);
        assert_eq!(kde_off.restore_steps[0].args, vec!["output.DP-1.enable"]);

        let gnome_off = build_privacy_plan(LinuxDesktopKind::GnomeWayland, "screen_off", &outs, false).unwrap();
        assert_eq!(gnome_off.apply_steps[0].program, "gdbus");
        assert!(gnome_off.apply_steps[0].args.contains(&"<int32 3>".to_string()));
        assert!(gnome_off.restore_steps[0].args.contains(&"<int32 0>".to_string()));

        let x11_curtain = build_privacy_plan(LinuxDesktopKind::X11, "curtain", &outs, false).unwrap();
        assert_eq!(x11_curtain.apply_steps[0].args, vec!["--output", "DP-1", "--brightness", "0"]);
        assert_eq!(x11_curtain.restore_steps[0].args, vec!["--output", "DP-1", "--brightness", "0.85"]);

        assert!(build_privacy_plan(LinuxDesktopKind::Headless, "screen_off", &outs, false).is_err());
    }
}
