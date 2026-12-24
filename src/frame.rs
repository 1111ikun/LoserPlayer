// Keep the OS title bar, snap layouts, hit testing and restore behavior on
// both HWNDs. Older Windows versions ignore unsupported DWM attributes.
use std::sync::atomic::{AtomicBool, Ordering};
static NIGHT: AtomicBool = AtomicBool::new(false);
pub fn set_dark(value: bool) {
    NIGHT.store(value, Ordering::Relaxed);
}

pub fn apply(hwnd: isize) {
    #[link(name = "dwmapi")]
    extern "system" {
        fn DwmSetWindowAttribute(hwnd: isize, attr: u32, value: *const u32, size: u32) -> i32;
    }
    let dark = NIGHT.load(Ordering::Relaxed);
    let set = |key, value: u32| unsafe { DwmSetWindowAttribute(hwnd, key, &value, 4) };
    if set(20, dark as u32) < 0 {
        set(19, dark as u32);
    }
    // DWMWA_BORDER_COLOR, CAPTION_COLOR and TEXT_COLOR use COLORREF (BGR).
    set(34, if dark { 0x292723 } else { 0xe4e1df });
    set(35, if dark { 0x110e0d } else { 0xf9f7f6 });
    set(36, if dark { 0xfaf9f8 } else { 0x1b1715 });
}
