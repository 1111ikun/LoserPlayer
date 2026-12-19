//! Run from a verified staging folder while the original application exits.
//! Never take a destination path or shell command from an update or argument.
use std::{
    env, fs, io,
    path::{Path, PathBuf},
    process::Command,
    thread,
    time::Duration,
};

const FILES: &[&str] = &[
    "LoserPlayer.exe",
    "loser_net.dll",
    "libmpv-2.dll",
    "controls.lua",
    "fonts/wqy-zenhei.ttc",
    "README.md",
    "THIRD-PARTY.md",
    "licenses/GPL-2",
    "licenses/GPL-3",
    "licenses/GO-NOTICES.txt",
    "licenses/go-sqlite3.txt",
    "licenses/FONT-LICENSE.txt",
];

fn stage_name(s: &str) -> bool {
    s.strip_prefix(".loser-update-")
        .is_some_and(|id| !id.is_empty() && id.bytes().all(|b| b.is_ascii_digit()))
}

fn app_dir() -> io::Result<PathBuf> {
    env::current_exe()?
        .parent()
        .map(Path::to_path_buf)
        .ok_or(io::ErrorKind::InvalidInput.into())
}

pub fn launch(folder: &str) -> io::Result<()> {
    let stage = Path::new(folder);
    if !stage
        .file_name()
        .and_then(|s| s.to_str())
        .is_some_and(stage_name)
        || stage.parent().and_then(|p| p.canonicalize().ok()) != Some(app_dir()?.canonicalize()?)
    {
        return Err(io::ErrorKind::InvalidInput.into());
    }
    // Copy the *current* helper, so subsequent releases can change the app.
    let helper = stage.join("apply.exe");
    fs::copy(env::current_exe()?, &helper)?;
    Command::new(helper)
        .arg("--apply-update")
        .current_dir(stage)
        .spawn()?;
    Ok(())
}

fn replace(root: &Path, stage: &Path) -> io::Result<()> {
    let old = stage.join("previous");
    fs::create_dir(&old)?;
    for dir in ["fonts", "licenses"] {
        fs::create_dir(old.join(dir))?;
        fs::create_dir_all(root.join(dir))?;
        if !fs::symlink_metadata(root.join(dir))?.is_dir()
            || root.join(dir).canonicalize()?.parent() != Some(root.canonicalize()?.as_path())
        {
            return Err(io::ErrorKind::InvalidInput.into());
        }
    }
    let mut saved = Vec::new();
    let mut installed = Vec::new();
    let result = (|| {
        for &name in FILES {
            let dest = root.join(name);
            if dest.try_exists()? {
                if !fs::symlink_metadata(&dest)?.is_file() {
                    return Err(io::ErrorKind::InvalidInput.into());
                }
                fs::rename(&dest, old.join(name))?;
                saved.push(name);
            }
            fs::rename(stage.join(name), dest)?;
            installed.push(name);
        }
        Command::new(root.join("LoserPlayer.exe"))
            .current_dir(root)
            .arg("--updated")
            .arg(stage.file_name().ok_or(io::ErrorKind::InvalidInput)?)
            .spawn()?;
        Ok(())
    })();
    if result.is_err() {
        for name in installed.into_iter().rev() {
            let _ = fs::rename(root.join(name), stage.join(name));
        }
        for name in saved.into_iter().rev() {
            let _ = fs::rename(old.join(name), root.join(name));
        }
    }
    result
}

fn apply() -> io::Result<()> {
    let stage = app_dir()?;
    if !stage
        .file_name()
        .and_then(|n| n.to_str())
        .is_some_and(stage_name)
        || env::current_exe()?.file_name() != Some("apply.exe".as_ref())
    {
        return Err(io::ErrorKind::InvalidInput.into());
    }
    let root = stage.parent().ok_or(io::ErrorKind::InvalidInput)?;
    // Wait until the player and its DLLs are unlocked, including a second
    // open window. Nothing is changed during this wait.
    for _ in 0..100 {
        if FILES[..3].iter().all(|p| {
            fs::OpenOptions::new()
                .write(true)
                .open(root.join(p))
                .is_ok()
        }) {
            return replace(root, &stage);
        }
        thread::sleep(Duration::from_millis(150));
    }
    Err(io::ErrorKind::TimedOut.into())
}

fn cleanup(stage: PathBuf) {
    thread::sleep(Duration::from_secs(2));
    if !fs::symlink_metadata(&stage).is_ok_and(|m| m.is_dir()) {
        return;
    }
    let old = stage.join("previous");
    if !fs::symlink_metadata(&old).is_ok_and(|m| m.is_dir()) {
        return;
    }
    for name in FILES {
        let path = old.join(name);
        if path
            .parent()
            .and_then(|p| p.canonicalize().ok())
            .is_some_and(|p| p.starts_with(&old))
        {
            let _ = fs::remove_file(path);
        }
    }
    for dir in ["fonts", "licenses", ""] {
        let _ = fs::remove_dir(old.join(dir));
        if !dir.is_empty() {
            let _ = fs::remove_dir(stage.join(dir));
        }
    }
    let _ = fs::remove_file(stage.join("apply.exe"));
    let _ = fs::remove_dir(stage);
}

pub fn process_args() -> bool {
    let mut args = env::args_os().skip(1);
    if let Some(cmd) = args.next() {
        if cmd == "--apply-update" {
            if apply().is_err() {
                #[cfg(windows)]
                unsafe {
                    #[link(name = "user32")]
                    extern "system" {
                        fn MessageBoxW(
                            hwnd: isize,
                            text: *const u16,
                            title: *const u16,
                            kind: u32,
                        ) -> i32;
                    }
                    let msg:Vec<_>="更新未完成，请关闭所有播放器窗口，检查目录权限后重试。旧文件在更新暂存目录的 previous 中保留或已恢复。\0".encode_utf16().collect();
                    let title: Vec<_> = "Loser Player\0".encode_utf16().collect();
                    MessageBoxW(0, msg.as_ptr(), title.as_ptr(), 16);
                }
            }
            return true;
        }
        if cmd == "--updated" {
            if let (Some(name), Ok(root)) = (args.next(), app_dir().and_then(|d| d.canonicalize()))
            {
                if name.to_str().is_some_and(stage_name) {
                    thread::spawn(move || cleanup(root.join(name)));
                }
            }
        }
    }
    false
}

#[test]
fn rollback_preserves_unrelated_files() {
    let root = env::temp_dir().join(format!("loser-rollback-{}", std::process::id()));
    let stage = root.join(".loser-update-9876");
    fs::create_dir_all(&stage).unwrap();
    for name in FILES.iter().take(3) {
        fs::write(root.join(name), b"old").unwrap();
    }
    fs::write(root.join("settings"), b"stay").unwrap();
    fs::write(stage.join(FILES[0]), b"new").unwrap();
    assert!(replace(&root, &stage).is_err());
    for name in FILES.iter().take(3) {
        assert_eq!(fs::read(root.join(name)).unwrap(), b"old");
    }
    assert_eq!(fs::read(root.join("settings")).unwrap(), b"stay");
    assert!(!stage_name(".loser-update-123/../"));
    fs::remove_dir_all(root).unwrap();
}
