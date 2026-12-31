//! libmpv is only handed a private seekable stream; it never knows the
//! server address, cookies or access token. mpv owns each Cursor until close.
use crate::net;
use libloading::Library;
use std::sync::Mutex;
use std::{
    ffi::{c_char, c_void, CStr, CString},
    ptr,
    sync::atomic::{AtomicI64, Ordering},
};

type Ptr = *mut c_void;
#[repr(C)]
struct StreamInfo {
    cookie: Ptr,
    read: unsafe extern "C" fn(Ptr, *mut c_char, u64) -> i64,
    seek: unsafe extern "C" fn(Ptr, i64) -> i64,
    size: unsafe extern "C" fn(Ptr) -> i64,
    close: unsafe extern "C" fn(Ptr),
    cancel: unsafe extern "C" fn(Ptr),
}
#[derive(Clone, Copy)]
struct Input {
    key: i64,
    len: i64,
    read: net::Read,
    cancel: net::Cancel,
}
struct Cursor {
    input: Input,
    at: AtomicI64,
}
unsafe extern "C" fn read(p: Ptr, dst: *mut c_char, n: u64) -> i64 {
    let c = &*p.cast::<Cursor>();
    let at = c.at.load(Ordering::Relaxed);
    if at >= c.input.len {
        return 0;
    }
    let got = (c.input.read)(c.input.key, at, dst, n.min(1024 * 1024) as i32);
    if got > 0 {
        c.at.fetch_add(got as i64, Ordering::Relaxed);
    }
    got as i64
}
unsafe extern "C" fn seek(p: Ptr, pos: i64) -> i64 {
    let c = &*p.cast::<Cursor>();
    if pos < 0 || pos > c.input.len {
        return -1;
    }
    c.at.store(pos, Ordering::Relaxed);
    pos
}
unsafe extern "C" fn size(p: Ptr) -> i64 {
    (*p.cast::<Cursor>()).input.len
}
unsafe extern "C" fn close(p: Ptr) {
    drop(Box::from_raw(p.cast::<Cursor>()))
}
unsafe extern "C" fn cancel(p: Ptr) {
    let c = &*p.cast::<Cursor>();
    (c.input.cancel)(c.input.key)
}
unsafe extern "C" fn open(data: Ptr, _uri: *mut c_char, out: *mut StreamInfo) -> i32 {
    let Ok(guard) = (*data.cast::<Mutex<Input>>()).lock() else {
        return -1;
    };
    let input = *guard;
    let cookie = Box::into_raw(Box::new(Cursor {
        input,
        at: AtomicI64::new(0),
    }))
    .cast();
    ptr::write(
        out,
        StreamInfo {
            cookie,
            read,
            seek,
            size,
            close,
            cancel,
        },
    );
    0
}

#[repr(C)]
struct Event {
    id: i32,
    err: i32,
    reply: u64,
    data: Ptr,
}
#[repr(C)]
struct ClientMessage {
    count: i32,
    args: *const *const c_char,
}
type Open = unsafe extern "C" fn(Ptr, *mut c_char, *mut StreamInfo) -> i32;
struct Api {
    _lib: Library,
    create: unsafe extern "C" fn() -> Ptr,
    init: unsafe extern "C" fn(Ptr) -> i32,
    destroy: unsafe extern "C" fn(Ptr),
    register: unsafe extern "C" fn(Ptr, *const c_char, Ptr, Open) -> i32,
    command: unsafe extern "C" fn(Ptr, *const *const c_char) -> i32,
    wait: unsafe extern "C" fn(Ptr, f64) -> *const Event,
    #[cfg(windows)]
    clock_us: unsafe extern "C" fn(Ptr) -> i64,
    get: unsafe extern "C" fn(Ptr, *const c_char) -> *mut c_char,
    free: unsafe extern "C" fn(Ptr),
    set: unsafe extern "C" fn(Ptr, *const c_char, *const c_char) -> i32,
}
impl Api {
    // The Player owns this module until terminate_destroy returns. An idle
    // player can be reused, but browsing by itself never needs a loaded DLL.
    fn load() -> Result<Self, String> {
        unsafe {
            #[cfg(windows)]
            let lib = Library::new(net::beside_exe("libmpv-2.dll")?);
            #[cfg(not(windows))]
            let lib = Library::new("libmpv.so.2");
            let lib = lib.map_err(|_| "无法载入 libmpv，请完整解压播放包")?;
            macro_rules! sym {
                ($fn:literal) => {
                    *lib.get(concat!("mpv_", $fn, "\0").as_bytes())
                        .map_err(|_| "播放核心版本不兼容")?
                };
            }
            Ok(Self {
                create: sym!("create"),
                init: sym!("initialize"),
                destroy: sym!("terminate_destroy"),
                register: sym!("stream_cb_add_ro"),
                command: sym!("command"),
                wait: sym!("wait_event"),
                #[cfg(windows)]
                clock_us: sym!("get_time_us"),
                get: sym!("get_property_string"),
                free: sym!("free"),
                set: sym!("set_option_string"),
                _lib: lib,
            })
        }
    }
}

// Keep the same thread and mpv core between consecutive launches.
// No raw libmpv handle or stream cursor crosses a Rust thread boundary.
type SessionJob = Box<dyn FnOnce(&mut Option<Player>) + Send>;
static QUEUE: std::sync::OnceLock<std::sync::mpsc::Sender<(i64, SessionJob)>> =
    std::sync::OnceLock::new();
#[cfg(windows)]
pub fn release_idle(login: i64) {
    // Runs on the same thread after the session job returns. This never
    // interrupts playback, switches the episode or touches a live core.
    if let Some(queue) = QUEUE.get() {
        let _ = queue.send((login, Box::new(|p| drop(p.take()))));
    }
}
pub fn session(login: i64, job: impl FnOnce(&mut Option<Player>) + Send + 'static) {
    use std::sync::mpsc;
    let q = QUEUE.get_or_init(|| {
        let (tx, rx) = mpsc::channel::<(i64, SessionJob)>();
        std::thread::spawn(move || {
            let mut player: Option<Player> = None;
            let mut active = 0;

            loop {
                match rx.recv_timeout(std::time::Duration::from_secs(45)) {
                    Ok((login, job)) => {
                        if active != login {
                            drop(player.take())
                        }
                        active = login;
                        job(&mut player);
                    }
                    Err(mpsc::RecvTimeoutError::Timeout) => drop(player.take()),
                    Err(_) => break,
                }
            }
        });
        tx
    });
    if let Err(mpsc::SendError((_, task))) = q.send((login, Box::new(job))) {
        std::thread::spawn(move || {
            task(&mut None);
        });
    }
}
pub struct Player {
    api: Api,
    h: Ptr,
    input: Box<Mutex<Input>>,
}
impl Drop for Player {
    fn drop(&mut self) {
        unsafe {
            if let Ok(input) = self.input.lock() {
                if input.key > 0 {
                    (input.cancel)(input.key);
                }
            }
            (self.api.destroy)(self.h)
        }
    }
}
pub enum Signal {
    Loaded,
    Track(bool, i32),
    Caption(i32, i32, i32),
    Episode(usize),
    Route(usize),
    Edition(usize),
    Preview(usize),
    Danmu(usize),
    DanmuScale(i32),
    #[cfg(windows)]
    DanmuFrame(Vec<u8>),
    ControlsReady,
    TransportChanged,
    Ready,
    Seek,
    End(i32, i32),
    None,
}
impl Player {
    // Lua's mp.get_time() uses this same monotonic libmpv clock.
    #[cfg(windows)]
    pub(crate) fn clock_seconds(&self) -> f64 {
        unsafe { (self.api.clock_us)(self.h) as f64 / 1_000_000. }
    }
    // Only manipulate mpv's own HWND. Fall back to normal teardown on
    // backends without window-id, foreign handles or a destroyed window.
    #[cfg(windows)]
    pub fn sync_frame(&self) {
        if let Some(hwnd) = self.root_window() {
            crate::frame::apply(hwnd)
        }
    }
    #[cfg(windows)]
    pub(crate) fn root_window(&self) -> Option<isize> {
        #[link(name = "user32")]
        extern "system" {
            fn GetAncestor(hwnd: isize, flags: u32) -> isize;
            fn GetWindowThreadProcessId(hwnd: isize, pid: *mut u32) -> u32;
        }
        let id = self.property("window-id");
        let raw = id
            .parse::<isize>()
            .or_else(|_| isize::from_str_radix(id.trim_start_matches("0x"), 16))
            .ok()?;
        let mut pid = 0;
        unsafe {
            let hwnd = GetAncestor(raw, 2);
            (hwnd != 0
                && GetWindowThreadProcessId(hwnd, &mut pid) != 0
                && pid == std::process::id())
            .then_some(hwnd)
        }
    }
    #[cfg(windows)]
    pub fn visible(&self, show: bool) -> bool {
        #[link(name = "user32")]
        extern "system" {
            fn ShowWindow(hwnd: isize, cmd: i32) -> i32;
            fn SetForegroundWindow(hwnd: isize) -> i32;
            fn IsWindowVisible(hwnd: isize) -> i32;
        }
        let Some(hwnd) = self.root_window() else {
            return false;
        };
        if show {
            crate::frame::apply(hwnd);
        }
        unsafe {
            if !show && IsWindowVisible(hwnd) == 0 {
                return true;
            }
            if !show {
                // Minimize the swapchain before hiding it. Some fullscreen drivers
                // otherwise keep presenting an empty surface after SW_HIDE.
                ShowWindow(hwnd, 6);
            }
            ShowWindow(hwnd, if show { 9 } else { 0 });
            if show {
                SetForegroundWindow(hwnd);
            }
            (IsWindowVisible(hwnd) != 0) == show
        }
    }
    #[cfg(not(windows))]
    pub fn visible(&self, _: bool) -> bool {
        false
    }
    pub fn prepare(headless: bool) -> Result<Self, String> {
        let api = Api::load()?;
        let net = net::api()?;
        let input = Box::new(Mutex::new(Input {
            key: 0,
            len: 0,
            read: net.read,
            cancel: net.cancel,
        }));
        let h = unsafe { (api.create)() };
        if h.is_null() {
            return Err("无法创建播放器".into());
        }
        let me = Self { api, h, input };
        let controls = net::beside_exe("controls.lua")?;
        let custom = !headless && controls.is_file();
        for (k, v) in [
            ("config", "no"),
            ("load-scripts", "no"),
            ("ytdl", "no"),
            ("access-references", "no"),
            ("sub-auto", "no"),
            ("sub-visibility", "yes"),
            ("sub-ass-override", "no"),
            ("embeddedfonts", "yes"),
            ("demuxer-mkv-probe-video-duration", "no"),
            ("audio-file-auto", "no"),
            ("input-default-bindings", "yes"),
            ("input-vo-keyboard", "yes"),
            ("osc", if custom || headless { "no" } else { "yes" }),
            ("input-cursor", "yes"),
            ("osd-level", if custom { "0" } else { "1" }),
            ("cursor-autohide", "2600"),
            ("idle", "yes"),
            ("keep-open", "no"),
            ("title", "Loser Player"),
            ("cache", "yes"),
            ("cache-pause-initial", "no"),
            ("demuxer-readahead-secs", "0"),
            ("stop-screensaver", "yes"),
            ("demuxer-max-back-bytes", "16MiB"),
            ("hwdec", "auto-safe"),
            ("geometry", "78%x78%"),
            ("terminal", "no"),
        ] {
            me.option(k, v)?
        }
        // Use the source ASS styles, positioning, shaping and attachments.
        // These extra knobs vary between libmpv builds.
        for (name, value) in [
            ("sub-ass", "yes"),
            ("sub-ass-shaper", "complex"),
            ("vd-lavc-software-fallback", "yes"),
            ("target-colorspace-hint", "auto"),
            ("hdr-compute-peak", "auto"),
            ("tone-mapping", "auto"),
            ("scale", "spline36"),
            ("cscale", "spline36"),
            ("dscale", "mitchell"),
            ("correct-downscaling", "yes"),
            ("hidpi-window-scale", "yes"),
            ("cache-pause-wait", "0.5"),
        ] {
            let _ = me.option(name, value);
        }
        #[cfg(windows)]
        if !headless {
            me.option("vo", "gpu-next,gpu")?;
        }
        // The UI has an embedded font, but libass uses a separate provider.
        // Make Chinese subtitles usable on systems without Chinese fonts.
        if let Ok(fonts) = net::beside_exe("fonts") {
            if fonts.join("wqy-zenhei.ttc").is_file() {
                for prefix in ["sub", "osd"] {
                    let _ = me.option(&format!("{prefix}-fonts-dir"), &fonts.to_string_lossy());
                    let _ = me.option(&format!("{prefix}-font"), crate::ui_font());
                }
            }
        }
        if headless {
            me.option("vo", "null")?;
            me.option("ao", "null")?;
            me.option("hwdec", "no")?
        } else {
            // Bring up the video device while PlaybackInfo and the first
            // range are in flight, not after the demuxer has read the tail.
            #[cfg(target_os = "linux")]
            if std::env::var("LOSER_TEST_NULL_AUDIO").as_deref() == Ok("1") {
                me.option("vo", "x11")?;
            }
            if custom {
                me.option("force-window", "immediate")?;
            }
            if std::env::var("LOSER_TEST_NULL_AUDIO").as_deref() == Ok("1") {
                me.option("ao", "null")?;
            }
        }
        if unsafe { (me.api.init)(h) } < 0 {
            return Err("播放核心初始化失败".into());
        }
        if custom {
            me.command(&["load-script", &controls.to_string_lossy()])?;
        }
        Ok(me)
    }
    pub fn attach(&mut self, key: i64, size: i64) -> Result<(), String> {
        let mut input = self.input.lock().map_err(|_| "播放数据源不可用")?;
        let registered = input.key != 0;
        input.key = key;
        input.len = size;
        drop(input);
        if registered {
            return Ok(());
        }
        let data = std::ptr::from_ref(self.input.as_ref()).cast_mut().cast();
        if unsafe { (self.api.register)(self.h, c"lpstream".as_ptr(), data, open) } < 0 {
            return Err("自定义数据源注册失败".into());
        }
        Ok(())
    }
    fn option(&self, k: &str, v: &str) -> Result<(), String> {
        let name = CString::new(k).unwrap();
        let val = CString::new(v).unwrap();
        if unsafe { (self.api.set)(self.h, name.as_ptr(), val.as_ptr()) } < 0 {
            return Err(format!("播放核心不支持选项 {k}"));
        }
        Ok(())
    }
    pub fn command(&self, args: &[&str]) -> Result<(), String> {
        let list = args
            .iter()
            .map(|s| CString::new(*s))
            .collect::<Result<Vec<_>, _>>()
            .map_err(|_| "参数无效")?;
        let ptrs: Vec<_> = list
            .iter()
            .map(|s| s.as_ptr())
            .chain(std::iter::once(ptr::null()))
            .collect();
        if unsafe { (self.api.command)(self.h, ptrs.as_ptr()) } < 0 {
            return Err(format!("操作失败：{}", args[0]));
        }
        Ok(())
    }
    pub fn property(&self, k: &str) -> String {
        let name = CString::new(k).unwrap();
        unsafe {
            let p = (self.api.get)(self.h, name.as_ptr());
            if p.is_null() {
                return String::new();
            }
            let value = CStr::from_ptr(p).to_string_lossy().into_owned();
            (self.api.free)(p.cast());
            value
        }
    }
    pub fn wait(&self) -> Signal {
        unsafe {
            let ev = &*(self.api.wait)(self.h, 0.1);
            match ev.id {
                1 => Signal::End(3, 0),
                7 if !ev.data.is_null() => {
                    Signal::End(*ev.data.cast::<i32>(), *ev.data.cast::<i32>().add(1))
                }
                // MPV_EVENT_CLIENT_MESSAGE. The strings are only valid until
                // the next wait_event; never forward arbitrary mpv commands.
                16 if !ev.data.is_null() => {
                    let msg = &*ev.data.cast::<ClientMessage>();
                    if !(1..=4).contains(&msg.count) || msg.args.is_null() {
                        return Signal::None;
                    }
                    let parts = std::slice::from_raw_parts(msg.args, msg.count as usize);
                    if parts.iter().any(|p| p.is_null()) {
                        return Signal::None;
                    }
                    let arg = |i: usize| CStr::from_ptr(parts[i]).to_bytes();
                    #[cfg(windows)]
                    if parts.len() == 2 && arg(0) == b"lp-danmu-frame" && arg(1).len() <= 256 * 1024
                    {
                        // Copy before the next wait_event. Deserialize on the
                        // overlay thread so bursts cannot hold up playback.
                        return Signal::DanmuFrame(arg(1).to_vec());
                    }
                    if arg(0) == b"lp-ready" {
                        return Signal::ControlsReady;
                    }
                    if arg(0) == b"lp-transport" {
                        return Signal::TransportChanged;
                    }
                    if parts.len() == 2
                        && matches!(
                            arg(0),
                            b"lp-episode"
                                | b"lp-edition"
                                | b"lp-route"
                                | b"lp-preview"
                                | b"lp-danmu"
                                | b"lp-danmu-scale"
                        )
                    {
                        if let Ok(index) =
                            std::str::from_utf8(arg(1)).unwrap_or("").parse::<usize>()
                        {
                            return match arg(0) {
                                b"lp-route" => Signal::Route(index),
                                b"lp-edition" => Signal::Edition(index),
                                b"lp-preview" => Signal::Preview(index),
                                b"lp-danmu" => Signal::Danmu(index),
                                b"lp-danmu-scale" if (50..=170).contains(&index) => {
                                    Signal::DanmuScale(index as i32)
                                }
                                b"lp-danmu-scale" => Signal::None,
                                _ => Signal::Episode(index),
                            };
                        }
                    }
                    if parts.len() == 4 && arg(0) == b"lp-caption" {
                        let n = |i| std::str::from_utf8(arg(i)).unwrap_or("").parse::<i32>();
                        if let (Ok(scale), Ok(ink), Ok(bg)) = (n(1), n(2), n(3)) {
                            return Signal::Caption(scale, ink, bg);
                        }
                    }
                    if parts.len() == 3
                        && arg(0) == b"lp-track"
                        && (arg(1) == b"sub" || arg(1) == b"audio")
                    {
                        if let Ok(index) = std::str::from_utf8(arg(2)).unwrap_or("").parse::<i32>()
                        {
                            return Signal::Track(arg(1) == b"sub", index);
                        }
                    }
                    Signal::None
                }
                8 => Signal::Loaded,
                20 => Signal::Seek,
                21 => Signal::Ready,
                _ => Signal::None,
            }
        }
    }
}
