use super::*;
use crate::Edition;

fn video(src: &Value) -> Option<&Value> {
    src["MediaStreams"]
        .as_array()?
        .iter()
        .find(|t| t["Type"] == "Video")
}

pub(super) fn quality(v: &Value) -> String {
    let h = num(v, "Height");
    let w = num(v, "Width");
    match (w, h) {
        (7000.., _) | (_, 4000..) => "8K".into(),
        (3500.., _) | (_, 2000..) => "4K".into(),
        (2400.., _) | (_, 1350..) => "1440p".into(),
        (1800.., _) | (_, 1000..) => "1080p".into(),
        (1200.., _) | (_, 700..) => "720p".into(),
        (_, 1..) => format!("{h}p"),
        _ => String::new(),
    }
}

fn edition_rows(item: &Value) -> Vec<Edition> {
    let srcs = item["MediaSources"]
        .as_array()
        .map(Vec::as_slice)
        .unwrap_or_default();
    srcs.iter()
        .zip(source_names(srcs))
        .map(|(src, name)| {
            let mut picture = Vec::new();
            let mut file = Vec::new();
            let mut badge = String::new();
            if let Some(v) = video(src) {
                badge = quality(v);
                picture.push(badge.clone());
                let (w, h) = (num(v, "Width"), num(v, "Height"));
                if w > 0 && h > 0 {
                    picture.push(format!("{w} × {h}"));
                }
                picture.push(text(v, "Codec").to_uppercase());
                if num(v, "BitDepth") > 0 {
                    picture.push(format!("{} bit", num(v, "BitDepth")))
                }
                for key in ["VideoRangeType", "VideoRange"] {
                    let range = text(v, key);
                    if !range.is_empty() && !range.eq_ignore_ascii_case("unknown") {
                        picture.push(range);
                        break;
                    }
                }
                if let Some(fps) = ["AverageFrameRate", "RealFrameRate"].iter().find_map(|k| {
                    v[k].as_f64()
                        .or_else(|| v[k].as_str()?.parse::<f64>().ok())
                        .filter(|f| *f > 0. && f.is_finite())
                }) {
                    picture.push(
                        format!("{fps:.3}")
                            .trim_end_matches('0')
                            .trim_end_matches('.')
                            .to_string()
                            + " fps",
                    );
                }
            }
            picture.retain(|x| !x.is_empty());
            if picture.is_empty() {
                picture.push("暂无视频参数".into())
            }
            let ticks = match num(src, "RunTimeTicks") {
                n if n > 0 => n,
                _ => num(item, "RunTimeTicks"),
            };
            let bytes = num(src, "Size");
            let rate = num(src, "Bitrate");
            file.push(text(src, "Container").to_uppercase());
            if bytes > 0 {
                file.push(size(bytes))
            }
            if ticks > 0 {
                file.push(time(ticks as f64 / 1e7))
            }
            if rate > 0 {
                file.push(format!("{:.1} Mbps", rate as f64 / 1e6))
            } else if ticks > 0 && bytes > 0 {
                file.push(format!("约 {:.1} Mbps", bytes as f64 * 80. / ticks as f64))
            }
            let streams = src["MediaStreams"]
                .as_array()
                .map(Vec::as_slice)
                .unwrap_or_default();
            for (ty, title) in [("Audio", "音轨"), ("Subtitle", "字幕")] {
                let n = streams.iter().filter(|t| t["Type"] == ty).count();
                if n > 0 {
                    file.push(format!("{n} 条{title}"))
                }
            }
            file.retain(|x| !x.is_empty());
            Edition {
                coverage: text(src, "Coverage").into(),
                name: name.into(),
                quality: badge.into(),
                video: picture.join("   ·   ").into(),
                file: file.join("   ·   ").into(),
            }
        })
        .collect()
}

fn merge_metadata(v: &mut Value, fresh: &Value) {
    if fresh["Id"] != v["Id"] || text(v, "Id").is_empty() {
        return;
    }
    for k in [
        "Bitrate",
        "Size",
        "RunTimeTicks",
        "Container",
        "DefaultAudioStreamIndex",
        "DefaultSubtitleStreamIndex",
    ] {
        if !fresh[k].is_null() && fresh[k] != "" && (k.starts_with("Default") || fresh[k] != 0) {
            v[k] = fresh[k].clone()
        }
    }
    let Some(tracks) = fresh["MediaStreams"].as_array().filter(|a| !a.is_empty()) else {
        return;
    };
    let mut merged = tracks.clone();
    for old in v["MediaStreams"].as_array().into_iter().flatten() {
        if let Some(new) = merged.iter_mut().find(|n| {
            n["Type"] == old["Type"] && (n["Index"] == old["Index"] || n["Type"] == "Video")
        }) {
            // A playback response can omit dimensions present on the library item.
            for k in [
                "Width",
                "Height",
                "BitDepth",
                "Codec",
                "VideoRangeType",
                "VideoRange",
                "AverageFrameRate",
                "RealFrameRate",
                "DisplayTitle",
                "Language",
            ] {
                if !old[k].is_null() && (new[k].is_null() || new[k] == 0 || new[k] == "") {
                    new[k] = old[k].clone()
                }
            }
        } else {
            merged.push(old.clone())
        }
    }
    v["MediaStreams"] = Value::Array(merged);
}

fn selected_item(s: &mut App, series: bool) -> &mut Value {
    if series {
        &mut s.episodes.source
    } else {
        &mut s.detail
    }
}

pub(super) fn set_tracks(ui: &WindowUI, index: i32) {
    let series = ui.get_is_series();
    let Some((rows, id, src, missing, login, rev)) = state(|s| {
        s.source_rev = s.source_rev.wrapping_add(1);
        let (login, rev) = (s.login, s.source_rev);
        let it = selected_item(s, series);
        let v = it["MediaSources"]
            .as_array()?
            .get(usize::try_from(index).ok()?)?;
        let missing = video(v).is_none_or(|t| num(t, "Height") == 0)
            || !v["MediaStreams"].as_array().is_some_and(|a| {
                a.iter()
                    .any(|t| t["Type"] == "Audio" || t["Type"] == "Subtitle")
            });
        Some((
            edition_rows(it),
            text(it, "Id"),
            text(v, "Id"),
            missing,
            login,
            rev,
        ))
    }) else {
        return;
    };
    ui.set_version_idx(index);
    ui.set_editions(Rc::new(VecModel::from(rows)).into());
    set_track_options(ui, index);
    if !ui.get_playing() {
        let data = state(|s| selected_item(s, series)["MediaSources"].clone());
        let weak = ui.as_weak();
        let item_id = id.clone();
        thread::spawn(move || {
            let Ok(out) = net::request(
                json!({"op":"coverage","loginID":login,"id":item_id,"text":data.to_string()}),
            ) else {
                return;
            };
            let Some(rows) = out["Items"].as_array() else {
                return;
            };
            let rows = rows.clone();
            let _ = weak.upgrade_in_event_loop(move |ui| {
                if let Some(cards) = state(|s| {
                    if s.login != login || s.source_rev != rev {
                        return None;
                    }
                    let it = selected_item(s, series);
                    if it["Id"] != item_id {
                        return None;
                    }
                    for src in it["MediaSources"].as_array_mut()? {
                        if let Some(info) = rows.iter().find(|r| r["ID"] == src["Id"]) {
                            let mut map = ['·'; 56];
                            for part in info["Runs"].as_array().into_iter().flatten() {
                                let a = (part[0].as_f64().unwrap_or_default() * 56.) as usize;
                                let b =
                                    (part[1].as_f64().unwrap_or_default() * 56.).ceil() as usize;
                                if a < b && b <= 56 {
                                    map[a..b].fill('━');
                                }
                            }
                            src["Coverage"] = json!(format!(
                                "已缓存 {} / {}   ·   文件区间  {}",
                                size(num(info, "Used")),
                                size(num(info, "Size")),
                                map.iter().collect::<String>()
                            ));
                        }
                    }
                    Some(edition_rows(it))
                }) {
                    ui.set_editions(Rc::new(VecModel::from(cards)).into());
                }
            });
        });
    }
    if !missing || src.is_empty() || id.is_empty() || ui.get_playing() {
        return;
    }
    let weak = ui.as_weak();
    thread::spawn(move || {
        let Ok(fresh) =
            net::request(json!({"op":"source-info","loginID":login,"id":id,"source":src}))
        else {
            return;
        };
        if fresh["Id"] != src {
            return;
        }
        let _ = weak.upgrade_in_event_loop(move |ui| {
            if ui.get_detail_preview()
                || !ui.get_drawer()
                || ui.get_is_series() != series
                || ui.get_version_idx() != index
                || ui.get_playing()
            {
                return;
            }
            let Some(rows) = state(|s| {
                if s.source_rev != rev || s.login != login {
                    return None;
                }
                let it = selected_item(s, series);
                if it["Id"] != id || it["MediaSources"][index as usize]["Id"] != src {
                    return None;
                }
                merge_metadata(&mut it["MediaSources"][index as usize], &fresh);
                Some(edition_rows(it))
            }) else {
                return;
            };
            let (a, b) = state(|s| {
                (
                    s.audio.get(ui.get_audio_idx() as usize).copied(),
                    s.subs.get(ui.get_sub_idx() as usize).copied(),
                )
            });
            ui.set_editions(Rc::new(VecModel::from(rows)).into());
            set_track_options(&ui, index);
            state(|s| {
                if let Some(i) = s.audio.iter().position(|t| Some(*t) == a) {
                    ui.set_audio_idx(i as i32)
                }
                if let Some(i) = s.subs.iter().position(|t| Some(*t) == b) {
                    ui.set_sub_idx(i as i32)
                }
            });
        });
    });
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn partial_metadata_cannot_replace_another_version_or_erase_dimensions() {
        let mut v = json!({"Id":"hd","Size":123,"MediaStreams":[{"Type":"Video","Width":1920,"Height":800},{"Type":"Subtitle","Index":3}]});
        merge_metadata(&mut v, &json!({"Id":"other","Size":543}));
        assert_eq!(v["Size"], 123);
        merge_metadata(
            &mut v,
            &json!({"Id":"hd","Size":0,"MediaStreams":[{"Type":"Video","Width":0,"Codec":"h264"},{"Type":"Audio","Index":1}]}),
        );
        assert_eq!(v["Size"], 123);
        assert_eq!(quality(video(&v).unwrap()), "1080p");
        assert_eq!(v["MediaStreams"].as_array().unwrap().len(), 3);
    }
    #[test]
    fn per_edition_quality_and_duration() {
        let m = json!({"RunTimeTicks":90_000_000,"MediaSources":[
            {"Name":"UHD","MediaStreams":[{"Type":"Video","Height":1600,"Width":3840,"VideoRangeType":"HDR10"}]},
            {"Name":"HD","RunTimeTicks":50_000_000,"MediaStreams":[{"Type":"Video","Height":804,"Width":1920,"Codec":"h264"}]},
            {"Name":"empty"}
        ]});
        let rows = edition_rows(&m);
        assert_eq!(rows[0].quality, "4K");
        assert_eq!(rows[1].quality, "1080p");
        assert!(rows[1].video.contains("H264") && !rows[1].video.contains("HDR"));
        assert!(rows[1].file.contains("00:00:05"));
        assert!(rows[2].quality.is_empty());
    }
}
