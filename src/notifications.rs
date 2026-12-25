//! One notification icon for closing to tray and for new episode alerts.
use crate::{LibraryUI, WindowUI};
use raw_window_handle::{HasWindowHandle, RawWindowHandle};
use slint::ComponentHandle;
use std::cell::{Cell, RefCell};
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
    fn RegisterWindowMessageW(name: *const u16) -> u32;
    fn IsWindowVisible(hwnd: isize) -> i32;
    fn SendMessageW(hwnd: isize, msg: u32, w: usize, l: isize) -> isize;
    fn PostMessageW(hwnd: isize, msg: u32, w: usize, l: isize) -> i32;
    fn CreatePopupMenu() -> isize;
    fn AppendMenuW(menu: isize, flags: u32, id: usize, label: *const u16) -> i32;
    fn DestroyMenu(menu: isize) -> i32;
    fn GetCursorPos(pt: *mut [i32; 2]) -> i32;
    fn TrackPopupMenu(
        menu: isize,
        flags: u32,
        x: i32,
        y: i32,
        reserved: i32,
        owner: isize,
        rect: *const u8,
    ) -> i32;
    fn EnumWindows(proc: unsafe extern "system" fn(isize, isize) -> i32, param: isize) -> i32;
    fn SetPropW(hwnd: isize, name: *const u16, value: isize) -> i32;
    fn RemovePropW(hwnd: isize, name: *const u16) -> isize;
    fn GetPropW(hwnd: isize, name: *const u16) -> isize;
    fn LoadIconW(instance: isize, name: usize) -> isize;
    fn IsIconic(hwnd: isize) -> i32;
    fn ShowWindow(hwnd: isize, mode: i32) -> i32;
    fn SetForegroundWindow(hwnd: isize) -> i32;
}

const RESTORE: u32 = CALLBACK + 1;
fn wide(s: &str) -> Vec<u16> {
    s.encode_utf16().chain([0]).collect()
}
fn marker() -> Vec<u16> {
    wide("LoserPlayer.Tray.15c1cf13")
}
thread_local! {
static TRAY:Cell<bool>=const{Cell::new(true)};
static HWND:Cell<isize>=const{Cell::new(0)};
static TASKBAR:Cell<u32>=const{Cell::new(0)};
static TARGET:RefCell<Option<slint::Weak<WindowUI>>>=const{RefCell::new(None)}; }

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
}
fn register(hwnd: isize) -> bool {
    let mut d = data(hwnd);
    unsafe {
        d.flags = 1 | 2 | 4;
        d.callback = CALLBACK;
        d.icon = SendMessageW(hwnd, 0x7f, 0, 0);
        if d.icon == 0 {
            d.icon = SendMessageW(hwnd, 0x7f, 1, 0);
        }
        if d.icon == 0 {
            d.icon = LoadIconW(0, 32512);
        }
        copy(&mut d.tip, "Loser Player");
        Shell_NotifyIconW(1, &d) != 0 || Shell_NotifyIconW(0, &d) != 0
    }
}
fn attach(ui: &WindowUI) -> Option<isize> {
    let handle = ui.window().window_handle();
    let RawWindowHandle::Win32(win) = handle.window_handle().ok()?.as_raw() else {
        return None;
    };
    let hwnd = win.hwnd.get();
    if HWND.get() != hwnd {
        unsafe {
            if SetWindowSubclass(hwnd, callback, ICON as usize, 0) == 0 {
                return None;
            }
            TASKBAR.set(RegisterWindowMessageW(wide("TaskbarCreated").as_ptr()));
        }
        HWND.set(hwnd);
        TARGET.with(|t| *t.borrow_mut() = Some(ui.as_weak()));
    }
    Some(hwnd)
}
pub fn configure(ui: &WindowUI, enabled: bool) {
    TRAY.set(enabled);
    if let Some(hwnd) = attach(ui) {
        if enabled {
            register(hwnd);
        } else {
            remove(hwnd);
        }
    }
}
pub fn shutdown() {
    let hwnd = HWND.replace(0);
    if hwnd != 0 {
        remove(hwnd);
    }
}
pub fn hide(ui: &WindowUI) -> bool {
    if !TRAY.get() {
        return false;
    }
    let Some(hwnd) = attach(ui) else { return false };
    if !register(hwnd) {
        return false;
    }
    // Keep Slint's event loop alive for LAN sync, playback and notifications.
    unsafe {
        SetPropW(hwnd, marker().as_ptr(), 1);
        ShowWindow(hwnd, 0);
    }
    crate::app::tray::hide(ui);
    true
}
pub fn restore_hidden() -> bool {
    unsafe extern "system" fn check(hwnd: isize, param: isize) -> i32 {
        if GetPropW(hwnd, marker().as_ptr()) == 1 && PostMessageW(hwnd, RESTORE, 0, 0) != 0 {
            *(param as *mut bool) = true;
            return 0;
        }
        1
    }
    let mut restored = false;
    unsafe {
        EnumWindows(check, &mut restored as *mut bool as isize);
    }
    restored
}
unsafe fn open(hwnd: isize) {
    RemovePropW(hwnd, marker().as_ptr());
    if IsIconic(hwnd) != 0 {
        ShowWindow(hwnd, 9);
    } else {
        ShowWindow(hwnd, 5);
    }
    SetForegroundWindow(hwnd);
    TARGET.with(|t| {
        if let Some(w) = t.borrow().as_ref() {
            let _ = w.upgrade_in_event_loop(move |ui| {
                if HWND.get() == hwnd && IsWindowVisible(hwnd) != 0 {
                    crate::app::tray::restore(&ui);
                }
            });
        }
    });
}
unsafe fn menu(hwnd: isize) {
    let mut pos = [0, 0];
    if GetCursorPos(&mut pos) == 0 {
        return;
    }
    let menu = CreatePopupMenu();
    if menu == 0 {
        return;
    }
    AppendMenuW(menu, 0, 1, wide("打开主界面").as_ptr());
    AppendMenuW(menu, 0, 2, wide("退出").as_ptr());
    SetForegroundWindow(hwnd);
    let cmd = TrackPopupMenu(
        menu,
        0x100 | 0x80 | 0x2,
        pos[0],
        pos[1],
        0,
        hwnd,
        std::ptr::null(),
    );
    PostMessageW(hwnd, 0, 0, 0);
    DestroyMenu(menu);
    match cmd {
        1 => open(hwnd),
        2 => TARGET.with(|t| {
            if let Some(w) = t.borrow().as_ref() {
                let _ = w.upgrade_in_event_loop(|ui| crate::app::exit_tray(&ui));
            }
        }),
        _ => {}
    }
}
unsafe extern "system" fn callback(
    hwnd: isize,
    msg: u32,
    wp: usize,
    lp: isize,
    id: usize,
    _: usize,
) -> isize {
    if msg == RESTORE {
        open(hwnd);
        return 0;
    }
    if msg != 0 && msg == TASKBAR.get() && TRAY.get() {
        if !register(hwnd) && IsWindowVisible(hwnd) == 0 {
            open(hwnd);
        }
        return 0;
    }
    if msg == CALLBACK && wp == ICON as usize {
        match lp {
            0x205 => menu(hwnd),
            0x202 => open(hwnd),
            0x405 => {
                open(hwnd);
                TARGET.with(|t| {
                    if let Some(w) = t.borrow().as_ref() {
                        let _ = w.upgrade_in_event_loop(|u| {
                            u.global::<LibraryUI>().invoke_act("following".into(), 0)
                        });
                    }
                });
            }
            _ => {}
        }
        if matches!(lp, 0x403..=0x405 | 0x202) && !TRAY.get() {
            remove(hwnd);
        }
        return 0;
    }
    if msg == 0x82 {
        remove(hwnd);
        RemovePropW(hwnd, marker().as_ptr());
        if HWND.get() == hwnd {
            HWND.set(0);
            TARGET.with(|t| t.borrow_mut().take());
        }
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
    let Some(hwnd) = attach(ui) else { return false };
    if !register(hwnd) {
        return false;
    }
    let mut d = data(hwnd);
    unsafe {
        d.flags = 16;
        d.info_flags = 1 | 128;
        copy(&mut d.title, "Loser Player · 追剧更新");
        copy(&mut d.text, body);
        if Shell_NotifyIconW(1, &d) == 0 {
            if !TRAY.get() {
                remove(hwnd);
            }
            return false;
        }
    }
    true
}
