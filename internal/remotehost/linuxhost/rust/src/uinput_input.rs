#![allow(dead_code)]
//! Optional `/dev/uinput` virtual keyboard and pointer input injection.
//!
//! Layout-independent Linux evdev `KEY_*` scancodes (usable across X11,
//! Wayland lockscreens, and TTY/KDE greeter unlock without XKB keymap drift).

use crate::mygo::{Error, InputEvent};
use crate::x11_input::{KeyHoldTracker, LogicalKey};
use std::ffi::c_int;
use std::sync::Mutex;
use std::time::Instant;

pub const EV_SYN: u16 = 0x00;
pub const EV_KEY: u16 = 0x01;
pub const EV_REL: u16 = 0x02;
pub const EV_ABS: u16 = 0x03;
pub const SYN_REPORT: u16 = 0;

pub const BTN_LEFT: u16 = 0x110;
pub const BTN_RIGHT: u16 = 0x111;
pub const BTN_MIDDLE: u16 = 0x112;
pub const REL_X: u16 = 0x00;
pub const REL_Y: u16 = 0x01;
pub const REL_WHEEL: u16 = 0x08;
pub const REL_HWHEEL: u16 = 0x06;

// Standard Linux `<linux/input-event-codes.h>` keycodes
pub const KEY_ESC: u16 = 1;
pub const KEY_1: u16 = 2;
pub const KEY_2: u16 = 3;
pub const KEY_3: u16 = 4;
pub const KEY_4: u16 = 5;
pub const KEY_5: u16 = 6;
pub const KEY_6: u16 = 7;
pub const KEY_7: u16 = 8;
pub const KEY_8: u16 = 9;
pub const KEY_9: u16 = 10;
pub const KEY_0: u16 = 11;
pub const KEY_MINUS: u16 = 12;
pub const KEY_EQUAL: u16 = 13;
pub const KEY_BACKSPACE: u16 = 14;
pub const KEY_TAB: u16 = 15;
pub const KEY_Q: u16 = 16;
pub const KEY_W: u16 = 17;
pub const KEY_E: u16 = 18;
pub const KEY_R: u16 = 19;
pub const KEY_T: u16 = 20;
pub const KEY_Y: u16 = 21;
pub const KEY_U: u16 = 22;
pub const KEY_I: u16 = 23;
pub const KEY_O: u16 = 24;
pub const KEY_P: u16 = 25;
pub const KEY_LEFTBRACE: u16 = 26;
pub const KEY_RIGHTBRACE: u16 = 27;
pub const KEY_ENTER: u16 = 28;
pub const KEY_LEFTCTRL: u16 = 29;
pub const KEY_A: u16 = 30;
pub const KEY_S: u16 = 31;
pub const KEY_D: u16 = 32;
pub const KEY_F: u16 = 33;
pub const KEY_G: u16 = 34;
pub const KEY_H: u16 = 35;
pub const KEY_J: u16 = 36;
pub const KEY_K: u16 = 37;
pub const KEY_L: u16 = 38;
pub const KEY_SEMICOLON: u16 = 39;
pub const KEY_APOSTROPHE: u16 = 40;
pub const KEY_GRAVE: u16 = 41;
pub const KEY_LEFTSHIFT: u16 = 42;
pub const KEY_BACKSLASH: u16 = 43;
pub const KEY_Z: u16 = 44;
pub const KEY_X: u16 = 45;
pub const KEY_C: u16 = 46;
pub const KEY_V: u16 = 47;
pub const KEY_B: u16 = 48;
pub const KEY_N: u16 = 49;
pub const KEY_M: u16 = 50;
pub const KEY_COMMA: u16 = 51;
pub const KEY_DOT: u16 = 52;
pub const KEY_SLASH: u16 = 53;
pub const KEY_LEFTALT: u16 = 56;
pub const KEY_SPACE: u16 = 57;
pub const KEY_CAPSLOCK: u16 = 58;
pub const KEY_F1: u16 = 59;
pub const KEY_F2: u16 = 60;
pub const KEY_F3: u16 = 61;
pub const KEY_F4: u16 = 62;
pub const KEY_F5: u16 = 63;
pub const KEY_F6: u16 = 64;
pub const KEY_F7: u16 = 65;
pub const KEY_F8: u16 = 66;
pub const KEY_F9: u16 = 67;
pub const KEY_F10: u16 = 68;
pub const KEY_F11: u16 = 87;
pub const KEY_F12: u16 = 88;
pub const KEY_HOME: u16 = 102;
pub const KEY_UP: u16 = 103;
pub const KEY_PAGEUP: u16 = 104;
pub const KEY_LEFT: u16 = 105;
pub const KEY_RIGHT: u16 = 106;
pub const KEY_END: u16 = 107;
pub const KEY_DOWN: u16 = 108;
pub const KEY_PAGEDOWN: u16 = 109;
pub const KEY_DELETE: u16 = 111;
pub const KEY_LEFTMETA: u16 = 125;

#[repr(C)]
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct LinuxInputEvent {
    pub tv_sec: i64,
    pub tv_usec: i64,
    pub type_: u16,
    pub code: u16,
    pub value: i32,
}

impl LinuxInputEvent {
    pub fn new(type_: u16, code: u16, value: i32) -> Self {
        Self {
            tv_sec: 0,
            tv_usec: 0,
            type_,
            code,
            value,
        }
    }

    pub fn to_bytes(&self) -> Vec<u8> {
        let mut out = Vec::with_capacity(24);
        out.extend_from_slice(&self.tv_sec.to_ne_bytes());
        out.extend_from_slice(&self.tv_usec.to_ne_bytes());
        out.extend_from_slice(&self.type_.to_ne_bytes());
        out.extend_from_slice(&self.code.to_ne_bytes());
        out.extend_from_slice(&self.value.to_ne_bytes());
        out
    }
}

pub fn logical_key_to_evdev(key: &LogicalKey) -> Option<u16> {
    match key {
        LogicalKey::Named(s) => {
            let trimmed = if s.starts_with("key") && s.len() == 4 {
                &s[3..]
            } else if s.starts_with("digit") && s.len() == 6 {
                &s[5..]
            } else {
                s.as_str()
            };
            Some(match trimmed {
                "a" => KEY_A, "b" => KEY_B, "c" => KEY_C, "d" => KEY_D, "e" => KEY_E,
                "f" => KEY_F, "g" => KEY_G, "h" => KEY_H, "i" => KEY_I, "j" => KEY_J,
                "k" => KEY_K, "l" => KEY_L, "m" => KEY_M, "n" => KEY_N, "o" => KEY_O,
                "p" => KEY_P, "q" => KEY_Q, "r" => KEY_R, "s" => KEY_S, "t" => KEY_T,
                "u" => KEY_U, "v" => KEY_V, "w" => KEY_W, "x" => KEY_X, "y" => KEY_Y, "z" => KEY_Z,
                "0" => KEY_0, "1" => KEY_1, "2" => KEY_2, "3" => KEY_3, "4" => KEY_4,
                "5" => KEY_5, "6" => KEY_6, "7" => KEY_7, "8" => KEY_8, "9" => KEY_9,
                "=" => KEY_EQUAL, "-" => KEY_MINUS, "[" => KEY_LEFTBRACE, "]" => KEY_RIGHTBRACE,
                "\\" => KEY_BACKSLASH, ";" => KEY_SEMICOLON, "'" => KEY_APOSTROPHE,
                "," => KEY_COMMA, "." => KEY_DOT, "/" => KEY_SLASH, "`" => KEY_GRAVE,
                "enter" | "return" => KEY_ENTER,
                "tab" => KEY_TAB,
                "space" | " " => KEY_SPACE,
                "backspace" => KEY_BACKSPACE,
                "escape" | "esc" => KEY_ESC,
                "delete" => KEY_DELETE,
                "home" => KEY_HOME,
                "end" => KEY_END,
                "pageup" => KEY_PAGEUP,
                "pagedown" => KEY_PAGEDOWN,
                "left" | "arrowleft" => KEY_LEFT,
                "right" | "arrowright" => KEY_RIGHT,
                "up" | "arrowup" => KEY_UP,
                "down" | "arrowdown" => KEY_DOWN,
                "command" | "meta" | "cmd" => KEY_LEFTMETA,
                "shift" => KEY_LEFTSHIFT,
                "capslock" => KEY_CAPSLOCK,
                "alt" | "option" => KEY_LEFTALT,
                "control" | "ctrl" => KEY_LEFTCTRL,
                "f1" => KEY_F1, "f2" => KEY_F2, "f3" => KEY_F3, "f4" => KEY_F4,
                "f5" => KEY_F5, "f6" => KEY_F6, "f7" => KEY_F7, "f8" => KEY_F8,
                "f9" => KEY_F9, "f10" => KEY_F10, "f11" => KEY_F11, "f12" => KEY_F12,
                _ => return None,
            })
        }
        LogicalKey::MacCode(code) => Some(match *code {
            0 => KEY_A, 1 => KEY_S, 2 => KEY_D, 3 => KEY_F, 4 => KEY_H, 5 => KEY_G, 6 => KEY_Z,
            7 => KEY_X, 8 => KEY_C, 9 => KEY_V, 11 => KEY_B, 12 => KEY_Q, 13 => KEY_W, 14 => KEY_E,
            15 => KEY_R, 16 => KEY_Y, 17 => KEY_T, 18 => KEY_1, 19 => KEY_2, 20 => KEY_3,
            21 => KEY_4, 22 => KEY_6, 23 => KEY_5, 24 => KEY_EQUAL, 25 => KEY_9, 26 => KEY_7,
            27 => KEY_MINUS, 28 => KEY_8, 29 => KEY_0, 30 => KEY_RIGHTBRACE, 31 => KEY_O,
            32 => KEY_U, 33 => KEY_LEFTBRACE, 34 => KEY_I, 35 => KEY_P, 36 => KEY_ENTER,
            37 => KEY_L, 38 => KEY_J, 39 => KEY_APOSTROPHE, 40 => KEY_K, 41 => KEY_SEMICOLON,
            42 => KEY_BACKSLASH, 43 => KEY_COMMA, 44 => KEY_SLASH, 45 => KEY_N, 46 => KEY_M,
            47 => KEY_DOT, 48 => KEY_TAB, 49 => KEY_SPACE, 50 => KEY_GRAVE, 51 => KEY_BACKSPACE,
            53 => KEY_ESC, 55 => KEY_LEFTMETA, 56 => KEY_LEFTSHIFT, 57 => KEY_CAPSLOCK,
            58 => KEY_LEFTALT, 59 => KEY_LEFTCTRL,
            115 => KEY_HOME, 116 => KEY_PAGEUP, 117 => KEY_DELETE, 119 => KEY_END, 121 => KEY_PAGEDOWN,
            122 => KEY_F1, 120 => KEY_F2, 99 => KEY_F3, 118 => KEY_F4, 96 => KEY_F5, 97 => KEY_F6,
            98 => KEY_F7, 100 => KEY_F8, 101 => KEY_F9, 109 => KEY_F10, 103 => KEY_F11, 111 => KEY_F12,
            123 => KEY_LEFT, 124 => KEY_RIGHT, 125 => KEY_DOWN, 126 => KEY_UP,
            _ => return None,
        }),
    }
}

/// Converts printable ASCII text (e.g. lockscreen password entry via `/dev/uinput`)
/// into a sequence of evdev press/release events (including Shift for uppercase/symbols).
pub fn text_to_evdev_events(text: &str) -> Vec<LinuxInputEvent> {
    let mut out = Vec::new();
    for ch in text.chars() {
        let (code, need_shift) = match ch {
            'a'..='z' => {
                let Some(k) = logical_key_to_evdev(&LogicalKey::Named(ch.to_string())) else { continue };
                (k, false)
            }
            'A'..='Z' => {
                let Some(k) = logical_key_to_evdev(&LogicalKey::Named(ch.to_ascii_lowercase().to_string())) else { continue };
                (k, true)
            }
            '0'..='9' => {
                let Some(k) = logical_key_to_evdev(&LogicalKey::Named(ch.to_string())) else { continue };
                (k, false)
            }
            ' ' => (KEY_SPACE, false),
            '\n' => (KEY_ENTER, false),
            '-' => (KEY_MINUS, false),
            '_' => (KEY_MINUS, true),
            '=' => (KEY_EQUAL, false),
            '+' => (KEY_EQUAL, true),
            '[' => (KEY_LEFTBRACE, false),
            '{' => (KEY_LEFTBRACE, true),
            ']' => (KEY_RIGHTBRACE, false),
            '}' => (KEY_RIGHTBRACE, true),
            ';' => (KEY_SEMICOLON, false),
            ':' => (KEY_SEMICOLON, true),
            '\'' => (KEY_APOSTROPHE, false),
            '"' => (KEY_APOSTROPHE, true),
            ',' => (KEY_COMMA, false),
            '<' => (KEY_COMMA, true),
            '.' => (KEY_DOT, false),
            '>' => (KEY_DOT, true),
            '/' => (KEY_SLASH, false),
            '?' => (KEY_SLASH, true),
            '\\' => (KEY_BACKSLASH, false),
            '|' => (KEY_BACKSLASH, true),
            '!' => (KEY_1, true),
            '@' => (KEY_2, true),
            '#' => (KEY_3, true),
            '$' => (KEY_4, true),
            '%' => (KEY_5, true),
            '^' => (KEY_6, true),
            '&' => (KEY_7, true),
            '*' => (KEY_8, true),
            '(' => (KEY_9, true),
            ')' => (KEY_0, true),
            _ => continue,
        };
        if need_shift {
            out.push(LinuxInputEvent::new(EV_KEY, KEY_LEFTSHIFT, 1));
        }
        out.push(LinuxInputEvent::new(EV_KEY, code, 1));
        out.push(LinuxInputEvent::new(EV_SYN, SYN_REPORT, 0));
        out.push(LinuxInputEvent::new(EV_KEY, code, 0));
        if need_shift {
            out.push(LinuxInputEvent::new(EV_KEY, KEY_LEFTSHIFT, 0));
        }
        out.push(LinuxInputEvent::new(EV_SYN, SYN_REPORT, 0));
    }
    out
}

pub struct UinputDevice {
    fd: c_int,
    tracker: Mutex<KeyHoldTracker>,
}

impl Drop for UinputDevice {
    fn drop(&mut self) {
        let _ = self.release();
        if self.fd >= 0 {
            #[cfg(target_os = "linux")]
            unsafe {
                const UI_DEV_DESTROY: libc::c_ulong = 0x5502;
                let _ = libc::ioctl(self.fd, UI_DEV_DESTROY);
                let _ = libc::close(self.fd);
            }
            self.fd = -1;
        }
    }
}

impl UinputDevice {
    pub fn open() -> Result<Self, String> {
        #[cfg(target_os = "linux")]
        {
            const UI_SET_EVBIT: libc::c_ulong = 0x4004_5564;
            const UI_SET_KEYBIT: libc::c_ulong = 0x4004_5565;
            const UI_SET_RELBIT: libc::c_ulong = 0x4004_5566;
            const UI_DEV_CREATE: libc::c_ulong = 0x5501;

            #[repr(C)]
            struct UinputUserDev {
                name: [u8; 80],
                id_bustype: u16,
                id_vendor: u16,
                id_product: u16,
                id_version: u16,
                ff_effects_max: u32,
                absmax: [i32; 64],
                absmin: [i32; 64],
                absfuzz: [i32; 64],
                absflat: [i32; 64],
            }

            let fd = unsafe { libc::open(c"/dev/uinput".as_ptr(), libc::O_WRONLY | libc::O_NONBLOCK) };
            if fd < 0 {
                return Err("open(/dev/uinput) denied or unavailable".to_string());
            }
            unsafe {
                let _ = libc::ioctl(fd, UI_SET_EVBIT, EV_KEY as libc::c_int);
                let _ = libc::ioctl(fd, UI_SET_EVBIT, EV_REL as libc::c_int);
                for code in 1..=248 {
                    let _ = libc::ioctl(fd, UI_SET_KEYBIT, code);
                }
                for btn in [BTN_LEFT, BTN_RIGHT, BTN_MIDDLE] {
                    let _ = libc::ioctl(fd, UI_SET_KEYBIT, btn as libc::c_int);
                }
                for rel in [REL_X, REL_Y, REL_WHEEL, REL_HWHEEL] {
                    let _ = libc::ioctl(fd, UI_SET_RELBIT, rel as libc::c_int);
                }
                let mut dev: UinputUserDev = std::mem::zeroed();
                let label = b"Kong Virtual Input";
                dev.name[..label.len()].copy_from_slice(label);
                dev.id_bustype = 0x03; // BUS_USB
                dev.id_vendor = 0x1d6b;
                dev.id_product = 0x0104;
                dev.id_version = 1;
                let w = libc::write(fd, (&dev as *const UinputUserDev).cast(), std::mem::size_of::<UinputUserDev>());
                if w < 0 || libc::ioctl(fd, UI_DEV_CREATE) < 0 {
                    libc::close(fd);
                    return Err("uinput UI_DEV_CREATE failed".to_string());
                }
            }
            Ok(Self {
                fd,
                tracker: Mutex::new(KeyHoldTracker::default()),
            })
        }
        #[cfg(not(target_os = "linux"))]
        {
            Err("/dev/uinput is Linux-only".to_string())
        }
    }

    pub fn write_events(&self, evs: &[LinuxInputEvent]) -> Result<(), Error> {
        if self.fd < 0 {
            return Err(Error::other("uinput closed"));
        }
        for ev in evs {
            let bytes = ev.to_bytes();
            let written = unsafe {
                libc::write(self.fd, bytes.as_ptr().cast(), bytes.len())
            };
            if written < 0 {
                return Err(Error::other("write(/dev/uinput) failed"));
            }
        }
        Ok(())
    }

    pub fn send_input(&self, events: &[InputEvent]) -> Result<(), Error> {
        let now = Instant::now();
        let mut batch = Vec::new();
        {
            let mut tr = self.tracker.lock().unwrap();
            let (exp, _) = tr.sweep_expired(now);
            for a in exp {
                if let Some(kc) = logical_key_to_evdev(&a.key) {
                    batch.push(LinuxInputEvent::new(EV_KEY, kc, 0));
                    batch.push(LinuxInputEvent::new(EV_SYN, SYN_REPORT, 0));
                }
            }
            for ev in events {
                match ev.kind.as_str() {
                    "key_down" | "key_up" => {
                        let (actions, _) = tr.process_key_event(ev, now);
                        for a in actions {
                            if let Some(kc) = logical_key_to_evdev(&a.key) {
                                batch.push(LinuxInputEvent::new(EV_KEY, kc, if a.down { 1 } else { 0 }));
                                batch.push(LinuxInputEvent::new(EV_SYN, SYN_REPORT, 0));
                            }
                        }
                    }
                    "text" => batch.extend(text_to_evdev_events(&ev.text)),
                    _ => {}
                }
            }
        }
        self.write_events(&batch)
    }

    pub fn release(&self) -> Result<(), Error> {
        let (keys, btns, _) = self.tracker.lock().unwrap().release_all();
        let mut batch = Vec::new();
        for a in keys {
            if let Some(kc) = logical_key_to_evdev(&a.key) {
                batch.push(LinuxInputEvent::new(EV_KEY, kc, 0));
            }
        }
        for b in btns {
            let code = match b.as_str() {
                "right" => BTN_RIGHT,
                "middle" => BTN_MIDDLE,
                _ => BTN_LEFT,
            };
            batch.push(LinuxInputEvent::new(EV_KEY, code, 0));
        }
        if !batch.is_empty() {
            batch.push(LinuxInputEvent::new(EV_SYN, SYN_REPORT, 0));
            let _ = self.write_events(&batch);
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn evdev_key_mapping_covers_named_and_mac_keycodes() {
        assert_eq!(logical_key_to_evdev(&LogicalKey::Named("a".into())), Some(KEY_A));
        assert_eq!(logical_key_to_evdev(&LogicalKey::Named("cmd".into())), Some(KEY_LEFTMETA));
        assert_eq!(logical_key_to_evdev(&LogicalKey::MacCode(36)), Some(KEY_ENTER));
        assert_eq!(logical_key_to_evdev(&LogicalKey::MacCode(53)), Some(KEY_ESC));
    }

    #[test]
    fn text_to_evdev_injects_shift_and_sync_events() {
        let evs = text_to_evdev_events("Ab!");
        assert!(evs.iter().any(|e| e.type_ == EV_KEY && e.code == KEY_LEFTSHIFT && e.value == 1));
        assert!(evs.iter().any(|e| e.type_ == EV_KEY && e.code == KEY_A && e.value == 1));
        assert!(evs.iter().any(|e| e.type_ == EV_KEY && e.code == KEY_1 && e.value == 1));
        assert!(evs.iter().any(|e| e.type_ == EV_SYN && e.code == SYN_REPORT));
        assert_eq!(evs[0].to_bytes().len(), 24);
    }
}
