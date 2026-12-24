//! System notification for the portable Win32 build. The tray icon lives
//! only for the lifetime of the balloon and is removed on HWND destruction.
use crate::{LibraryUI, WindowUI};
use raw_window_handle::{HasWindowHandle, RawWindowHandle};
use slint::ComponentHandle;
use std::cell::RefCell;
const CALLBACK: u32 = 0x8000 + 0x315;
const ICON: u32 = 0x315;

#[repr(C)]
struct IconData {
    size: u32,
    window: isize,
    id: u32,
    flags: u32,
    callback: u32,
    icon: isize,
    tip: [u16; 128],
    state: u32,
    mask: u32,
    text: [u16; 256],
    timeout: u32,
    title: [u16; 64],
    info_flags: u32,
    guid: [u32; 4],
    balloon_icon: isize,
}
type Procedure = unsafe extern "system" fn(isize, u32, usize, isize, usize, usize) -> isize;
#[link(name = "shell32")]
extern "system" {
    fn Shell_NotifyIconW(command: u32, data: *const IconData) -> i32;
}
#[link(name = "comctl32")]
extern "system" {
    fn SetWindowSubclass(hwnd: isize, proc: Procedure, id: usize, data: usize) -> i32;
    fn RemoveWindowSubclass(hwnd: isize, proc: Procedure, id: usize) -> i32;
    fn DefSubclassProc(hwnd: isize, msg: u32, wp: usize, lp: isize) -> isize;
}
#[link(name = "user32")]
extern "system" {
    fn LoadIconW(instance: isize, name: usize) -> isize;
    fn IsIconic(hwnd: isize) -> i32;
    fn ShowWindow(hwnd: isize, mode: i32) -> i32;
    fn SetForegroundWindow(hwnd: isize) -> i32;
}

thread_local! { static TARGET:RefCell<Option<slint::Weak<WindowUI>>>=const{RefCell::new(None)}; }

fn data(hwnd: isize) -> IconData {
    // All fields are integer handles, arrays and flags.
    let mut d: IconData = unsafe { std::mem::zeroed() };
    d.size = std::mem::size_of::<IconData>() as u32;
    d.window = hwnd;
    d.id = ICON;
    d
}
fn remove(hwnd: isize) {
    unsafe {
        Shell_NotifyIconW(2, &data(hwnd));
    }
    TARGET.with(|t| t.borrow_mut().take());
}

unsafe extern "system" fn callback(
    hwnd: isize,
    msg: u32,
    wp: usize,
    lp: isize,
    id: usize,
    _: usize,
) -> isize {
    if msg == CALLBACK && wp == ICON as usize {
        // NIN_BALLOONUSERCLICK, WM_LBUTTONUP
        if matches!(lp, 0x405 | 0x202) {
            if IsIconic(hwnd) != 0 {
                ShowWindow(hwnd, 9);
            }
            SetForegroundWindow(hwnd);
            TARGET.with(|t| {
                if let Some(w) = t.borrow().as_ref() {
                    let _ = w.upgrade_in_event_loop(|u| {
                        u.global::<LibraryUI>().invoke_act("following".into(), 0)
                    });
                }
            });
        }
        if matches!(lp, 0x403..=0x405 | 0x202) {
            remove(hwnd);
        }
        return 0;
    }
    if msg == 0x82 {
        // WM_NCDESTROY
        remove(hwnd);
        RemoveWindowSubclass(hwnd, callback, id);
    }
    DefSubclassProc(hwnd, msg, wp, lp)
}
fn copy(buf: &mut [u16], s: &str) {
    let len = buf.len();
    for (dst, c) in buf.iter_mut().take(len - 1).zip(s.encode_utf16()) {
        *dst = c
    }
}

pub fn post(ui: &WindowUI, body: &str) -> bool {
    let handle = ui.window().window_handle();
    let Ok(window) = handle.window_handle() else {
        return false;
    };
    let RawWindowHandle::Win32(win) = window.as_raw() else {
        return false;
    };
    let hwnd = win.hwnd.get();
    let mut d = data(hwnd);
    unsafe {
        if SetWindowSubclass(hwnd, callback, ICON as usize, 0) == 0 {
            return false;
        }
        d.flags = 1 | 2 | 4;
        d.callback = CALLBACK;
        d.icon = LoadIconW(0, 32516);
        copy(&mut d.tip, "Loser Player");
        if Shell_NotifyIconW(0, &d) == 0 && Shell_NotifyIconW(1, &d) == 0 {
            return false;
        }
        d.flags = 16;
        d.info_flags = 1 | 128;
        copy(&mut d.title, "Loser Player · 追剧更新");
        copy(&mut d.text, body);
        TARGET.with(|t| *t.borrow_mut() = Some(ui.as_weak()));
        if Shell_NotifyIconW(1, &d) == 0 {
            remove(hwnd);
            return false;
        }
    }
    true
}
