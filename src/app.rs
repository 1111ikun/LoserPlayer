use crate::{
    mpv, net,
    play::{self, Control, Sample},
    Card, WindowUI,
};
use serde_json::{json, Value};
use slint::{ComponentHandle, Image, Model, ModelRc, SharedString, VecModel};
use std::{
    cell::RefCell,
    rc::Rc,
    sync::{
        atomic::{AtomicUsize, Ordering},
        mpsc, Arc,
    },
    thread,
};

fn text(v: &Value, k: &str) -> String {
    v[k].as_str().unwrap_or_default().to_string()
}
// Transfer the decoded page directly to the UI model. Cloning it also
// copies every overview, image tag and nested UserData object.
fn take_items(page: &mut Value) -> Vec<Value> {
    match page.get_mut("Items").map(Value::take) {
        Some(Value::Array(items)) => items,
        _ => Vec::new(),
    }
}
fn num(v: &Value, k: &str) -> i64 {
    v[k].as_i64().unwrap_or_default()
}
fn strings(list: Vec<String>) -> ModelRc<SharedString> {
    Rc::new(VecModel::from(
        list.into_iter().map(SharedString::from).collect::<Vec<_>>(),
    ))
    .into()
}
fn size(n: i64) -> String {
    if n >= 1 << 30 {
        format!("{:.2} GiB", n as f64 / 1073741824.)
    } else if n >= 1 << 20 {
        format!("{:.2} MiB", n as f64 / 1048576.)
    } else if n >= 1 << 10 {
        format!("{:.1} KiB", n as f64 / 1024.)
    } else {
        format!("{n} B")
    }
}
fn time(seconds: f64) -> String {
    let s = seconds as u64;
    format!("{:02}:{:02}:{:02}", s / 3600, s / 60 % 60, s % 60)
}
fn preferred_source(item: &Value) -> Option<usize> {
    let id = item["PreferredSourceId"]
        .as_str()
        .filter(|s| !s.is_empty())?;
    item["MediaSources"]
        .as_array()?
        .iter()
        .position(|v| v["Id"] == id)
}

fn position(item: &Value) -> i64 {
    let data = &item["UserData"];
    let length = num(item, "RunTimeTicks");
    let ticks = num(data, "PlaybackPositionTicks").max(0);
    if data["HideFromResume"] == true || data["Played"] == true || (length > 0 && ticks >= length) {
        0
    } else {
        ticks
    }
}

fn local_position(item: &Value) -> i64 {
    if item["UserData"]["HideFromResume"] == true {
        return 0;
    }
    num(item, "LocalPositionTicks")
}

fn remove_resume(row: &mut Value, id: &str, played: bool) {
    if row["Id"] != id {
        return;
    }
    row["LocalPositionTicks"] = json!(0);
    if played {
        row["UserData"]["PlaybackPositionTicks"] = json!(0);
        row["UserData"]["Played"] = json!(true);
    } else {
        row["UserData"]["HideFromResume"] = json!(true);
    }
}

// Preserve loaded artwork, banner hearts and quality flags when only
// the playhead changes. Updating the source row alone leaves a stale CTA.
fn refresh_cards(ui: &WindowUI, id: &str) {
    let cards = ui.get_cards();
    for i in 0..cards.row_count() {
        if let Some(mut old) = cards.row_data(i).filter(|c| c.item_id == id) {
            if let Some(c) = state(|s| s.rows.get(i).filter(|r| r["Id"] == id).map(card)) {
                old.fraction = c.fraction;
                old.elapsed = c.elapsed;
                old.remaining = c.remaining;
                cards.set_row_data(i, old);
            }
        }
    }
}

#[derive(Clone, Default)]
struct Page {
    kind: String,
    title: String,
    id: String,
    series: String,
    search: String,
    offset: i32,
    person_tag: String,
}
#[derive(Clone)]
struct DetailPoint {
    item: Value,
    scroll: f32,
}
#[derive(Clone)]
struct ReturnPage {
    grid: Page,
    scroll: f32,
    parents: Vec<DetailPoint>,
}
// Stopped is reported in the background. Keep the last settled playhead for
// a short time so reopening detail cannot replace it with the pre-play snapshot.
// App is recreated on account changes.
struct RecentStop {
    item: String,
    ticks: i64,
    duration: i64,
    completed: bool,
    when: std::time::Instant,
}

impl RecentStop {
    fn new(detail: &Value, sample: &Sample) -> Option<Self> {
        let item = text(detail, "Id");
        if item.is_empty() || sample.ready_ms.is_none() || !sample.pos.is_finite() {
            return None;
        }
        let duration = if sample.duration.is_finite() && sample.duration > 0. {
            (sample.duration * 1e7).round() as i64
        } else {
            num(detail, "RunTimeTicks")
        };
        let ticks = (sample.pos * 1e7).round() as i64;
        let completed = sample.completed || duration > 0 && ticks >= duration;
        if ticks <= 0 && !completed {
            return None;
        }
        Some(Self {
            item,
            ticks: if completed { 0 } else { ticks },
            duration,
            completed,
            when: std::time::Instant::now(),
        })
    }
    fn apply(&self, row: &mut Value) {
        if row["Id"] != self.item || self.when.elapsed() >= std::time::Duration::from_secs(30) {
            return;
        }
        if self.duration > 0 {
            row["RunTimeTicks"] = json!(self.duration);
        }
        row["UserData"]["PlaybackPositionTicks"] = json!(self.ticks);
        row["UserData"]["Played"] = json!(self.completed);
        row["UserData"]["HideFromResume"] = json!(false);
        row["LocalPositionTicks"] = json!(0);
    }
}
fn apply_recent_progress(rows: &mut [Value]) {
    state(|s| {
        if let Some(stop) = &s.recent_stop {
            for row in rows {
                stop.apply(row);
            }
        }
    });
}

#[derive(Default)]
struct App {
    recent_stop: Option<RecentStop>,
    library: library::Library,
    screen_data: Vec<Value>,
    snapshot: Value,
    motion: Option<slint::Timer>,
    login: i64,
    decoded: art::Decoded,
    views: Vec<Value>,
    source_rev: usize,
    loading: bool,
    favorite_revision: usize,
    banner_revision: usize,
    // Ignore late series reads only for hearts changed since this request.
    banner_edits: std::collections::HashSet<String>,
    pending_favorites: std::collections::HashMap<String, bool>,
    nav_request: Arc<AtomicUsize>,
    rails: detail::Rails,
    episodes: episodes::Episodes,
    history: Vec<ReturnPage>,
    parents: Vec<DetailPoint>,
    history_request: usize,
    page: Page,
    rows: Vec<Value>,
    continuing: Vec<Value>,
    resume_generation: Arc<AtomicUsize>,
    slide: Arc<AtomicUsize>,
    banners: Arc<AtomicUsize>,
    detail: Value,
    audio: Vec<i32>,
    subs: Vec<i32>,
    playback: Option<mpsc::Sender<Control>>,
    queued_at: Option<std::time::Instant>,
    epoch: Arc<AtomicUsize>,
}
thread_local! {static STATE: RefCell<App>=RefCell::new(App::default());}
fn state<T>(f: impl FnOnce(&mut App) -> T) -> T {
    STATE.with(|s| f(&mut s.borrow_mut()))
}
fn dispatch(w: &WindowUI, q: Value, f: impl FnOnce(&WindowUI, Value) + Send + 'static) {
    let mut q = q;
    let token = state(|s| {
        s.loading = true;
        q["loginID"] = json!(s.login);
        s.nav_request.clone()
    });
    let ticket = token.fetch_add(1, Ordering::Relaxed) + 1;
    w.set_busy(true);
    w.set_status("正在加载…".into());
    let weak = w.as_weak();
    thread::spawn(move || {
        let res = net::request(q);
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if token.load(Ordering::Relaxed) != ticket {
                return;
            }
            state(|s| s.loading = false);
            ui.set_busy(false);
            ui.set_status("".into());
            match res {
                Ok(data) => f(&ui, data),
                Err(e) => ui.set_status(e.into()),
            }
        });
    });
}

fn card(it: &Value) -> Card {
    let mut c = Card::default();
    c.liked = it["UserData"]["IsFavorite"] == true;
    c.playable = matches!(text(it, "Type").as_str(), "Movie" | "Episode" | "Video");
    if c.playable || banner_series(it) {
        c.item_id = text(it, "Id").into();
    }
    let year = num(it, "ProductionYear");
    let duration = num(it, "RunTimeTicks");
    let (name, label, kind) = match text(it, "Type").as_str() {
        "Episode" => (
            text(it, "SeriesName"),
            format!(
                "S{:02} E{:02}   {}",
                num(it, "ParentIndexNumber"),
                num(it, "IndexNumber"),
                text(it, "Name")
            ),
            "剧集",
        ),
        "Person" => (text(it, "Name"), text(it, "Role"), ""),
        "Series" => (text(it, "Name"), "查看剧集".into(), "剧集"),
        "Season" => (text(it, "Name"), "查看剧集".into(), "季"),
        "CollectionFolder" | "Folder" | "UserView" => {
            (text(it, "Name"), "浏览媒体库".into(), "媒体库")
        }
        _ => (
            text(it, "Name"),
            if duration >= 600_000_000 {
                format!("{} 分钟", duration / 600_000_000)
            } else if duration > 0 {
                time(duration as f64 / 1e7)
            } else {
                String::new()
            },
            "影片",
        ),
    };
    c.title = if name.is_empty() {
        text(it, "Name")
    } else {
        name
    }
    .into();
    c.info = if year > 0 {
        format!("{year}  ·  {label}")
    } else {
        label
    }
    .into();
    c.badge = kind.into();
    c.copy = text(it, "Overview")
        .split_whitespace()
        .collect::<Vec<_>>()
        .join(" ")
        .into();
    c.facts = [
        if year > 0 {
            year.to_string()
        } else {
            String::new()
        },
        kind.into(),
        it["Genres"]
            .as_array()
            .into_iter()
            .flatten()
            .filter_map(Value::as_str)
            .take(3)
            .collect::<Vec<_>>()
            .join("  /  "),
    ]
    .into_iter()
    .filter(|v| !v.is_empty())
    .collect::<Vec<_>>()
    .join("   ·   ")
    .into();
    if let Some(r) = it["CommunityRating"].as_f64().filter(|r| *r > 0.0) {
        c.score = format!("{r:.1}").into()
    }
    if position(it) > 0 {
        c.elapsed = time(position(it) as f64 / 1e7).into();
        if duration > position(it) {
            c.remaining = format!("剩余 {}", time((duration - position(it)) as f64 / 1e7)).into();
        }
    }
    if duration > 0 {
        c.fraction = (position(it) as f32 / duration as f32).clamp(0., 1.)
    }
    c
}
mod accounts;
mod art;
mod detail;
mod discovery;
mod editions;
mod episodes;
mod history;
mod library;
mod network;
mod settings;
mod sharing;
#[cfg(windows)]
pub(crate) mod tray;
mod updates;
use editions::set_tracks;

fn load_continue(ui: &WindowUI) {
    let weak = ui.as_weak();
    let gen = state(|s| s.epoch.clone());
    let refresh = state(|s| s.resume_generation.clone());
    let login = state(|s| s.login);
    let next = refresh.fetch_add(1, Ordering::Relaxed) + 1;
    let ticket = gen.load(Ordering::Relaxed);
    thread::spawn(move || {
        let res = net::request(
            json!({"op":"browse","kind":"home-resume","refresh":true,"loginID":login}),
        );
        let _ = weak.upgrade_in_event_loop(move |w| {
            if gen.load(Ordering::Relaxed) != ticket || refresh.load(Ordering::Relaxed) != next {
                return;
            }
            let v = match res {
                Ok(data) => data,
                Err(error) => {
                    if error.contains("登录")
                        || error.contains("HTTP 403")
                        || error.contains("HTTP 401")
                    {
                        w.set_continuing(ModelRc::default());
                        state(|s| s.continuing.clear());
                    }
                    w.set_continue_issue(true);
                    return;
                }
            };
            w.set_continue_issue(false);
            let mut v = v;
            let mut items = take_items(&mut v);
            apply_recent_progress(&mut items);
            let items: Vec<_> = items
                .into_iter()
                .filter(|it| {
                    it["UserData"]["Played"] != true && it["UserData"]["HideFromResume"] != true
                })
                .take(8)
                .collect();
            let previous = w.get_continuing().row_count();
            let y = w.get_scroll();
            let selected = w.get_resume_index();
            let focused = state(|s| s.continuing.get(selected as usize).map(|it| text(it, "Id")));
            let anchor = focused.and_then(|id| items.iter().position(|it| it["Id"] == id));
            w.set_resume_index(anchor.map_or(-1, |i| i as i32));
            w.set_shelf_pos(w.get_shelf_pos().min((items.len() as i32 - 1).max(0)));
            w.set_resume_menu(-1);
            w.set_continuing(
                Rc::new(VecModel::from(items.iter().map(card).collect::<Vec<_>>())).into(),
            );
            if previous == 0 && !items.is_empty() && y < -10. {
                w.set_scroll(y - w.get_history_height());
            }
            art::posters(&w, &items, 1);
            state(|s| s.continuing = items);
            library::dedup(&w);
        });
    });
}

// The slowest global Emby query must not hold the libraries and resume row.
// Start all three immediately and commit each independently.
fn home(ui: &WindowUI, p: Page, mode: &str) {
    if !ui.get_playing() {
        detail::reset(ui)
    }
    ui.set_continue_issue(false);
    ui.set_resume_menu(-1);
    ui.set_resume_index(-1);
    ui.set_continuing(ModelRc::default());
    ui.set_shelves(ModelRc::default());
    ui.set_cards(ModelRc::default());
    ui.set_tab("latest".into());
    library::sync(ui, false);
    ui.set_heading(p.title.clone().into());
    ui.set_status("".into());
    ui.set_has_back(false);
    ui.set_has_next(false);
    ui.set_has_prev(false);
    ui.set_drawer(false);
    ui.set_scroll(0.);
    ui.set_slide(0);
    ui.set_wide(false);
    ui.set_hero_ready(false);
    ui.set_frame_a(Image::default());
    ui.set_frame_b(Image::default());
    ui.set_home_loading(true);
    let (gen, login, shelves) = state(|s| {
        s.parents.clear();
        if mode == "reset" {
            s.history.clear()
        } else if mode == "pop" {
            s.history.pop();
        }
        ui.set_has_back(!s.history.is_empty());
        s.page = p;
        s.rows.clear();
        s.banners.fetch_add(1, Ordering::Relaxed);
        s.continuing.clear();
        let shelves = s.rails.reset_home();
        (s.epoch.clone(), s.login, shelves)
    });
    ui.set_shelves(shelves);
    let ticket = gen.fetch_add(1, Ordering::Relaxed) + 1;
    let early = ui.as_weak();
    let epoch = gen.clone();
    thread::spawn(move || {
        let Ok(mut v) = net::request(json!({"op":"preview","loginID":login})) else {
            return;
        };
        let rows = take_items(&mut v);
        if rows.is_empty() {
            return;
        };
        let _ = early.upgrade_in_event_loop(move |ui| {
            if epoch.load(Ordering::Relaxed) == ticket
                && ui.get_home_loading()
                && ui.get_cards().row_count() == 0
            {
                show_banners(&ui, rows);
            }
        });
    });
    detail::libraries(ui);
    load_continue(ui);
    let weak = ui.as_weak();
    thread::spawn(move || {
        let res = net::request(json!({"op":"browse","kind":"latest","loginID":login}));
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if gen.load(Ordering::Relaxed) != ticket {
                return;
            }
            ui.set_home_loading(false);
            let mut v = match res {
                Ok(v) => v,
                Err(e) => {
                    ui.set_status(e.into());
                    return;
                }
            };
            let rows = take_items(&mut v);
            if rows.is_empty() && ui.get_shelves().row_count() > 0 {
                // Fall back only to current, server-authorized library content.
                if let Some(items) = detail::first_shelf() {
                    show_banners(&ui, items);
                    return;
                }
            }
            show_banners(&ui, rows);
        });
    });
}

fn banner_series(it: &Value) -> bool {
    matches!(it["Type"].as_str(), Some("Episode" | "Season" | "Series"))
}

fn banner_target(it: &Value) -> String {
    if matches!(it["Type"].as_str(), Some("Episode" | "Season")) {
        text(it, "SeriesId")
    } else {
        text(it, "Id")
    }
}

fn show_banners(ui: &WindowUI, mut rows: Vec<Value>) {
    apply_recent_progress(&mut rows);
    let selected = ui.get_slide().max(0) as usize;
    let index = state(|s| {
        if selected == 0 {
            return 0;
        }
        s.rows
            .get(selected)
            .and_then(|old| rows.iter().take(5).position(|r| r["Id"] == old["Id"]))
            .unwrap_or(0)
    });
    ui.set_slide(index as i32);
    let (login, revision, cards) = state(|s| {
        s.banner_revision += 1;
        s.banner_edits = s.pending_favorites.keys().cloned().collect();
        let cards = rows
            .iter()
            .map(|it| {
                let mut row = card(it);
                let id = banner_target(it);
                row.banner_series = banner_series(it);
                let known = s
                    .pending_favorites
                    .get(&id)
                    .copied()
                    .or_else(|| it["BannerFavorite"].as_bool());
                row.banner_ready = known.is_some() || !row.banner_series;
                row.banner_liked = known.unwrap_or(!row.banner_series && row.liked);
                row.banner_loading = !row.banner_ready;
                row.favorite_id = id.into();
                row
            })
            .collect::<Vec<_>>();
        (s.login, s.banner_revision, cards)
    });
    let mut ids = cards
        .iter()
        .take(5)
        .filter(|r| r.banner_series && !r.favorite_id.is_empty())
        .map(|r| r.favorite_id.to_string())
        .collect::<Vec<_>>();
    ids.sort();
    ids.dedup();
    ui.set_cards(Rc::new(VecModel::from(cards)).into());
    if !ids.is_empty() {
        refresh_banner_hearts(ui, login, revision, ids, false);
    }
    let visible = if state(|s| s.rails.fallback) {
        rows.clone()
    } else if ui.get_shelves().row_count() == 0 {
        rows.iter().take(5).cloned().collect()
    } else {
        Vec::new()
    };
    state(|s| s.rows = rows);
    art::prepare_slides(ui);
    art::posters(ui, &visible, 0);
}

fn refresh_banner_hearts(
    ui: &WindowUI,
    login: i64,
    revision: usize,
    ids: Vec<String>,
    retry: bool,
) {
    let weak = ui.as_weak();
    thread::spawn(move || {
        let result = net::request(
            json!({"op":"browse","kind":"banner-series","loginID":login,"id":ids.join(","),"refresh":retry}),
        );
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if state(|s| {
                s.login != login || s.page.kind != "latest" || s.banner_revision != revision
            }) {
                return;
            }
            let rows = take_items(&mut result.unwrap_or_default());
            let model = ui.get_cards();
            for i in 0..model.row_count().min(5) {
                let Some(mut row) = model.row_data(i) else {
                    continue;
                };
                let id = row.favorite_id.as_str();
                if !row.banner_series
                    || !ids.iter().any(|key| key == id)
                    || state(|s| s.banner_edits.contains(id))
                {
                    continue;
                }
                row.banner_loading = false;
                if let Some(on) = rows
                    .iter()
                    .find(|r| r["Id"] == id)
                    .and_then(|r| r["UserData"]["IsFavorite"].as_bool())
                {
                    row.banner_ready = true;
                    row.banner_liked = on;
                    if row.item_id == id {
                        row.liked = on;
                    }
                }
                model.set_row_data(i, row);
            }
        });
    });
}

fn page_size(p: &Page) -> i32 {
    if p.kind == "resume" {
        20
    } else {
        24
    }
}
fn pagination(ui: &WindowUI, p: &Page, count: i32, total: i32) {
    ui.set_has_prev(p.offset > 0);
    ui.set_has_next(p.offset + count < total && count > 0);
    ui.set_page_label(
        format!(
            "{} / {}",
            1 + p.offset / page_size(p),
            ((total + page_size(p) - 1) / page_size(p)).max(1)
        )
        .into(),
    );
}

// A successful toggle can change the page below an open detail view.
// Refresh just that grid without closing the detail or locking navigation.
fn refresh_favorites(ui: &WindowUI) {
    let Some((mut page, login, epoch, revision)) = state(|s| {
        if s.page.kind != "favorites" {
            return None;
        }
        s.favorite_revision += 1;
        Some((
            s.page.clone(),
            s.login,
            s.epoch.clone(),
            s.favorite_revision,
        ))
    }) else {
        return;
    };
    let ticket = epoch.load(Ordering::Relaxed);
    let weak = ui.as_weak();
    thread::spawn(move || {
        let query = |offset: i32| {
            net::request(json!({"op":"browse","kind":"favorites","loginID":login,"offset":offset}))
        };
        let Ok(mut data) = query(page.offset) else {
            return;
        };
        let total = num(&data, "TotalRecordCount") as i32;
        if page.offset > 0 && page.offset >= total {
            page.offset = (total - 1).max(0) / 24 * 24;
            let Ok(last) = query(page.offset) else { return };
            data = last;
        }
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if epoch.load(Ordering::Relaxed) != ticket
                || state(|s| s.favorite_revision != revision || s.login != login)
            {
                return;
            }
            let rows = take_items(&mut data);
            epoch.fetch_add(1, Ordering::Relaxed);
            pagination(
                &ui,
                &page,
                rows.len() as i32,
                num(&data, "TotalRecordCount") as i32,
            );
            ui.set_cards(Rc::new(VecModel::from(rows.iter().map(card).collect::<Vec<_>>())).into());
            art::posters(&ui, &rows, 0);
            state(|s| {
                s.page = page;
                s.rows = rows;
            });
        });
    });
}

fn restore_point(ui: &WindowUI, point: DetailPoint) {
    let id = text(&point.item, "Id");
    open_item(ui, point.item, Page::default());
    let weak = ui.as_weak();
    let rev = state(|s| s.nav_request.load(Ordering::Relaxed));
    // Layout has to remeasure the cast and episode rows first.
    for delay in [60, 280] {
        let w = weak.clone();
        let id = id.clone();
        slint::Timer::single_shot(std::time::Duration::from_millis(delay), move || {
            if let Some(ui) = w.upgrade() {
                if ui.get_drawer()
                    && state(|s| {
                        s.detail["Id"] == id && s.nav_request.load(Ordering::Relaxed) == rev
                    })
                    && (delay == 60 || ui.get_detail_scroll() == 0.)
                {
                    ui.set_detail_scroll(point.scroll);
                }
            }
        });
    }
}
fn remember_detail(ui: &WindowUI) {
    state(|s| {
        if s.parents.len() >= 40 {
            s.parents.remove(0);
        }
        s.parents.push(DetailPoint {
            item: s.detail.clone(),
            scroll: ui.get_detail_scroll(),
        });
    });
}
fn restore_page(ui: &WindowUI, last: Option<ReturnPage>) {
    if let Some(last) = last {
        ui.set_scroll(last.scroll);
        let detail = state(|s| {
            s.parents = last.parents;
            s.parents.pop()
        });
        if let Some(point) = detail {
            restore_point(ui, point)
        }
    }
}
fn grid_request(p: &Page) -> Value {
    json!({"op":"browse","kind":p.kind,"id":p.id,"series":p.series,"offset":p.offset,"text":p.search})
}

// One adjacent page, only after navigation has settled. The page cache in
// the engine joins a real page turn with an in-flight request. Never start
// a further page from a speculative result or touch the playback endpoints.
fn warm_next_page(ui: &WindowUI, p: &Page) {
    if !ui.get_has_next()
        || !matches!(
            p.kind.as_str(),
            "library" | "person" | "search" | "favorites" | "season"
        )
    {
        return;
    }
    let (epoch, login) = state(|s| (s.epoch.clone(), s.login));
    let ticket = epoch.load(Ordering::Relaxed);
    let mut next = p.clone();
    next.offset += page_size(p);
    let weak = ui.as_weak();
    slint::Timer::single_shot(std::time::Duration::from_millis(340), move || {
        let Some(ui) = weak.upgrade() else { return };
        if epoch.load(Ordering::Relaxed) != ticket
            || ui.get_in_tray()
            || ui.get_drawer()
            || ui.get_busy()
            || ui.get_playing()
        {
            return;
        }
        let mut q = grid_request(&next);
        q["loginID"] = json!(login);
        let wide = ui.get_wide();
        let cols = ((ui.window().size().width as f32 / ui.window().scale_factor() * 0.92)
            / if wide { 252. } else { 153. })
        .floor() as usize;
        thread::spawn(move || {
            let Ok(mut data) = net::request(q) else {
                return;
            };
            let mut rows = take_items(&mut data);
            rows.truncate((cols * 2).clamp(4, 16));
            let _ = weak.upgrade_in_event_loop(move |ui| {
                if epoch.load(Ordering::Relaxed) != ticket
                    || ui.get_drawer()
                    || ui.get_playing()
                    || state(|s| s.login) != login
                {
                    return;
                }
                art::warm_grid(&ui, rows, if wide { 3 } else { 0 }, epoch, ticket);
            });
        });
    });
}

fn load(w: &WindowUI, p: Page, mode: &'static str) {
    let returning = state(|s| {
        if mode == "pop" {
            s.history.last().cloned()
        } else {
            None
        }
    });
    let prior = state(|s| {
        let mut parents = Vec::new();
        if mode == "push" && w.get_drawer() && w.get_can_play() {
            parents = s.parents.clone();
            parents.push(DetailPoint {
                item: s.detail.clone(),
                scroll: w.get_detail_scroll(),
            });
        }
        ReturnPage {
            grid: s.page.clone(),
            scroll: w.get_scroll(),
            parents,
        }
    });
    if p.kind == "latest" {
        home(w, p, mode);
        restore_page(w, returning);
        return;
    }
    let q = grid_request(&p);
    dispatch(w, q, move |ui, mut v| {
        let rows = take_items(&mut v);
        let total = num(&v, "TotalRecordCount") as i32;
        let count = rows.len() as i32;
        if !ui.get_playing() {
            detail::reset(ui);
        } else {
            ui.set_shelves(ModelRc::default());
        }
        ui.set_heading(p.title.clone().into());
        pagination(ui, &p, count, total);
        state(|s| {
            s.epoch.fetch_add(1, Ordering::Relaxed);
            s.banners.fetch_add(1, Ordering::Relaxed);
            s.continuing.clear();
        });
        ui.set_home_loading(false);
        ui.set_continuing(ModelRc::default());
        ui.set_slide(0);
        ui.set_title_art(Image::default());
        ui.set_thumbs(ModelRc::default());
        ui.set_outgoing(Image::default());
        ui.set_hero_ready(false);
        ui.set_frame_a(Image::default());
        ui.set_frame_b(Image::default());
        ui.set_drawer(false);
        ui.set_wide(matches!(p.kind.as_str(), "season" | "resume" | "views"));
        ui.set_tab(p.kind.clone().into());
        ui.set_library_id(p.id.clone().into());
        ui.set_person_art(Image::default());
        person_image(ui, &p);
        ui.set_scroll(0.);
        ui.set_cards(Rc::new(VecModel::from(rows.iter().map(card).collect::<Vec<_>>())).into());
        art::posters(ui, &rows, if ui.get_wide() { 3 } else { 0 });
        warm_next_page(ui, &p);
        state(|s| {
            s.parents.clear();
            match mode {
                "reset" => s.history.clear(),
                "push" => s.history.push(prior),
                "pop" => {
                    s.history.pop();
                }
                _ => {}
            }
            ui.set_has_back(!s.history.is_empty());
            s.page = p;
            s.rows = rows;
        });
        restore_page(ui, returning);
    });
}

fn person_image(ui: &WindowUI, p: &Page) {
    if p.kind == "person" {
        ui.set_person_name(p.title.trim_end_matches(" · 参演作品").into());
        if !p.id.is_empty() {
            let epoch = state(|s| s.epoch.clone());
            let ticket = epoch.load(Ordering::Relaxed);
            art::request(
                ui,
                &json!({"Type":"Person","Id":p.id,"ImageTags":{"Primary":p.person_tag}}),
                4,
                0,
                move || epoch.load(Ordering::Relaxed) == ticket,
                |ui, img| ui.set_person_art(img.unwrap_or_default()),
            );
        }
    }
}

fn open_library(ui: &WindowUI, index: i32) {
    if let Some(row) = ui.get_libraries().row_data(index.max(0) as usize) {
        load(
            ui,
            Page {
                kind: "library".into(),
                id: row.item_id.to_string(),
                title: row.title.to_string(),
                ..Default::default()
            },
            "reset",
        );
    }
}

fn library_images(ui: &WindowUI, rows: &[Value]) {
    let login = state(|s| s.login);
    for (i, lib) in rows.iter().enumerate() {
        let id = text(lib, "Id");
        art::request(
            ui,
            lib,
            3,
            if i < 5 { 1 } else { 3 },
            || true,
            move |ui, img| {
                let list = ui.get_libraries();
                if let Some(mut c) = list
                    .row_data(i)
                    .filter(|c| state(|s| s.login) == login && c.item_id.as_str() == id)
                {
                    c.has_art = img.is_some();
                    c.art = img.unwrap_or_default();
                    list.set_row_data(i, c);
                }
            },
        );
    }
}

fn libraries(ui: &WindowUI) {
    dispatch(
        ui,
        json!({"op":"browse","kind":"views"}),
        |ui, mut response| {
            let rows = take_items(&mut response);
            let model = rows
                .iter()
                .map(|lib| Card {
                    title: text(lib, "Name").into(),
                    item_id: text(lib, "Id").into(),
                    ..Default::default()
                })
                .collect::<Vec<_>>();
            ui.set_libraries(Rc::new(VecModel::from(model)).into());
            ui.set_library_start(0);
            if rows.is_empty() {
                load(
                    ui,
                    Page {
                        kind: "views".into(),
                        title: "媒体库".into(),
                        ..Default::default()
                    },
                    "reset",
                );
                return;
            }
            library_images(ui, &rows);
            state(|s| s.views = rows);
            open_library(ui, 0);
        },
    );
}

fn navigate(w: &WindowUI, kind: &str) {
    if kind == "search" && w.get_query().trim().is_empty() {
        return;
    }
    if w.get_busy() {
        if !state(|s| s.loading) {
            return;
        }
        state(|s| {
            s.nav_request.fetch_add(1, Ordering::Relaxed);
            s.loading = false;
        });
        w.set_busy(false);
        w.set_status("".into());
    }
    if kind == "search" {
        w.set_dialog("".into());
    }
    if w.get_drawer() && matches!(kind, "latest" | "views" | "favorites" | "resume" | "search") {
        if w.get_detail_preview() {
            w.invoke_close_detail();
        }
        w.set_drawer(false);
        state(|s| s.parents.clear());
    }
    if kind == "search" && w.global::<crate::LibraryUI>().get_across() {
        library::search(w);
        return;
    }
    library::leave(w);
    let mut p = Page {
        kind: kind.into(),
        ..Default::default()
    };
    p.title = match kind {
        "resume" => "继续观看".to_string(),
        "favorites" => "收藏夹".to_string(),
        "views" => return libraries(w),
        "latest" => "最近添加".to_string(),
        "search" => {
            p.search = w.get_query().trim().to_string();
            if p.search.is_empty() {
                w.set_status("请输入搜索内容".into());
                return;
            }
            let q = json!({"op":"display","kind":"remember","text":p.search,"loginID":state(|s|s.login)});
            thread::spawn(move || {
                let _ = net::request(q);
            });
            format!("搜索  ·  {}", p.search)
        }
        "back" => {
            if let Some(last) = state(|s| s.history.last().cloned()) {
                load(w, last.grid, "pop");
            }
            return;
        }
        _ => {
            p = state(|s| s.page.clone());
            p.offset = (p.offset
                + if kind == "prev" {
                    -page_size(&p)
                } else {
                    page_size(&p)
                })
            .max(0);
            load(w, p, "page");
            return;
        }
    };
    load(w, p, "reset");
}

fn source_names(srcs: &[Value]) -> Vec<String> {
    srcs.iter()
        .enumerate()
        .map(|(i, v)| {
            let name = text(v, "Name");
            if !name.is_empty() {
                name
            } else if num(v, "Size") > 0 {
                format!("版本 {} · {}", i + 1, size(num(v, "Size")))
            } else {
                format!("版本 {}", i + 1)
            }
        })
        .collect()
}

fn set_track_options(ui: &WindowUI, index: i32) {
    state(|s| {
        let selected = if ui.get_is_series() {
            &s.episodes.source
        } else {
            &s.detail
        };
        let v = &selected["MediaSources"][index.max(0) as usize];

        let mut names = vec!["自动".into()];
        let mut titles = vec!["自动".into(), "关闭".into()];
        let mut ai = 0;
        let mut si = 0;
        s.audio = vec![-2];
        s.subs = vec![-2, -1];
        if let Some(streams) = v["MediaStreams"].as_array() {
            for t in streams {
                let label = ["DisplayTitle", "Title", "Language", "Codec"]
                    .iter()
                    .map(|k| text(t, k))
                    .find(|v| !v.is_empty())
                    .unwrap_or_else(|| format!("轨道 {}", num(t, "Index")));
                let id = num(t, "Index") as i32;
                if t["Type"] == "Audio" {
                    if s.detail["Type"] != "Episode" && v["DefaultAudioStreamIndex"] == id {
                        ai = names.len() as i32
                    }
                    names.push(label);
                    s.audio.push(id)
                } else if t["Type"] == "Subtitle" {
                    if s.detail["Type"] != "Episode" && v["DefaultSubtitleStreamIndex"] == id {
                        si = titles.len() as i32
                    }
                    let codec = text(t, "Codec").to_ascii_lowercase();
                    let label = if codec.contains("pgs") || codec == "sup" {
                        format!("{label} · PGS 图形")
                    } else {
                        label
                    };
                    titles.push(if t["IsExternal"] == true {
                        format!("外挂 · {label}")
                    } else {
                        label
                    });
                    s.subs.push(id)
                }
            }
        }
        ui.set_languages(strings(names));
        ui.set_subtitles(strings(titles));
        if selected["Draft"]["Source"] == v["Id"] {
            if let Some(n) = s
                .audio
                .iter()
                .position(|&x| selected["Draft"]["Audio"] == x)
            {
                ai = n as i32
            }
            if let Some(n) = s
                .subs
                .iter()
                .position(|&x| selected["Draft"]["Subtitle"] == x)
            {
                si = n as i32
            }
        }
        ui.set_audio_idx(ai);
        ui.set_sub_idx(si);
    });
}

fn select(ui: &WindowUI, index: usize, resume: bool, autoplay: bool) {
    if ui.get_busy() || (autoplay && ui.get_playing()) {
        return;
    }
    let Some((it, page)) = state(|s| {
        let rows = if resume { &s.continuing } else { &s.rows };
        rows.get(index).cloned().map(|r| (r, s.page.clone()))
    }) else {
        return;
    };
    if !ui.get_playing() {
        state(|s| s.parents.clear());
    }
    if autoplay && matches!(it["Type"].as_str(), Some("Movie" | "Video" | "Episode")) {
        // A play press on a banner or the resume rail never opens the detail drawer,
        // even while metadata is loading or a version is being selected.
        let start = std::time::Instant::now();
        dispatch(
            ui,
            json!({"op":"detail","id":it["Id"]}),
            move |w, mut detail| {
                let at = resume_position(&detail, &it);
                if at > 0 {
                    detail["UserData"]["PlaybackPositionTicks"] = json!(at);
                    detail["UserData"]["Played"] = json!(false);
                }
                state(|s| s.queued_at = Some(start));
                render_detail(w, detail, it, DetailMode::Resume);
            },
        );
        return;
    }
    open_detail(ui, it, page, autoplay);
}

fn resume_position(detail: &Value, row: &Value) -> i64 {
    if detail["UserData"]["HideFromResume"] == true || row["UserData"]["HideFromResume"] == true {
        return 0;
    }
    let length = num(detail, "RunTimeTicks");
    [
        local_position(detail),
        local_position(row),
        position(detail),
        position(row),
    ]
    .into_iter()
    .find(|&t| t > 0 && (length <= 0 || t < length))
    .unwrap_or(0)
}

fn open_item(ui: &WindowUI, it: Value, page: Page) {
    open_detail(ui, it, page, false)
}
fn person_page(it: &Value) -> Page {
    let id = text(it, "Id").trim().to_owned();
    let name = text(it, "Name").trim().to_owned();
    Page {
        kind: "person".into(),
        person_tag: text(&it["ImageTags"], "Primary"),
        title: format!("{name} · 参演作品"),
        search: if id.is_empty() { name } else { String::new() },
        id,
        ..Default::default()
    }
}
fn open_detail(ui: &WindowUI, mut it: Value, page: Page, autoplay: bool) {
    apply_recent_progress(std::slice::from_mut(&mut it));
    let id = text(&it, "Id");
    let ty = text(&it, "Type");
    if ty == "Person" {
        load(ui, person_page(&it), "push");
        return;
    }
    let kind = match ty.as_str() {
        "Series" => "",
        "Season" => "season",
        "CollectionFolder" | "UserView" | "Folder" => "library",
        _ if page.kind == "views" => "library",
        _ => "",
    };
    if !kind.is_empty() {
        load(
            ui,
            Page {
                kind: kind.into(),
                title: text(&it, "Name"),
                id,
                series: page.id,
                ..Default::default()
            },
            "push",
        );
        return;
    }
    if ui.get_playing() {
        ui.set_status("请先结束当前播放，再打开其他影片。".into());
        return;
    }
    // Start independent detail rows before the (often much slower) detail
    // call finishes. The engine joins duplicate requests from the UI.
    let login = state(|s| s.login);
    let series = if ty == "Series" {
        id.clone()
    } else {
        text(&it, "SeriesId")
    };
    let key = if series.is_empty() {
        id.clone()
    } else {
        series.clone()
    };
    if !autoplay {
        thread::spawn(move || {
            let _ = net::request(json!({"op":"browse","kind":"similar","id":key,"loginID":login}));
        });
    }
    if !series.is_empty() && !state(|s| s.episodes.contains(&id)) {
        thread::spawn(move || {
            let _ = net::request(
                json!({"op":"browse","kind":"detail-seasons","id":series,"loginID":login}),
            );
        });
    }
    let mut req = json!({"op":"detail","id":id});
    if ty == "Episode" && ui.get_drawer() && state(|s| s.episodes.contains(&id)) {
        state(|s| {
            let d = if ui.get_is_series() {
                &s.episodes.source
            } else {
                &s.detail
            };
            if d["Type"] == "Episode" && d["SeriesId"] == it["SeriesId"] {
                req["series"] = d["SeriesId"].clone();
                req["previous"] = d["MediaSources"][ui.get_version_idx().max(0) as usize].clone();
                req["audio"] = json!(s
                    .audio
                    .get(ui.get_audio_idx() as usize)
                    .filter(|n| **n >= 0));
                req["subtitle"] =
                    json!(s.subs.get(ui.get_sub_idx() as usize).filter(|n| **n >= -1));
            }
        });
    }
    detail::preview(ui, &it, autoplay);
    dispatch(ui, req, move |w, detail| {
        render_detail(
            w,
            detail,
            it,
            if autoplay {
                DetailMode::Autoplay
            } else {
                DetailMode::Open
            },
        );
    });
}
fn watch_state(w: &WindowUI, d: &Value) {
    w.set_watched(d["UserData"]["Played"] == true);
    w.set_removable(
        d["UserData"]["HideFromResume"] != true
            && (position(d) > 0 || state(|s| s.continuing.iter().any(|row| row["Id"] == d["Id"]))),
    );
}
#[derive(PartialEq, Eq)]
enum DetailMode {
    Open,
    Autoplay,
    Resume,
    Switching,
}

fn render_detail(w: &WindowUI, mut detail: Value, it: Value, mode: DetailMode) {
    apply_recent_progress(std::slice::from_mut(&mut detail));
    let switching = mode == DetailMode::Switching;
    if switching && w.get_dialog() == "synopsis" {
        w.set_dialog("".into());
    }
    if detail["Overview"]
        .as_str()
        .is_none_or(|s| s.trim().is_empty())
    {
        detail["Overview"] = it["Overview"].clone();
    }
    if detail["Type"] == "Episode" {
        for k in [
            "SeriesId",
            "SeriesName",
            "SeasonId",
            "IndexNumber",
            "ParentIndexNumber",
        ] {
            if (detail[k].is_null() || detail[k] == "" || detail[k] == 0) && !it[k].is_null() {
                detail[k] = it[k].clone();
            }
        }
    }
    w.set_is_series(detail["Type"] == "Series");
    library::detail(w, &detail);
    watch_state(w, &detail);
    w.set_editions(ModelRc::default());
    w.set_series_tracks(false);
    if w.get_is_series() {
        w.set_local_resume("".into());
        w.set_selection(text(&detail, "Name").into());
        w.set_resume("".into());
        w.set_has_run(false);
        detail::show(w, &detail, &it);
        state(|s| s.detail = detail);
        w.set_can_play(true);
        w.set_drawer(true);
        return;
    }
    let Some(srcs) = detail["MediaSources"].as_array().filter(|v| !v.is_empty()) else {
        w.set_status("没有可播放的媒体源".into());
        return;
    };
    let preferred = preferred_source(&detail);
    let automatic = srcs.len() == 1 || preferred.is_some();
    let names = source_names(srcs);
    let local = local_position(&detail);
    w.set_local_resume(
        if local > 0 {
            time(local as f64 / 1e7)
        } else {
            String::new()
        }
        .into(),
    );
    let resume = position(&detail);
    w.set_resume(
        if resume > 0 {
            time(resume as f64 / 1e7)
        } else {
            String::new()
        }
        .into(),
    );
    let mut title = text(&detail, "Name");
    if detail["Type"] == "Episode" {
        title = format!(
            "{} · S{:02}E{:02}",
            text(&detail, "SeriesName"),
            num(&detail, "ParentIndexNumber"),
            num(&detail, "IndexNumber")
        )
    }
    w.set_selection(title.into());
    detail::show(w, &detail, &it);
    w.set_versions(strings(names));
    let version = preferred.unwrap_or_default() as i32;
    w.set_version_idx(version);
    w.set_has_run(switching);
    state(|s| s.detail = detail);
    set_tracks(w, version);
    w.set_can_play(true);
    if switching {
        w.set_progress(0.);
        w.set_metrics(strings(vec![]));
        w.set_timeline("正在切换剧集…".into());
        w.set_queued_play(false);
    } else if mode == DetailMode::Resume {
        w.set_queued_play(false);
        launch(w, resume > 0);
    } else {
        w.set_drawer(true);
        if automatic && local <= 0 && (mode == DetailMode::Autoplay || w.get_queued_play()) {
            launch(w, resume > 0);
        }
    }
}

fn show_metrics(ui: &WindowUI, s: &Sample) {
    if let Some(scale) = s.danmu_scale {
        settings::show_scale(ui, scale);
    }
    state(|app| {
        let idx = |a: &[i32], v: Option<i64>| {
            a.iter()
                .position(|i| *i as i64 == v.unwrap_or(-2))
                .unwrap_or(0) as i32
        };
        ui.set_audio_idx(idx(&app.audio, s.audio));
        ui.set_sub_idx(idx(&app.subs, s.subtitle));
    });
    state(|a| {
        a.snapshot = s.stat.clone();
        if a.snapshot.is_object() {
            a.snapshot["ReadyMs"] = json!(s.ready_ms);
        }
    });
    let v = &s.stat;
    ui.set_jump_seconds(s.jump);
    let plan = &v["Plan"];
    let target = if num(plan, "Bytes") > 0 {
        size(num(plan, "Bytes"))
    } else {
        String::new()
    };
    let seconds = plan["Seconds"].as_f64().unwrap_or_default();
    let duration = if seconds > 0. {
        format!("约 {seconds:.1} 秒")
    } else {
        String::new()
    };
    ui.set_cache_summary(
        [
            format!(
                "{} · {}",
                if text(v, "CacheMode") == "memory" {
                    "内存缓冲"
                } else if plan["Limited"] == true {
                    "磁盘限额"
                } else {
                    "目标"
                },
                text(plan, "Basis")
            ),
            target,
            duration,
            format!("已缓冲 {}", size(num(v, "DiskAhead"))),
            format!("缓存就绪 {} ms", num(v, "CacheMs")),
        ]
        .into_iter()
        .filter(|v| !v.is_empty())
        .collect::<Vec<_>>()
        .join("   /   ")
        .into(),
    );
    let total = num(v, "Received");
    let fresh = num(v, "Unique");
    let percent = 100. * (total - fresh) as f64 / total.max(1) as f64;
    let mut metrics = vec![
        format!("{} ms", num(v, "InfoMs")),
        format!("{} ms", num(v, "FirstMs")),
        s.ready_ms
            .map(|ms| format!("{ms} ms"))
            .unwrap_or_else(|| "…".into()),
        size(num(v, "Size")),
        size(total),
        size(fresh),
        format!("{}  ·  {percent:.2}%", size(total - fresh)),
        size(num(v, "Cached")),
        format!(
            "{} / {}",
            num(v, "Requests") - num(v, "Redirects"),
            num(v, "Redirects")
        ),
        format!("{}/s", size(s.rate as i64)),
        format!("{:.1} s", s.buffered),
    ];
    metrics.push(
        text(v, "LastRange")
            .trim_start_matches("bytes=")
            .to_string(),
    );
    for key in ["EntryMs", "ConnectMs"] {
        metrics.push(format!("{} ms", num(v, key)));
    }
    let timing = |key| match num(v, key) {
        0 => "—".to_string(),
        ms => ms.to_string(),
    };
    metrics.push(format!(
        "{} / {} ms",
        timing("IndexMs"),
        timing("IndexReadMs")
    ));
    metrics.push(text(v, "Route"));
    metrics.push(size(num(v, "RouteBytes")));
    metrics.push(size(num(v, "Reused")));
    ui.set_metrics(strings(metrics));
    if !text(v, "CacheNotice").is_empty() {
        ui.set_cache_summary(text(v, "CacheNotice").into());
    }
    ui.set_paused(s.paused);
    ui.set_timeline(format!("{}   /   {}", time(s.pos), time(s.duration)).into());
    ui.set_progress((s.pos / s.duration.max(1.)).clamp(0., 1.) as f32);
    if !s.notice.is_empty() {
        ui.set_status(s.notice.clone().into())
    } else if s.ready_ms.is_some() {
        let mode = text(v, "ReadPolicy");
        ui.set_status(
            format!(
                "{}   ·   {}   ·   {}   ·   {}",
                s.video,
                if s.paused { "暂停" } else { "原画直放" },
                if num(v, "Redirects") == 0 {
                    "无重定向"
                } else {
                    "302 转发"
                },
                if num(v, "Received") == 0 && num(v, "Reused") > 0 {
                    "本地缓存"
                } else if mode.is_empty() {
                    "等待节点"
                } else {
                    &mode
                }
            )
            .into(),
        );
    }
}
fn send(what: Control) {
    state(|s| {
        if let Some(tx) = &s.playback {
            let _ = tx.send(what);
        }
    });
}
fn store_progress(ui: &WindowUI, last: Option<&Sample>) {
    let Some(sample) = last.filter(|s| s.ready_ms.is_some()) else {
        return;
    };
    // Publish the final position to the action and its backing item together.
    // A failed launch or empty time-pos during teardown must not erase progress.
    let (at, duration, played, id) = state(|s| {
        if let Some(stop) = RecentStop::new(&s.detail, sample) {
            stop.apply(&mut s.detail);
            stop.apply(&mut s.episodes.source);
            for row in s.rows.iter_mut().chain(&mut s.continuing) {
                stop.apply(row);
            }
            s.recent_stop = Some(stop);
        }
        (
            position(&s.detail),
            num(&s.detail, "RunTimeTicks"),
            s.detail["UserData"]["Played"] == true,
            text(&s.detail, "Id"),
        )
    });
    ui.set_local_resume("".into());
    ui.set_resume(if at > 0 {
        time(at as f64 / 1e7).into()
    } else {
        SharedString::default()
    });
    ui.set_watched(played);
    ui.set_removable(at > 0);
    ui.set_progress(if duration > 0 {
        (at as f32 / duration as f32).clamp(0., 1.)
    } else {
        0.
    });
    if duration > 0 {
        let elapsed = if played { duration } else { at };
        ui.set_timeline(
            format!(
                "{}   /   {}",
                time(elapsed as f64 / 1e7),
                time(duration as f64 / 1e7)
            )
            .into(),
        );
    }
    refresh_cards(ui, &id);
    episodes::refresh_progress(ui);
    library::sync(ui, false);
    if ui.get_tab() == "latest" {
        load_continue(ui);
    }
}
// Preserve the selected cut when only Item detail includes chapters.
fn chapters_for_source(item: &Value, source: &Value) -> Value {
    if source["Chapters"].is_array() {
        return source["Chapters"].clone();
    }
    if let Some(id) = source["ItemId"].as_str().filter(|id| !id.is_empty()) {
        if item["Id"] != id {
            return Value::Null;
        }
    }
    item["Chapters"].clone()
}
fn launch(ui: &WindowUI, resume: bool) {
    launch_at(ui, resume, false)
}
fn edition_menu(d: &Value) -> Value {
    let mut list = Vec::new();
    for src in d["MediaSources"].as_array().into_iter().flatten() {
        let stream = |ty: &str| {
            src["MediaStreams"]
                .as_array()
                .and_then(|a| a.iter().find(|t| t["Type"] == ty))
                .unwrap_or(&Value::Null)
        };
        let v = stream("Video");
        let rate = num(src, "Bitrate");
        let mut parts = vec![
            editions::quality(v),
            text(v, "Codec").to_uppercase(),
            text(v, "VideoRangeType"),
            text(stream("Audio"), "Codec").to_uppercase(),
        ];
        if rate > 0 {
            parts.push(format!("{:.1} Mbps", rate as f64 / 1e6));
        }
        parts.retain(|p| !p.is_empty());
        let name = text(src, "Name");
        list.push(json!({"id":src["Id"],"label":format!("{}  {}",parts.join(" · "),name)}));
    }
    Value::Array(list)
}
fn launch_at(ui: &WindowUI, resume: bool, local: bool) {
    if ui.get_playing() || ui.get_busy() || !ui.get_can_play() {
        return;
    }
    let (tx, rx) = mpsc::channel();
    let q = state(|s| {
        s.playback = Some(tx);
        let queue = s
            .queued_at
            .take()
            .map(|t| t.elapsed().as_millis() as u64)
            .unwrap_or_default();
        let d = &s.detail;
        let id = text(
            &d["MediaSources"][ui.get_version_idx().max(0) as usize],
            "Id",
        );
        let audio = s
            .audio
            .get(ui.get_audio_idx() as usize)
            .filter(|i| **i >= 0);
        let sub = s.subs.get(ui.get_sub_idx() as usize).filter(|i| **i >= -1);
        let series = if d["Type"] == "Episode" {
            text(d, "SeriesId")
        } else {
            String::new()
        };
        json!({"op":"play","MirrorID":d["MirrorID"],"sources":d["MediaSources"],"versionMenu":edition_menu(d),"loginID":s.login,"series":series,"series_name":d["SeriesName"],"reverse":ui.get_episode_reverse(),"queue_ms":queue,"chapters":chapters_for_source(d, &d["MediaSources"][ui.get_version_idx().max(0) as usize]),"id":d["Id"],"source":id,"position":if local{local_position(d)}else if resume{position(d)}else{0},
            "title":ui.get_selection().to_string(),"audio":audio,"subtitle":sub,"duration":num(d,"RunTimeTicks")})
    });
    ui.set_playing(true);
    ui.set_has_run(true);
    ui.set_timeline("正在连接播放节点…".into());
    ui.set_progress(0.);
    ui.set_paused(false);
    ui.set_metrics(strings(vec![]));
    ui.set_cache_summary("".into());
    ui.set_status("正在获取播放信息…".into());
    let weak = ui.as_weak();
    mpv::session(num(&q, "loginID"), move |player| {
        let mut args = q;
        let clock = std::time::Instant::now();
        let mut played = 0u32;
        let mut fallback: Option<Value> = None;
        let mut last;
        let res: Result<(), String> = loop {
            last = None;
            args["elapsed"] = json!(clock.elapsed().as_secs());
            args["played"] = json!(played);
            let result = play::run(args.clone(), &rx, player, false, |s| {
                let sample = s.clone();
                last = Some(s.clone());
                let _ = weak.upgrade_in_event_loop(move |ui| show_metrics(&ui, &sample));
            });
            let change_ui = |args: &Value| {
                let Some(idx) = args["sources"]
                    .as_array()
                    .and_then(|v| v.iter().position(|x| x["Id"] == args["source"]))
                else {
                    return;
                };
                let _ = weak.upgrade_in_event_loop(move |ui| {
                    ui.set_version_idx(idx as i32);
                    set_tracks(&ui, idx as i32);
                });
            };
            if result.is_err() {
                if last.as_ref().is_none_or(|s| s.ready_ms.is_none()) {
                    if let Some(prev) = fallback.take() {
                        args = prev;
                        change_ui(&args);
                        let _ = weak.upgrade_in_event_loop(|w| {
                            w.set_status("新版本无法播放，已恢复原版本".into())
                        });
                        continue;
                    }
                }
                break result;
            }
            fallback = None;
            if let Some((s, idx)) = last.as_ref().and_then(|s| s.edition.map(|i| (s, i))) {
                if rx.try_iter().any(|c| matches!(c, Control::Stop)) {
                    break Ok(());
                }
                let src = args["sources"][idx].clone();
                let old = args["sources"]
                    .as_array()
                    .and_then(|v| v.iter().find(|x| x["Id"] == args["source"]));
                let matched=net::request(json!({"op":"match-tracks","loginID":args["loginID"],"previous":old,"text":src.to_string(),"audio":s.audio,"subtitle":s.subtitle})).unwrap_or_default();
                args["position"] = json!((s.pos * 1e7) as i64);
                args["keepPaused"] = json!(s.paused);
                args["keepSpeed"] = json!(s.speed);
                args["switching"] = json!(true);
                args["audio"] = json!(s.audio);
                args["subtitle"] = json!(s.subtitle);
                fallback = Some(args.clone());
                args["source"] = src["Id"].clone();
                args["chapters"] = src["Chapters"].clone();
                args["audio"] = matched["Audio"].clone();
                args["subtitle"] = matched["Subtitle"].clone();
                change_ui(&args);
                continue;
            }
            let Some(episode) = last.as_ref().and_then(|v| v.next.clone()) else {
                break Ok(());
            };
            if rx.try_iter().any(|c| matches!(c, Control::Stop)) {
                break Ok(());
            }
            played += 1;
            let login = args["loginID"].clone();
            let mut next =
                match net::request(json!({"op":"detail","loginID":login,"id":episode["Id"]})) {
                    Ok(v) => v,
                    Err(e) => break Err(format!("切集失败，{e}")),
                };
            if next["Id"] != episode["Id"]
                || next["Type"] != "Episode"
                || next["MediaSources"].as_array().is_none_or(Vec::is_empty)
            {
                break Err("下一集没有可用片源".into());
            }
            for k in ["SeriesId", "SeasonId", "IndexNumber", "ParentIndexNumber"] {
                if next[k].is_null() || next[k] == "" || next[k] == 0 {
                    next[k] = episode[k].clone();
                }
            }
            if next["SeriesId"] != args["series"] {
                break Err("返回的剧集不属于当前电视剧".into());
            }
            if next["SeriesName"].as_str().unwrap_or("").is_empty() {
                next["SeriesName"] = args["series_name"].clone();
            }
            let title = format!(
                "{} · S{:02}E{:02}",
                text(&next, "SeriesName"),
                num(&next, "ParentIndexNumber"),
                num(&next, "IndexNumber")
            );
            let start = position(&next);
            let version = &next["MediaSources"][preferred_source(&next).unwrap_or_default()];
            args = json!({"op":"play","sources":next["MediaSources"],"versionMenu":edition_menu(&next),"loginID":login,"series":next["SeriesId"],"series_name":next["SeriesName"],"chapters":chapters_for_source(&next, version),"id":next["Id"],"source":version["Id"],"title":title,"position":start,"duration":num(&next,"RunTimeTicks")});
            args["AutoAdvance"] = json!(last.as_ref().is_some_and(|s| s.completed));
            if let Some(speed) = last
                .as_ref()
                .map(|s| s.speed)
                .filter(|s| (0.25..=4.).contains(s))
            {
                args["keepSpeed"] = json!(speed);
            }
            let prev = last.take();
            let _ = weak.upgrade_in_event_loop(move |ui| {
                store_progress(&ui, prev.as_ref());
                render_detail(&ui, next, episode, DetailMode::Switching);
            });
        };
        if res.is_err() {
            drop(player.take());
        }
        let _ = weak.upgrade_in_event_loop(move |ui| {
            ui.set_playing(false);
            #[cfg(windows)]
            if ui.get_art_suspended() {
                tray::release_idle(&ui);
            }
            if CLOSING.with(|c| c.get()) {
                let _ = ui.hide();
                return;
            }
            state(|state| state.playback = None);
            store_progress(&ui, last.as_ref());
            let notice = last.as_ref().map(|m| m.notice.clone()).unwrap_or_default();
            if res.is_err() && last.is_none() {
                ui.set_has_run(false)
            }
            ui.set_status(
                res.err()
                    .unwrap_or_else(|| {
                        if notice.is_empty() {
                            "播放已结束  ·  本次统计已保留".into()
                        } else {
                            notice
                        }
                    })
                    .into(),
            );
        });
    });
}

fn register_ui_fonts() {
    // Share the packaged collection with libass instead of embedding a
    // second copy. Keep cargo run useful before a package is assembled.
    use slint::fontique_012::{fontique::Blob, shared_collection};
    let path = net::beside_exe("fonts").map(|dir| dir.join("wqy-zenhei.ttc"));
    let data = path.ok().and_then(|path| std::fs::read(path).ok());
    #[cfg(debug_assertions)]
    let data = data
        .or_else(|| std::fs::read(concat!(env!("CARGO_MANIFEST_DIR"), "/ui/wqy-zenhei.ttc")).ok());
    if let Some(data) = data {
        shared_collection().register_fonts(Blob::new(Arc::new(data)), None);
    }
}

pub fn run() -> Result<(), slint::PlatformError> {
    register_ui_fonts();
    let ui = WindowUI::new()?;
    ui.set_ui_font(crate::ui_font().into());
    thread::spawn(|| {
        let _ = net::api();
    });
    library::init(&ui);
    sharing::init(&ui);
    detail::init(&ui);
    episodes::init(&ui);
    settings::init(&ui);
    updates::init(&ui);
    history::init(&ui);
    network::init(&ui);
    discovery::init(&ui);
    accounts::init(&ui);
    let w = ui.as_weak();
    ui.on_nav(move |kind| navigate(&w.unwrap(), kind.as_str()));
    let w = ui.as_weak();
    ui.on_select_card(move |idx, from_resume| {
        select(&w.unwrap(), idx as usize, from_resume, false)
    });
    let w = ui.as_weak();
    ui.on_resume_now(move |i| select(&w.unwrap(), i as usize, true, true));
    let w = ui.as_weak();
    ui.on_retry_continue(move || load_continue(&w.unwrap()));
    let w = ui.as_weak();
    ui.on_change_resume(move |i, played| {
        let ui = w.unwrap();
        if ui.get_busy() {
            return;
        }
        let series = ui.get_is_series();
        let Some(id) = state(|s| {
            if i < 0 {
                let d = if series {
                    &s.episodes.source
                } else {
                    &s.detail
                };
                Some(text(d, "Id")).filter(|id| !id.is_empty())
            } else {
                s.continuing.get(i as usize).map(|it| text(it, "Id"))
            }
        }) else {
            return;
        };
        let op = if played { "mark-played" } else { "hide-resume" };
        ui.set_resume_menu(-1);
        dispatch(&ui, json!({"op":op,"id":id}), move |ui, _| {
            let (changed, episode, removed) = state(|s| {
                if s.recent_stop.as_ref().is_some_and(|stop| stop.item == id) {
                    s.recent_stop = None;
                }
                remove_resume(&mut s.detail, &id, played);
                remove_resume(&mut s.episodes.source, &id, played);
                for row in &mut s.rows {
                    remove_resume(row, &id, played);
                }
                for parent in &mut s.parents {
                    remove_resume(&mut parent.item, &id, played);
                }
                let target = if series {
                    &s.episodes.source
                } else {
                    &s.detail
                };
                let changed = i < 0 && target["Id"] == id;
                let episode = s
                    .episodes
                    .rows
                    .iter_mut()
                    .enumerate()
                    .find(|(_, r)| r["Id"] == id)
                    .map(|(j, row)| {
                        remove_resume(row, &id, played);
                        (j, row.clone())
                    });
                let removed = s.continuing.iter().position(|r| r["Id"] == id);
                if let Some(index) = removed {
                    s.continuing.remove(index);
                }
                (changed, episode, removed)
            });
            if let Some(index) = removed {
                let model = ui.get_continuing();
                let mut cards: Vec<_> = model.iter().collect();
                if index < cards.len() {
                    cards.remove(index);
                }
                ui.set_continuing(Rc::new(VecModel::from(cards)).into());
                ui.set_resume_index(-1);
                ui.set_shelf_pos(
                    ui.get_shelf_pos()
                        .min((model.row_count() as i32 - 2).max(0)),
                );
            }
            refresh_cards(ui, &id);
            if let Some((j, row)) = episode {
                episodes::update_card(ui, j, &row);
            }
            if changed {
                ui.set_removable(false);
                if played {
                    ui.set_watched(true);
                }
                ui.set_local_resume("".into());
                ui.set_progress(0.);
                ui.set_resume("".into());
                ui.set_has_run(false);
                ui.set_timeline("".into());
                ui.set_status(
                    if played {
                        "已标记为看过"
                    } else {
                        "已从继续观看移除"
                    }
                    .into(),
                );
            }
            library::sync(ui, false);
            load_continue(ui)
        });
    });
    let w = ui.as_weak();
    ui.on_slide_to(move |idx| art::slide(&w.unwrap(), idx));
    let w = ui.as_weak();
    ui.on_pick_library(move |index| open_library(&w.unwrap(), index));
    let w = ui.as_weak();
    ui.on_quick_play(move |i| select(&w.unwrap(), i as usize, false, true));
    let w = ui.as_weak();
    ui.on_select_version(move |i| {
        let ui = w.unwrap();
        if !ui.get_playing() && !ui.get_detail_preview() {
            set_tracks(&ui, i)
        }
    });
    ui.on_choose_track(move |sub, i| {
        if let Some(id) = state(|s| {
            if sub { &s.subs } else { &s.audio }
                .get(i as usize)
                .copied()
        }) {
            send(if sub {
                Control::Subtitle(id)
            } else {
                Control::Audio(id)
            })
        }
    });
    let w = ui.as_weak();
    ui.on_local_play(move || launch_at(&w.unwrap(), true, true));
    let w = ui.as_weak();
    ui.on_play(move |resume| launch(&w.unwrap(), resume));
    let w = ui.as_weak();
    ui.on_control(move |kind| {
        let jump = w.unwrap().get_jump_seconds();
        send(match kind.as_str() {
            "pause" => Control::Toggle,
            "fwd" => Control::Jump(jump),
            "rew" => Control::Jump(-jump),
            _ => Control::Stop,
        })
    });
    let w = ui.as_weak();
    ui.window().on_close_requested(move || {
        let ui = w.unwrap();
        #[cfg(windows)]
        if !CLOSING.with(|c| c.get()) && crate::notifications::hide(&ui) {
            return slint::CloseRequestResponse::KeepWindowShown;
        }
        if ui.get_playing() {
            send(Control::Stop);
            ui.set_status("正在结束播放并保存记录…".into());
            CLOSING.with(|c| c.set(true));
            slint::CloseRequestResponse::KeepWindowShown
        } else {
            slint::CloseRequestResponse::HideWindow
        }
    });
    ui.show()?;
    // winit creates the native window when the event loop resumes. At show()
    // there may be no HWND yet.
    #[cfg(windows)]
    let _ = ui.as_weak().upgrade_in_event_loop(|ui| {
        crate::frame::attach(&ui);
        let enabled =
            net::request(json!({"op":"window-options"})).map_or(true, |v| v["ExitOnClose"] != true);
        crate::notifications::configure(&ui, enabled);
    });
    #[cfg(windows)]
    let _alerts = {
        let timer = slint::Timer::default();
        let w = ui.as_weak();
        // The timer is local. The engine checks the account's persisted
        // two-hour deadline before any HTTP request.
        timer.start(
            slint::TimerMode::Repeated,
            std::time::Duration::from_secs(600),
            move || {
                if let Some(u) = w.upgrade() {
                    library::scheduled(&u);
                }
            },
        );
        timer
    };
    let result = slint::run_event_loop();
    #[cfg(windows)]
    crate::notifications::shutdown();
    result
}
#[cfg(windows)]
pub(crate) fn exit_tray(ui: &WindowUI) {
    if ui.get_playing() {
        if !CLOSING.with(|c| c.replace(true)) {
            send(Control::Stop);
        }
    } else {
        let _ = slint::quit_event_loop();
    }
}
thread_local! {static CLOSING:std::cell::Cell<bool>=const {std::cell::Cell::new(false)};}

#[cfg(test)]
mod chapter_source_tests {
    use super::*;

    #[test]
    fn removed_resume_cannot_leak_from_a_card_local_progress_or_a_stale_detail() {
        let mut row = json!({"Id":"a","LocalPositionTicks":123,"RunTimeTicks":500,"UserData":{"PlaybackPositionTicks":111,"IsFavorite":true}});
        let stale = row.clone();
        remove_resume(&mut row, "b", false);
        assert_eq!(row, stale);
        remove_resume(&mut row, "a", false);
        assert_eq!(resume_position(&row, &stale), 0);
        assert_eq!(resume_position(&stale, &row), 0);
        assert_eq!(position(&row), 0);
        assert_eq!(local_position(&row), 0);
        assert_eq!(card(&row).fraction, 0.);
        assert_eq!(row["UserData"]["IsFavorite"], true);
        assert_ne!(row["UserData"]["Played"], true);
        let mut sample = Sample::default();
        sample.ready_ms = Some(1);
        sample.pos = 6.;
        sample.duration = 30.;
        RecentStop::new(&row, &sample).unwrap().apply(&mut row);
        assert_eq!(position(&row), 60_000_000);
        remove_resume(&mut row, "a", true);
        assert_eq!(position(&row), 0);
        assert_eq!(row["UserData"]["Played"], true);
    }

    #[test]
    fn stopped_playback_survives_stale_detail_for_the_same_item_only() {
        let mut movie = json!({"Id":"a","LocalPositionTicks":100,"RunTimeTicks":20_000_000,"UserData":{"Played":true,"IsFavorite":true}});
        let mut sample = Sample::default();
        sample.pos = 0.375;
        assert!(RecentStop::new(&movie, &sample).is_none());
        sample.ready_ms = Some(80);
        sample.duration = 40.;
        let mut stop = RecentStop::new(&movie, &sample).unwrap();
        stop.apply(&mut movie);
        assert_eq!(position(&movie), 3_750_000);
        assert_eq!(movie["RunTimeTicks"], 400_000_000);
        assert_eq!(movie["LocalPositionTicks"], 0);
        assert_eq!(movie["UserData"]["IsFavorite"], true);
        let mut another = json!({"Id":"b"});
        stop.apply(&mut another);
        assert_eq!(position(&another), 0);
        stop.when -= std::time::Duration::from_secs(31);
        let mut fresh = json!({"Id":"a","UserData":{"PlaybackPositionTicks":123}});
        stop.apply(&mut fresh);
        assert_eq!(position(&fresh), 123);
        sample.pos = 0.;
        assert!(RecentStop::new(&movie, &sample).is_none());
        sample.completed = true;
        RecentStop::new(&movie, &sample).unwrap().apply(&mut movie);
        assert_eq!(position(&movie), 0);
        assert_eq!(movie["UserData"]["Played"], true);
    }

    #[test]
    fn banner_heart_follows_the_show_across_episodes() {
        for n in [1, 2] {
            assert_eq!(
                banner_target(&json!({"Id":n.to_string(),"Type":"Episode","SeriesId":"show"})),
                "show"
            );
        }
        assert_eq!(
            banner_target(&json!({"Id":"movie","Type":"Movie"})),
            "movie"
        );
        assert!(banner_target(&json!({"Id":"ep","Type":"Episode"})).is_empty());
        for row in [
            json!({"Id":"msgo-series-a","Type":"Series"}),
            json!({"Id":"s1","Type":"Season","SeriesId":"msgo-series-a"}),
            json!({"Id":"e1","Type":"Episode","SeriesId":"msgo-series-a"}),
        ] {
            assert!(banner_series(&row));
            assert_eq!(banner_target(&row), "msgo-series-a");
        }
        assert!(!banner_series(&json!({"Id":"movie","Type":"Movie"})));
    }

    #[test]
    fn resume_button_prefers_valid_local_then_server_then_shelf_progress() {
        let row = json!({"UserData":{"PlaybackPositionTicks":80}});
        let mut detail = json!({"RunTimeTicks":120,"UserData":{"PlaybackPositionTicks":90},"LocalPositionTicks":100});
        assert_eq!(resume_position(&detail, &row), 100);
        detail["LocalPositionTicks"] = json!(150);
        assert_eq!(resume_position(&detail, &row), 90);
        detail["UserData"] = Value::Null;
        assert_eq!(resume_position(&detail, &row), 80);
        assert_eq!(resume_position(&detail, &Value::Null), 0);
    }

    #[test]
    fn preferred_version_uses_the_next_items_source_id() {
        let mut d =
            json!({"PreferredSourceId":"new1080","MediaSources":[{"Id":"new4k"},{"Id":"new1080"}]});
        assert_eq!(preferred_source(&d), Some(1));
        d["MediaSources"] = json!([{"Id":"new4k"}]);
        assert_eq!(preferred_source(&d), None);
    }

    #[test]
    fn selected_timeline_stays_with_its_cut() {
        let d = json!({"Id":"one","Chapters":[{"Name":"primary"}]});
        assert_eq!(chapters_for_source(&d, &json!({})), d["Chapters"]);
        assert_eq!(chapters_for_source(&d, &json!({"Chapters":[]})), json!([]));
        assert!(chapters_for_source(&d, &json!({"ItemId":"other"})).is_null());
        assert_eq!(
            chapters_for_source(&d, &json!({"ItemId":"other","Chapters":[{"Name":"cut2"}]}))[0]
                ["Name"],
            "cut2"
        );
    }
}
