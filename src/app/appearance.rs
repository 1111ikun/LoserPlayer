use super::*;
use std::{fs, path::PathBuf};

fn preference_file() -> Option<PathBuf> {
    let dir = if cfg!(windows) {
        std::env::var_os("APPDATA").map(PathBuf::from)
    } else {
        std::env::var_os("XDG_CONFIG_HOME")
            .map(PathBuf::from)
            .or_else(|| std::env::var_os("HOME").map(|h| PathBuf::from(h).join(".config")))
    };
    Some(dir?.join("LoserPlayer").join("appearance"))
}

fn mode(value: &str) -> i32 {
    match value.trim() {
        "light" => 1,
        "dark" => 2,
        _ => 0,
    }
}

pub(super) fn init(ui: &WindowUI) {
    ui.set_appearance(mode(
        &preference_file()
            .and_then(|f| fs::read_to_string(f).ok())
            .unwrap_or_default(),
    ));
    let weak = ui.as_weak();
    ui.on_choose_appearance(move |index| {
        let Some(name) = ["system", "light", "dark"].get(index as usize) else {
            return;
        };
        let Some(ui) = weak.upgrade() else { return };
        ui.set_appearance(index);
        let saved = preference_file().and_then(|path| {
            fs::create_dir_all(path.parent()?).ok()?;
            fs::write(path, name).ok()
        });
        ui.set_appearance_note(if saved.is_some() {
            "".into()
        } else {
            "本次已切换，无法保存外观偏好".into()
        });
    });
    let weak = ui.as_weak();
    ui.on_refresh_frame(move || {
        if let Some(ui) = weak.upgrade() {
            refresh(&ui)
        }
    });
}

pub(super) fn refresh(ui: &WindowUI) {
    #[cfg(windows)]
    {
        use raw_window_handle::{HasWindowHandle, RawWindowHandle};
        let dark = ui.get_night();
        crate::frame::set_dark(dark);
        let handle = ui.window().window_handle();
        if let Ok(window) = handle.window_handle() {
            if let RawWindowHandle::Win32(win) = window.as_raw() {
                crate::frame::apply(win.hwnd.get());
            }
        }
        if ui.get_playing() {
            send(Control::Frame);
        }
    }
    #[cfg(not(windows))]
    let _ = ui;
}

#[cfg(test)]
mod tests {
    #[test]
    fn defaults_to_system() {
        for value in ["system", "", "invalid"] {
            assert_eq!(super::mode(value), 0);
        }
        assert_eq!(super::mode("dark\n"), 2);
        assert_eq!(super::mode("light"), 1);
    }
}
