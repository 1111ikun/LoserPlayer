use super::*;
use crate::Shelf;

#[derive(Default)]
pub(super) struct Rails {
    home: Vec<Group>,
    shelves: Rc<VecModel<Shelf>>,
    detail: Vec<Group>,
    libraries: Vec<Value>,
    cursor: usize,
    loading: bool,
    pub(super) fallback: bool,
    revision: Arc<AtomicUsize>,
}
impl Rails {
    pub(super) fn reset_home(&mut self) -> ModelRc<Shelf> {
        self.home.clear();
        self.shelves = Rc::new(VecModel::default());
        self.libraries.clear();
        self.cursor = 0;
        self.loading = false;
        self.fallback = false;
        self.shelves.clone().into()
    }

    // One pending row per request. Both this vector and the UI model follow
    // the order returned by Views, including when replies arrive backwards.
    fn reserve(&mut self, page: Page) {
        self.home.push(Group {
            page,
            rows: Vec::new(),
            queued: 0,
        });
    }

    fn position(&self, id: &str) -> Option<usize> {
        self.home.iter().position(|g| g.page.id == id)
    }

    fn complete(&mut self, id: &str, rows: Vec<Value>) -> Option<usize> {
        let i = self.position(id)?;
        if rows.is_empty() {
            self.home.remove(i);
        } else {
            self.home[i].rows = rows;
        }
        Some(i)
    }
}
struct Group {
    page: Page,
    rows: Vec<Value>,
    queued: usize,
}
pub(super) fn first_shelf() -> Option<Vec<Value>> {
    state(|s| {
        s.rails
            .home
            .first()
            .filter(|g| !g.rows.is_empty())
            .map(|g| g.rows.iter().take(10).cloned().collect())
    })
}
fn model(items: &[Value]) -> ModelRc<Card> {
    Rc::new(VecModel::from(items.iter().map(card).collect::<Vec<_>>())).into()
}
fn detail_group(ui: &WindowUI, page: Page, rows: Vec<Value>, tag: Arc<AtomicUsize>, ticket: usize) {
    if rows.is_empty() {
        return;
    }
    let wide = page.kind == "season";
    let shelf = Shelf {
        title: page.title.clone().into(),
        loading: false,
        cards: model(&rows),
        wide,
        more: !matches!(page.kind.as_str(), "similar" | "cast"),
    };
    let index = state(|s| {
        s.rails.detail.push(Group {
            page,
            rows,
            queued: 0,
        });
        s.rails.detail.len() - 1
    });
    let mut all = ui.get_details().iter().collect::<Vec<_>>();
    all.push(shelf);
    ui.set_details(Rc::new(VecModel::from(all)).into());
    visible_art(ui, true, index, tag, ticket);
}

fn visible_art(ui: &WindowUI, detail: bool, index: usize, tag: Arc<AtomicUsize>, ticket: usize) {
    let width = ui.window().size().width as f32 / ui.window().scale_factor();
    let count = ((if detail { width * 0.92 } else { width - 180. }) / 149.) as usize + 2;
    load_art(ui, detail, index, count, tag, ticket);
}
fn load_art(
    ui: &WindowUI,
    detail: bool,
    index: usize,
    count: usize,
    tag: Arc<AtomicUsize>,
    ticket: usize,
) {
    let Some((mode, first, rows, library)) = state(|s| {
        let groups = if detail {
            &mut s.rails.detail
        } else {
            &mut s.rails.home
        };
        let row = groups.get_mut(index)?;
        let first = row.queued;
        row.queued = count.min(row.rows.len()).max(first);
        let mode = match row.page.kind.as_str() {
            "cast" => 4,
            "season" => 3,
            _ => 0,
        };
        Some((
            mode,
            first,
            row.rows[first..row.queued].to_vec(),
            (!detail).then(|| row.page.id.clone()),
        ))
    }) else {
        return;
    };
    for (i, it) in (first..).zip(rows) {
        let guard = tag.clone();
        let library = library.clone();
        let priority = if detail {
            if mode == 4 {
                2
            } else {
                1
            }
        } else if index == 0 || first > 0 {
            1
        } else {
            3
        };
        art::request(
            ui,
            &it,
            mode,
            priority,
            move || guard.load(Ordering::Relaxed) == ticket,
            move |ui, img| {
                let Some(img) = img else { return };
                let dest = if detail {
                    ui.get_details()
                } else {
                    ui.get_shelves()
                };
                // Empty or failed shelves above this one may have been
                // removed since the image request was queued.
                let target = match library {
                    Some(id) => state(|s| s.rails.position(&id)),
                    None => Some(index),
                };
                if let Some(s) = target.and_then(|i| dest.row_data(i)) {
                    if let Some(mut c) = s.cards.row_data(i) {
                        c.art = img;
                        c.has_art = true;
                        s.cards.set_row_data(i, c);
                    }
                }
            },
        );
    }
}
fn rows(v: &Value, n: usize) -> Vec<Value> {
    v["Items"]
        .as_array()
        .into_iter()
        .flatten()
        .take(n)
        .cloned()
        .collect()
}
pub(super) fn reset(ui: &WindowUI) {
    if ui.get_dialog() == "synopsis" {
        ui.set_dialog("".into());
    }
    ui.set_detail_preview(false);
    episodes::reset(ui);
    state(|s| {
        s.rails.revision.fetch_add(1, Ordering::Relaxed);
        s.rails = Rails::default();
    });
    ui.set_shelves(ModelRc::default());
    ui.set_details(ModelRc::default());
    ui.set_backdrop(Image::default());
    ui.set_can_play(false);
}
pub(super) fn libraries(ui: &WindowUI) {
    let login = state(|s| s.login);
    let weak = ui.as_weak();
    let gen = state(|s| s.epoch.clone());
    let ticket = gen.load(Ordering::Relaxed);
    thread::spawn(move || {
        let v = net::request(json!({"op":"home-sections","loginID":login})).unwrap_or_default();
        let mut seen = std::collections::HashSet::new();
        let libs = rows(&v, usize::MAX)
            .into_iter()
            .filter(|v| {
                let id = text(v, "Id");
                !id.is_empty()
                    && matches!(
                        text(v, "Type").as_str(),
                        "UserView" | "CollectionFolder" | "Folder"
                    )
                    && !matches!(
                        text(v, "CollectionType").as_str(),
                        "music" | "books" | "playlists" | "photos"
                    )
                    && seen.insert(id)
            })
            .collect();
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if gen.load(Ordering::Relaxed) != ticket {
                return;
            }
            let was_hidden = ui.get_no_banner();
            ui.set_no_banner(v["Home"]["NoBanner"] == true);
            if was_hidden && !ui.get_no_banner() && ui.get_cards().row_count() > 0 {
                art::prepare_slides(&ui);
            }
            let no_resume = v["Home"]["NoResume"] == true;
            if ui.get_no_resume() != no_resume {
                ui.set_no_resume(no_resume);
                library::dedup(&ui);
            }
            state(|s| s.rails.libraries = libs);
            next_libs(&ui);
        });
    });
}
fn next_libs(ui: &WindowUI) {
    let fallback = state(|s| {
        s.rails.cursor >= s.rails.libraries.len()
            && s.rails.home.is_empty()
            && !s.rails.loading
            && !s.rails.fallback
    });
    if fallback && ui.get_tab() == "latest" {
        let items = state(|s| {
            s.rails.fallback = true;
            s.rows.clone()
        });
        art::posters(ui, &items, 0);
        return;
    }
    if ui.get_tab() != "latest" || ui.get_playing() || ui.get_drawer() {
        return;
    }
    let Some((gen, batch, shelves, login)) = state(|s| {
        let r = &mut s.rails;
        if r.loading
            || r.cursor >= r.libraries.len()
            || (r.home.len() >= 2
                && -ui.get_scroll() + ui.window().size().height as f32 / ui.window().scale_factor()
                    < (r.home.len() as f32) * 300.)
        {
            return None;
        }
        let end = (r.cursor + 2).min(r.libraries.len());
        let batch = r.libraries[r.cursor..end]
            .iter()
            .map(|lib| Page {
                kind: "library".into(),
                title: format!("最近添加 · {}", text(lib, "Name")),
                id: text(lib, "Id"),
                ..Page::default()
            })
            .collect::<Vec<_>>();
        r.cursor = end;
        r.loading = true;
        for page in &batch {
            r.reserve(page.clone())
        }
        Some((s.epoch.clone(), batch, r.shelves.clone(), s.login))
    }) else {
        return;
    };
    let ticket = gen.load(Ordering::Relaxed);
    let weak = ui.as_weak();
    for page in &batch {
        shelves.push(Shelf {
            title: page.title.clone().into(),
            loading: true,
            ..Default::default()
        });
    }
    thread::spawn(move || {
        let (tx, rx) = mpsc::channel();
        for page in batch {
            let send = tx.clone();
            thread::spawn(move || {
                let reply = net::request(
                    json!({"op":"browse","kind":"shelf","loginID":login,"id":page.id}),
                );
                let items = reply.map(|v| rows(&v, 12)).unwrap_or_default();
                let _ = send.send((page, items));
            });
        }
        drop(tx);
        for (page, items) in rx {
            if gen.load(Ordering::Relaxed) != ticket {
                return;
            }
            let guard = gen.clone();
            let _ = weak.upgrade_in_event_loop(move |ui| {
                if guard.load(Ordering::Relaxed) != ticket {
                    return;
                }
                let ready = !items.is_empty();
                let cards = model(&items);
                let Some((index, shelves)) = state(|s| {
                    let i = s.rails.complete(&page.id, items)?;
                    Some((i, s.rails.shelves.clone()))
                }) else {
                    return;
                };
                if ready {
                    shelves.set_row_data(
                        index,
                        Shelf {
                            title: page.title.into(),
                            cards,
                            more: true,
                            ..Default::default()
                        },
                    );
                    visible_art(&ui, false, index, guard, ticket);
                } else {
                    shelves.remove(index);
                }
                // Only seed the banner from the first server-ordered shelf.
                if ui.get_cards().row_count() == 0 {
                    if let Some(items) = first_shelf() {
                        show_banners(&ui, items);
                    }
                }
            });
        }
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if gen.load(Ordering::Relaxed) == ticket {
                state(|s| s.rails.loading = false);
                if state(|s| s.rails.home.len()) < 2 || ui.get_scroll() < -40. {
                    next_libs(&ui);
                }
            }
        });
    });
}

pub(super) fn warm(ui: &WindowUI, id: String) {
    if ui.get_in_tray()
        || id.is_empty()
        || ui.get_busy()
        || ui.get_playing()
        || !ui.get_dialog().is_empty()
    {
        return;
    }
    let login = state(|s| s.login);
    thread::spawn(move || {
        let _ = net::request(json!({"op":"warm-detail","loginID":login,"id":id}));
    });
}

pub(super) fn preview(ui: &WindowUI, it: &Value, autoplay: bool) {
    if ui.get_dialog() == "synopsis" {
        ui.set_dialog("".into());
    }
    ui.set_switching_episode(
        it["Type"] == "Episode" && state(|s| s.episodes.contains(&text(it, "Id"))),
    );
    ui.set_detail_preview(true);
    ui.set_queued_play(autoplay);
    state(|s| s.queued_at = autoplay.then(std::time::Instant::now));
    ui.set_is_series(it["Type"] == "Series");
    ui.set_has_run(false);
    ui.set_selection(card(it).title);
    ui.set_credits("".into());
    ui.set_editions(ModelRc::default());
    ui.set_series_tracks(false);
    ui.set_can_play(true);
    ui.set_detail_scroll(0.);
    ui.set_backdrop(Image::default());
    state(|s| s.detail = it.clone());
    library::detail(ui, it);
    header(ui, it);
    ui.set_drawer(true);
}

// Compact card copy is for the preview only. Keep paragraphs and
// punctuation from the detail endpoint for full-text reading.
fn overview(meta: &Value) -> String {
    meta["Overview"]
        .as_str()
        .unwrap_or_default()
        .trim()
        .replace("\r\n", "\n")
        .replace('\r', "\n")
}

fn header(ui: &WindowUI, meta: &Value) -> (Arc<AtomicUsize>, usize) {
    let summary = card(meta);
    ui.set_media(summary.clone());
    ui.set_description(overview(meta).into());
    ui.set_progress(summary.fraction);
    ui.set_timeline(summary.elapsed);
    let pending = state(|s| s.pending_favorites.get(&text(meta, "Id")).copied());
    ui.set_favorite_pending(pending.is_some());
    ui.set_favorite(pending.unwrap_or(meta["UserData"]["IsFavorite"] == true));
    ui.set_original(
        if meta["Type"] == "Episode" {
            text(meta, "Name")
        } else {
            text(meta, "OriginalTitle")
        }
        .into(),
    );
    ui.set_details(ModelRc::default());
    let gen = state(|s| {
        s.rails.detail.clear();
        s.rails.revision.clone()
    });
    let ticket = gen.fetch_add(1, Ordering::Relaxed) + 1;
    header_images(ui, meta, &gen, ticket);
    (gen, ticket)
}

fn header_images(ui: &WindowUI, meta: &Value, gen: &Arc<AtomicUsize>, ticket: usize) {
    ui.set_detail_logo(Image::default());
    let photo = if meta["Type"] == "Episode" { 6 } else { 2 };
    ui.set_backdrop(Image::default());
    for mode in [photo, 5] {
        let guard = gen.clone();
        art::request(
            ui,
            meta,
            mode,
            0,
            move || guard.load(Ordering::Relaxed) == ticket,
            move |ui, img| {
                if let Some(img) = img {
                    if mode == 5 {
                        ui.set_detail_logo(img)
                    } else {
                        ui.set_backdrop(img)
                    }
                }
            },
        );
    }
}

// Restore only the shelf prefixes that had been exposed. Their horizontal
// offsets and the scroll view itself remain in place while hidden.
#[cfg(windows)]
pub(super) fn restore_images(ui: &WindowUI) {
    let (gen, item) = state(|s| (s.rails.revision.clone(), s.detail.clone()));
    if ui.get_can_play() && !text(&item, "Id").is_empty() {
        header_images(ui, &item, &gen, gen.load(Ordering::Relaxed));
    }
    for detail in [true, false] {
        let (tag, counts) = state(|s| {
            let (tag, groups) = if detail {
                (s.rails.revision.clone(), &mut s.rails.detail)
            } else {
                (s.epoch.clone(), &mut s.rails.home)
            };
            (
                tag,
                groups
                    .iter_mut()
                    .map(|r| std::mem::take(&mut r.queued))
                    .collect::<Vec<_>>(),
            )
        });
        let ticket = tag.load(Ordering::Relaxed);
        for (idx, count) in counts.into_iter().enumerate() {
            if count > 0 {
                load_art(ui, detail, idx, count, tag.clone(), ticket);
            }
        }
    }
}

fn cast_cards(detail: &Value) -> Vec<Value> {
    let mut seen = std::collections::HashSet::new();
    detail["People"]
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(|person| {
            let name = person["Name"].as_str()?.trim();
            let id = person["Id"].as_str().unwrap_or("").trim();
            let key = if id.is_empty() {
                ("name", name)
            } else {
                ("id", id)
            };
            if name.is_empty() || !seen.insert(key) {
                return None;
            }
            Some(
                json!({"Type":"Person","Name":name,"Role":person["Role"],"Id":id,
            "ImageTags":{"Primary":person["PrimaryImageTag"]}}),
            )
        })
        .take(24)
        .collect()
}

pub(super) fn show(ui: &WindowUI, v: &Value, old: &Value) {
    let mut meta = v.clone();
    for k in [
        "ImageTags",
        "ParentLogoItemId",
        "ParentLogoImageTag",
        "PrimaryImageTag",
        "PrimaryImageItemId",
        "BackdropImageTags",
        "ParentBackdropImageTags",
        "SeriesId",
        "SeasonId",
        "ParentBackdropItemId",
        "SeriesPrimaryImageTag",
        "ProductionYear",
        "Overview",
        "Genres",
        "CommunityRating",
    ] {
        if meta[k].is_null() || meta[k] == "" || meta[k] == 0 {
            meta[k] = old[k].clone();
        }
    }
    if meta["Type"] == "Episode" && old["Id"] == meta["Id"] {
        for key in ["Primary", "Thumb", "Logo"] {
            if text(&meta["ImageTags"], key).is_empty() && !text(&old["ImageTags"], key).is_empty()
            {
                meta["ImageTags"][key] = old["ImageTags"][key].clone();
            }
        }
        if meta["BackdropImageTags"][0].is_null() {
            meta["BackdropImageTags"] = old["BackdropImageTags"].clone();
        }
    }
    let (gen, ticket) = header(ui, &meta);
    ui.set_detail_preview(false);
    let cast = cast_cards(v);
    ui.set_credits(
        if cast.is_empty() {
            String::new()
        } else {
            format!(
                "演职人员    {}",
                cast.iter()
                    .take(5)
                    .map(|p| text(p, "Name"))
                    .collect::<Vec<_>>()
                    .join("   /   ")
            )
        }
        .into(),
    );
    let id = text(v, "Id");
    let is_series = v["Type"] == "Series";
    let series = if is_series {
        id.clone()
    } else {
        text(&meta, "SeriesId")
    };
    episodes::start(ui, &meta, &series);
    detail_group(
        ui,
        Page {
            kind: "cast".into(),
            title: "演员与工作人员".into(),
            ..Default::default()
        },
        cast,
        gen.clone(),
        ticket,
    );
    let login = state(|s| s.login);
    let weak = ui.as_weak();
    thread::spawn(move || {
        let emit = |p: Page, items: Vec<Value>| {
            let tag = gen.clone();
            let _ = weak.upgrade_in_event_loop(move |ui| {
                if tag.load(Ordering::Relaxed) == ticket {
                    detail_group(&ui, p, items, tag, ticket)
                }
            });
        };
        let key = if !series.is_empty() { series } else { id };
        if let Ok(v) =
            net::request(json!({"op":"browse","kind":"similar","loginID":login,"id":key}))
        {
            emit(
                Page {
                    kind: "similar".into(),
                    title: "更多类似".into(),
                    ..Default::default()
                },
                rows(&v, 12)
                    .into_iter()
                    .filter(|it| it["Id"] != key)
                    .collect(),
            );
        }
    });
}

pub(super) fn init(ui: &WindowUI) {
    let w = ui.as_weak();
    ui.global::<crate::Preview>()
        .on_warm(move |id| warm(&w.unwrap(), id.to_string()));
    let w = ui.as_weak();
    ui.on_queue_start(|| state(|s| s.queued_at = Some(std::time::Instant::now())));
    ui.on_close_detail(move || {
        let ui = w.unwrap();
        if ui.get_detail_preview() {
            state(|s| {
                s.queued_at = None;
                s.nav_request.fetch_add(1, Ordering::Relaxed);
                s.rails.revision.fetch_add(1, Ordering::Relaxed);
                s.loading = false;
            });
            ui.set_status("".into());
            ui.set_busy(false);
            ui.set_detail_preview(false);
            ui.set_can_play(false);
            ui.set_queued_play(false);
        }
        if !ui.get_playing() {
            if let Some(point) = state(|s| s.parents.pop()) {
                restore_point(&ui, point);
                return;
            }
        }
        ui.set_drawer(false);
        if ui.get_tab() == "latest" {
            next_libs(&ui);
        }
    });
    let w = ui.as_weak();
    ui.on_detail_visible(move |detail, i, end| {
        let tag = state(|s| {
            if detail {
                s.rails.revision.clone()
            } else {
                s.epoch.clone()
            }
        });
        let ticket = tag.load(Ordering::Relaxed);
        load_art(
            &w.unwrap(),
            detail,
            i as usize,
            end.max(0) as usize + 2,
            tag,
            ticket,
        );
    });
    let w = ui.as_weak();
    ui.on_load_shelves(move || next_libs(&w.unwrap()));
    let w = ui.as_weak();
    ui.on_open_row(move |detail, i, j| {
        let ui = w.unwrap();
        if ui.get_busy() || ui.get_playing() {
            return;
        }
        let Some((page, item)) = state(|s| {
            let groups = if detail {
                &s.rails.detail
            } else {
                &s.rails.home
            };
            groups
                .get(i as usize)
                .map(|g| (g.page.clone(), g.rows.get(j as usize).cloned()))
        }) else {
            return;
        };
        if j < 0 {
            load(&ui, page, "push");
        } else if let Some(it) = item {
            if !detail {
                state(|s| s.parents.clear());
            } else if it["Type"] != "Person" {
                // A person opens a grid. load() already saves the current detail.
                remember_detail(&ui);
            }
            open_item(&ui, it, page);
        }
    });
    let w = ui.as_weak();
    ui.on_toggle_fav(move || {
        let ui = w.unwrap();
        let id = state(|s| text(&s.detail, "Id"));
        set_favorite(&ui, id, !ui.get_favorite());
    });
    let w = ui.as_weak();
    ui.on_like_slide(move |idx| {
        let ui = w.unwrap();
        let cards = ui.get_cards();
        let index = idx.max(0) as usize;
        if let Some(mut row) = cards.row_data(index) {
            let id = row.favorite_id.to_string();
            if row.banner_ready {
                set_favorite(&ui, id, !row.banner_liked);
            } else if !row.banner_loading {
                let (login, revision) = state(|s| (s.login, s.banner_revision));
                row.banner_loading = true;
                cards.set_row_data(index, row);
                refresh_banner_hearts(&ui, login, revision, vec![id], true);
            }
        }
    });
}

fn show_favorite(ui: &WindowUI, id: &str, on: bool, pending: bool) {
    let (selected, idx) = state(|s| {
        let selected = s.detail["Id"] == id;
        if selected && !pending {
            s.detail["UserData"]["IsFavorite"] = json!(on);
        }
        let idx = s.rows.iter().position(|row| row["Id"] == id);
        if let Some(i) = idx {
            if !pending {
                s.rows[i]["UserData"]["IsFavorite"] = json!(on);
            }
        }
        (selected, idx)
    });
    if selected {
        ui.set_favorite_pending(pending);
        ui.set_favorite(on);
    }
    let cards = ui.get_cards();
    for i in 0..cards.row_count().min(5) {
        if let Some(mut row) = cards.row_data(i).filter(|r| r.favorite_id == id) {
            row.banner_liked = on;
            row.banner_loading = false;
            row.banner_ready = true;
            cards.set_row_data(i, row);
        }
    }
    if let Some(i) = idx {
        if let Some(mut row) = cards.row_data(i) {
            row.liked = on;
            cards.set_row_data(i, row);
        }
    }
}

fn set_favorite(ui: &WindowUI, id: String, on: bool) {
    if ui.get_busy() || id.is_empty() || state(|s| s.pending_favorites.contains_key(&id)) {
        return;
    }
    let login = state(|s| {
        s.pending_favorites.insert(id.clone(), on);
        s.banner_edits.insert(id.clone());
        s.login
    });
    show_favorite(ui, &id, on, true);
    let weak = ui.as_weak();
    thread::spawn(move || {
        let result =
            net::request(json!({"op":"favorite","loginID":login,"id":id,"offset":if on{1}else{0}}));
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if state(|s| s.login) != login {
                return;
            }
            let confirmed = if result.is_ok() { on } else { !on };
            state(|s| s.pending_favorites.remove(&id));
            show_favorite(&ui, &id, confirmed, false);
            if let Err(e) = result {
                ui.set_status(format!("收藏同步失败，已还原  ·  {e}").into())
            } else {
                refresh_favorites(&ui);
            }
        });
    });
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn cast_keeps_distinct_ids_and_supports_name_only_credits() {
        let credits = cast_cards(&json!({"People":[
            {"Name":"A","Id":"1","Role":"主演"},{"Name":"A","Id":"1"},
            {"Name":"A","Id":"2"},{"Name":"  张三  "},{"Name":"张三"},{"Name":" "}
        ]}));
        assert_eq!(credits.len(), 3);
        assert_eq!(credits[0]["Role"], "主演");
        let person = person_page(&credits[1]);
        assert_eq!(person.kind, "person");
        assert_eq!(person.id, "2");
        assert!(person.search.is_empty());
        let by_name = person_page(&credits[2]);
        assert!(by_name.id.is_empty());
        assert_eq!(by_name.search, "张三");
    }

    #[test]
    fn shelves_ignore_completion_order_and_keep_click_targets() {
        for order in [
            [0, 1, 2],
            [0, 2, 1],
            [1, 0, 2],
            [1, 2, 0],
            [2, 0, 1],
            [2, 1, 0],
        ] {
            let mut rails = Rails::default();
            let ids = ["movies", "empty", "shows"];
            for id in ids {
                rails.reserve(Page {
                    id: id.into(),
                    ..Default::default()
                });
            }
            for index in order {
                let id = ids[index];
                let data = if id == "empty" {
                    Vec::new()
                } else {
                    vec![
                        json!({"Id":format!("{id}-2")}),
                        json!({"Id":format!("{id}-1")}),
                    ]
                };
                let slot = rails.complete(id, data).unwrap();
                if id != "empty" {
                    assert_eq!(rails.position(id), Some(slot));
                }
            }
            assert_eq!(rails.home.len(), 2);
            assert_eq!(rails.position("movies"), Some(0));
            assert_eq!(rails.position("shows"), Some(1));
            assert_eq!(rails.home[0].rows[0]["Id"], "movies-2");
            assert_eq!(rails.home[1].rows[1]["Id"], "shows-1");
            assert_eq!(rails.complete("old-account", Vec::new()), None);
            let _ = rails.reset_home();
            assert!(rails.home.is_empty());
        }
    }

    #[test]
    fn full_synopsis_preserves_all_paragraphs() {
        let many = "这是一段很长的剧情介绍。".repeat(500);
        let v = json!({"Overview":format!("前言\r\n\r\n{many}\n最后一行")});
        assert_eq!(overview(&v), format!("前言\n\n{many}\n最后一行"));
        assert!(overview(&json!({"Overview":" \n\t "})).is_empty());
        assert!(overview(&json!({})).is_empty());
    }
}
