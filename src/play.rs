use crate::{
    mpv::{Player, Signal},
    net::request,
};
use serde_json::{json, Value};
use std::sync::mpsc::{channel, Receiver};
use std::thread;
use std::time::{Duration, Instant};

// Profile 5 uses IPT-PQ and cannot safely be treated as a plain HEVC base layer.
// Do not disable hardware based on a generic Dolby tag or HDR transfer function.
fn dv_profile(track: &Value) -> u8 {
    let field = &track["DvProfile"];
    field
        .as_u64()
        .and_then(|v| v.try_into().ok())
        .or_else(|| field.as_str()?.trim().parse().ok())
        .unwrap_or(0)
}

#[derive(Clone)]
pub enum Control {
    Toggle,
    Jump(i32),
    Stop,
    Audio(i32),
    Subtitle(i32),
    DanmuStyle(Value),
}
#[derive(Default, Clone)]
pub struct Sample {
    pub stat: Value,
    pub danmu_scale: Option<i32>,
    pub next: Option<Value>,
    pub edition: Option<usize>,
    pub speed: f64,
    pub watched_ms: u64,
    picked_audio: bool,
    picked_sub: bool,
    sub_delay: f64,
    audio_delay: f64,
    pub completed: bool,
    pub ready_ms: Option<u128>,
    pub pos: f64,
    pub duration: f64,
    pub paused: bool,
    pub jump: i32,
    pub buffered: f64,
    pub notice: String,
    pub rate: f64,
    pub audio: Option<i64>,
    pub subtitle: Option<i64>,
    #[cfg(test)]
    pub has_sub_text: bool,
    #[cfg(test)]
    pub graphic_sub: bool,
    pub video: String,
}
struct Cleanup(i64);
impl Drop for Cleanup {
    fn drop(&mut self) {
        let _ = request(json!({"op":"close","key":self.0}));
    }
}
fn playhead(p: &Player, previous: f64, allow_zero: bool) -> f64 {
    p.property("time-pos")
        .parse::<f64>()
        .ok()
        .filter(|&v| v.is_finite() && (v > 0. || v == 0. && allow_zero))
        .unwrap_or(previous)
}
fn ticks(x: f64) -> i64 {
    (x.max(0.0) * 1e7).round() as i64
}
fn tr(v: &Value, k: &str) -> i32 {
    v[k].as_i64().unwrap_or(0) as i32
}
fn track_setting(name: &str, index: i32) -> String {
    let v = match index {
        1.. => index.to_string(),
        -1 | -2 => "no".into(),
        _ => "auto".into(),
    };
    format!("{name}={v}")
}

type Download = (i32, Result<Value, String>);
struct Sidecars {
    tx: std::sync::mpsc::Sender<Download>,
    files: Receiver<Download>,
    loading: std::collections::HashSet<i32>,
    loaded: std::collections::HashMap<i32, String>,
}
impl Sidecars {
    fn new() -> Self {
        let (tx, files) = channel();
        Self {
            tx,
            files,
            loading: Default::default(),
            loaded: Default::default(),
        }
    }
    fn load(&mut self, key: i64, index: i32) {
        if !self.loading.insert(index) {
            return;
        }
        let tx = self.tx.clone();
        thread::spawn(move || {
            let _ = tx.send((
                index,
                request(json!({"op":"subtitle","key":key,"Offset":index})),
            ));
        });
    }
    fn pick(
        &mut self,
        p: &Player,
        meta: &Value,
        key: i64,
        sub: bool,
        index: i32,
    ) -> Result<(), String> {
        let (field, name) = if sub {
            ("SubTracks", "sid")
        } else {
            ("AudioTracks", "aid")
        };
        if index < 0 {
            return p.command(&["set", name, if index == -1 { "no" } else { "auto" }]);
        }
        if sub {
            p.command(&["set", "sub-visibility", "yes"])?;
        }
        if let Some(n) = meta[field]
            .as_array()
            .and_then(|a| a.iter().position(|v| v.as_i64() == Some(index as i64)))
        {
            return p.command(&["set", name, &(n + 1).to_string()]);
        }
        if sub
            && meta["Tracks"].as_array().is_some_and(|a| {
                a.iter().any(|t| {
                    t["Index"] == index
                        && t["IsExternal"] == true
                        && t["Type"]
                            .as_str()
                            .is_some_and(|v| v.eq_ignore_ascii_case("subtitle"))
                })
            })
        {
            if let Some(id) = self.loaded.get(&index) {
                return p.command(&["set", "sid", id]);
            }
            self.load(key, index);
            return Ok(());
        }
        Err("当前版本没有此轨道".into())
    }
    fn receive(&mut self, p: &Player, sub: Option<i64>) -> Result<(), String> {
        while let Ok((idx, res)) = self.files.try_recv() {
            self.loading.remove(&idx);
            let select = sub == Some(idx as i64);
            if !select {
                continue;
            }
            let f = res?;
            p.command(&[
                "sub-add",
                f.as_str().ok_or("无效字幕路径")?,
                "select",
                &format!("外挂字幕 {idx}"),
            ])?;
            p.command(&["set", "sub-visibility", "yes"])?;
            let id = p.property("sid");
            if id.parse::<i32>().is_ok_and(|n| n > 0) {
                self.loaded.insert(idx, id);
            }
        }
        Ok(())
    }
}

// Only the packet queue belongs in RAM. Go supplies the remainder from
// the same range stream, so a large percentage never becomes a RAM budget.
fn cache_options(plan: &Value) -> (f64, i64) {
    let secs = plan["Seconds"].as_f64().unwrap_or_default();
    let bytes = plan["Bytes"].as_i64().unwrap_or_default();
    let limit = if plan["Basis"] == "时间" || bytes <= 0 {
        64 << 20
    } else {
        bytes.clamp(1, 64 << 20)
    };
    (if secs > 0. { secs } else { 86400. }, limit)
}

fn selected_track(p: &Player, meta: &Value, field: &str, list: &str) -> Option<i64> {
    let i = p.property(field).parse::<usize>().ok()?.checked_sub(1)?;
    meta[list].get(i)?.as_i64()
}
fn next_episode(list: &[Value], current: Option<usize>) -> Option<usize> {
    let n = current?;
    let cur = list.get(n)?;
    // Skip alternate rows of the current episode. Never advance from
    // specials into the first regular season.
    let season = tr(cur, "ParentIndexNumber");
    let episode = tr(cur, "IndexNumber");
    (n + 1..list.len()).find(|&i| {
        let candidate = &list[i];
        let other = tr(candidate, "ParentIndexNumber");
        (season != 0 || other == 0)
            && (other > season || other == season && tr(candidate, "IndexNumber") > episode)
    })
}
fn intro_seconds(meta: &Value, args: &Value) -> i32 {
    if args["position"].as_i64().unwrap_or(0) > 0 {
        0
    } else {
        tr(meta, "Intro").clamp(0, 3600)
    }
}

pub fn run(
    args: Value,
    controls: &Receiver<Control>,
    player: &mut Option<Player>,
    headless: bool,
    mut update: impl FnMut(&Sample),
) -> Result<(), String> {
    let start = Instant::now();
    let mut params = args.clone();
    params["DiskNext"] = json!(true);
    if !headless && args["switching"] != true {
        params["UseResumeSetting"] = json!(true);
    }
    let fetching = thread::spawn(move || request(params));
    let series = args["series"].as_str().filter(|v| !v.is_empty());
    let (list_tx, list_rx) = channel();
    if let Some(series) = series {
        let q = json!({"op":"playlist","id":args["id"],"series":series,"loginID":args["loginID"]});
        thread::spawn(move || {
            let result = request(q.clone());
            if result.is_err() {
                thread::sleep(Duration::from_millis(800));
                let _ = list_tx.send(request(q));
            } else {
                let _ = list_tx.send(result);
            }
        });
    }
    let mut episodes = Vec::new();
    let mut current = None;
    let mut list_ready = false;
    let mut list_update = false;
    let was_idle = player.is_some() && tr(&args, "played") == 0;
    if was_idle && !headless {
        if let Some(p) = player.as_ref() {
            let _ = p.command(&["script-message", "lp-reset"]);
            if !p.visible(true) {
                drop(player.take());
            }
        }
    }
    let preparing = if player.is_none() {
        Player::prepare(headless).map(Some)
    } else {
        Ok(None)
    };
    let meta = fetching.join().map_err(|_| "获取播放信息失败")??;
    let key = meta["Key"].as_i64().ok_or("未收到流 ID")?;
    let _cleanup = Cleanup(key);
    let size = meta["Size"].as_i64().ok_or("未收到文件大小")?;
    let mut sample = Sample {
        picked_audio: args["audio"].is_i64(),
        picked_sub: args["subtitle"].is_i64(),
        audio_delay: meta["AudioDelay"].as_f64().unwrap_or_default(),
        sub_delay: meta["SubDelay"].as_f64().unwrap_or_default(),
        jump: tr(&meta, "Jump").clamp(1, 120),
        duration: meta["Duration"].as_f64().unwrap_or_default() / 1e7,
        pos: args["position"].as_f64().unwrap_or_default() / 1e7,
        ..Default::default()
    };
    if let Some(new_player) = preparing? {
        *player = Some(new_player);
    }
    let p = player.as_mut().ok_or("播放器初始化失败")?;
    p.attach(key, size)?;
    if !headless {
        #[cfg(windows)]
        p.sync_frame();
        // Keep the native title useful in Alt+Tab even when mpv is reused.
        let name = args["title"]
            .as_str()
            .unwrap_or("")
            .split_whitespace()
            .collect::<Vec<_>>()
            .join(" ");
        let caption = if name.is_empty() {
            "Loser Player".to_owned()
        } else {
            format!("Loser Player · {name}")
        };
        let _ = p.command(&["set", "title", &caption]);
        let _ = p.command(&["script-message", "lp-reset"]);
        let _ = p.command(&[
            "set",
            "pause",
            if args["keepPaused"] == true {
                "yes"
            } else {
                "no"
            },
        ]);
        let _ = p.command(&["set", "sub-visibility", "yes"]);
    }
    let mut audio = meta["ChosenAudio"]
        .as_i64()
        .or_else(|| args["audio"].as_i64());
    let auto = meta["AutoSubtitle"].as_i64();
    let mut sub = meta["ChosenSubtitle"]
        .as_i64()
        .or_else(|| args["subtitle"].as_i64())
        .or(auto);
    let mut files = Sidecars::new();
    if tr(&meta, "Subtitle") == -2 {
        if let Some(id) = sub {
            files.load(key, id as i32);
        }
    }
    let mut pending = None;
    let mut refresh = true;
    let ext = meta["Container"]
        .as_str()
        .filter(|s| !s.is_empty() && s.len() <= 10 && s.bytes().all(|x| x.is_ascii_alphanumeric()))
        .unwrap_or("mkv");
    // Explicit start=0 is a seek, even on a fresh handle. It makes the
    // Matroska demuxer fetch deferred Cues before the first video frame.
    let mut options = format!(
        "{},{}",
        track_setting("aid", tr(&meta, "Audio")),
        track_setting("sid", tr(&meta, "Subtitle"))
    );
    let (mut seconds, mut limit) = cache_options(&meta["Plan"]);
    let speed = args["keepSpeed"]
        .as_f64()
        .or_else(|| meta["Speed"].as_f64())
        .unwrap_or(1.)
        .clamp(0.25, 4.);
    options.push_str(&format!(
        ",cache-secs={seconds:.6},demuxer-max-bytes={limit},speed={speed}"
    ));
    let mut dolby = meta["DolbyVision"] == true;
    let auto_dolby = meta["AutoDolbySW"] == true;
    let mut profile = dv_profile(&meta["Video"]);
    let force_sw = meta["Software"] == true || auto_dolby && profile == 5;
    if !headless {
        if meta["SDR"] != true {
            for (k, v) in [
                ("target-colorspace-hint", "auto"),
                ("target-prim", "auto"),
                ("target-trc", "auto"),
            ] {
                let _ = p.command(&["set", k, v]);
            }
        }
        if meta["SDR"] == true {
            for (k, v) in [
                ("target-colorspace-hint", "no"),
                ("target-prim", "bt.709"),
                ("target-trc", "bt.1886"),
            ] {
                p.command(&["set", k, v])?;
            }
        }
        if force_sw {
            options.push_str(",hwdec=no");
        } else {
            options.push_str(",hwdec=auto-safe");
        }
        if meta["Fullscreen"] == true {
            options.push_str(",fullscreen=yes");
        }
    }
    options.push_str(&format!(
        ",sub-delay={},audio-delay={}",
        sample.sub_delay, sample.audio_delay
    ));
    // Allow the first decoded frame to appear before rebuffer thresholds apply.
    let _ = p.command(&["set", "cache-pause", "no"]);
    if sample.pos > 0.0 {
        options.push_str(&format!(",start={:.4}", sample.pos));
    }
    p.command(&[
        "loadfile",
        &format!("lpstream://media/video.{ext}"),
        "replace",
        "-1",
        &options,
    ])?;
    // Progress is serialized off the decode / UI threads. Always send Stopped
    // last, and never manufacture a start or overwrite history on load failure.
    let (events, rx) = channel::<Value>();
    let (notice, problems) = channel::<String>();
    let mut danmu_style = meta["DanmuStyle"].clone();
    let mut caption =
        request(json!({"op":"caption"})).unwrap_or(json!({"Scale":100,"Ink":0,"Background":0}));
    // Keep style writes independent of potentially slow Emby progress reports.
    let (save_style, style_queue) = channel::<Value>();
    let style_error = notice.clone();
    let writer = thread::spawn(move || {
        while let Ok(first) = style_queue.recv() {
            // Coalesce repeated clicks independently for captions and comments.
            let mut batch = [None, None];
            for req in std::iter::once(first).chain(style_queue.try_iter()) {
                let idx = usize::from(req["op"] == "danmu-settings");
                batch[idx] = Some(req);
            }
            for req in batch.into_iter().flatten() {
                if let Err(e) = request(req) {
                    let _ = style_error.send(format!("样式保存失败：{e}"));
                }
            }
        }
    });
    let reporter = thread::spawn(move || {
        // Keep the session alive until the last report, without holding
        // the player or its disk cache while the server replies.
        let _session = _cleanup;
        for event in rx {
            if let Err(e) = request(event) {
                let _ = notice.send(format!("进度上报失败：{e}"));
            }
        }
    });
    let report = |event: &str, s: &Sample, a: Option<i64>, t: Option<i64>| {
        let _=events.send(json!({"op":"report","key":key,"event":event,"position":ticks(s.pos),"duration":ticks(s.duration),"paused":s.paused,"watchedMs":s.watched_ms,"completed":s.completed,"audio":a,"subtitle":t,"pickedAudio":s.picked_audio,"pickedSubtitle":s.picked_sub,"audioDelay":s.audio_delay,"subDelay":s.sub_delay}));
    };
    let mut last_update = None::<Instant>;
    let mut last_report = start;
    let mut seeking = false;

    let mut last_bytes = 0;
    let mut last_read = start;
    let mut failure = None;
    let mut eof = false;
    let mut reusable = false;
    let mut watched_clock = None::<Instant>;
    let mut playing = false;
    let mut selected = None;
    let mut preview = crate::preview::Preview::new();
    // Keep choices and requests scoped to this item, even when reusing mpv.
    // Lua only sends a menu index. Service addresses stay inside the engine.
    let (dm_tx, dm_rx) = channel();
    #[cfg(windows)]
    let mut layer = crate::danmu::Overlay::default();
    #[cfg(windows)]
    let mut layer_ready = false;
    let mut dm_revision = 0u64;
    let mut dm_ids = Vec::<String>::new();
    let mut dm_sources = Vec::<String>::new();
    let load_comments = |kind: &str, source: &str, revision: u64| {
        let tx = dm_tx.clone();
        let q = json!({"op":"danmaku","id":args["id"],"loginID":args["loginID"],"kind":kind,"source":source});
        thread::spawn(move || {
            let reply = request(q).unwrap_or_else(|e| json!({"Note":e}));
            let ids: Vec<String> = reply["Choices"]
                .as_array()
                .into_iter()
                .flatten()
                .map(|row| row["ID"].as_str().unwrap_or_default().to_owned())
                .collect();
            let sources = reply["Sources"]
                .as_array()
                .into_iter()
                .flatten()
                .filter(|s| s["Enabled"] == true)
                .map(|s| s["ID"].as_str().unwrap_or_default().to_owned())
                .collect::<Vec<_>>();
            let _ = tx.send((revision, ids, sources, reply.to_string()));
        });
    };
    let mut notified = false;
    let mut reminded = false;
    let mut switched = None;
    let (done, changes) = channel::<Result<Value, String>>();
    let deadline = tr(&meta, "SleepMinutes") as u64 * 60;
    let elapsed = args["elapsed"].as_u64().unwrap_or_default();
    let limit_eps = tr(&meta, "EpisodeLimit");
    let last_episode = limit_eps > 0 && tr(&args, "played") + 1 >= limit_eps;
    let quota = meta["QuotaGiB"].as_u64().unwrap_or(0) << 30;
    let mut state_sent = false;
    let mut dropped = 0;
    let mut issue_until = None;
    let mut status = "播放正常";
    'player: loop {
        if sample.ready_ms.is_none() && start.elapsed() > Duration::from_secs(45) {
            failure = Some("45 秒内没有收到播放就绪事件".to_string());
            break;
        }
        let mut event = "";
        let remaining = deadline.saturating_sub(elapsed + start.elapsed().as_secs());
        if deadline > 0 && remaining == 0 {
            sample.notice = "定时播放已结束".into();
            break;
        }
        if deadline > 0 && remaining <= 30 && !reminded {
            reminded = true;
            let _ = p.command(&[
                "script-message",
                "lp-notice",
                &format!("{remaining} 秒后停止播放"),
            ]);
        }
        preview.poll(p, &meta);
        for (revision, ids, sources, payload) in dm_rx.try_iter() {
            if revision == dm_revision {
                dm_ids = ids;
                dm_sources = sources;
                let _ = p.command(&["script-message", "lp-danmu-data", &payload]);
            }
        }
        if let Ok(result) = changes.try_recv() {
            let msg = match result {
                Ok(_) => "已切换，下一次读取缺失片段时生效".to_string(),
                Err(e) => e,
            };
            switched = None;
            let _ = p.command(&["script-message", "lp-notice", &msg]);
        }
        if let Ok(result) = list_rx.try_recv() {
            episodes = result
                .ok()
                .and_then(|v| v.as_array().cloned())
                .unwrap_or_default();
            current = episodes.iter().position(|ep| ep["Id"] == args["id"]);
            list_ready = true;
            list_update = true;
        }
        for ctl in pending.take().into_iter().chain(controls.try_iter()) {
            let result = match ctl {
                Control::Stop => {
                    // Stop can arrive between the first rendered frame and
                    // the next stats tick. Ignore a reset during teardown.
                    if sample.ready_ms.is_some() && !seeking {
                        sample.pos = playhead(p, sample.pos, false);
                    }
                    break 'player;
                }
                Control::DanmuStyle(style) => {
                    danmu_style = style;
                    sample.danmu_scale = None;
                    p.command(&["script-message", "lp-danmu-style", &danmu_style.to_string()])
                }
                Control::Toggle => {
                    last_update = None;
                    p.command(&["cycle", "pause"])
                }
                Control::Jump(delta) => p.command(&["seek", &delta.to_string(), "relative+exact"]),
                Control::Audio(idx) => files.pick(p, &meta, key, false, idx).map(|()| {
                    sample.picked_audio = idx >= 0;
                    audio = (idx >= 0).then_some(idx as i64);
                    event = "AudioTrackChange";
                }),
                Control::Subtitle(idx) => {
                    let requested = if idx < -1 { auto } else { Some(idx as i64) };
                    files
                        .pick(p, &meta, key, true, requested.unwrap_or(-2) as i32)
                        .map(|()| {
                            sample.picked_sub = idx >= -1;
                            sub = requested;
                            event = "SubtitleTrackChange";
                        })
                }
            };
            if let Err(err) = result {
                sample.notice = err;
                refresh = true;
                last_update = None;
                let _ = p.command(&["script-message", "lp-notice", &sample.notice]);
            }
        }
        if sample.ready_ms.is_some() {
            if let Err(e) = files.receive(p, sub) {
                sample.notice = format!("外挂字幕加载失败：{e}");
                let _ = p.command(&["script-message", "lp-notice", &sample.notice]);
                let _ = p.command(&["set", "sid", "no"]);
                sample.picked_sub = false;
                sub = Some(-1);
                last_update = None;
                refresh = true;
            }
        }
        match p.wait() {
            Signal::Edition(n)
                if sample.ready_ms.is_some()
                    && n > 0
                    && args["sources"].as_array().is_some_and(|v| n <= v.len())
                    && args["sources"][n - 1]["Id"] != args["source"] =>
            {
                sample.edition = Some(n - 1);
                sample.pos = p.property("time-pos").parse().unwrap_or(sample.pos);
                sample.paused = p.property("pause") == "yes";
                sample.speed = p.property("speed").parse().unwrap_or(speed);
                sample.audio = audio;
                sample.subtitle = sub;
                break;
            }
            Signal::Preview(i) => preview.load(&args, &meta, i),
            #[cfg(windows)]
            Signal::DanmuFrame(frame) if !headless => {
                if !layer.present(p, &frame) {
                    let _ = p.command(&["script-message", "lp-danmu-fallback"]);
                } else if !layer_ready && frame["rows"].is_array() {
                    layer_ready = true;
                    let _ = p.command(&["script-message", "lp-danmu-active"]);
                }
            }
            Signal::Danmu(i) if !headless => {
                let (kind, source) = match i {
                    0 => ("off", ""),
                    1 => ("enable", ""),
                    2 => ("search", ""),
                    3 => ("local", ""),
                    4 => ("file", ""),
                    99_999 => ("paste", ""),
                    100_000 => ("pick", ""),
                    100_001.. => match dm_sources.get(i - 100_001) {
                        Some(id) => ("pick", id.as_str()),
                        None => continue,
                    },
                    _ => match dm_ids.get(i - 5) {
                        Some(id) => ("select", id.as_str()),
                        None => continue,
                    },
                };
                dm_revision += 1;
                load_comments(kind, source, dm_revision);
            }
            Signal::Route(i)
                if switched.is_none()
                    && i > 0
                    && meta["Lanes"].as_array().is_some_and(|list| i <= list.len()) =>
            {
                let done = done.clone();
                switched = Some(i);
                thread::spawn(move || {
                    let _ = done.send(request(json!({"op":"switch-lane","key":key,"offset":i-1})));
                });
            }
            Signal::Caption(scale, ink, bg) => {
                caption = json!({"Scale":scale,"Ink":ink,"Background":bg});
                let _ = save_style.send(json!({"op":"save-caption","Caption":caption}));
            }
            Signal::DanmuScale(scale) => {
                danmu_style["Scale"] = json!(scale);
                sample.danmu_scale = Some(scale);
                let _ =
                    save_style.send(json!({"op":"danmu-settings","Kind":"scale","Offset":scale}));
            }
            Signal::Track(s, i) => {
                pending = Some(if s {
                    Control::Subtitle(i)
                } else {
                    Control::Audio(i)
                })
            }
            Signal::ControlsReady => {
                state_sent = false;
                refresh = true;
                list_update = list_ready;
            }
            Signal::TransportChanged if sample.ready_ms.is_some() => {
                last_update = None;
            }
            Signal::Episode(n)
                if sample.ready_ms.is_some()
                    && n > 0
                    && n <= episodes.len()
                    && Some(n - 1) != current =>
            {
                selected = Some(n - 1);
                if !seeking {
                    sample.pos = playhead(p, sample.pos, false);
                }
                sample.speed = p.property("speed").parse().unwrap_or(speed);
                break;
            }
            Signal::Loaded => {
                #[cfg(windows)]
                if !headless {
                    p.sync_frame();
                }
                if let Ok(n) = p
                    .property("current-tracks/video/dolby-vision-profile")
                    .parse::<u8>()
                {
                    if n > 0 {
                        profile = n;
                        dolby = true;
                        if n == 5
                            && auto_dolby
                            && !force_sw
                            && !headless
                            && p.command(&["set", "hwdec", "no"]).is_err()
                        {
                            sample.notice = "杜比视界 P5 兼容解码切换失败".into();
                        }
                    }
                }
            }
            Signal::Ready if sample.ready_ms.is_none() => {
                sample.ready_ms = Some(
                    start.elapsed().as_millis() + args["queue_ms"].as_u64().unwrap_or(0) as u128,
                );
                let _ = p.command(&["set", "cache-pause", "yes"]);
                if audio.is_none() {
                    audio = selected_track(p, &meta, "aid", "AudioTracks");
                }
                if sub.is_none() {
                    sub = selected_track(p, &meta, "sid", "SubTracks");
                }
                event = "Start";
                seeking = false;
            }
            Signal::Seek => {
                seeking = true;
                last_update = None;
            }
            Signal::Ready if seeking => {
                event = "Seeked";
                seeking = false;
            }
            Signal::End(reason, code) => {
                if reason == 4 || sample.ready_ms.is_none() {
                    failure = Some(match code {
                        -14 => "无法初始化音频设备，请检查声卡和默认输出设备".into(),
                        -15 => "视频输出初始化失败，请检查显卡驱动".into(),
                        -17 => "不支持的媒体封装，或媒体头部不完整".into(),
                        _ => format!("播放中断，libmpv 返回 {code} (原因 {reason})"),
                    });
                }
                eof = reason == 0;
                reusable = matches!(reason, 0 | 2);
                break;
            }
            _ => {}
        }
        if !headless && dm_revision == 0 && state_sent && sample.ready_ms.is_some() {
            dm_revision = 1;
            let kind = if tr(&args, "played") > 0 || args["switching"] == true {
                "auto"
            } else if meta["DanmuDefault"] == false {
                "off"
            } else {
                let _ = p.command(&["script-message", "lp-danmu-loading"]);
                "enable"
            };
            load_comments(kind, "", dm_revision);
        }
        if list_update && !headless {
            let labels: Vec<_> = episodes
                .iter()
                .map(|v| {
                    format!(
                        "S{:02}E{:02}   {}",
                        tr(v, "ParentIndexNumber"),
                        tr(v, "IndexNumber"),
                        v["Name"].as_str().unwrap_or("")
                    )
                })
                .collect();
            let mut playlist = json!({"rows":labels,"current":current.map(|i|i+1).unwrap_or_default(),"next":next_episode(&episodes,current).map(|i|i+1).unwrap_or_default()});
            if let Some(reverse) = args["reverse"].as_bool() {
                playlist["reverse"] = json!(reverse);
            }
            let _ = p.command(&["script-message", "lp-list", &playlist.to_string()]);
            list_update = false;
        }
        if refresh || !event.is_empty() {
            let state = json!({"title":args["title"],"tracks":meta["Tracks"],"audio":audio,"sub":sub,"jump":meta["Jump"],"intro":intro_seconds(&meta,&args),"series":series.is_some()});
            if !headless {
                if !state_sent {
                    let options = json!({"native_danmu":cfg!(windows) && crate::ui_font()=="Microsoft YaHei UI","danmu_style":danmu_style,"danmu_disabled":meta["DanmuDisabled"],"caption":caption,"versions":args["versionMenu"],"active":args["source"],"keys":meta["Keys"],"lanes":meta["Lanes"],"preview":meta["Preview"],"chapter_preview":meta["ChapterPreview"],"chapters":meta["Chapters"],"credits_seconds":meta["Credits"],"resumed":args["position"].as_i64().unwrap_or(0)>0,"auto_intro":meta["AutoIntro"],"auto_credits":meta["AutoCredits"],"last_episode":last_episode});
                    let _ = p.command(&["script-message", "lp-options", &options.to_string()]);
                    state_sent = true;
                }
                let _ = p.command(&["script-message", "lp-state", &state.to_string()]);
            }
            refresh = false;
        }
        if !event.is_empty()
            || last_update.is_none_or(|t| t.elapsed() >= Duration::from_millis(480))
        {
            last_update = Some(Instant::now());
            let ready = sample.ready_ms.is_some();
            let mut position = sample.pos;
            let mut stats =
                json!({"op":"stats","key":key,"seeking":seeking,"paused":sample.paused});
            if ready && !seeking {
                position = playhead(p, sample.pos, event == "Seeked" || event == "Start");
                sample.duration = p.property("duration").parse().unwrap_or(sample.duration);
                sample.buffered = p
                    .property("demuxer-cache-duration")
                    .parse()
                    .unwrap_or_default();
                let forward = p
                    .property("demuxer-cache-state/fw-bytes")
                    .parse::<i64>()
                    .unwrap_or_default();
                stats = json!({"op":"stats","key":key,"ready":true,"position":ticks(position),"duration":ticks(sample.duration),"paused":p.property("pause")=="yes","buffered":sample.buffered,"forward":forward});
            }
            if meta["PreloadNext"] == true && ready && !seeking {
                // The engine can recover a missing playlist. Send the settled
                // playhead even when the asynchronous list hasn't arrived yet.
                stats["DiskNext"] = json!(true);
                stats["Constrained"] = json!(p.property("paused-for-cache") == "yes");
                if let Some(n) = next_episode(&episodes, current) {
                    stats["NextID"] = episodes[n]["Id"].clone();
                }
            }
            sample.stat = request(stats).unwrap_or_default();
            if sample.stat["Rejected"] == true {
                sample.ready_ms = None;
                failure = Some("缓存校验失败，请重试".to_owned());
                break;
            }
            if ready && !seeking {
                // Reconcile once the decoder knows a duration missing from PlaybackInfo.
                if sample.stat["Plan"].is_object() {
                    let actual = cache_options(&sample.stat["Plan"]);
                    if (seconds, limit) != actual {
                        (seconds, limit) = actual;
                        if p.command(&["set", "cache-secs", &format!("{seconds:.6}")])
                            .is_err()
                            || p.command(&["set", "demuxer-max-bytes", &limit.to_string()])
                                .is_err()
                        {
                            sample.notice = "无法更新播放核心的缓存上限".into();
                        }
                    }
                }
                let end = sample.stat["BufferEndMs"].as_f64().unwrap_or_default() / 1000.;
                sample.buffered = sample.buffered.max(end - position);
                if sample.duration > 0. {
                    sample.buffered = sample.buffered.min((sample.duration - position).max(0.));
                }
            }
            if ready {
                let hw = p.property("hwdec-current");
                let decode = if hw.is_empty() || hw == "no" {
                    if dolby && auto_dolby && meta["Software"] != true {
                        "自动软解"
                    } else {
                        "软解"
                    }
                } else {
                    hw.as_str()
                };
                let gamma = p.property("video-params/gamma");
                let range = if dolby {
                    "Dolby Vision"
                } else {
                    match gamma.as_str() {
                        "pq" | "st2084" => "HDR PQ",
                        "hlg" => "HDR HLG",
                        "" => "视频",
                        _ => "SDR",
                    }
                };
                sample.video = if dolby && profile > 0 {
                    format!("{range} P{profile} · {decode}")
                } else {
                    format!("{range} · {decode}")
                };
                sample.stat["Video"] = json!(sample.video);
            }
            if last_read.elapsed() >= Duration::from_millis(900) {
                let bytes = sample.stat["Received"].as_i64().unwrap_or_default();
                sample.rate = (bytes - last_bytes) as f64 / last_read.elapsed().as_secs_f64();
                last_bytes = bytes;
                last_read = Instant::now();
            }

            sample.stat["Rate"] = json!(sample.rate);
            sample.stat["ReadyMs"] = json!(sample.ready_ms);
            sample.stat["Remaining"] = json!(remaining);
            if ready {
                sample.speed = p.property("speed").parse().unwrap_or(speed);
                sample.sub_delay = p.property("sub-delay").parse().unwrap_or(sample.sub_delay);
                sample.audio_delay = p
                    .property("audio-delay")
                    .parse()
                    .unwrap_or(sample.audio_delay);
                let count = p.property("frame-drop-count").parse::<u64>().unwrap_or(0)
                    + p.property("decoder-frame-drop-count")
                        .parse::<u64>()
                        .unwrap_or(0);
                if !seeking && !sample.paused {
                    let diagnostic = if tr(&sample.stat, "WaitMs") >= 1200 {
                        Some("正在等待节点响应")
                    } else if p.property("paused-for-cache") == "yes" {
                        Some(if sample.rate < 1. {
                            "网络接收停滞"
                        } else {
                            "下载速度不足，正在缓冲"
                        })
                    } else if count >= dropped + 3 {
                        Some("解码或渲染掉帧")
                    } else {
                        None
                    };
                    if let Some(issue) = diagnostic {
                        status = issue;
                        issue_until = Some(Instant::now() + Duration::from_secs(5));
                    }
                }
                dropped = count;
                sample.stat["Dropped"] = json!(dropped);
                sample.stat["Diagnostic"] =
                    json!(if issue_until.is_some_and(|t| Instant::now() < t) {
                        status
                    } else {
                        "播放正常"
                    });
                let proxy = sample.stat["ProxyBytes"].as_u64().unwrap_or_default();
                if !notified
                    && quota > 0
                    && proxy > 0
                    && proxy + meta["MonthProxy"].as_u64().unwrap_or(0) >= quota
                {
                    notified = true;
                    sample.notice = format!("本月代理流量已达 {} GiB", quota >> 30);
                    let _ = p.command(&["script-message", "lp-notice", &sample.notice]);
                }
            }
            sample.audio = audio;
            sample.subtitle = sub;
            if !headless {
                let _ = p.command(&["script-message", "lp-stats", &sample.stat.to_string()]);
            }
            if sample.ready_ms.is_some() {
                #[cfg(test)]
                {
                    sample.has_sub_text |= !p.property("sub-text").is_empty();
                    sample.graphic_sub |= p.property("current-tracks/sub/codec").contains("pgs");
                    assert_eq!(p.property("sub-ass-override"), "no");
                    assert_eq!(p.property("embeddedfonts"), "yes");
                    let applied = p.property("cache-secs").parse::<f64>().unwrap();
                    assert!(
                        (applied - seconds).abs() < 0.01,
                        "cache-secs {applied} vs {seconds}"
                    );
                    assert_eq!(
                        p.property("demuxer-max-bytes").parse::<i64>().unwrap(),
                        limit
                    );
                }
                let prev = sample.pos;
                sample.pos = position;
                let now = Instant::now();
                if let Some(t) = watched_clock {
                    if playing && !seeking && event != "Seeked" && sample.pos > prev {
                        sample.watched_ms += now.duration_since(t).as_millis().min(1600) as u64;
                    }
                }
                watched_clock = Some(now);
                let paused = p.property("pause") == "yes";
                if paused != sample.paused && event.is_empty() {
                    event = if paused { "Pause" } else { "Unpause" }
                }
                sample.paused = paused;
                playing = !paused && !seeking && p.property("paused-for-cache") != "yes";
                if event.is_empty() && last_report.elapsed() >= Duration::from_secs(10) {
                    event = "TimeUpdate"
                }
                if !event.is_empty() {
                    report(event, &sample, audio, sub);
                    last_report = Instant::now();
                }
            }
            for msg in problems.try_iter() {
                sample.notice = msg
            }
            update(&sample);
            sample.danmu_scale = None;
        }
    }
    sample.stat = request(json!({"op":"finish","key":key})).unwrap_or_default();
    if let Some(text) = sample.stat["Problem"].as_str().filter(|s| !s.is_empty()) {
        failure = Some(text.to_string())
    }
    if playing && !seeking && failure.is_none() {
        if let Some(t) = watched_clock {
            sample.watched_ms += t.elapsed().as_millis().min(1600) as u64;
        }
    }
    sample.completed = eof && failure.is_none() && sample.ready_ms.is_some();
    if sample.completed && !last_episode && meta["AutoNext"] == true {
        selected = next_episode(&episodes, current);
    }
    if failure.is_none() {
        sample.next = selected.and_then(|n| episodes.get(n).cloned());
    }
    if sample.completed && sample.duration > 0.0 {
        sample.pos = sample.duration
    }
    if sample.ready_ms.is_some() {
        report("Stopped", &sample, audio, sub);
    }
    drop(events);
    drop(save_style);
    let _ = writer.join();
    if sample.next.is_some() || sample.edition.is_some() {
        // Drain this item's EndFile before reusing the private input. Manual
        // selection can happen while paused or while the reader is blocked.
        if !eof {
            p.command(&["stop"])?;
            let deadline = Instant::now() + Duration::from_secs(4);
            loop {
                if matches!(p.wait(), Signal::End(_, _)) {
                    break;
                }
                if Instant::now() > deadline {
                    return Err("等待上集结束超时".into());
                }
            }
        }
        if !headless {
            let _ = p.command(&["script-message", "lp-reset"]);
        }
    } else if reusable && !headless && failure.is_none() {
        let _ = p.command(&["script-message", "lp-standby"]);
        let _ = p.command(&["set", "fullscreen", "no"]);
        thread::sleep(Duration::from_millis(85));
        if !p.visible(false) {
            drop(player.take());
        }
    } else {
        drop(player.take());
    }
    if headless || reporter.is_finished() {
        let _ = reporter.join();
    }
    for msg in problems.try_iter() {
        sample.notice = msg
    }
    sample.rate = 0.;
    update(&sample);
    if let Some(err) = failure {
        return Err(err);
    }
    Ok(())
}

#[cfg(test)]
mod episode_tests {
    use super::*;
    #[test]
    fn distinct_dolby_profiles() {
        assert_eq!(dv_profile(&json!({"DvProfile":"5"})), 5);
        assert_eq!(dv_profile(&json!({"DvProfile":8})), 8);
        assert_eq!(dv_profile(&json!({"VideoRange":"DolbyVision"})), 0);
        assert_eq!(dv_profile(&json!({"DvProfile":261})), 0);
    }
    #[test]
    fn next_uses_real_episodes_and_stops_at_end() {
        let eps = vec![
            json!({"ParentIndexNumber":0}),
            json!({"ParentIndexNumber":1,"IndexNumber":5}),
            json!({"ParentIndexNumber":2,"IndexNumber":3}),
        ];
        assert_eq!(next_episode(&eps, None), None);
        assert_eq!(next_episode(&eps, Some(0)), None);
        assert_eq!(next_episode(&eps, Some(1)), Some(2));
        assert_eq!(next_episode(&eps, Some(2)), None);
        let repeated = vec![eps[1].clone(), eps[1].clone(), eps[2].clone()];
        assert_eq!(next_episode(&repeated, Some(0)), Some(2));
        assert_eq!(next_episode(&repeated, Some(3)), None);
        assert_eq!(
            intro_seconds(&json!({"Intro":30}), &json!({"position":0})),
            30
        );
        assert_eq!(
            intro_seconds(&json!({"Intro":30}), &json!({"position":1})),
            0
        );
    }
}
