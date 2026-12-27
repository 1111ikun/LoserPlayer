use super::*;
use crate::{TransferUI, UpdateUI};
use std::time::Duration;

#[derive(Default)]
struct Session {
    previous: SharedString,
    via: String,
    checksum: String,
    retry: String,
    routes: Vec<(String, String)>,
    visible: Vec<(String, String)>,
    ticket: usize,
}
thread_local! {static SESSION: RefCell<Session> = RefCell::new(Session::default());}
fn edit<R>(f: impl FnOnce(&mut Session) -> R) -> R {
    SESSION.with(|s| f(&mut s.borrow_mut()))
}
static SERIAL: AtomicUsize = AtomicUsize::new(1);

fn filter(ui: &WindowUI) {
    let t = ui.global::<TransferUI>();
    let query = t.get_query().to_lowercase();
    let labels = edit(|s| {
        s.visible = s
            .routes
            .iter()
            .filter(|(_, name)| name.to_lowercase().contains(query.trim()))
            .cloned()
            .collect();
        s.visible.iter().map(|(_, name)| name.clone()).collect()
    });
    t.set_options(strings(labels));
}
pub(super) fn picker(ui: &WindowUI, player: bool, retry: &str, error: &str) {
    let t = ui.global::<TransferUI>();
    edit(|s| {
        s.retry = retry.to_owned();
        s.routes = vec![
            ("".into(), "本地直连".into()),
            ("cf".into(), "CF 优选".into()),
        ];
    });
    t.set_problem(error.into());
    t.set_player(player);
    t.set_query("".into());
    filter(ui);
    t.set_visible(true);
    let w = ui.as_weak();
    thread::spawn(move || {
        let kind = if player { "release-routes" } else { "routes" };
        if let Ok(data) = net::request(json!({"op":"update","kind":kind})) {
            let rows = data["Routes"]
                .as_array()
                .into_iter()
                .flatten()
                .map(|r| (text(r, "ID"), text(r, "Name")))
                .collect::<Vec<_>>();
            let _ = w.upgrade_in_event_loop(move |ui| {
                let t = ui.global::<TransferUI>();
                if t.get_visible() && t.get_player() == player && !rows.is_empty() {
                    edit(|s| s.routes = rows);
                    filter(&ui);
                }
            });
        }
    });
}

fn progress(ui: &WindowUI, ticket: usize) {
    let weak = ui.as_weak();
    slint::Timer::single_shot(Duration::from_millis(300), move || {
        let Some(ui) = weak.upgrade() else { return };
        if edit(|s| s.ticket) != ticket {
            return;
        }
        if let Ok(data) = net::request(json!({"op":"update","kind":"progress","key":ticket})) {
            let done = num(&data, "Bytes");
            let total = num(&data, "Size");
            if total > 0 {
                let u = ui.global::<UpdateUI>();
                u.set_progress((done as f32 / total as f32).clamp(0., 1.));
                u.set_size(format!("{} / {}", size(done), size(total)).into());
            }
        }
        progress(&ui, ticket);
    });
}

fn handle(ui: &WindowUI, cmd: &str) {
    let u = ui.global::<UpdateUI>();
    if cmd == "cancel" || cmd == "close" {
        if u.get_step() == "install" {
            return;
        }
        let id = edit(|s| std::mem::take(&mut s.ticket));
        if id != 0 {
            thread::spawn(move || {
                let _ = net::request(json!({"op":"update","kind":"cancel","key":id}));
            });
            u.set_step("".into());
            u.set_status("已取消更新".into());
        }
        if cmd == "close" {
            ui.set_dialog(edit(|s| s.previous.clone()));
        }
        return;
    }
    if !u.get_step().is_empty() || ui.get_playing() {
        return;
    }
    let kind = match cmd {
        "open" => {
            edit(|s| {
                *s = Session {
                    previous: ui.get_dialog(),
                    ..Default::default()
                }
            });
            u.set_label("本地直连".into());
            ui.set_dialog("update".into());
            "check"
        }
        "route" => {
            picker(ui, true, "", "");
            return;
        }
        "check" | "download" | "install" => cmd,
        _ => return,
    }
    .to_owned();
    if kind == "check" {
        u.set_notes("".into());
        u.set_available(false);
        u.set_ready(false);
    }
    let ticket = SERIAL.fetch_add(1, Ordering::Relaxed);
    let q = edit(|s| {
        s.ticket = ticket;
        json!({"op":"update","kind":kind,"key":ticket,"via":s.via,"id":s.checksum})
    });
    u.set_step(kind.clone().into());
    u.set_failed(false);
    u.set_progress(0.);
    u.set_size("".into());
    u.set_status(
        match kind.as_str() {
            "download" => "正在下载并校验安装包…",
            "install" => "正在准备更新，即将重启…",
            _ => "正在检查更新…",
        }
        .into(),
    );
    if kind == "download" {
        progress(ui, ticket);
    }
    let w = ui.as_weak();
    thread::spawn(move || {
        let result = net::request(q);
        let _ = w.upgrade_in_event_loop(move |ui| {
            if edit(|s| s.ticket) != ticket {
                return;
            }
            edit(|s| s.ticket = 0);
            let u = ui.global::<UpdateUI>();
            u.set_step("".into());
            let data = match result {
                Ok(data) => data,
                Err(e) => {
                    let reason = if kind == "install" {
                        e
                    } else {
                        format!("{}失败 · {e}", u.get_label())
                    };
                    u.set_status(reason.clone().into());
                    u.set_failed(true);
                    if kind != "install" {
                        picker(&ui, true, &kind, &reason);
                    }
                    return;
                }
            };
            if kind == "install" {
                if ui.get_playing() || crate::installer::launch(&text(&data, "Path")).is_err() {
                    u.set_failed(true);
                    u.set_status("无法重启，请先关闭播放并检查目录权限。".into());
                } else {
                    let _ = slint::quit_event_loop();
                }
                return;
            }
            edit(|s| s.checksum = text(&data, "SHA256"));
            u.set_available(data["Available"] == true);
            u.set_ready(kind == "download");
            u.set_label(text(&data, "Route").into());
            u.set_notes(text(&data, "Notes").into());
            u.set_status(if kind == "download" {
                "更新已下载，可以安装。".into()
            } else if u.get_available() {
                format!(
                    "发现新版本 {}   ·   {}",
                    text(&data, "Version"),
                    size(num(&data, "Size"))
                )
                .into()
            } else {
                "已是最新版本".into()
            });
        });
    });
}

pub(super) fn init(ui: &WindowUI) {
    ui.global::<UpdateUI>()
        .set_current(env!("CARGO_PKG_VERSION").into());
    let w = ui.as_weak();
    ui.global::<UpdateUI>()
        .on_action(move |cmd| handle(&w.unwrap(), cmd.as_str()));
    let w = ui.as_weak();
    ui.global::<TransferUI>()
        .on_filter(move || filter(&w.unwrap()));
    let w = ui.as_weak();
    ui.global::<TransferUI>().on_choose(move |idx| {
        let ui = w.unwrap();
        let t = ui.global::<TransferUI>();
        t.set_visible(false);
        if idx < 0 {
            return;
        }
        let (choice, retry) = edit(|s| {
            (
                s.visible.get(idx as usize).cloned(),
                std::mem::take(&mut s.retry),
            )
        });
        if let Some((id, name)) = choice {
            if t.get_player() {
                edit(|s| s.via = id);
                ui.global::<UpdateUI>().set_label(name.into());
                if !retry.is_empty() {
                    handle(&ui, &retry);
                } else if !ui.global::<UpdateUI>().get_available() {
                    handle(&ui, "check");
                }
            } else {
                network::transfer(&ui, id, name, &retry);
            }
        }
    });
}
