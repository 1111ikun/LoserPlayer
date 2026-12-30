use super::*;

const PAGE: usize = 24;

#[derive(Default)]
pub(super) struct Episodes {
    series: String,
    seasons: Vec<Value>,
    pub(super) rows: Vec<Value>,
    focus: Value,
    generation: Arc<AtomicUsize>,
    offset: usize,
    images: [bool; PAGE],
    preferred: Option<usize>,
    pub(super) source: Value,
}

impl Episodes {
    pub(super) fn contains(&self, id: &str) -> bool {
        self.rows.iter().any(|r| r["Id"] == id)
    }
}

pub(super) fn reset(ui: &WindowUI) {
    state(|s| {
        s.episodes.generation.fetch_add(1, Ordering::Relaxed);
        s.episodes = Episodes::default();
    });
    ui.set_series_tracks(false);
    ui.set_suggested_episode(-1);
    ui.set_episode_cards(ModelRc::default());
    ui.set_season_names(ModelRc::default());
    ui.set_season_idx(0);
    ui.set_episode_label("".into());
    ui.set_episode_note("".into());
    ui.set_episode_pos(0);
    ui.set_another_page(false);
    ui.set_earlier_page(false);
    ui.set_episode_loading(false);
    ui.set_episode_error(false);
    ui.set_has_episodes(false);
}

fn choose_season(seasons: &[Value], focus: &Value) -> usize {
    let id = text(focus, "SeasonId");
    let number = focus["ParentIndexNumber"].as_i64();
    seasons
        .iter()
        .position(|it| !id.is_empty() && it["Id"] == id)
        .or_else(|| {
            seasons
                .iter()
                .position(|it| number.is_some() && it["IndexNumber"].as_i64() == number)
        })
        .or_else(|| {
            seasons.iter().position(|it| {
                num(it, "IndexNumber") > 0 && num(&it["UserData"], "UnplayedItemCount") > 0
            })
        })
        .or_else(|| {
            seasons
                .iter()
                .position(|it| num(it, "IndexNumber") > 0 && it["UserData"]["Played"] != true)
        })
        .or_else(|| seasons.iter().position(|it| num(it, "IndexNumber") > 0))
        .unwrap_or(0)
}
fn season_name(it: &Value) -> String {
    let name = text(it, "Name");
    if !name.is_empty() {
        return name;
    }
    match num(it, "IndexNumber") {
        0 => "特别篇".into(),
        n => format!("第 {n} 季"),
    }
}

pub(super) fn start(ui: &WindowUI, meta: &Value, series: &str) {
    // Selecting a card in the current strip keeps the actual page and its artwork.
    // Episode numbers aren't necessarily dense (missing episodes, specials, etc.).
    if meta["Type"] == "Episode"
        && !series.is_empty()
        && state(|s| {
            let ep = &mut s.episodes;
            if ep.series != series {
                return false;
            }
            let Some(i) = ep.rows.iter().position(|r| r["Id"] == meta["Id"]) else {
                return false;
            };
            ui.set_suggested_episode(i as i32);
            let cols = ((ui.window().size().width as f32 / ui.window().scale_factor() * 0.92 + 16.)
                / 230.)
                .floor()
                .clamp(2., 5.) as usize;
            let first = ui.get_episode_pos().max(0) as usize;
            if i < first || i >= first + cols {
                ui.set_episode_pos(i.saturating_sub(1) as i32)
            }
            ep.focus = meta.clone();
            ep.preferred = Some(i);
            true
        })
    {
        return;
    }
    reset(ui);
    if series.is_empty() || !matches!(text(meta, "Type").as_str(), "Series" | "Episode") {
        return;
    }
    ui.set_has_episodes(true);
    ui.set_episode_loading(true);
    ui.set_episode_note("正在加载季…".into());
    let gen = state(|s| {
        s.episodes.series = series.to_string();
        s.episodes.focus = if meta["Type"] == "Episode" {
            meta.clone()
        } else {
            s.continuing
                .iter()
                .find(|it| it["SeriesId"] == series && position(it) > 0)
                .cloned()
                .unwrap_or_default()
        };
        s.episodes.generation.clone()
    });
    let login = state(|s| s.login);
    let weak = ui.as_weak();
    let key = series.to_string();
    thread::spawn(move || {
        let data =
            net::request(json!({"op":"browse","loginID":login,"kind":"detail-seasons","id":key}))
                .unwrap_or_default();
        let mut seasons: Vec<_> = data["Items"]
            .as_array()
            .into_iter()
            .flatten()
            .filter(|x| !text(x, "Id").is_empty())
            .cloned()
            .collect();
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if gen.load(Ordering::Relaxed) != 0 {
                return;
            }
            if seasons.is_empty() {
                // Servers without season objects can still expose /Shows/{id}/Episodes.
                let sid = state(|s| text(&s.episodes.focus, "SeasonId"));
                seasons
                    .push(json!({"Id":sid, "Name":if sid.is_empty() {"全部剧集"}else{"本季剧集"}}));
            }
            ui.set_season_names(strings(seasons.iter().map(season_name).collect()));
            let (idx, offset) = state(|s| {
                let idx = choose_season(&seasons, &s.episodes.focus);
                let n = num(&s.episodes.focus, "IndexNumber").clamp(1, 1_000_000) as usize;
                s.episodes.seasons = seasons;
                (idx, (n - 1) / PAGE * PAGE)
            });
            load_page(&ui, idx, if ui.get_episode_reverse() { 0 } else { offset });
        });
    });
}

fn load_page(ui: &WindowUI, idx: usize, offset: usize) {
    let Some((series, sid, gen)) = state(|s| {
        let ep = &mut s.episodes;
        let sid = text(ep.seasons.get(idx)?, "Id");
        ep.offset = offset;
        ep.images = [false; PAGE];
        ep.rows.clear();
        ep.preferred = None;
        ep.source = Value::Null;
        Some((ep.series.clone(), sid, ep.generation.clone()))
    }) else {
        return;
    };
    let ticket = gen.fetch_add(1, Ordering::Relaxed) + 1;
    ui.set_season_idx(idx as i32);
    if ui.get_is_series() {
        ui.set_series_tracks(false);
        ui.set_resume("".into());
        ui.set_editions(ModelRc::default());
        ui.set_episode_label("".into());
    }
    ui.set_episode_pos(0);
    ui.set_episode_loading(true);
    ui.set_episode_error(false);
    ui.set_episode_note("正在加载剧集…".into());
    ui.set_suggested_episode(-1);
    ui.set_episode_cards(ModelRc::default());
    ui.set_episode_label("".into());
    ui.set_earlier_page(offset > 0);
    ui.set_another_page(false);
    let login = state(|s| s.login);
    let weak = ui.as_weak();
    let reverse = ui.get_episode_reverse();
    thread::spawn(move || {
        let kind = if reverse { "season-reverse" } else { "season" };
        let page = net::request(
            json!({"op":"browse","loginID":login,"kind":kind,"id":sid,"series":series,"offset":offset}),
        );
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if gen.load(Ordering::Relaxed) != ticket {
                return;
            }
            ui.set_episode_loading(false);
            let Ok(mut page) = page else {
                ui.set_episode_note("剧集加载失败".into());
                ui.set_episode_error(true);
                return;
            };
            let total = num(&page, "TotalRecordCount").max(0) as usize;
            let mut rows = page["Items"]
                .as_array_mut()
                .map(std::mem::take)
                .unwrap_or_default();
            apply_recent_progress(&mut rows);
            if rows.is_empty() {
                if offset > 0 && total > 0 && offset >= total {
                    load_page(&ui, idx, (total - 1) / PAGE * PAGE);
                    return;
                }
                ui.set_episode_note("本季暂无可用剧集".into());
                return;
            }
            let end = offset + rows.len();
            ui.set_episode_note(
                if reverse && total >= end {
                    format!(
                        "{} – {}   /   共 {} 集",
                        total - offset,
                        total - end + 1,
                        total
                    )
                } else if total > 0 && total >= end {
                    format!("{} – {}   /   共 {} 集", offset + 1, end, total)
                } else {
                    format!("{} – {} 集", offset + 1, end)
                }
                .into(),
            );
            ui.set_another_page(end < total || total == 0 && rows.len() == PAGE);
            let focus = state(|s| text(&s.episodes.focus, "Id"));
            let chosen = rows
                .iter()
                .position(|r| r["Id"] == focus)
                .or_else(|| rows.iter().position(|r| position(r) > 0))
                .or_else(|| rows.iter().position(|r| r["UserData"]["Played"] != true))
                .unwrap_or(0);
            let number = |i: usize| {
                let n = num(&rows[i], "IndexNumber");
                if n > 0 {
                    n as usize
                } else if reverse && total >= end {
                    total - offset - i
                } else {
                    offset + i + 1
                }
            };
            let show_choice = ui.get_is_series() || rows[chosen]["Id"] == focus;
            ui.set_suggested_episode(if show_choice { chosen as i32 } else { -1 });
            ui.set_episode_label(episode_label(&rows[chosen], number(chosen)).into());
            let cards: Vec<_> = rows
                .iter()
                .enumerate()
                .map(|(i, it)| {
                    let mut c = card(it);
                    let title = text(it, "Name");
                    let n = number(i);
                    c.number = n as i32;
                    c.title = if title.is_empty()
                        || title == format!("第{n}集")
                        || title == format!("第 {n} 集")
                    {
                        format!("第 {n} 集")
                    } else {
                        format!("第 {n} 集    {title}")
                    }
                    .into();
                    c.info = episode_info(it).into();
                    c.badge = if it["UserData"]["Played"] == true {
                        "✓".into()
                    } else {
                        "".into()
                    };
                    c
                })
                .collect();
            ui.set_episode_cards(Rc::new(VecModel::from(cards)).into());
            let first = if reverse { 0 } else { chosen.saturating_sub(1) };
            ui.set_episode_pos(first as i32);
            state(|s| {
                s.episodes.rows = rows;
                s.episodes.preferred = Some(chosen);
            });
            let cols =
                (ui.window().size().width as f32 / ui.window().scale_factor() / 238.) as usize;
            load_images(&ui, first, cols.max(2));
            if ui.get_is_series() {
                load_selected_source(&ui, chosen)
            }
        });
    });
}

// Keep series artwork and metadata on screen while loading source choices
// for the suggested episode. A season change invalidates the request.
fn load_selected_source(ui: &WindowUI, chosen: usize) {
    let Some((episode, login, gen)) = state(|s| {
        let ep = &s.episodes;
        Some((
            text(ep.rows.get(chosen)?, "Id"),
            s.login,
            ep.generation.clone(),
        ))
    }) else {
        return;
    };
    let ticket = gen.load(Ordering::Relaxed);
    let weak = ui.as_weak();
    thread::spawn(move || {
        let Ok(mut detail) = net::request(json!({"op":"detail","id":episode,"loginID":login}))
        else {
            return;
        };
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if gen.load(Ordering::Relaxed) != ticket
                || !ui.get_is_series()
                || !ui.get_drawer()
                || ui.get_detail_preview()
                || detail["Id"] != episode
                || detail["Type"] != "Episode"
                || !state(|s| {
                    s.login == login
                        && s.detail["Id"] == s.episodes.series
                        && s.episodes.preferred == Some(chosen)
                })
            {
                return;
            }
            apply_recent_progress(std::slice::from_mut(&mut detail));
            let Some(srcs) = detail["MediaSources"].as_array().filter(|v| !v.is_empty()) else {
                return;
            };
            library::detail(&ui, &detail);
            watch_state(&ui, &detail);
            update_card(&ui, chosen, &detail);
            ui.set_versions(strings(source_names(srcs)));
            let index = preferred_source(&detail).unwrap_or_default() as i32;
            ui.set_version_idx(index);
            state(|s| s.episodes.source = detail);
            set_tracks(&ui, index);
            ui.set_series_tracks(true);
        });
    });
}

#[cfg(windows)]
pub(super) fn restore_images(ui: &WindowUI) {
    state(|s| s.episodes.images.fill(false));
    let cols = (ui.window().size().width as f32 / ui.window().scale_factor() / 238.) as usize;
    load_images(ui, ui.get_episode_pos().max(0) as usize, cols.max(2));
}

fn load_images(ui: &WindowUI, chosen: usize, cols: usize) {
    let count = ui.get_episode_cards().row_count();
    let first = chosen.min(count.saturating_sub(cols));
    for i in first..count.min(first + cols + 2) {
        let Some((it, guard)) = state(|s| {
            let ep = &mut s.episodes;
            let it = ep.rows.get(i)?;
            if std::mem::replace(ep.images.get_mut(i)?, true) {
                return None;
            }
            Some((it.clone(), ep.generation.clone()))
        }) else {
            continue;
        };
        let ticket = guard.load(Ordering::Relaxed);
        art::request(
            ui,
            &it,
            3,
            if i < first + cols { 0 } else { 2 },
            move || guard.load(Ordering::Relaxed) == ticket,
            move |ui, img| {
                let Some(img) = img else { return };
                let cards = ui.get_episode_cards();
                if let Some(mut c) = cards.row_data(i) {
                    c.art = img;
                    c.has_art = true;
                    cards.set_row_data(i, c);
                }
            },
        );
    }
}
fn episode_label(row: &Value, number: usize) -> String {
    let action = if position(row) > 0 {
        "继续播放"
    } else {
        "播放"
    };
    let season = num(row, "ParentIndexNumber");
    if season > 0 {
        format!("{action}    S{season} E{number}")
    } else {
        format!("{action}    第 {number} 集")
    }
}

fn episode_info(it: &Value) -> String {
    let mut parts = Vec::new();
    if it["UserData"]["Played"] == true {
        parts.push("已观看".to_string())
    } else if position(it) > 0 {
        parts.push("继续观看".to_string())
    }
    let mins = num(it, "RunTimeTicks") / 600_000_000;
    if mins > 0 {
        parts.push(format!("{mins} 分钟"))
    }
    if parts.is_empty() {
        parts.push("查看详情".to_string())
    }
    parts.join("  ·  ")
}

pub(super) fn refresh_progress(ui: &WindowUI) {
    let Some((i, row)) = state(|s| {
        let (i, row) = s
            .episodes
            .rows
            .iter_mut()
            .enumerate()
            .find(|(_, r)| r["Id"] == s.detail["Id"])?;
        row["UserData"] = s.detail["UserData"].clone();
        if num(&s.detail, "RunTimeTicks") > 0 {
            row["RunTimeTicks"] = s.detail["RunTimeTicks"].clone();
        }
        Some((i, row.clone()))
    }) else {
        return;
    };
    update_card(ui, i, &row);
}

pub(super) fn update_card(ui: &WindowUI, i: usize, row: &Value) {
    let cards = ui.get_episode_cards();
    if let Some(mut existing) = cards.row_data(i) {
        let updated = card(row);
        if ui.get_is_series() && ui.get_suggested_episode() == i as i32 {
            ui.set_episode_label(episode_label(row, existing.number as usize).into());
            ui.set_resume(updated.elapsed.clone());
        }
        existing.elapsed = updated.elapsed;
        existing.badge = if row["UserData"]["Played"] == true {
            "✓".into()
        } else {
            "".into()
        };
        existing.fraction = updated.fraction;
        existing.info = episode_info(row).into();
        cards.set_row_data(i, existing);
    }
}

pub(super) fn after_batch(ui: &WindowUI, result: &Value) {
    let next = &result["Next"];
    if next.is_null() {
        refresh_page(ui);
        return;
    }
    if !ui.get_is_series() {
        // A click on an episode card opens its own detail page. Refresh
        // the strip as well so the new watched indicators aren't stale.
        let mut target = next.clone();
        state(|s| target["SeriesName"] = s.detail["SeriesName"].clone());
        reset(ui);
        open_item(ui, target, Page::default());
        return;
    }
    let idx = state(|s| {
        let ep = &mut s.episodes;
        ep.focus = next.clone();
        choose_season(&ep.seasons, next)
    });
    let index = num(result, "NextIndex");
    let pos = if ui.get_episode_reverse() {
        num(result, "NextCount") - index - 1
    } else {
        index
    };
    load_page(ui, idx, pos.max(0) as usize / PAGE * PAGE);
}

pub(super) fn refresh_page(ui: &WindowUI) {
    let offset = state(|s| s.episodes.offset);
    if !ui.get_is_series() {
        let it = state(|s| s.detail.clone());
        open_item(ui, it, Page::default());
    } else {
        load_page(ui, ui.get_season_idx().max(0) as usize, offset);
    }
}
pub(super) fn init(ui: &WindowUI) {
    let w = ui.as_weak();
    ui.on_episode_visible(move |start, cols| {
        load_images(&w.unwrap(), start.max(0) as usize, cols.max(2) as usize);
    });
    let w = ui.as_weak();
    ui.on_select_season(move |idx| {
        let ui = w.unwrap();
        if idx >= 0 {
            load_page(&ui, idx as usize, 0)
        }
    });
    let w = ui.as_weak();
    ui.on_reverse_episodes(move || {
        let ui = w.unwrap();
        if !ui.get_episode_loading() {
            ui.set_episode_reverse(!ui.get_episode_reverse());
            load_page(&ui, ui.get_season_idx().max(0) as usize, 0);
        }
    });
    let w = ui.as_weak();
    ui.on_episode_page(move |direction| {
        let ui = w.unwrap();
        if ui.get_episode_loading() {
            return;
        }
        let offset = state(|s| s.episodes.offset);
        let next = match direction {
            -1 => offset.saturating_sub(PAGE),
            1 => offset + PAGE,
            _ => offset,
        };
        load_page(&ui, ui.get_season_idx() as usize, next);
    });
    let w = ui.as_weak();
    ui.on_open_episode(move |idx, play_now| {
        let ui = w.unwrap();
        // A pending episode preview can be superseded. dispatch() already
        // rejects late metadata, and header() independently guards artwork.
        let preview = ui.get_detail_preview() && ui.get_switching_episode();
        if (ui.get_busy() && !preview) || ui.get_playing() || ui.get_episode_loading() {
            return;
        }
        let item = state(|s| {
            let ep = &s.episodes;
            let index = if idx < 0 { ep.preferred? } else { idx as usize };
            ep.rows.get(index).cloned()
        });
        if let Some(it) = item {
            let previous = ui.get_suggested_episode();
            if idx >= 0 {
                ui.set_suggested_episode(idx);
            }
            if ui.get_is_series()
                && (idx < 0 || idx == previous)
                && ui.get_series_tracks()
                && play_now
            {
                let episode = state(|s| s.episodes.source.clone());
                if episode["Id"] == it["Id"] {
                    let (version, audio, sub) =
                        (ui.get_version_idx(), ui.get_audio_idx(), ui.get_sub_idx());
                    remember_detail(&ui);
                    let resume = position(&episode) > 0;
                    let local = local_position(&episode);
                    render_detail(&ui, episode, it, DetailMode::Open);
                    ui.set_version_idx(version);
                    set_tracks(&ui, version);
                    ui.set_audio_idx(audio);
                    ui.set_sub_idx(sub);
                    if idx == -2 || local <= 0 {
                        launch(&ui, idx != -2 && resume)
                    }
                    return;
                }
            }
            if !preview && state(|s| s.detail["Id"] == it["Id"]) {
                if play_now {
                    launch(&ui, true);
                } else {
                    ui.set_detail_scroll(0.);
                }
            } else {
                if ui.get_is_series() {
                    remember_detail(&ui);
                }
                open_detail(&ui, it, Page::default(), play_now);
            }
        }
    });
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn follows_focus_then_unwatched_regular_season() {
        let seasons = vec![
            json!({"Id":"specials","IndexNumber":0}),
            json!({"Id":"first","IndexNumber":1,"UserData":{"Played":true}}),
            json!({"Id":"second","IndexNumber":2,"UserData":{"UnplayedItemCount":8}}),
        ];
        assert_eq!(choose_season(&seasons, &Value::Null), 2);
        assert_eq!(choose_season(&seasons, &json!({"SeasonId":"first"})), 1);
        assert_eq!(choose_season(&seasons, &json!({"ParentIndexNumber":0})), 0);
        assert_eq!(choose_season(&seasons[..2], &Value::Null), 1);
        assert_eq!(choose_season(&seasons[..1], &Value::Null), 0);
    }
}
