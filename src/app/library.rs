use super::*;
use crate::{Chapter, Feature, LibraryUI, Variant};

#[derive(Default)]
pub(super) struct Library {
    tracking: Value,
    air: Value,
    posters: Value,
    poster_req: usize,
    poster_timer: slint::Timer,
    track_req: usize,
    batch_job: i64,
    #[cfg(windows)]
    receipt: String,
    track_art: Arc<AtomicUsize>,
    grid: Grid,
    picker_art: Arc<AtomicUsize>,
    jobs: [i64; 2],
    generation: [Arc<AtomicUsize>; 2],
    results: Value,
    options: Value,
    shown: Vec<Value>,
    chosen: Option<(String, String)>,
    term: String,
    series: String,
    picker_item: Value,
}

fn model<T: 'static + Clone>(items: Vec<T>) -> ModelRc<T> {
    Rc::new(VecModel::from(items)).into()
}
fn rows<'a>(v: &'a Value, k: &str) -> &'a [Value] {
    v[k].as_array().map(Vec::as_slice).unwrap_or_default()
}
fn bump(gen: &Arc<AtomicUsize>) -> usize {
    gen.fetch_add(1, Ordering::Relaxed) + 1
}
fn active(gen: &Arc<AtomicUsize>, ticket: usize) -> bool {
    gen.load(Ordering::Relaxed) == ticket
}
fn join(parts: Vec<String>) -> String {
    parts
        .into_iter()
        .filter(|s| !s.trim().is_empty())
        .collect::<Vec<_>>()
        .join("  ·  ")
}
fn feature(d: &Value) -> Feature {
    let series = d["Type"] == "Series";
    let ep = d["Type"] == "Episode";
    let title = if ep {
        text(d, "SeriesName")
    } else {
        text(d, "Name")
    };
    let year = num(d, "ProductionYear");
    let minutes = num(d, "RunTimeTicks") / 600_000_000;
    let info = join(vec![
        if year > 0 {
            year.to_string()
        } else {
            String::new()
        },
        if ep {
            format!(
                "S{:02} E{:02}",
                num(d, "ParentIndexNumber"),
                num(d, "IndexNumber")
            )
        } else if series {
            "剧集".into()
        } else {
            "电影".into()
        },
        if minutes > 0 {
            format!("{minutes} 分钟")
        } else {
            String::new()
        },
    ]);
    Feature {
        key: text(d, "Id").into(),
        title: title.into(),
        info: info.into(),
        series,
        count: num(d, "SourceCount").max(1) as i32,
        ..Feature::default()
    }
}
fn tracked(d: &Value) -> Feature {
    let watched = num(d, "Watched");
    let total = num(d, "Total");
    let new = num(d, "New");
    let next = &d["Next"];
    let n = num(next, "IndexNumber");
    let caught = d["Caught"] == true;
    let ended = d["Ended"] == true;
    let action = if position(next) > 0 {
        "续播"
    } else {
        "下集"
    };
    let caption = if total == 0 {
        "暂无可播放剧集".into()
    } else if caught {
        format!("共 {total} 集  ·  全部看完")
    } else {
        format!("{action}  S{:02} E{n:02}", num(next, "ParentIndexNumber"))
    };
    let badge = if new > 0 {
        format!("新到 {new} 集")
    } else if ended {
        "✓ 已完结".into()
    } else if caught {
        "✓ 已追平".into()
    } else {
        String::new()
    };
    Feature {
        key: text(&d["Show"], "Id").into(),
        title: text(&d["Show"], "Name").into(),
        badge: badge.into(),
        info: format!("{watched} / {total}").into(),
        caption: caption.into(),
        progress: watched as f32 / total.max(1) as f32,
        finished: caught,
        count: new as i32,
        muted: d["Muted"] == true,
        pinned: d["Pinned"] == true,
        unread: d["Read"] != true,
        ..Feature::default()
    }
}
fn accepted(d: &Value, i: i32) -> bool {
    match i {
        1 => num(d, "New") > 0,
        2 => d["Caught"] != true && (num(d, "Watched") > 0 || position(&d["Next"]) > 0),
        3 => d["Caught"] == true && d["Ended"] != true,
        4 => d["Ended"] == true,
        _ => true,
    }
}
fn episode(ui: &WindowUI) -> Value {
    state(|s| {
        if ui.get_is_series() {
            s.episodes.source.clone()
        } else {
            s.detail.clone()
        }
    })
}
fn lookup(id: &str) -> Option<Value> {
    state(|s| {
        rows(&s.library.tracking, "Items")
            .iter()
            .find(|x| x["Show"]["Id"] == id)
            .cloned()
    })
}
pub(super) fn detail(ui: &WindowUI, d: &Value) {
    let lib = ui.global::<LibraryUI>();
    let key = if d["Type"] == "Series" {
        text(d, "Id")
    } else {
        text(d, "SeriesId")
    };
    lib.set_reveal(false);
    lib.set_trackable(!key.is_empty() && !key.starts_with("lp~"));
    state(|s| s.library.series = key);
    protection(ui, d);
}
fn protection(ui: &WindowUI, d: &Value) {
    let lib = ui.global::<LibraryUI>();
    let tracked = lookup(&state(|s| s.library.series.clone())).is_some();
    lib.set_following(tracked);
    lib.set_masked(
        tracked && lib.get_protected() && d["Type"] == "Episode" && d["UserData"]["Played"] != true,
    );
}
fn set_art(m: ModelRc<Feature>, key: &str, img: Image) {
    for n in 0..m.row_count() {
        if let Some(mut feat) = m.row_data(n).filter(|f| f.key == key) {
            feat.art = img;
            m.set_row_data(n, feat);
            return;
        }
    }
}
// Keep the filtered indices, not a second copy of the server's metadata.
// The model owns decoded art only around the viewport. A weak range also
// invalidates outstanding requests if a filter or the entire view changes.
#[derive(Default)]
struct Grid {
    indices: Vec<usize>,
    window: Rc<std::cell::Cell<(usize, usize)>>,
}
fn grid_art(
    ui: &WindowUI,
    following: bool,
    range: Option<(usize, usize)>,
    indices: Option<Vec<usize>>,
) {
    let lib = ui.global::<LibraryUI>();
    if lib.get_page() != if following { "following" } else { "search" } {
        return;
    }
    let list = if following {
        lib.get_shows()
    } else {
        lib.get_results()
    };
    let (old, visible, guard, jobs) = state(|s| {
        let lib = &mut s.library;
        let grid = &mut lib.grid;
        let mut old = grid.window.get();
        let (first, last) = range.unwrap_or_else(|| if old.1 == 0 { (0, 24) } else { old });
        if let Some(indices) = indices {
            grid.indices = indices;
            grid.window = Rc::default();
            old = (0, 0);
        }
        grid.window.set((first, last));
        let old = old.0..old.1.min(grid.indices.len());
        let visible = first..last.min(grid.indices.len());
        let data = rows(
            if following {
                &lib.tracking
            } else {
                &lib.results
            },
            "Items",
        );
        let jobs = visible
            .clone()
            .filter(|i| !old.contains(i))
            .filter_map(|i| {
                let it = data.get(grid.indices[i])?;
                Some((i, if following { &it["Show"] } else { it }.clone()))
            })
            .collect::<Vec<_>>();
        (old, visible, Rc::downgrade(&grid.window), jobs)
    });
    for i in old.filter(|i| !visible.contains(i)) {
        if let Some(mut f) = list.row_data(i).filter(|f| f.art.size().width > 0) {
            f.art = Image::default();
            list.set_row_data(i, f);
        }
    }
    for (i, it) in jobs {
        let id = text(&it, "Id");
        let window = guard.clone();
        art::request(
            ui,
            &it,
            i32::from(following),
            if i < visible.start + 12 { 1 } else { 2 },
            move || {
                window.upgrade().is_some_and(|w| {
                    let (first, last) = w.get();
                    (first..last).contains(&i)
                })
            },
            move |ui, img| {
                let Some(img) = img else { return };
                let lib = ui.global::<LibraryUI>();
                let list = if following {
                    lib.get_shows()
                } else {
                    lib.get_results()
                };
                if let Some(mut f) = list.row_data(i).filter(|f| f.key == id.as_str()) {
                    f.art = img;
                    list.set_row_data(i, f);
                }
            },
        );
    }
}
fn show_on_home(card: &Value, resume: &[(String, String)]) -> bool {
    let next = &card["Next"];
    let series = card["Show"]["Id"].as_str().unwrap_or_default();
    let episode = next["Id"].as_str().unwrap_or_default();
    card["Caught"] != true
        && num(card, "Total") > 0
        && !series.is_empty()
        && !episode.is_empty()
        && next["UserData"]["HideFromResume"] != true
        && !resume.iter().any(|(s, e)| s == series || e == episode)
}
fn render_tracking(ui: &WindowUI) {
    let lib = ui.global::<LibraryUI>();
    let filter = lib.get_filter();
    let no_resume = ui.get_no_resume();
    let (v, gen, posters, resume) = state(|s| {
        (
            s.library.tracking.clone(),
            s.library.track_art.clone(),
            s.library.posters.clone(),
            s.continuing
                .iter()
                .filter(|_| !no_resume)
                .map(|d| (text(d, "SeriesId"), text(d, "Id")))
                .collect::<Vec<_>>(),
        )
    });
    let ticket = bump(&gen);
    lib.set_protected(v["ShowSpoilers"] != true);
    lib.set_quiet(v["Quiet"] == true);
    lib.set_system_alerts(v["System"] == true);
    lib.set_sort(num(&v, "Sort") as i32);
    lib.set_unread(num(&v, "Unread") as i32);
    let all = rows(&v, "Items");
    lib.set_total(all.len() as i32);
    let hero = all
        .iter()
        .filter(|x| x["Caught"] != true && num(x, "Total") > 0)
        .max_by_key(|x| num(x, "LastWatch").max(num(x, "Added")));
    let mut inbox = Vec::new();
    let mut shows = Vec::new();
    let mut home = Vec::new();
    let mut images = Vec::new();
    let mut indices = Vec::new();
    let following = lib.get_page() == "following";
    for (index, d) in all.iter().enumerate() {
        let mut f = tracked(d);
        if f.count > 0 {
            let mut msg = f.clone();
            msg.caption = format!(
                "新到 {} 集    ·    S{:02} E{:02} 起",
                f.count,
                num(d, "FirstSeason"),
                num(d, "From")
            )
            .into();
            inbox.push(msg);
        }
        let show = accepted(d, filter);
        let continue_on_home = home.len() < 10 && show_on_home(d, &resume);
        if show && following {
            if d["Ended"] != true {
                set_broadcast(&mut f, &posters, false);
            }
            indices.push(index);
            shows.push(f.clone())
        }
        if continue_on_home {
            home.push(f);
            images.push(&d["Show"])
        }
    }
    lib.set_updates(inbox.len() as i32);
    lib.set_inbox(model(inbox));
    lib.set_shows(model(shows));
    lib.set_home(model(home));
    protection(ui, &episode(ui));
    if let Some(d) = hero {
        let mut h = tracked(d);
        if following && d["Ended"] != true {
            set_broadcast(&mut h, &posters, true);
        }
        let next = &d["Next"];
        let watched = num(d, "SeasonWatched");
        let season = num(d, "Season");
        let number = num(next, "IndexNumber");
        h.info = if watched > 0 {
            format!("接着看    |    本季已看完 {watched} 集")
        } else {
            "我的追剧   ·   开始观看".into()
        }
        .into();
        let len = num(next, "RunTimeTicks") / 600_000_000;
        h.caption = join(vec![
            format!("第 {season} 季 第 {number} 集"),
            if len > 0 {
                format!("{len} 分钟")
            } else {
                String::new()
            },
        ])
        .into();
        h.badge = format!(
            "{}第 {number} 集",
            if position(next) > 0 {
                "续播"
            } else {
                "播放"
            }
        )
        .into();
        lib.set_season(
            format!(
                "第 {season} 季    已看 {watched} / {} 集",
                num(d, "SeasonTotal")
            )
            .into(),
        );
        lib.set_steps(model(
            rows(d, "Strip")
                .iter()
                .map(|ep| Chapter {
                    number: num(ep, "Number").to_string().into(),
                    done: ep["Played"] == true,
                    active: ep["ID"] == next["Id"],
                })
                .collect(),
        ));
        if lib.get_hero().key == h.key {
            h.art = lib.get_hero().art
        } else {
            lib.set_logo(Image::default())
        }
        lib.set_hero(h);
        if lib.get_page() == "following" {
            for mode in [2, 5] {
                let tag = gen.clone();
                art::request(
                    ui,
                    &d["Show"],
                    mode,
                    0,
                    move || active(&tag, ticket),
                    move |ui, img| {
                        if let Some(img) = img {
                            let l = ui.global::<LibraryUI>();
                            if l.get_page() != "following" {
                                return;
                            }
                            if mode == 5 {
                                l.set_logo(img)
                            } else {
                                let mut h = l.get_hero();
                                h.art = img;
                                l.set_hero(h);
                            }
                        }
                    },
                );
            }
        }
    } else {
        lib.set_hero(Feature::default());
        lib.set_logo(Image::default());
    }
    for (i, item) in images.into_iter().enumerate() {
        let tag = gen.clone();
        let key = text(item, "Id");
        art::request(
            ui,
            item,
            1,
            if i < 8 { 1 } else { 2 },
            move || active(&tag, ticket),
            move |ui, img| {
                if let Some(img) = img {
                    let l = ui.global::<LibraryUI>();
                    set_art(l.get_home(), &key, img);
                }
            },
        );
    }
    grid_art(ui, true, None, Some(indices));
}
pub(super) fn sync(ui: &WindowUI, refresh: bool) {
    track(ui, if refresh { "auto" } else { "list" }, "", 0)
}

fn set_broadcast(f: &mut Feature, dates: &Value, expanded: bool) {
    let date = &dates[f.key.as_str()];
    let label = text(date, "Label");
    f.broadcast = if expanded && !label.is_empty() {
        join(vec![text(date, "Episode"), label]).into()
    } else {
        label.into()
    };
    f.air_today = date["Today"] == true;
}

// Update in place so a slow schedule response doesn't recreate the artwork
// model, move the scroll position or steal focus from a selected show.
fn apply_broadcasts(ui: &WindowUI, dates: Value) {
    let l = ui.global::<LibraryUI>();
    if l.get_page() != "following" {
        return;
    }
    let list = l.get_shows();
    for i in 0..list.row_count() {
        if let Some(mut row) = list.row_data(i) {
            set_broadcast(&mut row, &dates, false);
            list.set_row_data(i, row);
        }
    }
    let mut hero = l.get_hero();
    if !hero.key.is_empty() {
        set_broadcast(&mut hero, &dates, true);
        l.set_hero(hero);
    }
    state(|s| s.library.posters = dates);
}

fn load_broadcasts(ui: &WindowUI, refresh: bool) {
    let l = ui.global::<LibraryUI>();
    if l.get_page() != "following" || l.get_total() == 0 {
        return;
    }
    let (owner, revision) = state(|s| {
        s.library.poster_timer.stop();
        s.library.poster_req += 1;
        (s.login, s.library.poster_req)
    });
    let weak = ui.as_weak();
    thread::spawn(move || {
        for kind in ["cached", "auto"] {
            let Ok(result) = net::request(json!({
                "op":"air-posters","Text":"schedule","LoginID":owner,"Kind":kind,"Refresh":refresh
            })) else {
                continue;
            };
            let done = kind == "auto" || (!refresh && result["Complete"] == true);
            let _ = weak.upgrade_in_event_loop(move |ui| {
                if !state(|s| s.login == owner && s.library.poster_req == revision)
                    || ui.global::<LibraryUI>().get_page() != "following"
                {
                    return;
                }
                apply_broadcasts(&ui, result["Posters"].clone());
                let delay = result["CheckInMs"].as_u64().unwrap_or(0);
                if done && delay > 0 {
                    let weak = ui.as_weak();
                    state(|s| {
                        s.library.poster_timer.start(
                            slint::TimerMode::SingleShot,
                            std::time::Duration::from_millis(delay),
                            move || {
                                if let Some(ui) = weak.upgrade() {
                                    if state(|s| {
                                        s.login == owner && s.library.poster_req == revision
                                    }) {
                                        load_broadcasts(&ui, false);
                                    }
                                }
                            },
                        )
                    });
                }
            });
            if done {
                break;
            }
        }
    });
}
#[cfg(windows)]
pub(super) fn scheduled(ui: &WindowUI) {
    let l = ui.global::<LibraryUI>();
    if l.get_system_alerts() && !l.get_quiet() && l.get_total() > 0 && !ui.get_playing() {
        track(ui, "scheduled", "", 0);
    }
}

#[cfg(windows)]
fn notify(ui: &WindowUI, v: &Value, owner: i64) {
    let token = text(&v["Alert"], "Token");
    if token.is_empty() || state(|s| s.library.receipt == token) {
        return;
    }
    if crate::notifications::post(ui, &text(&v["Alert"], "Text")) {
        state(|s| s.library.receipt = token.clone());
        thread::spawn(move || {
            let _ = net::request(json!({"op":"follow","Kind":"ack","Text":token,"LoginID":owner}));
        });
    }
}

fn batch_watch(ui: &WindowUI, action: &str) {
    let l = ui.global::<LibraryUI>();
    let (owner, id, job) = state(|s| (s.login, s.library.series.clone(), s.library.batch_job));
    if owner == 0 || id.is_empty() || id.starts_with("lp~") || l.get_modal() != "batch" {
        return;
    }
    let phase = l.get_batch_stage();
    if matches!(action, "status" | "stop") {
        if phase != "save" {
            return;
        }
        // Reads only the in-memory progress counter in the native engine.
        if let Ok(v) = net::request(
            json!({"op":"watch-batch","LoginID":owner,"ID":id,"Kind":action,"Job":job}),
        ) {
            if num(&v, "Job") == job {
                l.set_batch_completed(num(&v, "Completed") as i32);
                l.set_batch_retry(num(&v, "RetryIn") as i32);
                if action == "stop" {
                    l.set_batch_stopping(true)
                }
            }
        }
        return;
    }
    if phase != "edit" && phase != "preview" {
        return;
    }
    let save = phase == "preview";
    let number = |v: SharedString| v.trim().parse::<u32>().unwrap_or(0);
    let q = json!({"op":"watch-batch","LoginID":owner,"ID":id,
        "Source":l.get_batch_through().as_str(),
        "Kind":if !l.get_batch_through().is_empty(){"through"}else if l.get_batch_whole(){"series"}else{"range"},
        "FromSeason":number(l.get_from_season()),"ToSeason":number(l.get_to_season()),
        "FromEpisode":number(l.get_from_episode()),"ToEpisode":number(l.get_to_episode()),
        "Save":save,"Job":job});
    l.set_batch_stage(if save { "save" } else { "loading" }.into());
    l.set_batch_stopping(false);
    l.set_batch_completed(0);
    l.set_batch_retry(0);
    l.set_batch_note("".into());
    let weak = ui.as_weak();
    thread::spawn(move || {
        let result = net::request(q);
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if !state(|s| s.login == owner && s.library.series == id) {
                return;
            }
            let l = ui.global::<LibraryUI>();
            if l.get_modal() != "batch" {
                return;
            }
            match result {
                Err(err) => {
                    l.set_batch_stage("edit".into());
                    l.set_batch_through("".into());
                    l.set_batch_note(err.into());
                }
                Ok(v) => {
                    state(|s| s.library.batch_job = num(&v, "Job"));
                    l.set_batch_note(text(&v, "Note").into());
                    l.set_batch_label(text(&v, "Label").into());
                    l.set_batch_pending(num(&v, "Pending") as i32);
                    l.set_batch_stage(
                        if num(&v, "Job") > 0 {
                            "preview"
                        } else {
                            "done"
                        }
                        .into(),
                    );
                    if save {
                        state(|s| s.recent_stop = None);
                        episodes::after_batch(&ui, &v);
                        load_continue(&ui);
                        sync(&ui, false);
                    }
                }
            }
        });
    });
}

fn track(ui: &WindowUI, op: &str, id: &str, offset: i32) {
    let l = ui.global::<LibraryUI>();
    if l.get_working() {
        return;
    }
    let owner = state(|s| s.login);
    if owner == 0 {
        return;
    }
    let auto = op == "auto";
    let edit = !matches!(op, "list" | "auto" | "scheduled");
    if edit {
        l.set_working(true)
    }
    let n = state(|s| {
        s.library.track_req += 1;
        s.library.track_req
    });
    let op = op.to_owned();
    let q = json!({"op":"follow","Kind":if auto{"refresh"}else{&op},"LoginID":owner,"ID":id,"Offset":offset,"Save":op=="system" && !l.get_system_alerts(),"Refresh":op=="refresh"});
    let weak = ui.as_weak();
    thread::spawn(move || {
        if auto {
            if let Ok(v) = net::request(json!({"op":"follow","Kind":"list","LoginID":owner})) {
                let _ = weak.upgrade_in_event_loop(move |ui| {
                    if state(|s| s.login == owner && s.library.track_req == n) {
                        state(|s| s.library.tracking = v);
                        render_tracking(&ui);
                    }
                });
            }
        }
        let res = net::request(q.clone());
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if !state(|s| s.login == owner && s.library.track_req == n) {
                return;
            }
            let l = ui.global::<LibraryUI>();
            l.set_working(false);
            match res {
                Ok(v) => {
                    #[cfg(windows)]
                    notify(&ui, &v, owner);
                    if l.get_page() != "search" {
                        l.set_note(text(&v, "Warning").into());
                    }
                    let changed = state(|s| s.library.tracking != v);
                    if changed {
                        state(|s| s.library.tracking = v);
                        render_tracking(&ui);
                    }
                    if auto
                        || op == "refresh"
                        || (changed
                            && matches!(op.as_str(), "list" | "scheduled" | "add" | "remove"))
                    {
                        load_broadcasts(&ui, op == "refresh");
                    }
                    if edit && ui.get_drawer() {
                        ui.set_status(
                            match op.as_str() {
                                "add" => "已加入我的追剧",
                                "remove" => "已取消追剧，保留观看进度和收藏",
                                _ => "",
                            }
                            .into(),
                        );
                    }
                }
                Err(e) => {
                    l.set_note(e.clone().into());
                    ui.set_status(e.into());
                    if edit {
                        l.set_modal("".into());
                    }
                }
            }
        });
    });
}
fn calendar_rows(ui: &WindowUI, v: &Value) {
    let l = ui.global::<LibraryUI>();
    let all = rows(v, "Items");
    let week = rows(v, "Week");
    let today = week.first().map(|d| text(d, "Date")).unwrap_or_default();
    let mut days = vec![crate::AirDay {
        label: "全部".into(),
        number: all.len().to_string().into(),
        count: all.len() as i32,
    }];
    days.extend(week.iter().map(|d| crate::AirDay {
        label: text(d, "Label").into(),
        number: text(d, "Number").into(),
        count: num(d, "Count") as i32,
    }));
    l.set_calendar_days(model(days));
    let filter = l.get_calendar_filter();
    let selected = week
        .get((filter - 1) as usize)
        .map(|d| text(d, "Date"))
        .unwrap_or_default();
    let mut pending = 0;
    let mut items = Vec::new();
    for d in all {
        let date = text(d, "Date");
        let upcoming =
            !date.is_empty() && date >= today && d["Available"] != true && d["Status"] != "待入库";
        if upcoming {
            pending += 1
        }
        if !selected.is_empty() && selected != date {
            continue;
        }
        let next = upcoming && pending == 1;
        let time = text(d, "Time");
        items.push(crate::AirRow {
            key: text(d, "ShowID").into(),
            name: text(d, "Title").into(),
            day: text(d, "Day").into(),
            time: if next && time.is_empty() {
                "下一集".into()
            } else {
                time.into()
            },
            episode: join(vec![text(d, "Episode"), text(d, "Provider")]).into(),
            status: text(d, "Status").into(),
            next,
            ready: d["Available"] == true,
        });
    }
    l.set_calendar_summary(format!("{}  ·  {} 集待播", today, pending).into());
    l.set_calendar(model(items));
}
fn calendar(ui: &WindowUI, refresh: bool) {
    let l = ui.global::<LibraryUI>();
    if l.get_calendar_busy() {
        return;
    }
    let show = l.get_calendar_show().to_string();
    l.set_calendar_busy(true);
    l.set_calendar_notice("正在同步公开排期，已有记录可正常查看".into());
    let owner = state(|s| s.login);
    let weak = ui.as_weak();
    thread::spawn(move || {
        for kind in ["cached", "auto"] {
            if kind == "cached" && refresh {
                continue;
            }
            let result = net::request(
                json!({"op":"calendar","LoginID":owner,"ID":show,"Kind":kind,"Refresh":refresh}),
            );
            let done = kind == "auto" || result.as_ref().is_ok_and(|v| v["Complete"] == true);
            let all_shows = show.is_empty();
            let _ = weak.upgrade_in_event_loop(move |ui| {
                if state(|s| s.login != owner) {
                    return;
                }
                let lib = ui.global::<LibraryUI>();
                lib.set_calendar_busy(!done);
                match result {
                    Ok(v) => {
                        calendar_rows(&ui, &v);
                        if done {
                            lib.set_calendar_notice(text(&v, "Notice").into());
                            if all_shows {
                                apply_broadcasts(&ui, v["Posters"].clone());
                            }
                        }
                        state(|s| s.library.air = v);
                    }
                    Err(e) => lib.set_calendar_notice(e.into()),
                }
            });
            if done {
                break;
            }
        }
    });
}
fn from_feature(l: &LibraryUI, op: &str, i: usize) -> Feature {
    if op.starts_with("hero") || op == "step" {
        return l.get_hero();
    }
    if op.starts_with("home") {
        l.get_home()
    } else if op.starts_with("inbox") {
        l.get_inbox()
    } else {
        l.get_shows()
    }
    .row_data(i)
    .unwrap_or_default()
}
fn open_show(ui: &WindowUI, op: &str, i: usize) {
    let l = ui.global::<LibraryUI>();
    let feat = from_feature(&l, op, i);
    let Some(d) = lookup(&feat.key) else { return };
    if op.ends_with("manage") {
        l.set_managed(feat);
        l.set_modal("manage".into());
        return;
    }
    if op == "inbox-read" {
        track(ui, "read", &feat.key, 0);
        return;
    }
    if op == "inbox-detail" {
        l.set_modal("".into());
        track(ui, "read", &feat.key, 0)
    }
    if ui.get_playing() {
        return;
    }
    let mut ep = d["Next"].clone();
    if op == "step" {
        let Some(step) = rows(&d, "Strip").get(i) else {
            return;
        };
        ep["Id"] = step["ID"].clone();
        ep["IndexNumber"] = step["Number"].clone();
        ep["Name"] = json!(format!("第 {} 集", num(step, "Number")));
        ep["UserData"] = json!({"Played":step["Played"],"PlaybackPositionTicks":step["Position"]});
    }
    if text(&ep, "Id").is_empty() {
        ep = d["Show"].clone()
    }
    open_detail(ui, ep, Page::default(), op.ends_with("play"));
}

fn result_page(ui: &WindowUI) {
    let l = ui.global::<LibraryUI>();
    let (v, term) = state(|s| (s.library.results.clone(), s.library.term.clone()));
    let category = l.get_category();
    let items = rows(&v, "Items");
    let indices: Vec<_> = (0..items.len())
        .filter(|&i| match category {
            1 => items[i]["Type"] == "Movie",
            2 => items[i]["Type"] == "Series",
            _ => true,
        })
        .collect();
    l.set_note(format!("搜索「{term}」   {}", indices.len()).into());
    l.set_results(model(indices.iter().map(|&i| feature(&items[i])).collect()));
    l.set_more(v["More"] == true && num(&v, "Pending") == 0);
    let groups = rows(&v, "Groups");
    let failed = groups.iter().filter(|g| g["Failed"] == true).count();
    let pending = num(&v, "Pending");
    l.set_retry(failed > 0 && pending == 0);
    l.set_issue(
        join(vec![
            format!("{} 个来源", groups.len()),
            if pending > 0 {
                format!("等待 {pending} 个来源")
            } else {
                "搜索完成".into()
            },
            if failed > 0 {
                format!("{failed} 个失败")
            } else {
                "".into()
            },
        ])
        .into(),
    );
    grid_art(ui, false, None, Some(indices));
}
fn rate(v: &Value) -> String {
    let r = num(v, "Rate");
    if r <= 0 {
        "未提供".into()
    } else {
        format!("{:.1}", r as f64 / 1e6)
    }
}
fn filtered(v: &Value, filter: i32, order: i32, expanded: bool) -> (Vec<Value>, usize) {
    let mut rated = Vec::new();
    let mut unknown = Vec::new();
    for item in rows(v, "Variants") {
        let r = num(item, "Rate");
        if !match filter {
            1 => item["Quality"] == "4K" || item["Quality"] == "8K",
            2 => item["Mandarin"] == true,
            3 => item["Chinese"] == true,
            4 => r > 0 && r <= 20_000_000,
            _ => true,
        } {
            continue;
        }
        if r > 0 {
            rated.push(item.clone())
        } else if filter == 0 {
            unknown.push(item.clone())
        }
    }
    if order > 0 {
        rated.sort_by_key(|i| {
            if order == 1 {
                -num(i, "Rate")
            } else {
                num(i, "Rate")
            }
        })
    }
    let count = unknown.len();
    if expanded {
        rated.extend(unknown)
    }
    (rated, count)
}
fn identity(v: &Value) -> (String, String) {
    (text(v, "ID"), text(v, "Source"))
}
fn detail_choice(item: &Value, index: i32) -> Option<(String, String)> {
    let source = rows(item, "MediaSources").get(usize::try_from(index).ok()?)?;
    let id = text(source, "Id");
    (!id.is_empty()).then(|| (text(item, "Id"), id))
}
fn version_index(items: &[Value], chosen: Option<&(String, String)>) -> Option<usize> {
    chosen
        .and_then(|key| items.iter().position(|i| &identity(i) == key))
        .or_else(|| items.iter().position(|i| num(i, "Rate") > 0))
}
fn version_page(ui: &WindowUI) {
    let l = ui.global::<LibraryUI>();
    let (v, chosen) = state(|s| (s.library.options.clone(), s.library.chosen.clone()));
    let manual = num(&v, "Pending") == 0
        && !rows(&v, "Variants").is_empty()
        && rows(&v, "Variants").iter().all(|it| num(it, "Rate") <= 0);
    if manual {
        l.set_expanded(true);
    }
    let (items, unknown) = filtered(&v, l.get_quality(), l.get_order(), l.get_expanded());
    let idx = version_index(&items, chosen.as_ref());
    let selected = idx.map(|n| &items[n]);
    let groups = rows(&v, "Groups");
    let all = rows(&v, "Variants");
    let total = all.len();
    let count = all.iter().filter(|i| num(i, "Rate") > 0).count();
    let pending = num(&v, "Pending");
    l.set_failed(pending == 0 && groups.iter().any(|g| g["Failed"] == true));
    let info = if pending > 0 {
        format!("  ·  等待 {pending} 服")
    } else if manual {
        "  ·  请手动选择".into()
    } else if let Some(group) = groups.iter().find(|g| !text(g, "Notice").is_empty()) {
        format!("  ·  {}", text(group, "Notice"))
    } else {
        String::new()
    };
    l.set_version_note(
        format!(
            "{} 服  ·  {total} 个版本  ·  {count} 个可比{info}",
            groups.len()
        )
        .into(),
    );
    l.set_unrated(if manual { 0 } else { unknown as i32 });
    if selected.map(identity) != chosen {
        l.set_sync(false)
    }
    let it = selected.unwrap_or(&Value::Null);
    l.set_can_sync(!text(it, "MirrorID").is_empty());
    if !l.get_can_sync() {
        l.set_sync(false)
    }
    l.set_selected(join(vec![text(it, "Name"), text(it, "Quality")]).into());
    l.set_format(
        join(vec![
            if num(it, "Rate") > 0 {
                format!("{} Mbps", rate(it))
            } else {
                String::new()
            },
            text(it, "Range"),
            text(it, "Codec"),
        ])
        .into(),
    );
    l.set_video(join(vec![text(it, "Resolution"), text(it, "Range")]).into());
    l.set_audio(text(it, "Audio").into());
    l.set_caption(text(it, "Sub").into());
    l.set_file(join(vec![text(it, "Container"), text(it, "Label")]).into());
    let pos = num(it, "Position");
    l.set_position(
        if pos > 0 {
            time(pos as f64 / 1e7)
        } else {
            String::new()
        }
        .into(),
    );
    l.set_variants(model(
        items
            .iter()
            .enumerate()
            .map(|(i, d)| {
                let bytes = num(d, "Size");
                Variant {
                    server: text(d, "Name").into(),
                    source: if d["Current"] == true {
                        "当前服".into()
                    } else {
                        text(d, "Label")
                    }
                    .into(),
                    quality: format!("{} {}", text(d, "Quality"), text(d, "Range")).into(),
                    codec: text(d, "Codec").into(),
                    rate: rate(d).into(),
                    sound: text(d, "Audio").into(),
                    subs: text(d, "Sub").into(),
                    size: if bytes > 0 {
                        format!("{:.1}", bytes as f64 / 1073741824.)
                    } else {
                        "—".into()
                    }
                    .into(),
                    selected: Some(i) == idx,
                    unknown: num(d, "Rate") <= 0,
                    current: d["Current"] == true,
                }
            })
            .collect(),
    ));
    let key = selected.map(identity);
    state(|s| {
        // The empty loading view must not erase the detail selection.
        if !v.is_null() {
            s.library.chosen = key;
        }
        s.library.shown = items;
    });
}
fn cancel(login: i64, job: i64) {
    if job != 0 {
        let _ = net::request(json!({"op":"explore","Kind":"cancel","Job":job,"LoginID":login}));
    }
}
fn end(ui: &WindowUI, idx: usize) {
    let (login, job) = state(|s| {
        bump(&s.library.generation[idx]);
        (s.login, std::mem::take(&mut s.library.jobs[idx]))
    });
    if job != 0 {
        thread::spawn(move || cancel(login, job));
    }
    if idx == 1 {
        state(|s| {
            bump(&s.library.picker_art);
            s.library.picker_item = Value::Null;
        });
        ui.global::<LibraryUI>().set_modal("".into());
        ui.global::<LibraryUI>().set_movie(Feature::default());
    }
}
fn query(ui: &WindowUI, idx: usize, kind: &str, id: String) {
    let new = kind == "versions" || kind == "search";
    if new {
        end(ui, idx);
    }
    let (gen, login, job) = state(|s| {
        (
            s.library.generation[idx].clone(),
            s.login,
            s.library.jobs[idx],
        )
    });
    let ticket = bump(&gen);
    let mut q = json!({"op":"explore","Kind":kind,"LoginID":login,"Job":job,"ID":id,"Text":ui.get_query().trim()});
    let weak = ui.as_weak();
    thread::spawn(move || loop {
        let v = match net::request(q) {
            Ok(v) => v,
            Err(e) => {
                let _ = weak.upgrade_in_event_loop(move |ui| {
                    if active(&gen, ticket) {
                        let l = ui.global::<LibraryUI>();
                        if idx == 1 {
                            l.set_version_note(e.into())
                        } else {
                            l.set_issue(e.into())
                        }
                    }
                });
                return;
            }
        };
        let job = num(&v, "Job");
        if !active(&gen, ticket) {
            cancel(login, job);
            return;
        }
        let next = num(&v, "Pending") > 0;
        let guard = gen.clone();
        if weak
            .upgrade_in_event_loop(move |ui| {
                if !active(&guard, ticket) {
                    thread::spawn(move || cancel(login, job));
                    return;
                }
                state(|s| {
                    s.library.jobs[idx] = job;
                    if idx == 1 {
                        s.library.options = v
                    } else {
                        s.library.results = v
                    }
                });
                if idx == 1 {
                    version_page(&ui)
                } else {
                    result_page(&ui)
                }
            })
            .is_err()
        {
            cancel(login, job);
            return;
        }
        if !next {
            break;
        }
        q = json!({"op":"explore","Kind":"next","Job":job,"LoginID":login});
    });
}
pub(super) fn search(ui: &WindowUI) {
    let term = ui.get_query().trim().to_string();
    if term.is_empty() {
        ui.set_status("请先输入片名".into());
        return;
    }
    let l = ui.global::<LibraryUI>();
    leave(ui);
    l.set_across(true);
    ui.set_dialog("".into());
    ui.set_drawer(false);
    l.set_search_scroll(0.);
    l.set_page("search".into());
    l.set_category(0);
    l.set_results(ModelRc::default());
    l.set_note(format!("搜索「{term}」").into());
    l.set_issue("正在搜索全部来源…".into());
    l.set_retry(false);
    l.set_more(false);
    let owner = state(|s| {
        s.library.results = Value::Null;
        s.library.term = term.clone();
        s.login
    });
    thread::spawn(move || {
        let _ = net::request(json!({"op":"display","kind":"remember","text":term,"LoginID":owner}));
    });
    query(ui, 0, "search", String::new());
}
fn versions(ui: &WindowUI, d: &Value, index: Option<i32>) {
    let id = text(d, "Id");
    if id.is_empty() || ui.get_playing() {
        return;
    }
    let l = ui.global::<LibraryUI>();
    l.set_quality(0);
    l.set_order(0);
    l.set_expanded(false);
    l.set_sync(false);
    let gen = state(|s| {
        s.library.options = Value::Null;
        s.library.chosen = index.and_then(|i| detail_choice(d, i));
        s.library.picker_item = d.clone();
        s.library.picker_art.clone()
    });
    version_page(ui);
    l.set_movie(feature(d));
    l.set_version_note("正在汇总各服版本…".into());
    query(ui, 1, "versions", id);
    l.set_modal("versions".into());
    picker_image(ui, d, gen);
}

fn picker_image(ui: &WindowUI, d: &Value, gen: Arc<AtomicUsize>) {
    let ticket = bump(&gen);
    art::request(
        ui,
        d,
        9,
        0,
        move || active(&gen, ticket),
        move |ui, img| {
            if let Some(img) = img {
                let l = ui.global::<LibraryUI>();
                let mut feat = l.get_movie();
                feat.art = img;
                l.set_movie(feat);
            }
        },
    );
}
fn play_choice(ui: &WindowUI, resume: bool) {
    if ui.get_playing() || ui.get_busy() {
        return;
    }
    let l = ui.global::<LibraryUI>();
    let Some(chosen) = state(|s| {
        s.library
            .shown
            .iter()
            .find(|i| Some(identity(i)) == s.library.chosen)
            .cloned()
    }) else {
        return;
    };
    let (id, source) = identity(&chosen);
    let mirror = if l.get_sync() {
        text(&chosen, "MirrorID")
    } else {
        String::new()
    };
    end(ui, 1);
    dispatch(ui, json!({"op":"detail","id":id}), move |ui, mut d| {
        if d["Id"] != id || !rows(&d, "MediaSources").iter().any(|s| s["Id"] == source) {
            ui.set_status("所选版本已变更，请重新选择".into());
            return;
        }
        d["PreferredSourceId"] = json!(source);
        d["MirrorID"] = json!(mirror);
        ui.set_queued_play(false);
        render_detail(ui, d, Value::Null, DetailMode::Open);
        launch(ui, resume);
    });
}
pub(super) fn leave(ui: &WindowUI) {
    let l = ui.global::<LibraryUI>();
    if l.get_page() == "search" {
        end(ui, 0);
        state(|s| {
            s.library.results = Value::Null;
        });
        l.set_results(ModelRc::default());
    }
    if l.get_page() == "following" {
        l.set_shows(ModelRc::default());
        l.set_logo(Image::default());
        l.set_hero(Feature::default());
    }
    state(|s| s.library.grid = Grid::default());
    l.set_page("".into());
}
pub(super) fn clear(ui: &WindowUI) {
    leave(ui);
    end(ui, 1);
    state(|s| {
        bump(&s.library.track_art);
        s.library = Library::default();
    });
    let l = ui.global::<LibraryUI>();
    l.set_across(false);
    l.set_working(false);
    l.set_unread(0);
    l.set_note("".into());
    l.set_filter(0);
    l.set_series_scroll(0.);
    l.set_hero(Feature::default());
    l.set_logo(Image::default());
    l.set_home(ModelRc::default());
    l.set_shows(ModelRc::default());
    l.set_inbox(ModelRc::default());
    l.set_calendar(ModelRc::default());
    l.set_calendar_days(ModelRc::default());
    l.set_calendar_filter(0);
    l.set_calendar_summary("".into());
    l.set_calendar_show("".into());
    l.set_calendar_busy(false);
    l.set_calendar_notice("".into());
}
pub(super) fn dedup(ui: &WindowUI) {
    if state(|s| !rows(&s.library.tracking, "Items").is_empty()) {
        render_tracking(ui)
    }
}
#[cfg(windows)]
pub(super) fn restore_images(ui: &WindowUI) {
    let lib = ui.global::<LibraryUI>();
    dedup(ui);
    if lib.get_page() == "search" {
        result_page(ui);
    }
    if lib.get_modal() == "versions" {
        let (it, tag) = state(|s| (s.library.picker_item.clone(), s.library.picker_art.clone()));
        picker_image(ui, &it, tag);
    }
}

pub(super) fn init(ui: &WindowUI) {
    let weak = ui.as_weak();
    ui.global::<LibraryUI>()
        .on_visible_art(move |following, first, last| {
            if let Some(ui) = weak.upgrade().filter(|_| last > first && first >= 0) {
                grid_art(&ui, following, Some((first as usize, last as usize)), None);
            }
        });
    let weak = ui.as_weak();
    ui.global::<LibraryUI>().on_act(move |op, i| {
        let ui = weak.unwrap();
        let l = ui.global::<LibraryUI>();
        let ix = i.max(0) as usize;
        match op.as_str() {
            "scope" => {
                l.set_across(!l.get_across());
                if ui.get_dialog().is_empty() && !ui.get_query().trim().is_empty() {
                    navigate(&ui, "search")
                }
            }
            "leave" => leave(&ui),
            "close" => {
                if l.get_modal() == "batch"
                    && matches!(l.get_batch_stage().as_str(), "loading" | "save")
                {
                    return;
                }
                if l.get_modal() == "sync" {
                    ui.global::<crate::ShareUI>()
                        .invoke_action("close".into(), "".into());
                } else if l.get_modal() == "versions" {
                    end(&ui, 1)
                } else {
                    l.set_modal("".into())
                }
            }
            "following" => {
                if ui.get_playing() {
                    ui.set_status("请先结束当前播放".into());
                    return;
                }
                if ui.get_drawer() {
                    ui.invoke_close_detail();
                    ui.set_drawer(false);
                }
                leave(&ui);
                l.set_page("following".into());
                l.set_note("".into());
                render_tracking(&ui);
                sync(&ui, true)
            }
            "track" => {
                let id = state(|s| s.library.series.clone());
                if let Some(d) = lookup(&id) {
                    l.set_managed(tracked(&d));
                    l.set_modal("manage".into())
                } else if l.get_trackable() {
                    track(&ui, "add", &id, 0)
                }
            }
            "filter" => {
                l.set_series_scroll(0.);
                l.set_filter(i);
                render_tracking(&ui)
            }
            "system" | "shield" | "quiet" | "read-all" | "sort" | "refresh" => {
                track(&ui, &op, "", i)
            }
            "pin" | "mute" | "read" => {
                track(&ui, &op, &l.get_managed().key, 0);
                l.set_modal("".into());
            }
            "confirm-remove" => {
                l.set_confirm("保留观看进度和收藏，停止接收这部剧的更新。".into());
                l.set_modal("remove".into())
            }
            "inbox" => l.set_modal("inbox".into()),
            "open-calendar" => {
                let show = if i == 1 {
                    l.get_managed().key
                } else {
                    SharedString::default()
                };
                if l.get_calendar_busy() && l.get_calendar_show() != show {
                    ui.set_status("正在查询排期，请稍后再试".into());
                    return;
                }
                if l.get_calendar_show() != show {
                    l.set_calendar(ModelRc::default());
                    l.set_calendar_days(ModelRc::default());
                    l.set_calendar_show(show);
                }
                l.set_calendar_filter(0);
                l.set_modal("calendar".into());
                calendar(&ui, false);
            }
            "calendar-day" => {
                l.set_calendar_filter(if i == l.get_calendar_filter() { 0 } else { i });
                state(|s| calendar_rows(&ui, &s.library.air));
            }
            "calendar" => calendar(&ui, i == 1),
            "calendar-detail" => {
                if let Some(d) = l.get_calendar().row_data(ix).and_then(|r| lookup(&r.key)) {
                    l.set_modal("".into());
                    open_item(&ui, d["Show"].clone(), Page::default());
                }
            }
            "batch" | "through" => {
                let d = episode(&ui);
                let through = op == "through";
                if through
                    && (num(&d, "IndexNumber") <= 0
                        || num(&d, "ParentIndexNumber") <= 0
                        || text(&d, "Id").is_empty())
                {
                    ui.set_status("请选择正片集数".into());
                    return;
                }
                l.set_batch_through(if through {
                    text(&d, "Id").into()
                } else {
                    SharedString::default()
                });
                let season = num(&d, "ParentIndexNumber").max(1).to_string();
                let number = num(&d, "IndexNumber").max(1).to_string();
                l.set_from_season(season.clone().into());
                l.set_to_season(season.into());
                l.set_from_episode("1".into());
                l.set_to_episode(number.into());
                l.set_batch_whole(false);
                l.set_batch_stage("edit".into());
                l.set_batch_note("".into());
                l.set_modal("batch".into());
                if through {
                    batch_watch(&ui, "run");
                }
            }
            "batch-run" => batch_watch(&ui, "run"),
            "batch-status" => batch_watch(&ui, "status"),
            "batch-stop" => batch_watch(&ui, "stop"),
            "confirm" => {
                if l.get_modal() == "remove" {
                    track(&ui, "remove", &l.get_managed().key, 0);
                    l.set_modal("".into());
                }
            }
            "unwatch" => {
                let item = episode(&ui);
                dispatch(
                    &ui,
                    json!({"op":"mark-unplayed","id":item["Id"]}),
                    move |ui, _| {
                        state(|s| s.recent_stop = None);
                        sync(ui, false);
                        load_continue(ui);
                        open_item(ui, item, Page::default());
                    },
                );
            }
            "category" => {
                l.set_search_scroll(0.);
                l.set_category(i);
                result_page(&ui)
            }
            "retry" | "more" => query(&ui, 0, &op, String::new()),
            "retry-v" => query(&ui, 1, "retry", String::new()),
            "result" | "pick" => {
                if let Some(f) = l.get_results().row_data(ix) {
                    let row = state(|s| {
                        rows(&s.library.results, "Items")
                            .iter()
                            .find(|it| it["Id"] == f.key.as_str())
                            .cloned()
                    });
                    if let Some(d) = row {
                        if op == "pick" && !f.series {
                            versions(&ui, &d, None)
                        } else {
                            open_item(&ui, d, Page::default())
                        }
                    }
                }
            }
            "versions" => versions(&ui, &episode(&ui), Some(ui.get_version_idx())),
            "select" | "quality" | "order" | "expand" => {
                match op.as_str() {
                    "select" => {
                        state(|s| s.library.chosen = s.library.shown.get(ix).map(identity));
                        l.set_sync(false);
                    }
                    "quality" => l.set_quality(i),
                    "order" => l.set_order(i),
                    _ => l.set_expanded(!l.get_expanded()),
                }
                version_page(&ui)
            }
            "launch" => play_choice(&ui, i == 1),
            _ => open_show(&ui, &op, ix),
        }
    });
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn detail_version_survives_reordered_and_cross_server_results() {
        let detail = json!({"Id":"a","MediaSources":[{"Id":"hd"},{"Id":"4k"}]});
        let mut items = vec![
            json!({"ID":"a","Source":"hd","Rate":8_000_000}),
            json!({"ID":"a","Source":"4k","Rate":29_000_000}),
        ];
        let selected = detail_choice(&detail, 1);
        assert_eq!(version_index(&items, selected.as_ref()), Some(1));
        items.insert(0, json!({"ID":"lp~b~a","Source":"4k","Rate":30_000_000}));
        assert_eq!(version_index(&items, selected.as_ref()), Some(2));
        assert_eq!(version_index(&items[1..2], selected.as_ref()), Some(0));
        assert!(detail_choice(&detail, -1).is_none());
        assert!(detail_choice(&detail, 2).is_none());
    }
    #[test]
    fn home_tracking_only_skips_visible_or_hidden_episodes() {
        let mut show = json!({"Show":{"Id":"show"},"Total":4,
            "Next":{"Id":"ep","UserData":{"PlaybackPositionTicks":120_000_000}}});
        let mut resume = vec![("other".to_string(), "other-ep".to_string()); 8];
        assert!(show_on_home(&show, &resume));
        resume[7] = ("show".into(), "another".into());
        assert!(!show_on_home(&show, &resume));
        resume[7] = ("".into(), "ep".into());
        assert!(!show_on_home(&show, &resume));
        show["Next"]["UserData"]["HideFromResume"] = json!(true);
        assert!(!show_on_home(&show, &[]));
        show["Next"]["UserData"]["HideFromResume"] = json!(false);
        show["Caught"] = json!(true);
        assert!(!show_on_home(&show, &[]));
    }
    #[test]
    fn bitrate_order_is_stable_and_never_includes_missing_rates() {
        let data = json!({"Variants":[{"Rate":0},{"Rate":25_000_000},{"Rate":9_000_000},{"Rate":20_000_000}]});
        let (v, n) = filtered(&data, 0, 1, false);
        assert_eq!(n, 1);
        assert_eq!(num(&v[0], "Rate"), 25_000_000);
        assert_eq!(filtered(&data, 4, 1, true).0.len(), 2);
        let (v, _) = filtered(&data, 0, 2, true);
        assert_eq!(num(&v[0], "Rate"), 9_000_000);
        assert_eq!(num(v.last().unwrap(), "Rate"), 0);
    }
}
