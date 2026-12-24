// Keep the OS title bar, snap layouts, hit testing and restore behavior on
// both HWNDs. Older Windows versions ignore unsupported DWM attributes.
pub fn attach(ui: &crate::WindowUI) {
    use raw_window_handle::{HasWindowHandle, RawWindowHandle};
    use slint::ComponentHandle;
    let handle = ui.window().window_handle();
    if let Ok(window) = handle.window_handle() {
        if let RawWindowHandle::Win32(win) = window.as_raw() {
            apply(win.hwnd.get());
        }
    }
}

pub fn apply(hwnd: isize) {
    #[link(name = "dwmapi")]
    extern "system" {
        fn DwmSetWindowAttribute(hwnd: isize, attr: u32, value: *const u32, size: u32) -> i32;
    }
    let set = |key, value: u32| unsafe { DwmSetWindowAttribute(hwnd, key, &value, 4) };
    if set(20, 1) < 0 {
        set(19, 1);
    }
    // DWMWA_BORDER_COLOR, CAPTION_COLOR and TEXT_COLOR use COLORREF (BGR).
    set(34, 0x292723);
    set(35, 0x110e0d);
    set(36, 0xfaf9f8);
}
