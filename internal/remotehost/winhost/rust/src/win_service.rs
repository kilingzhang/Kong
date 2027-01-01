use crate::mygo::{
    AppEntry, CaptureOptions, ClipboardSnapshot, Context, CursorState, Display, DisplayMode,
    EncoderState, Error, Frame, Info, InputCount, InputEvent, PrivacyState, ReachState, SecurityState, Service, Stream,
    StreamLimits, Window, WindowPlacement,
};
use crate::win_capture::start_capture_stream;
use crate::win_clipboard::ClipboardManager;
use crate::win_cursor::CursorTracker;
use crate::win_displays::{ensure_dpi_aware, to_go_displays, DisplayModeManager};
use crate::win_encoder::EncoderRegistry;
use crate::win_input::InputController;
use crate::win_system::{
    desktop, host_info, lock_workstation, security_state, verify_peer_process, Desktop, KeepAwakeState,
};
use crate::win_workspace::{list_windows, WorkspaceManager};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;

pub struct WinHostService {
    display_modes: DisplayModeManager,
    workspace: WorkspaceManager,
    input: InputController,
    clipboard: ClipboardManager,
    cursor: CursorTracker,
    encoders: Arc<EncoderRegistry>,
    keep_awake: KeepAwakeState,
    closed: Arc<AtomicBool>,
}

impl WinHostService {
    pub fn new() -> Result<Arc<dyn Service>, Error> {
        ensure_dpi_aware();
        Ok(Arc::new(Self {
            display_modes: DisplayModeManager::default(),
            workspace: WorkspaceManager::default(),
            input: InputController::default(),
            clipboard: ClipboardManager::default(),
            cursor: CursorTracker::default(),
            encoders: Arc::new(EncoderRegistry::default()),
            keep_awake: KeepAwakeState::default(),
            closed: Arc::new(AtomicBool::new(false)),
        }))
    }
}

impl Service for WinHostService {
    fn info(&self, _ctx: &Context) -> Result<Info, Error> {
        Ok(host_info())
    }

    fn displays(&self, _ctx: &Context) -> Result<Vec<Display>, Error> {
        Ok(to_go_displays())
    }

    fn windows(&self, _ctx: &Context) -> Result<Vec<Window>, Error> {
        list_windows()
    }

    fn capture(
        &self,
        _ctx: &Context,
        encoder_id: String,
        opts: CaptureOptions,
        limits: StreamLimits,
    ) -> Stream<Result<Frame, Error>> {
        start_capture_stream(
            Arc::clone(&self.closed),
            encoder_id,
            opts,
            limits,
            Arc::clone(&self.encoders),
        )
    }

    fn request_keyframe(&self, _ctx: &Context, encoder_id: String) -> Result<(), Error> {
        self.encoders.request_keyframe(&encoder_id);
        Ok(())
    }

    fn hold(&self, _ctx: &Context, encoder_id: String, ms: i64) -> Result<(), Error> {
        self.encoders.hold(&encoder_id, ms);
        Ok(())
    }

    fn set_stream_limits(
        &self,
        _ctx: &Context,
        encoder_id: String,
        limits: StreamLimits,
    ) -> Result<(), Error> {
        self.encoders.set_stream_limits(&encoder_id, &limits);
        Ok(())
    }

    fn encoder(&self, _ctx: &Context, encoder_id: String) -> Result<EncoderState, Error> {
        Ok(self.encoders.encoder(&encoder_id))
    }

    fn set_privacy_mode(&self, _ctx: &Context, mode: String) -> Result<PrivacyState, Error> {
        crate::win_privacy::set_privacy_mode(&mode)
    }

    fn set_host_audio_mute(&self, _ctx: &Context, muted: bool) -> Result<(), Error> {
        crate::win_privacy::set_host_audio_mute(muted)
    }

    fn verify_peer_process(
        &self,
        _ctx: &Context,
        pid: i64,
        _bundle_id: String,
        _team_id: String,
    ) -> Result<bool, Error> {
        verify_peer_process(pid)
    }

    fn input_count(&self, _ctx: &Context) -> Result<InputCount, Error> {
        Ok(crate::win_input::input_count())
    }

    fn reach(&self, _ctx: &Context) -> Result<ReachState, Error> {
        Ok(ReachState {
            ready: crate::win_reach::ready(true),
            needed: security_state().screen_locked
                || desktop() == Desktop::Secure
                || crate::win_input::missed_helper(),
        })
    }

    fn send_input(&self, _ctx: &Context, events: Vec<InputEvent>) -> Result<(), Error> {
        self.input.send(events)
    }

    fn release_input(&self) -> Result<(), Error> {
        self.input.release()
    }

    fn get_clipboard(
        &self,
        _ctx: &Context,
        last_change_count: i64,
    ) -> Result<ClipboardSnapshot, Error> {
        self.clipboard.get(last_change_count)
    }

    fn set_clipboard(&self, _ctx: &Context, text: String) -> Result<(), Error> {
        self.clipboard.set_text(text)
    }

    fn set_clipboard_image(&self, _ctx: &Context, png: Vec<u8>) -> Result<(), Error> {
        self.clipboard.set_image(png)
    }

    fn cursor_shape(&self, _ctx: &Context) -> Result<String, Error> {
        self.cursor.current_shape()
    }

    fn cursor_state(&self, _ctx: &Context, display_id: u32) -> Result<CursorState, Error> {
        self.cursor.cursor_state(display_id)
    }

    fn display_modes(&self, _ctx: &Context, display_id: u32) -> Result<Vec<DisplayMode>, Error> {
        self.display_modes.list_modes(display_id)
    }

    fn set_display_mode(
        &self,
        _ctx: &Context,
        display_id: u32,
        width: i64,
        height: i64,
        _hidpi: bool,
    ) -> Result<(), Error> {
        self.display_modes.set_mode(display_id, width, height)
    }

    fn restore_display_modes(&self, _ctx: &Context) -> Result<(), Error> {
        self.display_modes.restore_all()
    }

    fn ensure_virtual_display(
        &self,
        _ctx: &Context,
        width: i64,
        height: i64,
        hidpi: bool,
    ) -> Result<Display, Error> {
        crate::win_virtual_display::ensure_virtual_display(width, height, hidpi)
    }

    fn destroy_virtual_display(&self, _ctx: &Context) -> Result<(), Error> {
        crate::win_virtual_display::destroy_virtual_display()
    }

    fn apps(&self, _ctx: &Context) -> Result<Vec<AppEntry>, Error> {
        self.workspace.list_apps()
    }

    fn open_app(&self, _ctx: &Context, bundle_id: String, path: String) -> Result<(), Error> {
        self.workspace.open_app(&bundle_id, &path)
    }

    fn focus_window(
        &self,
        _ctx: &Context,
        pid: i64,
        window_id: u32,
        display_id: u32,
        fit: bool,
    ) -> Result<WindowPlacement, Error> {
        self.workspace.focus_window(pid, window_id, display_id, fit)
    }

    fn window_action(
        &self,
        _ctx: &Context,
        pid: i64,
        window_id: u32,
        action: String,
    ) -> Result<(), Error> {
        self.workspace.window_action(pid, window_id, &action)
    }

    fn window_snapshot(&self, _ctx: &Context, window_id: u32) -> Result<Vec<u8>, Error> {
        self.workspace.window_snapshot(window_id)
    }

    fn restore_windows(&self, _ctx: &Context) -> Result<(), Error> {
        self.workspace.restore_windows()
    }

    fn set_state_dir(&self, _ctx: &Context, _dir: String) -> Result<(), Error> {
        Ok(())
    }

    fn set_keep_awake(&self, _ctx: &Context, enabled: bool) -> Result<(), Error> {
        self.keep_awake.set_enabled(enabled)
    }

    fn save_unlock_password(
        &self,
        _ctx: &Context,
        account: String,
        password: String,
    ) -> Result<(), Error> {
        crate::win_unlock::save(&account, &password)
    }

    fn load_unlock_password(&self, _ctx: &Context, account: String) -> Result<String, Error> {
        crate::win_unlock::load(&account)
    }

    fn delete_unlock_password(&self, _ctx: &Context, account: String) -> Result<(), Error> {
        crate::win_unlock::delete(&account)
    }

    fn unlock_with_password(&self, _ctx: &Context, password: String) -> Result<(), Error> {
        crate::win_unlock::unlock(&password)
    }

    fn lock_screen(&self, _ctx: &Context) -> Result<(), Error> {
        lock_workstation()
    }

    fn security(&self, _ctx: &Context) -> Result<SecurityState, Error> {
        Ok(security_state())
    }

    fn close(&self) -> Result<(), Error> {
        self.closed.store(true, Ordering::Release);
        self.encoders.stop_all();
        self.input.close();
        let _ = self.keep_awake.set_enabled(false);
        let _ = self.display_modes.restore_all();
        let _ = self.workspace.restore_windows();
        Ok(())
    }
}
