use super::*;
use crate::{DailyBar, HistoryUI, NodeRow, WatchRow};

fn viewing(ms: i64) -> String {
    let minutes = ms / 60000;
    if minutes >= 60 {
        format!("{} 小时 {} 分", minutes / 60, minutes % 60)
    } else if minutes > 0 {
        format!("{minutes} 分钟")
    } else {
        format!("{} 秒", ms / 1000)
    }
}

fn render(ui: &WindowUI, v: Value) {
    let h = ui.global::<HistoryUI>();
    let count = num(&v, "Count");
    let offset = num(&v, "Offset");
    let total = num(&v, "Received");
    let daily = v["Daily"].as_array().map(Vec::as_slice).unwrap_or_default();
    let peak = daily
        .iter()
        .map(|r| num(r, "WatchedMs"))
        .max()
        .unwrap_or(0)
        .max(1);
    let watched = num(&v, "WatchedMs");
    h.set_watch(viewing(watched).into());
    h.set_average(viewing(watched / daily.len().max(1) as i64).into());
    h.set_keep(num(&v, "Days") as i32);
    h.set_bars(
        Rc::new(VecModel::from(
            daily
                .iter()
                .map(|r| {
                    let ms = num(r, "WatchedMs");
                    DailyBar {
                        day: text(r, "Label").into(),
                        time: viewing(ms).into(),
                        ratio: ms as f32 / peak as f32,
                    }
                })
                .collect::<Vec<_>>(),
        ))
        .into(),
    );
    h.set_offset(offset as i32);
    h.set_prev(offset > 0);
    h.set_next(offset + 20 < count);
    h.set_pages(format!("第 {} / {} 页", offset / 20 + 1, ((count + 19) / 20).max(1)).into());
    h.set_period(
        format!(
            "{}   ·   保留 {} 天   ·   本月代理 {}{}",
            ui.get_account(),
            num(&v, "Days"),
            size(num(&v, "MonthProxy")),
            if num(&v, "QuotaGiB") > 0 {
                format!(" / {} GiB", num(&v, "QuotaGiB"))
            } else {
                String::new()
            }
        )
        .into(),
    );
    h.set_totals(strings(vec![
        count.to_string(),
        time(num(&v, "WatchedMs") as f64 / 1000.),
        size(total),
        size(num(&v, "Proxied")),
        size(num(&v, "Reused")),
    ]));
    let rows = v["Rows"]
        .as_array()
        .into_iter()
        .flatten()
        .map(|r| {
            let complete = r["Completed"] == true;
            let progress = if complete {
                "已播完".to_string()
            } else {
                format!(
                    "{} / {}",
                    time(num(r, "PositionMs") as f64 / 1000.),
                    time(num(r, "DurationMs") as f64 / 1000.)
                )
            };
            WatchRow {
                thumbnail: Default::default(),
                has_art: false,
                ratio: if complete {
                    1.
                } else {
                    (num(r, "PositionMs") as f32 / num(r, "DurationMs").max(1) as f32).clamp(0., 1.)
                },
                title: text(r, "Title").into(),
                date: text(r, "Date").into(),
                progress: progress.into(),
                complete,
                watched: time(num(r, "WatchedMs") as f64 / 1000.).into(),
                bytes: size(num(r, "Received")).into(),
                reused: size(num(r, "Reused")).into(),
                route_name: text(r, "Route").split("  ").next().unwrap_or("").into(),
                route: text(r, "Route").replace(" · CF ", "-CF优选 · ").into(),
            }
        })
        .collect::<Vec<_>>();
    // Image subscribers may be checked while App is already borrowed.
    // Only the current page owns its model; old requests cannot paint a new row.
    let rows = Rc::new(VecModel::from(rows));
    h.set_rows(rows.clone().into());
    for (index, row) in v["Rows"].as_array().into_iter().flatten().enumerate() {
        let id = text(row, "Item");
        if id.is_empty() {
            continue;
        }
        let page = Rc::downgrade(&rows);
        let dest = page.clone();
        super::art::request(
            ui,
            &json!({"Id":id}),
            3,
            1,
            move || page.strong_count() != 0,
            move |_, image| {
                if let (Some(img), Some(rows)) = (image, dest.upgrade()) {
                    if let Some(mut row) = rows.row_data(index) {
                        row.thumbnail = img;
                        row.has_art = true;
                        rows.set_row_data(index, row);
                    }
                }
            },
        );
    }
    let nodes = v["Routes"]
        .as_array()
        .into_iter()
        .flatten()
        .map(|r| {
            let n = num(r, "Bytes");
            let amount = (n as f32 / total.max(1) as f32).clamp(0., 1.);
            NodeRow {
                name: text(r, "Name").replace(" · CF ", "-CF优选 · ").into(),
                kind: if text(r, "Name")
                    .split('（')
                    .next()
                    .is_some_and(|s| s.contains("-CF优选") || s.contains(" · CF "))
                {
                    if r["Proxy"] == true {
                        "代理-CF优选".into()
                    } else {
                        "直连-CF优选".into()
                    }
                } else if r["Proxy"] == true {
                    "代理".into()
                } else {
                    "直连".into()
                },
                bytes: size(n).into(),
                amount,
                share: format!("{:.1}%", amount * 100.).into(),
            }
        })
        .collect::<Vec<_>>();
    h.set_nodes(Rc::new(VecModel::from(nodes)).into());
}
pub(super) fn clear(ui: &WindowUI) {
    let h = ui.global::<HistoryUI>();
    h.set_totals(ModelRc::default());
    h.set_bars(ModelRc::default());
    h.set_days(7);
    h.set_watch("".into());
    h.set_average("".into());
    h.set_rows(ModelRc::default());
    h.set_nodes(ModelRc::default());
    h.set_period("".into());
    h.set_pages("".into());
    h.set_busy(false);
    h.set_prev(false);
    h.set_next(false);
    h.set_offset(0);
}
pub(super) fn init(ui: &WindowUI) {
    let weak = ui.as_weak();
    ui.global::<HistoryUI>().on_load(move |offset| {
        let ui = weak.unwrap();
        let h = ui.global::<HistoryUI>();
        if ui.get_dialog() != "history" {
            clear(&ui);
            ui.set_dialog("history".into());
        }
        if h.get_busy() {
            return;
        }
        let days = h.get_days();
        let (login, ticket) = state(|s| {
            s.history_request += 1;
            (s.login, s.history_request)
        });
        h.set_busy(true);
        h.set_note("".into());
        let w = ui.as_weak();
        thread::spawn(move || {
            let res =
                net::request(json!({"op":"history","loginID":login,"offset":offset,"days":days}));
            let _ = w.upgrade_in_event_loop(move |ui| {
                if !state(|s| s.login == login && s.history_request == ticket) {
                    return;
                }
                let global = ui.global::<HistoryUI>();
                global.set_busy(false);
                match res {
                    Ok(v) => render(&ui, v),
                    Err(e) => global.set_note(e.into()),
                }
            });
        });
    });
}
