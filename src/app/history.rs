use super::*;
use crate::{HistoryUI, NodeRow, WatchRow};

fn render(ui: &WindowUI, v: Value) {
    let h = ui.global::<HistoryUI>();
    let count = num(&v, "Count");
    let offset = num(&v, "Offset");
    let total = num(&v, "Received");
    h.set_offset(offset as i32);
    h.set_prev(offset > 0);
    h.set_next(offset + 50 < count);
    h.set_pages(format!("第 {} / {} 页", offset / 50 + 1, ((count + 49) / 50).max(1)).into());
    h.set_period(
        format!(
            "{}   ·   最近 {} 天   ·   本账号本月代理 {}{}",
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
                title: text(r, "Title").into(),
                date: text(r, "Date").into(),
                progress: progress.into(),
                complete,
                watched: time(num(r, "WatchedMs") as f64 / 1000.).into(),
                bytes: size(num(r, "Received")).into(),
                reused: size(num(r, "Reused")).into(),
                route: text(r, "Route").replace(" · CF ", "-CF优选 · ").into(),
            }
        })
        .collect::<Vec<_>>();
    h.set_rows(Rc::new(VecModel::from(rows)).into());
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
        let (login, ticket) = state(|s| {
            s.history_request += 1;
            (s.login, s.history_request)
        });
        h.set_busy(true);
        h.set_note("".into());
        let w = ui.as_weak();
        thread::spawn(move || {
            let res = net::request(json!({"op":"history","loginID":login,"offset":offset}));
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
