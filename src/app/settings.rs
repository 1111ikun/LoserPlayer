use super::*;
use crate::{NetworkUI, PanelUI, PrefEntry};

fn sidebar(ui: &WindowUI, query: &str) {
    let panel = ui.global::<PanelUI>();
    let term = query.trim().to_lowercase();
    let mut rows = Vec::new();
    let mut last = "";
    for (id, group, title, hint) in [
        (
            1,
            "观看体验",
            "播放与解码",
            "倍速、硬件解码、全屏、自动连播、下一集预缓存、片头片尾与托盘",
        ),
        (3, "观看体验", "字幕", "调整字幕字号、文字颜色与背景"),
        (
            4,
            "观看体验",
            "弹幕",
            "管理播放时的弹幕显示、文字表情、Emoji、颜色和匹配来源",
        ),
        (
            6,
            "观看体验",
            "追剧与提醒",
            "管理入库通知、防剧透与追剧日历",
        ),
        (5, "观看体验", "横图与排期", "首页横图来源与剧集预告日期"),
        (7, "通用", "首页与搜索", "首页顺序、最近搜索与跨服搜索"),
        (
            0,
            "通用",
            "缓存与流量",
            "预读策略、存储空间与代理月流量提醒",
        ),
        (
            8,
            "通用",
            "网络与代理",
            "页面与播放线路、代理订阅、节点、测速与 CF 优选",
        ),
        (2, "通用", "快捷键", "键盘操作、跳过片头片尾与定时停止"),
        (
            9,
            "服务与支持",
            "账号与设备",
            "切换服务器、账号备份与退出登录",
        ),
        (10, "服务与支持", "关于与更新", "检查版本更新，查看播放诊断"),
    ] {
        let tags = match id {
            4 => "开关 源 屏蔽词 字号 透明度 哔哩哔哩 爱奇艺 弹弹play",
            5 => "TMDB API KEY Token 海报",
            1 => "自动播放 HDR 杜比 统计 保留天数 快进快退",
            0 => "清理 目录 内存",
            _ => "",
        };
        if !format!("{title}{hint}{tags}")
            .to_lowercase()
            .contains(&term)
        {
            continue;
        }
        rows.push(PrefEntry {
            id,
            title: title.into(),
            group: if group != last { group } else { "" }.into(),
        });
        last = group;
    }
    panel.set_entries(Rc::new(VecModel::from(rows)).into());
}

pub(super) fn show_scale(ui: &WindowUI, scale: i32) {
    let p = ui.global::<PanelUI>();
    p.set_scale(scale);
    p.set_scale_text(scale.to_string().into());
}

fn style(ui: &WindowUI) -> Value {
    let p = ui.global::<PanelUI>();
    json!({"Area":p.get_area(),"Scale":p.get_scale(),"Monochrome":!p.get_colors(),"ConvertFaces":p.get_faces(),"Opacity":p.get_alpha(),"Density":p.get_density(),"Words":p.get_words().as_str()})
}

fn comments(ui: &WindowUI, v: &Value) {
    let p = ui.global::<PanelUI>();
    ui.set_danmu_default(v["DanmuDefault"] != false);
    p.set_master(v["DanmuDisabled"] != true);
    let s = &v["DanmuStyle"];
    p.set_area(s["Area"].as_i64().unwrap_or(50) as i32);
    p.set_alpha(s["Opacity"].as_i64().unwrap_or(85) as i32);
    show_scale(ui, s["Scale"].as_i64().unwrap_or(100) as i32);
    p.set_colors(s["Monochrome"] != true);
    p.set_faces(s["ConvertFaces"] != false);
    p.set_density(s["Density"].as_i64().unwrap_or(6) as i32);
    p.set_words(text(s, "Words").into());
}

fn number(s: SharedString) -> Result<i64, String> {
    if s.trim().is_empty() {
        return Ok(0);
    }
    s.trim()
        .parse()
        .map_err(|_| "容量、时间和跳转步长请填写整数".to_owned())
}
fn decimal(s: SharedString) -> Result<f64, String> {
    if s.trim().is_empty() {
        return Ok(0.);
    }
    s.trim()
        .parse::<f64>()
        .ok()
        .filter(|v| v.is_finite())
        .ok_or_else(|| "请填写有效的百分比和倍速".to_owned())
}

fn values(ui: &WindowUI) -> Result<Value, String> {
    let disk_limit = if ui.get_memory_only() {
        i64::from(ui.get_saved_cache_gib())
    } else {
        number(ui.get_cache_gib())?
    };
    Ok(json!({
        "CacheGiB":disk_limit,
        "CacheMode":if ui.get_memory_only() { "memory" } else { "smart" },
        "HistoryDays":number(ui.get_history_days())?,
        "AutoNext":ui.get_auto_next(),
        "PreloadNext":ui.get_preload_next(),
        "InstantResume":ui.get_instant_resume(),
        "DanmuDefault":ui.get_danmu_default(),"DanmuDisabled":!ui.global::<PanelUI>().get_master(),"DanmuStyle":style(ui),
        "AutoIntro":ui.get_auto_intro(), "AutoCredits":ui.get_auto_credits(),
        "SleepMinutes":number(ui.get_sleep_minutes())?, "EpisodeLimit":number(ui.get_episode_limit())?,
        "QuotaGiB":number(ui.get_quota_gib())?, "Keys":ui.get_shortcuts().iter().map(|key|key.trim().to_ascii_uppercase()).collect::<Vec<_>>().join(","),
        "Intro":number(ui.get_intro_seconds())?, "Credits":number(ui.get_credits_seconds())?,
        "MiB":number(ui.get_cache_mib())?,
        "Seconds":number(ui.get_cache_seconds())?,
        "Percent":decimal(ui.get_cache_percent())?,
        "Directory":ui.get_cache_path().trim(),
        "Speed":decimal(ui.get_default_speed())?,
        "Jump":number(ui.get_seek_step())?,
        "Software":ui.get_software(),
        "SDR":ui.get_sdr(), "DisableDolbySW":ui.get_disable_dolby_sw(),
        "Fullscreen":ui.get_fullscreen_start(), "ExitOnClose":!ui.get_close_to_tray()
    }))
}
fn populate_caption(ui: &WindowUI, v: &Value) {
    let scale = num(v, "Scale") as i32;
    ui.set_caption_scale(if (60..=200).contains(&scale) {
        scale
    } else {
        100
    });
    ui.set_caption_ink(num(v, "Ink") as i32);
    ui.set_caption_background(num(v, "Background") as i32);
}
fn populate(ui: &WindowUI, v: &Value) {
    populate_cache(ui, v);
    populate_playback(ui, v);
    populate_keys(ui, v);
    comments(ui, v);
}
fn populate_cache(ui: &WindowUI, v: &Value) {
    ui.set_memory_only(text(v, "CacheMode") == "memory");
    ui.set_saved_cache_gib(num(v, "CacheGiB") as i32);
    ui.set_cache_gib(num(v, "CacheGiB").to_string().into());
    ui.set_quota_gib(num(v, "QuotaGiB").to_string().into());
    ui.set_cache_mib(num(v, "MiB").to_string().into());
    ui.set_cache_seconds(num(v, "Seconds").to_string().into());
    ui.set_cache_percent(v["Percent"].as_f64().unwrap_or(0.).to_string().into());
    ui.set_cache_path(text(v, "Directory").into());
}

fn populate_keys(ui: &WindowUI, v: &Value) {
    ui.set_auto_intro(v["AutoIntro"] == true);
    ui.set_auto_credits(v["AutoCredits"] == true);
    ui.set_sleep_minutes(num(v, "SleepMinutes").to_string().into());
    ui.set_episode_limit(num(v, "EpisodeLimit").to_string().into());
    let keys = text(v, "Keys");
    let keys = if keys.is_empty() {
        "SPACE,LEFT,RIGHT,F,O,E"
    } else {
        &keys
    };
    ui.set_shortcuts(strings(
        keys.split(',')
            .map(|key| key.trim().to_ascii_uppercase())
            .collect(),
    ));
}

fn populate_playback(ui: &WindowUI, v: &Value) {
    ui.set_history_days(num(v, "HistoryDays").to_string().into());
    ui.set_intro_seconds(num(v, "Intro").to_string().into());
    ui.set_credits_seconds(num(v, "Credits").to_string().into());
    ui.set_auto_next(v["AutoNext"] == true);
    ui.set_preload_next(v["PreloadNext"] != false);
    ui.set_instant_resume(v["InstantResume"] == true);
    ui.set_default_speed(v["Speed"].as_f64().unwrap_or(1.).to_string().into());
    ui.set_seek_step(num(v, "Jump").to_string().into());
    ui.set_software(v["Software"] == true);
    ui.set_sdr(v["SDR"] == true);
    ui.set_disable_dolby_sw(v["DisableDolbySW"] == true);
    ui.set_fullscreen_start(v["Fullscreen"] == true);
    ui.set_close_to_tray(v["ExitOnClose"] != true);
}

fn capacity(ui: &WindowUI, v: &Value) {
    ui.set_cache_used(size(num(v, "VideoUsed")).into());
    let info = &v["Cache"];
    let free = num(info, "FreeBytes");
    let limit = num(info, "VideoBytes");
    ui.set_cache_ratio((num(v, "VideoUsed") as f32 / limit.max(1) as f32).clamp(0., 1.));
    let line = if free < 0 {
        "将于起播时检查缓存目录和可用空间，至少预留 512 MiB。".to_owned()
    } else if limit == 0 && text(info, "Mode") != "memory" {
        format!(
            "可用 {}   ·   当前使用内存缓冲   ·   至少预留 512 MiB",
            size(free)
        )
    } else {
        let cap = if limit == 0 {
            "起播时计算".to_owned()
        } else {
            size(limit)
        };
        format!(
            "可用 {}   ·   已保存的视频上限 {}   ·   至少预留 512 MiB",
            size(free),
            cap
        )
    };
    ui.set_disk_space(line.into());
}

pub(super) fn init(ui: &WindowUI) {
    let weak = ui.as_weak();
    ui.global::<PanelUI>()
        .on_filter(move |term| sidebar(&weak.unwrap(), &term));
    let weak = ui.as_weak();
    ui.on_configure(move |action| {
        let ui = weak.unwrap();
        if ui.get_setting_busy() {
            return;
        }
        ui.set_setting_note("".into());
        if action=="style" {
            let p=ui.global::<PanelUI>();
            let Ok(scale @ 50..=170)=p.get_scale_text().trim().parse::<i32>() else {
                ui.set_setting_note("文字大小请填写 50–170 之间的整数百分比".into());
                return;
            };
            p.set_scale(scale);
        }
        let q = match action.as_str() {
            "open" => {
                sidebar(&ui,"");
                ui.set_preference_tab(if ui.get_logged(){4}else{1});
                if ui.get_logged(){ui.global::<NetworkUI>().invoke_action("prefs".into(),-1);}
                ui.set_dialog("playback".into());
                json!({"op":"settings"})
            }
            "faces" => json!({"op":"danmu-settings","Kind":"faces","Save":!ui.global::<PanelUI>().get_faces()}),
            "colors" => json!({"op":"danmu-settings","Kind":"colors","Save":!ui.global::<PanelUI>().get_colors()}),
            "master" | "auto" | "style" => {
                let p=ui.global::<PanelUI>();
                json!({"op":"danmu-settings","Kind":action.as_str(),"Save":if action=="master"{!p.get_master()}else{!ui.get_danmu_default()},"Settings":{"DanmuStyle":style(&ui)}})
            }
            "defaults" => {
                let v=json!({"InstantResume":true,"Percent":20,"Speed":1,"Jump":10,"CacheGiB":20,"Intro":30,"HistoryDays":30});
                match ui.get_preference_tab(){
                    0=>populate_cache(&ui,&v),
                    1=>populate_playback(&ui,&v),
                    2=>populate_keys(&ui,&v),
                    _=>populate_caption(&ui,&Value::Null),
                }
                ui.set_setting_note("已恢复本页默认值，保存后生效".into());
                return;
            }
            "clear" => json!({"op":"clear-cache"}),
            "folder" => json!({"op":"pick-directory"}),
            "save" => match values(&ui) {
                Ok(settings) => json!({"op":"save-settings","Kind":"preferences","settings":settings,"Caption":{"Scale":ui.get_caption_scale(),"Ink":ui.get_caption_ink(),"Background":ui.get_caption_background()}}),
                Err(msg) => {
                    ui.set_setting_note(msg.into());
                    return;
                }
            },
            _ => {
                ui.set_dialog("".into());
                return;
            }
        };
        ui.set_setting_busy(true);
        let w = ui.as_weak();
        let action = action.to_string();
        thread::spawn(move || {
            let result = net::request(q);
            let _ = w.upgrade_in_event_loop(move |ui| {
                ui.set_setting_busy(false);
                match result {
                    Err(e) => ui.set_setting_note(e.into()),
                    Ok(v) => match action.as_str() {
                        "open" => {
                            populate(&ui, &v["Values"]);
                            populate_caption(&ui,&v["Caption"]);
                            capacity(&ui, &v);
                            ui.set_default_dir(text(&v, "DefaultDir").into());
                            ui.set_setting_note(text(&v, "Notice").into());
                        }
                        "master"|"auto"|"style"|"colors"|"faces"=>{
                            match action.as_str() {
                                "master"=>ui.global::<PanelUI>().set_master(v["DanmuDisabled"]!=true),
                                "auto"=>ui.set_danmu_default(v["DanmuDefault"]!=false),
                                "faces"=>ui.global::<PanelUI>().set_faces(v["DanmuStyle"]["ConvertFaces"]!=false),
                                "colors"=>ui.global::<PanelUI>().set_colors(v["DanmuStyle"]["Monochrome"]!=true),
                                _=>comments(&ui,&v),
                            }
                            if matches!(action.as_str(),"style"|"colors"|"faces") {
                                send(Control::DanmuStyle(v["DanmuStyle"].clone()));
                            }
                            ui.set_setting_note("已保存".into());
                        }
                        "clear" => {
                            capacity(&ui, &v);
                            let note = if num(&v, "Kept") > 0 {
                                "，已保留正在播放或占用中的文件"
                            } else {
                                ""
                            };
                            ui.set_setting_note(format!("已清理 {}{}", size(num(&v, "Removed")), note).into());
                        }
                        "folder" => {
                            if let Some(dir) = v.as_str().filter(|s| !s.is_empty()) {
                                ui.set_cache_path(dir.into());
                                ui.set_disk_space("将于起播时检查新目录，至少预留 512 MiB。".into())
                            }
                        }
                        _ => {
                            #[cfg(windows)]
                            crate::notifications::configure(&ui,v["ExitOnClose"] != true);
                            ui.set_setting_note("已保存，下次播放生效".into())
                        },
                    },
                }
            });
        });
    });
}
