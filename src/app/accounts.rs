use super::*;
use crate::Profile;

fn clear(ui: &WindowUI) {
    ui.set_settings_parent(false);
    library::clear(ui);
    detail::reset(ui);
    history::clear(ui);
    state(|s| {
        s.epoch.fetch_add(1, Ordering::Relaxed);
        s.nav_request.fetch_add(1, Ordering::Relaxed);
        *s = App::default();
    });
    ui.set_no_banner(false);
    ui.set_no_resume(false);
    ui.set_report("".into());
    ui.set_drawer(false);
    ui.set_logged(false);
    ui.set_home_loading(false);
    ui.set_favorite_pending(false);
    ui.set_continuing(ModelRc::default());
    ui.set_hero_ready(false);
    ui.set_frame_a(Image::default());
    ui.set_frame_b(Image::default());
    ui.set_can_play(false);
    ui.set_has_run(false);
    ui.set_query("".into());
    ui.set_cards(ModelRc::default());
    ui.set_libraries(ModelRc::default());
    ui.set_thumbs(ModelRc::default());
    ui.set_title_art(Image::default());
    ui.set_detail_logo(Image::default());
    ui.set_person_art(Image::default());
    ui.set_description("".into());
    ui.set_status("".into());
    ui.set_account("".into());
    ui.set_server_name("".into());
    ui.set_active_id("".into());
    ui.set_username("".into());
    ui.set_server("".into());
    ui.set_alias("".into());
}
pub(super) fn account_action(ui: &WindowUI, q: Value, op: &'static str) {
    ui.set_busy(true);
    ui.set_notice("".into());
    ui.set_status("".into());
    let w = ui.as_weak();
    thread::spawn(move || {
        let result = net::request(q);
        let _ = w.upgrade_in_event_loop(move |ui| {
            ui.set_busy(false);
            let v = match result {
                Ok(v) => v,
                Err(e) => {
                    if op == "auto" {
                        // Leave the known server and username in the login form.
                        // A temporary outage must not erase the saved session.
                        ui.set_dialog("".into());
                    }
                    if op == "logout" {
                        clear(&ui);
                    }
                    ui.set_notice(e.clone().into());
                    ui.set_status(e.into());
                    return;
                }
            };
            let notice = text(&v, "Notice");
            let profiles = v["Profiles"]
                .as_array()
                .into_iter()
                .flatten()
                .map(|p| Profile {
                    name: text(p, "Name").into(),
                    id: text(p, "ID").into(),
                    server: text(p, "Server").into(),
                    user: text(p, "User").into(),
                })
                .collect::<Vec<_>>();
            let active = text(&v, "Active");
            let user = profiles
                .iter()
                .find(|p| p.id == active)
                .map(|p| p.user.clone())
                .unwrap_or_else(|| ui.get_username());
            ui.set_profiles(Rc::new(VecModel::from(profiles)).into());
            ui.set_notice(notice.clone().into());
            match op {
                "init" if !active.is_empty() => {
                    if let Some(p) = ui.get_profiles().iter().find(|p| p.id == active) {
                        ui.set_server(p.server);
                        ui.set_username(p.user);
                    }
                    account_action(&ui, json!({"op":"switch","id":active}), "auto")
                }
                "init" if ui.get_profiles().row_count() > 0 => ui.set_dialog("accounts".into()),
                "switch" | "auto" | "login" => {
                    clear(&ui);
                    ui.set_dialog("".into());
                    let name = ui
                        .get_profiles()
                        .iter()
                        .find(|p| p.id == active)
                        .map(|p| p.name)
                        .filter(|n| !n.is_empty())
                        .unwrap_or_else(|| user.clone());
                    ui.set_server_name(name);
                    ui.set_account(user);
                    ui.set_active_id(active.into());
                    state(|s| s.login = num(&v, "LoginID"));
                    ui.set_logged(true);
                    sharing::watch(&ui);
                    navigate(&ui, "latest");
                    if !notice.is_empty() {
                        ui.set_dialog("accounts".into());
                    }
                }
                "logout" => {
                    clear(&ui);
                    ui.set_dialog("".into());
                }
                "list" => ui.set_dialog("accounts".into()),
                _ => {}
            }
        });
    });
}
pub(super) fn init(ui: &WindowUI) {
    let w = ui.as_weak();
    ui.on_manage(move |op, i| {
        let ui = w.unwrap();
        if ui.get_busy() || ui.get_playing() {
            return;
        }
        ui.set_notice("".into());
        let item = ui.get_profiles().row_data(i as usize).unwrap_or_default();
        let action = op.as_str();
        let secret = ui.get_vault_pass();
        let confirm = ui.get_vault_confirm();
        if action == "export" && secret != confirm {
            ui.set_notice("两次口令不一致".into());
            return;
        }
        ui.set_vault_pass("".into());
        ui.set_vault_confirm("".into());
        match action {
            "add" => {
                ui.set_server(item.server);
                ui.set_alias(item.name);
                ui.set_username(item.user);
                ui.set_password("".into());
                ui.set_dialog("add".into());
            }
            "show-export" | "show-import" => ui.set_dialog(action[5..].into()),
            "close" => {
                ui.set_password("".into());
                if ui.get_dialog() == "accounts" {
                    ui.invoke_dismiss_child();
                } else {
                    ui.set_dialog("accounts".into());
                }
            }
            "accounts" => {
                ui.set_settings_parent(ui.get_dialog() == "playback");
                ui.set_dialog("accounts".into());
                account_action(&ui, json!({"op":"profiles"}), "list");
            }
            "switch" => account_action(&ui, json!({"op":"switch","id":item.id.as_str()}), "switch"),
            "forget" if item.id != ui.get_active_id() => {
                account_action(&ui, json!({"op":"forget","id":item.id.as_str()}), "list")
            }
            "export" | "import" => {
                account_action(&ui, json!({"op":action,"password":secret.as_str()}), "list")
            }
            _ => {}
        }
    });
    let w = ui.as_weak();
    ui.on_login(move || {
        let ui=w.unwrap();
        if ui.get_busy()||ui.get_playing(){return;}
        let user=ui.get_username();
        let server=ui.get_server();
        if user.trim().is_empty()||server.trim().is_empty(){
            ui.set_status("请填写服务器和账号".into());
            ui.set_notice(ui.get_status());return;
        }
        let q=json!({"op":"login","server":server.trim(),"user":user.trim(),"password":ui.get_password().as_str(),"text":ui.get_alias().as_str(),"save":ui.get_remember()||ui.get_dialog()=="add"});
        ui.set_password("".into());
        account_action(&ui,q,"login");
    });
    let w = ui.as_weak();
    ui.on_logout(move || {
        let ui = w.unwrap();
        if !ui.get_playing() && (!ui.get_busy() || state(|s| s.loading)) {
            let logout =
                json!({"op":"logout","id":ui.get_active_id().as_str(),"loginID":state(|s|s.login)});
            clear(&ui);
            ui.set_dialog("".into());
            account_action(&ui, logout, "logout");
        }
    });
    account_action(ui, json!({"op":"profiles"}), "init");
}
