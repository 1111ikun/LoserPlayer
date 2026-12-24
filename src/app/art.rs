use super::*;
use slint::{Rgb8Pixel, Rgba8Pixel, SharedPixelBuffer};
use std::{
    collections::{HashMap, VecDeque},
    sync::{Condvar, Mutex, OnceLock},
    time::{Duration, Instant},
};

type Job = Box<dyn FnOnce() + Send>;
enum Pixels {
    Photo(SharedPixelBuffer<Rgb8Pixel>),
    Logo(SharedPixelBuffer<Rgba8Pixel>),
}
impl Pixels {
    fn into_image(self) -> Image {
        match self {
            Self::Photo(rgb) => Image::from_rgb8(rgb),
            Self::Logo(rgba) => Image::from_rgba8(rgba),
        }
    }
}
type Paint = Box<dyn FnOnce(&WindowUI) + Send>;
type Lanes = [VecDeque<Job>; 4];

#[derive(Default)]
struct Pool {
    jobs: Mutex<Lanes>,
    wake: Condvar,
}
impl Pool {
    fn start(n: usize) -> Arc<Self> {
        let pool = Arc::new(Self::default());
        for _ in 0..n {
            let pool = pool.clone();
            thread::spawn(move || loop {
                let task = {
                    let mut jobs = pool.jobs.lock().unwrap();
                    loop {
                        if let Some(job) = jobs.iter_mut().find_map(VecDeque::pop_front) {
                            break job;
                        }
                        jobs = pool.wake.wait(jobs).unwrap();
                    }
                };
                task();
            });
        }
        pool
    }
    fn push(&self, priority: usize, job: impl FnOnce() + Send + 'static) {
        self.jobs.lock().unwrap()[priority].push_back(Box::new(job));
        self.wake.notify_one();
    }
}

// A local hit never waits for an upstream socket. Callbacks update the
// visible model together on the next frame, with no pixel copies on the UI thread.
static LOCAL: OnceLock<Arc<Pool>> = OnceLock::new();
static NETWORK: OnceLock<Arc<Pool>> = OnceLock::new();
static PAINT: Mutex<VecDeque<Paint>> = Mutex::new(VecDeque::new());
fn paint(weak: slint::Weak<WindowUI>, job: Paint) {
    let mut pending = PAINT.lock().unwrap();
    pending.push_back(job);
    if pending.len() != 1 {
        return;
    }
    drop(pending);
    let _ = slint::invoke_from_event_loop(move || schedule(weak));
}

fn schedule(weak: slint::Weak<WindowUI>) {
    slint::Timer::single_shot(Duration::from_millis(12), move || {
        let Some(ui) = weak.upgrade() else { return };
        let (jobs, more) = {
            let mut queue = PAINT.lock().unwrap();
            let n = queue.len().min(6);
            let jobs = queue.drain(..n).collect::<Vec<_>>();
            (jobs, !queue.is_empty())
        };
        for job in jobs {
            job(&ui)
        }
        if more {
            schedule(weak)
        }
    });
}

#[derive(Default)]
pub(super) struct Decoded {
    items: HashMap<String, (Image, usize, Instant)>,
    bytes: usize,
}
impl Decoded {
    fn get(&mut self, key: &str) -> Option<Image> {
        let (image, _, used) = self.items.get_mut(key)?;
        if used.elapsed() > Duration::from_secs(300) {
            return None;
        }
        *used = Instant::now();
        Some(image.clone())
    }
    fn put(&mut self, key: String, image: Image) {
        let size = image.size();
        let bytes = (size.width * size.height * 4) as usize;
        if let Some((_, old, _)) = self.items.insert(key, (image, bytes, Instant::now())) {
            self.bytes -= old;
        }
        self.bytes += bytes;
        while self.bytes > 128 * 1024 * 1024 {
            let Some(k) = self
                .items
                .iter()
                .min_by_key(|(_, (_, _, t))| *t)
                .map(|(k, _)| k.clone())
            else {
                break;
            };
            self.bytes -= self.items.remove(&k).unwrap().1;
        }
    }
}

fn sources(it: &Value, mode: i32) -> Vec<Value> {
    let id = text(it, "Id");
    if matches!(mode, 7..=9) {
        let episode = matches!(text(it, "Type").as_str(), "Episode" | "Season");
        let owner = if episode { text(it, "SeriesId") } else { id };
        if owner.is_empty() {
            return vec![];
        }
        if mode == 9 {
            let poster = if episode {
                text(it, "SeriesPrimaryImageTag")
            } else {
                text(&it["ImageTags"], "Primary")
            };
            return vec![
                json!({"id":owner,"kind":"Primary","text":poster,"offset":0}),
                json!({"id":owner,"kind":"Backdrop","text":"","offset":1}),
            ];
        }
        let tmdb = if episode {
            String::new()
        } else {
            text(&it["ProviderIds"], "Tmdb")
        };
        let tag = if episode {
            if it["ParentBackdropItemId"] == owner {
                it["ParentBackdropImageTags"][0].as_str()
            } else {
                None
            }
        } else {
            it["BackdropImageTags"][0].as_str()
        }
        .unwrap_or_default();
        let mut rows = Vec::new();
        if mode == 7 {
            let kind = if episode || it["Type"] == "Series" {
                "TMDBSeries"
            } else {
                "TMDBMovie"
            };
            rows.push(json!({"id":owner,"kind":kind,"text":tmdb,"offset":7}));
            rows.push(json!({"id":owner,"kind":"Backdrop","text":tag,"offset":7}));
        }
        rows.push(json!({"id":owner,"kind":"Backdrop","text":tag,"offset":if mode==8 {1}else{2}}));
        if mode == 7 {
            let thumb = if episode {
                ""
            } else {
                it["ImageTags"]["Thumb"].as_str().unwrap_or_default()
            };
            rows.push(json!({"id":owner,"kind":"Thumb","text":thumb,"offset":2}));
        }
        return rows;
    }
    if mode == 6 {
        // Episode headers must never borrow series or season artwork.
        if id.is_empty() {
            return vec![];
        }
        let mut primary = text(&it["ImageTags"], "Primary");
        if primary.is_empty() {
            primary = text(it, "PrimaryImageTag")
        }
        let owner = text(it, "PrimaryImageItemId");
        if !owner.is_empty() && owner != id {
            primary.clear()
        }
        let back = it["BackdropImageTags"][0].as_str().unwrap_or("").to_owned();
        return [
            ("Backdrop", back),
            ("Thumb", text(&it["ImageTags"], "Thumb")),
            ("Primary", primary),
        ]
        .into_iter()
        .filter(|(_, tag)| !tag.is_empty())
        .map(|(kind, tag)| json!({"id":id,"kind":kind,"text":tag,"offset":2}))
        .collect();
    }
    if mode == 5 {
        let tag = text(&it["ImageTags"], "Logo");
        let (id, tag) = if tag.is_empty() {
            (text(it, "ParentLogoItemId"), text(it, "ParentLogoImageTag"))
        } else {
            (id, tag)
        };
        return if id.is_empty() || tag.is_empty() {
            vec![]
        } else {
            vec![json!({"id":id,"kind":"Logo","text":tag,"offset":5})]
        };
    }
    let series = text(it, "SeriesId");
    let parent = text(it, "ParentBackdropItemId");
    let parent_thumb = text(it, "ParentThumbItemId");
    let episode = it["Type"] == "Episode";
    let mut choices = Vec::new();
    let primary = (&id, "Primary", text(&it["ImageTags"], "Primary"));
    if mode == 0 && episode && !series.is_empty() {
        choices.push((&series, "Primary", text(it, "SeriesPrimaryImageTag")));
    }
    if (mode == 1 && episode) || mode == 3 {
        choices.push(primary.clone())
    }
    if (1..=3).contains(&mode) {
        if !parent.is_empty() && (episode || it["BackdropImageTags"][0].is_null()) {
            choices.push((
                &parent,
                "Backdrop",
                it["ParentBackdropImageTags"][0]
                    .as_str()
                    .unwrap_or("")
                    .into(),
            ));
        }
        if it["BackdropImageTags"][0].is_string() || parent.is_empty() {
            choices.push((
                &id,
                "Backdrop",
                it["BackdropImageTags"][0].as_str().unwrap_or("").into(),
            ));
        }
        if it["ImageTags"]["Thumb"].is_string() {
            choices.push((&id, "Thumb", text(&it["ImageTags"], "Thumb")))
        } else if !parent_thumb.is_empty() {
            choices.push((&parent_thumb, "Thumb", String::new()))
        }
    }
    if mode != 3 && (mode != 1 || !episode) {
        choices.push(primary)
    }

    choices.into_iter().filter(|(id,_,_)| !id.is_empty()).map(|(key,kind,tag)|{
        json!({"id":key,"kind":kind,"text":tag,"offset":if mode==3 {1}else{mode}})
    }).collect()
}
fn decode(bytes: Vec<u8>, mode: i32) -> Option<Pixels> {
    let Ok(mut r) = image::ImageReader::new(std::io::Cursor::new(bytes)).with_guessed_format()
    else {
        return None;
    };
    let mut limits = image::Limits::default();
    limits.max_image_width = Some(6000);
    limits.max_image_height = Some(6000);
    limits.max_alloc = Some(64 * 1024 * 1024);
    r.limits(limits);
    let img = r.decode().ok()?;
    if matches!(mode, 6..=8) && img.width() <= img.height() {
        return None;
    }
    if img.width() < 8 || img.height() < 8 {
        return None;
    }
    if mode == 5 {
        let logo = if img.width() > 800 || img.height() > 420 {
            img.resize(800, 420, image::imageops::FilterType::CatmullRom)
        } else {
            img
        }
        .into_rgba8();
        return Some(Pixels::Logo(SharedPixelBuffer::clone_from_slice(
            logo.as_raw(),
            logo.width(),
            logo.height(),
        )));
    }
    let (width, height) = match mode {
        4 => (256, 384),
        2 | 6 => (2048, 1280),
        7 => (3840, 2160),
        1 | 3 | 8 => (960, 640),
        _ => (640, 960),
    };

    let rgb = if img.width() > width || img.height() > height {
        img.resize(width, height, image::imageops::FilterType::CatmullRom)
            .into_rgb8()
    } else {
        img.into_rgb8()
    };
    Some(Pixels::Photo(SharedPixelBuffer::clone_from_slice(
        rgb.as_raw(),
        rgb.width(),
        rgb.height(),
    )))
}

pub(super) fn request(
    ui: &WindowUI,
    it: &Value,
    mode: i32,
    priority: usize,
    valid: impl Fn() -> bool + Sync + Send + 'static,
    apply: impl FnOnce(&WindowUI, Option<Image>) + Send + 'static,
) {
    let valid = Arc::new(valid);
    let choices = sources(it, mode);
    let Some(first) = choices.first() else {
        apply(ui, None);
        return;
    };
    let key = if mode == 6 || mode == 7 {
        format!("{mode}:{choices:?}")
    } else {
        first.to_string()
    };
    if let Some(img) = state(|s| s.decoded.get(&key)) {
        if valid() {
            apply(ui, Some(img))
        }
        return;
    }
    let weak = ui.as_weak();
    let login = state(|s| s.login);
    LOCAL
        .get_or_init(|| Pool::start(3))
        .push(priority, move || {
            if !valid() {
                return;
            }
            let check = valid.clone();
            let complete = move |pixels: Option<Pixels>| {
                paint(
                    weak,
                    Box::new(move |ui| {
                        if !check() || state(|s| s.login) != login {
                            return;
                        }
                        let img = pixels.map(Pixels::into_image);
                        if let Some(ref img) = img {
                            state(|s| s.decoded.put(key, img.clone()));
                        }
                        apply(ui, img);
                    }),
                );
            };
            let mut first = choices[0].clone();
            first["localOnly"] = json!(true);
            first["loginID"] = json!(login);
            if let Some(buf) = net::image(first).and_then(|b| decode(b, mode)) {
                complete(Some(buf));
                return;
            }
            NETWORK
                .get_or_init(|| Pool::start(8))
                .push(priority, move || {
                    for mut q in choices {
                        if !valid() {
                            return;
                        }
                        q["loginID"] = json!(login);
                        if let Some(buf) = net::image(q).and_then(|b| decode(b, mode)) {
                            complete(Some(buf));
                            return;
                        }
                    }
                    complete(None);
                });
        });
}

// Two low-priority chains leave the other workers available for visible art.
pub(super) fn warm_grid(
    ui: &WindowUI,
    rows: Vec<Value>,
    mode: i32,
    epoch: Arc<AtomicUsize>,
    ticket: usize,
) {
    fn advance(
        ui: &WindowUI,
        mut queue: VecDeque<Value>,
        mode: i32,
        epoch: Arc<AtomicUsize>,
        ticket: usize,
    ) {
        if ui.get_drawer() || ui.get_playing() || epoch.load(Ordering::Relaxed) != ticket {
            return;
        }
        let Some(item) = queue.pop_front() else {
            return;
        };
        let guard = epoch.clone();
        request(
            ui,
            &item,
            mode,
            3,
            move || guard.load(Ordering::Relaxed) == ticket,
            move |ui, _| advance(ui, queue, mode, epoch, ticket),
        );
    }
    let mut queues = [VecDeque::new(), VecDeque::new()];
    for (i, it) in rows.into_iter().enumerate() {
        queues[i % 2].push_back(it)
    }
    for q in queues {
        advance(ui, q, mode, epoch.clone(), ticket)
    }
}

pub(super) fn posters(w: &WindowUI, rows: &[Value], mode: i32) {
    let epoch = state(|s| s.epoch.clone());
    let ticket = epoch.load(Ordering::Relaxed);
    let refresh = state(|s| s.resume_generation.clone());
    let generation = refresh.load(Ordering::Relaxed);
    for (i, it) in rows.iter().enumerate() {
        let gen = epoch.clone();
        let current = refresh.clone();
        let expected = text(it, "Id");
        request(
            w,
            it,
            mode,
            if i < 8 { 1 } else { 3 },
            move || {
                gen.load(Ordering::Relaxed) == ticket
                    && (mode != 1 || current.load(Ordering::Relaxed) == generation)
            },
            move |ui, img| {
                let Some(img) = img else { return };
                let cards = if mode == 1 {
                    ui.get_continuing()
                } else {
                    ui.get_cards()
                };
                if let Some(mut c) = cards.row_data(i) {
                    if !c.item_id.is_empty() && c.item_id.as_str() != expected {
                        return;
                    }
                    c.art = img;
                    c.has_art = true;
                    cards.set_row_data(i, c);
                }
            },
        );
    }
}

// Keep at most two low priority backdrop requests in flight. A click can
// promote any image immediately, including while its neighbors are pending.
pub(super) fn prepare_slides(ui: &WindowUI) {
    slide(ui, ui.get_slide());
    let previews = state(|s| s.rows.iter().take(5).cloned().collect::<Vec<_>>());
    let epoch = state(|s| s.epoch.clone());
    let generation = epoch.load(Ordering::Relaxed);
    ui.set_thumbs(Rc::new(VecModel::from(vec![Image::default(); previews.len()])).into());
    for (i, it) in previews.iter().enumerate() {
        let guard = epoch.clone();
        let id = text(it, "Id");
        request(
            ui,
            it,
            9,
            2,
            move || guard.load(Ordering::Relaxed) == generation,
            move |ui, img| {
                if let Some(img) =
                    img.filter(|_| state(|s| s.rows.get(i).is_some_and(|r| r["Id"] == id)))
                {
                    ui.get_thumbs().set_row_data(i, img);
                }
            },
        )
    }
    let (epoch, n) = state(|s| (s.banners.clone(), s.rows.len().min(5)));
    let ticket = epoch.fetch_add(1, Ordering::Relaxed) + 1;
    if n == 0 {
        state(|s| s.slide.fetch_add(1, Ordering::Relaxed));
        ui.set_hero_ready(false);
    }
    if n < 2 {
        return;
    }
    let weak = ui.as_weak();
    slint::Timer::single_shot(Duration::from_millis(140), move || {
        let Some(ui) = weak.upgrade() else { return };
        if epoch.load(Ordering::Relaxed) != ticket {
            return;
        }
        let start = ui.get_slide() as usize;
        prefetch(
            &ui,
            epoch.clone(),
            ticket,
            (1..=n / 2).map(|i| (start + i) % n).collect(),
        );
        prefetch(
            &ui,
            epoch,
            ticket,
            (n / 2 + 1..n).rev().map(|i| (start + i) % n).collect(),
        );
    });
}
fn prefetch(ui: &WindowUI, epoch: Arc<AtomicUsize>, ticket: usize, mut indices: VecDeque<usize>) {
    if ui.get_playing() {
        return;
    }
    let Some(i) = indices.pop_front() else { return };
    let Some(it) = state(|s| s.rows.get(i).cloned()) else {
        return;
    };
    let guard = epoch.clone();
    request(
        ui,
        &it,
        7,
        if (ui.get_slide() - i as i32).abs() == 1 || i == 4 {
            1
        } else {
            2
        },
        move || guard.load(Ordering::Relaxed) == ticket,
        move |ui, _| {
            prefetch(ui, epoch, ticket, indices);
        },
    );
}
pub(super) fn slide(w: &WindowUI, index: i32) {
    let Some((item, epoch, token)) = state(|s| {
        Some((
            s.rows.get(usize::try_from(index).ok()?)?.clone(),
            s.epoch.clone(),
            s.slide.clone(),
        ))
    }) else {
        return;
    };
    let ticket = epoch.load(Ordering::Relaxed);
    let sequence = token.fetch_add(1, Ordering::Relaxed) + 1;
    let valid = move || {
        epoch.load(Ordering::Relaxed) == ticket && token.load(Ordering::Relaxed) == sequence
    };
    // Index, text and click target are committed before starting any I/O.
    let old = w.get_slide();
    let count = w.get_cards().row_count().min(5) as i32;
    state(|s| s.motion.take());
    w.set_transition_progress(1.);
    w.set_slide_shift(0.);
    if old != index && count > 1 {
        w.set_outgoing(if !w.get_hero_ready() {
            Image::default()
        } else if w.get_swap() {
            w.get_frame_a()
        } else {
            w.get_frame_b()
        });
        let forward = (index - old).rem_euclid(count);
        let direction = if forward * 2 < count || forward * 2 == count && index > old {
            1.0
        } else {
            -1.0
        };
        w.set_slide_direction(direction);
        w.set_transition_progress(0.);
        w.set_slide_shift(direction * 0.075);
        let start = std::time::Instant::now();
        let timer = slint::Timer::default();
        let guard = valid.clone();
        let weak = w.as_weak();
        timer.start(
            slint::TimerMode::Repeated,
            std::time::Duration::from_millis(16),
            move || {
                let Some(ui) = weak.upgrade() else { return };
                let t = (start.elapsed().as_secs_f32() / 0.56).min(1.);
                let eased = t * t * (3. - 2. * t);
                ui.set_transition_progress(eased);
                ui.set_slide_shift(direction * 0.075 * (1. - eased));
                if t >= 1. || !guard() {
                    state(|s| s.motion.take());
                    ui.set_slide_shift(0.);
                    ui.set_transition_progress(1.);
                    ui.set_outgoing(Image::default());
                }
            },
        );
        state(|s| s.motion = Some(timer));
    }
    w.set_slide(index);
    w.set_title_art(Image::default());
    request(w, &item, 5, 1, valid.clone(), |ui, img| {
        ui.set_title_art(img.unwrap_or_default())
    });
    // Never keep the previous title's artwork on a failed or slow request.
    // The small carousel thumbnail can paint while the original loads.
    w.set_hero_ready(false);
    let preview_guard = valid.clone();
    request(w, &item, 8, 1, preview_guard, |ui, img| {
        if !ui.get_hero_ready() {
            if let Some(img) = img {
                display(ui, img)
            }
        }
    });
    let weak = w.as_weak();
    let current = valid.clone();
    let id = text(&item, "Id");
    slint::Timer::single_shot(Duration::from_millis(230), move || {
        if current() {
            if let Some(ui) = weak
                .upgrade()
                .filter(|ui| !ui.get_drawer() && !ui.get_home_loading())
            {
                detail::warm(&ui, id);
            }
        }
    });
    request(w, &item, 7, 0, valid, move |ui, img| {
        let Some(image) = img else { return };
        display(ui, image);
    });
}
fn display(ui: &WindowUI, image: Image) {
    let swap = !ui.get_swap();
    if swap {
        ui.set_frame_a(image)
    } else {
        ui.set_frame_b(image)
    }
    ui.set_swap(swap);
    ui.set_hero_ready(true);
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn banner_never_uses_the_episode_image_or_provider_id() {
        let ep = json!({"Id":"e","Type":"Episode","SeriesId":"s","ProviderIds":{"Tmdb":"22"},"ImageTags":{"Primary":"frame","Thumb":"frame"},"BackdropImageTags":["still"]});
        for mode in [7, 8] {
            assert!(sources(&ep, mode)
                .iter()
                .all(|q| q["id"] == "s" && q["text"] == ""));
        }
        assert_eq!(sources(&ep, 7)[0]["kind"], "TMDBSeries");
        assert_eq!(
            sources(&ep, 9)[0],
            json!({"id":"s","kind":"Primary","text":"","offset":0})
        );
        assert!(sources(&ep, 9).iter().all(|q| q["id"] == "s"));
        assert!(sources(&json!({"Id":"orphan","Type":"Episode"}), 7).is_empty());
        let movie = json!({"Id":"m","Type":"Movie","ProviderIds":{"Tmdb":"123"}});
        assert_eq!(
            sources(&movie, 7)[0],
            json!({"id":"m","kind":"TMDBMovie","text":"123","offset":7})
        );
    }

    #[test]
    fn episode_artwork_never_falls_back_to_the_series() {
        let mut row = json!({"Id":"e2","Type":"Episode","SeriesId":"s","ParentBackdropItemId":"s","ParentBackdropImageTags":["bg"],"ParentThumbItemId":"s","SeriesPrimaryImageTag":"poster"});
        assert!(sources(&row, 6).is_empty());
        row["ImageTags"] = json!({"Thumb":"land","Primary":"frame"});
        row["PrimaryImageItemId"] = json!("s");
        assert_eq!(
            sources(&row, 6),
            vec![json!({"id":"e2","kind":"Thumb","text":"land","offset":2})]
        );
        row["BackdropImageTags"] = json!(["wide"]);
        assert_eq!(sources(&row, 6)[0]["kind"], "Backdrop");
        let mut png = std::io::Cursor::new(Vec::new());
        image::DynamicImage::new_rgba8(13, 20)
            .write_to(&mut png, image::ImageFormat::Png)
            .unwrap();
        assert!(decode(png.into_inner(), 6).is_none())
    }

    #[test]
    fn only_declared_logos_are_fetched() {
        let mut row = json!({"Type":"Episode","Id":"episode","ParentLogoItemId":"series"});
        assert!(sources(&row, 5).is_empty());
        row["ParentLogoImageTag"] = json!("parent");
        assert_eq!(sources(&row, 5)[0]["id"], "series");
        row["ImageTags"] = json!({"Logo":"own"});
        assert_eq!(
            sources(&row, 5),
            vec![json!({"kind":"Logo","id":"episode","text":"own","offset":5})]
        );
    }

    #[test]
    fn logos_preserve_alpha_without_inflating_photos() {
        let mut png = std::io::Cursor::new(Vec::new());
        image::DynamicImage::new_rgba8(11, 10)
            .write_to(&mut png, image::ImageFormat::Png)
            .unwrap();
        let data = png.into_inner();
        assert!(matches!(decode(data.clone(), 0), Some(Pixels::Photo(_))));
        let Some(Pixels::Logo(buf)) = decode(data, 5) else {
            panic!("not a transparent logo")
        };
        assert_eq!(buf.as_bytes()[3], 0);
    }
}
