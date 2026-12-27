use super::*;
use crate::{DanmuSource, EdgeRow, NetworkUI, ProxyLabel};

#[derive(Default)]
struct Editor {
    sources: Vec<Value>,
    tests: std::collections::HashMap<String, Value>,
    return_dialog: SharedString,
    request: usize,
    editing_form: bool,
    via: String,
}

thread_local! {
    static EDITOR: RefCell<Editor> = RefCell::new(Editor::default());
}
static NEXT: AtomicUsize = AtomicUsize::new(1);
fn edit<T>(f: impl FnOnce(&mut Editor) -> T) -> T {
    EDITOR.with(|e| f(&mut e.borrow_mut()))
}

fn notice(n: &NetworkUI, message: &str, bad: bool) {
    n.set_error(bad);
    n.set_status(message.into());
}

fn all_nodes(video: bool) -> Vec<ProxyLabel> {
    let mut list = Vec::new();
    if video {
        list.push(ProxyLabel {
            id: "".into(),
            name: "跟随页面线路".into(),
            group: "同一代理节点".into(),
            protocol: "默认".into(),
            ..Default::default()
        });
    }
    list.push(ProxyLabel {
        id: if video { "direct" } else { "" }.into(),
        name: "直连".into(),
        group: "不使用播放器代理".into(),
        protocol: "".into(),
        ..Default::default()
    });
    edit(|e| {
        for src in &e.sources {
            let group = if src["Remote"] == true {
                SharedString::from(text(src, "Name"))
            } else {
                "单个节点".into()
            };
            for node in src["Nodes"].as_array().into_iter().flatten() {
                let id = text(node, "ID");
                let check = e.tests.get(&id);
                list.push(ProxyLabel {
                    id: id.into(),
                    health: check.map(|v| text(v, "Status")).unwrap_or_default().into(),
                    usable: check.is_some_and(|v| v["OK"] == true),
                    name: text(node, "Name").into(),
                    protocol: text(node, "Type").to_uppercase().into(),
                    group: group.clone(),
                });
            }
        }
    });
    list
}
fn filter(n: &NetworkUI) {
    let query = n.get_search().trim().to_lowercase();
    let mut list = all_nodes(n.get_video_mode());
    if !query.is_empty() {
        list.retain(|row| {
            [&row.name, &row.group, &row.protocol]
                .iter()
                .any(|s| s.to_lowercase().contains(&query))
        });
    }
    edit(|e| {
        list.sort_by_key(|row| {
            if row.id.is_empty() || row.id == "direct" {
                return (0, 0);
            }
            match e.tests.get(row.id.as_str()) {
                Some(v) if row.usable => (1, v["MS"].as_i64().unwrap_or_default()),
                Some(_) => (2, 0),
                None => (3, 0),
            }
        })
    });
    n.set_nodes(Rc::new(VecModel::from(list)).into());
    if n.get_nodes().row_count() == 0 {
        notice(n, "没有匹配的节点", false);
    }
}
fn update_labels(n: &NetworkUI) {
    let label = |video: bool, id: SharedString| {
        let Some(item) = all_nodes(video).into_iter().find(|r| r.id == id) else {
            return "节点已移除，请重新选择".into();
        };
        if id.is_empty() || id == "direct" {
            return item.name;
        }
        format!(
            "{}    ·    {}    /    {}",
            item.name, item.protocol, item.group
        )
        .into()
    };
    n.set_page(label(false, n.get_page_id()));
    n.set_video(label(true, n.get_video_id()));
}

fn show_source(n: &NetworkUI, index: i32) {
    n.set_confirm(false);
    n.set_remote(edit(|e| {
        e.sources
            .get(index as usize)
            .is_some_and(|s| s["Remote"] == true)
    }));
}
fn reset_danmu(n: &NetworkUI) {
    n.set_dm_edit(-1);
    n.set_dm_remove(SharedString::default());
    n.set_dm_name("".into());
    n.set_danmu("".into());
    n.set_dm_signed(false);
    n.set_dm_app_id("".into());
    n.set_dm_secret("".into());
}

fn populate_danmu(n: &NetworkUI, data: &Value) {
    let sources = data["DanmuSources"]
        .as_array()
        .into_iter()
        .flatten()
        .map(|s| DanmuSource {
            id: text(s, "ID").into(),
            name: text(s, "Name").into(),
            enabled: s["Enabled"] == true,
            preferred: s["Preferred"] == true,
            custom: s["Custom"] == true,
            signed: s["Signed"] == true,
        })
        .collect::<Vec<_>>();
    n.set_enabled_count(sources.iter().filter(|r| r.enabled).count() as i32);
    n.set_dm_entries(Rc::new(VecModel::from(sources)).into());
    reset_danmu(n);
}

fn populate(n: &NetworkUI, data: &Value, first: bool) {
    n.set_server(text(data, "Server").into());
    n.set_origin(text(data, "Origin").into());
    n.set_last_url(text(data, "Last").into());
    n.set_tmdb_enabled(data["TMDBEnabled"] == true);
    populate_danmu(n, data);
    if first {
        let r = &data["Rules"];
        n.set_page_id(text(r, "Page").into());
        n.set_video_id(text(r, "Video").into());
        n.set_same_entry(r["SameOriginPage"] == true);
        n.set_page_ip(text(r, "PageIP").into());
        n.set_video_ip(text(r, "VideoIP").into());
        let url = text(r, "VideoOrigin");
        n.set_video_url(if url.is_empty() {
            if n.get_last_url().is_empty() {
                n.get_origin()
            } else {
                n.get_last_url()
            }
        } else {
            url.into()
        });
        n.set_video_mode(false);
        n.set_edges(ModelRc::default());
        n.set_manual(false);
        n.set_test_file("".into());
        n.set_tab(0);
    }
    edit(|e| e.tests.clear());
    let src = data["Sources"].as_array().cloned().unwrap_or_default();
    let index = src
        .iter()
        .position(|v| v["ID"] == data["Focus"])
        .unwrap_or(0);
    let labels = src
        .iter()
        .map(|s| {
            let count = s["Nodes"].as_array().map_or(0, Vec::len);
            if s["Remote"] == true {
                format!("{}    ·    {} 个节点", text(s, "Name"), count)
            } else {
                format!(
                    "{}    ·    {}",
                    text(s, "Name"),
                    text(&s["Nodes"][0], "Type").to_uppercase()
                )
            }
        })
        .collect();
    edit(|e| e.sources = src);
    n.set_sources(strings(labels));
    n.set_source_index(index as i32);
    show_source(n, index as i32);
    update_labels(n);
}
fn reset_edges(n: &NetworkUI) {
    n.set_edges(ModelRc::default());
}
fn edge_speed(mbps: f64) -> String {
    let mb = mbps / 8.;
    if mb < 1. {
        format!("{:.0} KB/s", mb * 1000.)
    } else {
        format!("{mb:.2} MB/s")
    }
}

fn results(n: &NetworkUI, v: &Value) {
    let rows = v["Results"]
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(|row| {
            let rate = row["Mbps"].as_f64()?;
            let ip = row["IP"].as_str()?.parse::<std::net::Ipv4Addr>().ok()?;
            if rate <= 0. || num(row, "Bytes") < 65536 {
                return None;
            }
            let ok = num(row, "OK");
            Some(EdgeRow {
                ip: ip.to_string().into(),
                colo: text(row, "Colo").into(),
                delay: format!("{} ms", num(row, "MS")).into(),
                samples: if ok == 0 {
                    "代理".into()
                } else {
                    format!("{ok} / 4").into()
                },
                payload: format!("{:.2} MB", num(row, "Bytes") as f64 / 1e6).into(),
                rate: edge_speed(rate).into(),
            })
        })
        .collect::<Vec<_>>();
    if n.get_video_mode() && !text(v, "Origin").is_empty() {
        n.set_video_url(text(v, "Origin").into())
    }
    if !rows.is_empty() {
        n.set_edges(Rc::new(VecModel::from(rows)).into());
    }
}

// This command only reads a small in-memory snapshot. It never starts a
// second test or takes the network configuration lock.
fn follow_edges(ui: &WindowUI, ticket: usize) {
    let weak = ui.as_weak();
    slint::Timer::single_shot(std::time::Duration::from_millis(300), move || {
        let Some(ui) = weak.upgrade() else { return };
        if edit(|e| e.request) != ticket || ui.get_dialog() != "network" {
            return;
        }
        let n = ui.global::<NetworkUI>();
        if let Ok(snapshot) =
            net::request(json!({"op":"network","kind":"edge-progress","key":ticket}))
        {
            let status = text(&snapshot, "Notice");
            if !status.is_empty() {
                notice(&n, &status, false);
                if snapshot["Results"].as_array().map_or(0, Vec::len) > n.get_edges().row_count() {
                    results(&n, &snapshot);
                }
            }
        }
        follow_edges(&ui, ticket);
    });
}

fn finish(ui: &WindowUI) {
    let n = ui.global::<NetworkUI>();
    n.set_tmdb("".into());
    reset_danmu(&n);
    n.set_link("".into());
    n.set_test_file("".into());
    n.set_alias("".into());
    n.set_busy(false);
    n.set_nodes(ModelRc::default());
    n.set_sources(ModelRc::default());
    reset_edges(&n);
    let old = edit(std::mem::take);
    if old.return_dialog == "playback" {
        ui.invoke_dismiss_child();
    } else {
        ui.set_dialog(old.return_dialog);
    }
}
fn cancel(ui: &WindowUI) {
    let id = edit(|e| std::mem::take(&mut e.request));
    if id > 0 {
        thread::spawn(move || {
            let _ = net::request(json!({"op":"network","kind":"cancel","key":id}));
        });
    }
    let n = ui.global::<NetworkUI>();
    n.set_busy(false);
    notice(
        &n,
        if n.get_tab() == 2 && n.get_edges().row_count() > 0 {
            "已停止测速，已完成的结果仍可选择。"
        } else {
            "已取消"
        },
        false,
    );
}
pub(super) fn transfer(ui: &WindowUI, via: String, name: String, retry: &str) {
    edit(|s| s.via = via);
    ui.global::<NetworkUI>().set_transfer(name.into());
    if !retry.is_empty() {
        handle(ui, retry, 0);
    }
}
fn handle(ui: &WindowUI, action: &str, index: i32) {
    let n = ui.global::<NetworkUI>();
    if action == "close" || action == "cancel" {
        if n.get_busy() {
            cancel(ui);
        }
        if action == "close" {
            finish(ui);
        }
        return;
    }
    if action == "dm-back" {
        reset_danmu(&n);
        return;
    }
    if n.get_busy() {
        return;
    }
    if action.starts_with("danmu-") || action == "dm-change" {
        ui.set_setting_note("".into());
    }
    notice(&n, "", false);
    let mut kind = action;
    let mut id = String::new();
    let mut video = index == 1;
    match action {
        "transfer" => {
            updates::picker(ui, false, "", "");
            return;
        }
        "prefs" => {
            n.set_server("".into());
            n.set_tmdb("".into());
            reset_danmu(&n);
            n.set_dm_entries(Default::default());
            n.set_tmdb_enabled(false);
            n.set_enabled_count(0);
            edit(|s| s.editing_form = false);
            kind = "get";
        }
        "open" => {
            transfer(ui, String::new(), "本地直连".into(), "");
            if ui.get_playing() || ui.get_busy() && !state(|s| s.loading) {
                return;
            }
            let dialog = ui.get_dialog();
            let in_form = index < 0 && (!ui.get_logged() || dialog == "add");
            let server = if index >= 0 {
                ui.get_profiles()
                    .row_data(index as usize)
                    .map(|p| p.server)
                    .unwrap_or_default()
            } else if in_form {
                ui.get_server()
            } else {
                "".into()
            };
            edit(|s| {
                s.return_dialog = dialog.clone();
                s.editing_form = in_form;
            });
            n.set_server(server);
            n.set_tab(-1);
            if dialog == "playback" {
                ui.set_settings_parent(true);
            }
            ui.set_dialog("network".into());
            if in_form && n.get_server().trim().is_empty() {
                return;
            }
            kind = "get";
        }
        "tab" => {
            reset_danmu(&n);
            n.set_tab(index);
            n.set_confirm(false);
            if index == 2 {
                n.set_video_mode(false);
                reset_edges(&n);
            }
            return;
        }
        "pick" => {
            n.set_video_mode(video);
            n.set_search("".into());
            filter(&n);
            n.set_tab(3);
            return;
        }
        "search" => {
            filter(&n);
            return;
        }
        "choose" => {
            let Some(item) = n.get_nodes().row_data(index as usize) else {
                return;
            };
            let lost_pin = if n.get_video_mode() {
                let effective = |id: &SharedString| match id.as_str() {
                    "" => n.get_page_id(),
                    "direct" => SharedString::default(),
                    _ => id.clone(),
                };
                let changed = effective(&n.get_video_id()) != effective(&item.id)
                    && !n.get_video_ip().is_empty();
                if changed {
                    n.set_video_ip("".into());
                }
                n.set_video_id(item.id);
                changed
            } else {
                let changed = n.get_page_id() != item.id;
                let reset_page = changed && !n.get_page_ip().is_empty();
                let reset_video =
                    changed && n.get_video_id().is_empty() && !n.get_video_ip().is_empty();
                if reset_page {
                    n.set_page_ip("".into());
                }
                if reset_video {
                    n.set_video_ip("".into());
                }
                n.set_page_id(item.id);
                reset_page || reset_video
            };
            update_labels(&n);
            n.set_tab(0);
            reset_edges(&n);
            notice(
                &n,
                if lost_pin {
                    "线路已切换，已取消该线路之前的优选 IP。可重新测速后保存。"
                } else {
                    "线路已选择，点击“保存线路”后生效。"
                },
                false,
            );
            return;
        }
        "mode" => {
            n.set_link("".into());
            n.set_manual(video);
            return;
        }
        "source" => {
            show_source(&n, index);
            return;
        }
        "import" => {
            kind = if n.get_manual() { "node" } else { "feed" };
        }
        "refresh" | "remove" | "test-nodes" => {
            if action == "remove" && !n.get_confirm() {
                n.set_confirm(true);
                notice(
                    &n,
                    "再次点击确认移除。正在使用的节点需要先解除绑定。",
                    false,
                );
                return;
            }
            n.set_confirm(false);
            id = edit(|e| {
                e.sources
                    .get(n.get_source_index() as usize)
                    .map(|v| text(v, "ID"))
                    .unwrap_or_default()
            });
        }
        "target" => {
            n.set_video_mode(video);
            reset_edges(&n);
            return;
        }
        "edit-test-file" => {
            reset_edges(&n);
            return;
        }
        "edit-host" => {
            n.set_video_ip("".into());
            reset_edges(&n);
            return;
        }
        "pin" | "unpin" => {
            let ip = if action == "unpin" {
                "".into()
            } else {
                let Some(row) = n.get_edges().row_data(index as usize) else {
                    return;
                };
                row.ip
            };
            if n.get_video_mode() {
                n.set_video_ip(ip)
            } else {
                n.set_page_ip(ip)
            }
            notice(&n, "优选设置已更改，点击“保存线路”后生效。", false);
            return;
        }
        "edges" => {
            video = n.get_video_mode();
            reset_edges(&n);
        }
        "dm-change" | "danmu-toggle" | "danmu-remove" | "danmu-first" | "danmu-edit"
        | "danmu-test" => {
            let Some(row) = n.get_dm_entries().row_data(index as usize) else {
                return;
            };
            if action == "dm-change" {
                reset_danmu(&n);
                n.set_dm_edit(index);
                n.set_dm_name(row.name);
                n.set_dm_signed(row.signed);
                return;
            }
            if action == "danmu-remove" {
                if !row.custom || row.id.is_empty() {
                    return;
                }
                if n.get_dm_remove() != row.id {
                    n.set_dm_remove(row.id);
                    return;
                }
            } else {
                n.set_dm_remove(SharedString::default());
            }
            id = row.id.to_string();
        }
        "apply" | "get" | "probe" | "tmdb" | "tmdb-clear" | "danmu-add" | "danmu-defaults" => {}
        _ => return,
    }
    let ticket = NEXT.fetch_add(1, Ordering::Relaxed);
    edit(|s| s.request = ticket);
    let mut q = json!({
        "op":"network","kind":kind,"key":ticket,"server":n.get_server().trim(),"loginID":state(|s|s.login),
        "id":id,"source":if video{"video"}else{"page"},
        "rules":{"Page":n.get_page_id().as_str(),"Video":n.get_video_id().as_str(),
            "VideoOrigin":n.get_video_url().trim(),"PageIP":n.get_page_ip().as_str(),
            "VideoIP":n.get_video_ip().as_str(),"SameOriginPage":n.get_same_entry()}
    });
    if action == "edges" {
        q["text"] = json!(n.get_test_file().trim());
        follow_edges(ui, ticket);
    }
    if matches!(kind, "feed" | "refresh") {
        q["via"] = json!(edit(|s| s.via.clone()));
    }
    if matches!(kind, "test-nodes" | "feed" | "refresh") {
        follow_edges(ui, ticket);
    }
    if action == "tmdb" {
        q["password"] = json!(n.get_tmdb().trim());
    }
    if matches!(action, "danmu-add" | "danmu-edit") {
        q["password"] = json!(n.get_danmu().trim());
        q["text"] = json!(n.get_dm_name().trim());
        if n.get_dm_signed() {
            q["DanmuAuth"] = json!({
                "AppID":n.get_dm_app_id().trim(),"AppSecret":n.get_dm_secret().trim()
            });
        }
    }
    if action == "import" {
        q["password"] = json!(n.get_link().as_str());
        q["text"] = json!(n.get_alias().as_str());
        if kind == "node" {
            n.set_link("".into());
        }
    }
    n.set_busy(true);
    notice(
        &n,
        match kind {
            "test-nodes" => "正在通过节点连接当前服务器…",
            "edges" => "正在准备 IPv4 优选，可随时停止…",
            "probe" => "正在测试连接，不发送登录信息…",
            "danmu-test" => "正在匹配测试集，最多抽取 5 条弹幕…",
            "feed" | "refresh" => "正在下载并读取订阅…",
            "get" => "正在读取线路…",
            _ => "正在保存…",
        },
        false,
    );
    let w = ui.as_weak();
    let kind = kind.to_owned();
    thread::spawn(move || {
        let result = net::request(q);
        let _ = w.upgrade_in_event_loop(move |ui| {
            if edit(|e| e.request) != ticket {
                return;
            }
            edit(|e| e.request = 0);
            if !matches!(ui.get_dialog().as_str(), "network" | "playback") {
                ui.global::<NetworkUI>().set_busy(false);
                return;
            }
            let n = ui.global::<NetworkUI>();
            n.set_busy(false);
            let data = match result {
                Ok(data) => data,
                Err(e) => {
                    if matches!(kind.as_str(), "feed" | "refresh") {
                        let msg = format!("{}失败 · {e}", n.get_transfer());
                        notice(&n, &msg, true);
                        updates::picker(
                            &ui,
                            false,
                            if kind == "feed" { "import" } else { "refresh" },
                            &msg,
                        );
                    } else {
                        notice(&n, &e, true);
                    }
                    return;
                }
            };
            if matches!(kind.as_str(), "feed" | "refresh") {
                if kind == "feed" {
                    n.set_link("".into());
                }
                transfer(&ui, String::new(), "本地直连".into(), "");
            }
            notice(&n, &text(&data, "Notice"), false);
            match kind.as_str() {
                "edges" => results(&n, &data),
                "test-nodes" => {
                    edit(|e| {
                        e.tests = data["Checks"]
                            .as_array()
                            .into_iter()
                            .flatten()
                            .map(|v| (text(v, "ID"), v.clone()))
                            .collect()
                    });
                    n.set_search("".into());
                    n.set_video_mode(false);
                    filter(&n);
                    n.set_tab(3);
                }
                k if k.starts_with("danmu-") => populate_danmu(&n, &data),
                "tmdb" | "tmdb-clear" => {
                    n.set_tmdb("".into());
                    n.set_tmdb_enabled(data["TMDBEnabled"] == true);
                    state(|s| s.decoded = Default::default());
                    if ui.get_tab() == "latest" && ui.get_logged() {
                        super::art::slide(&ui, ui.get_slide());
                    }
                }
                "probe" => {}
                "apply" => {
                    if edit(|e| e.editing_form) {
                        ui.set_server(text(&data, "Server").into());
                    }
                    finish(&ui);
                    if ui.get_dialog().is_empty() {
                        ui.set_status("已保存该服务器的网络线路".into());
                    } else {
                        ui.set_notice("已保存该服务器的网络线路".into());
                    }
                }
                _ => {
                    n.set_alias("".into());
                    populate(&n, &data, kind == "get");
                    if kind == "get" && edit(|e| e.editing_form) {
                        ui.set_server(n.get_server());
                    }
                }
            }
        });
    });
}

pub(super) fn init(ui: &WindowUI) {
    let w = ui.as_weak();
    ui.global::<NetworkUI>()
        .on_action(move |action, i| handle(&w.unwrap(), action.as_str(), i));
}
