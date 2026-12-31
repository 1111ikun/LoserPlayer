#![cfg_attr(all(windows, not(test)), windows_subsystem = "windows")]
#[cfg(windows)]
mod danmu;
#[cfg(any(windows, test))]
mod danmu_motion;
#[cfg(windows)]
mod frame;
mod installer;
mod mpv;
mod net;
#[cfg(windows)]
mod notifications;
mod play;
mod preview;

fn ui_font() -> &'static str {
    #[cfg(windows)]
    if let Some(root) = std::env::var_os("WINDIR") {
        if std::path::PathBuf::from(root)
            .join("Fonts")
            .join("msyh.ttc")
            .exists()
        {
            return "Microsoft YaHei UI";
        }
    }
    "WenQuanYi Zen Hei"
}
slint::include_modules!();
mod app;
fn main() -> Result<(), slint::PlatformError> {
    if installer::process_args() {
        return Ok(());
    }
    #[cfg(windows)]
    unsafe {
        // Run before the first HWND. Older Windows releases fall back to winit.
        if let Ok(user) = libloading::Library::new("user32.dll") {
            if let Ok(set) = user
                .get::<unsafe extern "system" fn(isize) -> i32>(b"SetProcessDpiAwarenessContext\0")
            {
                set(-4);
            }
        }
    }
    #[cfg(windows)]
    if crate::notifications::restore_hidden() {
        return Ok(());
    }
    app::run()
}

#[test]
#[ignore = "run by engine/integration_test.go"]
fn smoke() {
    use serde_json::json;
    let url = std::env::var("LP_TEST_URL").unwrap();
    if let Ok(node) = std::env::var("LP_TEST_NODE") {
        let out = net::request(json!({"op":"network","kind":"node","server":url,"password":node}))
            .unwrap();
        let id = out["Sources"][0]["Nodes"][0]["ID"].as_str().unwrap();
        net::request(json!({"op":"network","kind":"apply","server":url,"rules":{"Video":id}}))
            .unwrap();
    }
    net::request(json!({"op":"login","server":url,"user":"test","password":"test"})).unwrap();
    if std::env::var_os("LP_TEST_CACHE").is_some() {
        net::request(json!({"op":"save-settings","settings":{"MiB":1,"Seconds":1,"Percent":40,"Directory":"test-cache","Jump":27,"Speed":1.5}})).unwrap();
    }
    let (_tx, rx) = std::sync::mpsc::channel();
    let start = std::env::var("LP_RESUME_TICKS")
        .ok()
        .and_then(|s| s.parse::<i64>().ok())
        .unwrap_or_default();
    let mut last = play::Sample::default();
    play::run(
        json!({"op":"play","id":"video","source":"v1","position":start,"subtitle":(start>0).then_some(2)}),
        &rx,
        &mut None,
        true,
        |s| {
            last = s.clone();
        },
    )
    .unwrap();
    eprintln!(
        "ready={:?} position={} stat={}",
        last.ready_ms, last.pos, last.stat
    );
    assert!(last.ready_ms.is_some() && last.pos > start as f64 / 1e7);
    assert_eq!(last.notice, "");
    if std::env::var_os("LP_TEST_CACHE").is_some() {
        assert_eq!(last.jump, 27);
        assert_eq!(last.stat["Plan"]["Basis"], "百分比");
    }
    if std::env::var("LP_TEST_SUB").as_deref() == Ok("pgssub") {
        assert!(last.graphic_sub, "PGS track missing");
    } else {
        assert!(
            last.has_sub_text,
            "the selected subtitle never reached the decoder"
        );
    }
    if std::env::var_os("LP_TEST_CACHE").is_none() {
        assert_eq!(last.stat["Plan"]["Basis"], "百分比");
        assert_eq!(
            last.stat["Plan"]["Bytes"],
            (last.stat["Size"].as_i64().unwrap() * 20 + 99) / 100
        );
    }
    assert_eq!(last.stat["Received"], last.stat["Unique"]);
    let history = net::request(json!({"op":"history"})).unwrap();
    assert_eq!(history["Count"], 1);
    assert_eq!(history["Received"], last.stat["Received"]);
    assert_eq!(history["Proxied"], last.stat["ProxyBytes"]);
    assert_eq!(history["Rows"][0]["Completed"], true);
    assert!(history["WatchedMs"].as_u64().unwrap() > 0);
    let proxy = std::env::var_os("LP_TEST_NODE").is_some();
    assert_eq!(history["Routes"][0]["Proxy"], proxy);
    assert_eq!(history["Routes"][0]["Name"], last.stat["Route"]);
    assert_eq!(history["Routes"][0]["Bytes"], history["Received"]);
    if proxy {
        assert_eq!(history["Proxied"], history["Received"]);
    }
    if std::env::var_os("LP_TEST_CACHE").is_some() {
        // Repeat in the same authenticated process with a fresh PlaybackInfo.
        // The short fixture fits in the first run's cache, including MKV Cues.
        let mut warm = play::Sample::default();
        play::run(
            json!({"op":"play","id":"video","source":"v1","position":start,"subtitle":(start>0).then_some(2)}),
            &rx,
            &mut None,
            true,
            |s| { warm = s.clone(); },
        ).unwrap();
        eprintln!("warm ready={:?} stat={}", warm.ready_ms, warm.stat);
        assert!(warm.ready_ms.is_some() && warm.pos > start as f64 / 1e7);
        assert!(warm.stat["Reused"].as_i64().unwrap_or_default() > 0);
        if last.stat["Unique"] == last.stat["Size"] {
            assert_eq!(warm.stat["Requests"], 0);
            assert_eq!(warm.stat["Received"], 0);
        }
    }
}
