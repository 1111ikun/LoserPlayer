//! Parking the browser must not reset navigation, the live player or the
//! account. Keep the models and their scroll state, drop reconstructible art.
use super::*;
use crate::LibraryUI;
use std::time::Duration;

thread_local! {
    static IDLE: slint::Timer = slint::Timer::default();
}

pub(crate) fn hide(ui: &WindowUI) {
    ui.set_in_tray(true);
    let w = ui.as_weak();
    // A short trip to the tray should be instant in both directions.
    IDLE.with(|timer| {
        timer.start(
            slint::TimerMode::SingleShot,
            Duration::from_secs(2),
            move || {
                if let Some(ui) = w.upgrade().filter(|ui| ui.get_in_tray()) {
                    suspend(&ui);
                }
            },
        )
    });
}

fn clear_cards(cards: ModelRc<Card>) {
    for (i, mut card) in cards.iter().enumerate() {
        if card.has_art {
            card.art = Image::default();
            card.has_art = false;
            cards.set_row_data(i, card);
        }
    }
}

fn suspend(ui: &WindowUI) {
    ui.set_art_suspended(true);
    state(|s| {
        s.motion.take();
        s.decoded = art::Decoded::default();
        s.slide.fetch_add(1, Ordering::Relaxed);
        s.banners.fetch_add(1, Ordering::Relaxed);
    });
    ui.set_transition_progress(1.);
    ui.set_slide_shift(0.);
    ui.set_hero_ready(false);
    ui.set_frame_a(Image::default());
    ui.set_frame_b(Image::default());
    ui.set_outgoing(Image::default());
    ui.set_title_art(Image::default());
    ui.set_backdrop(Image::default());
    ui.set_detail_logo(Image::default());
    ui.set_person_art(Image::default());
    ui.set_thumbs(ModelRc::default());
    for list in [
        ui.get_cards(),
        ui.get_continuing(),
        ui.get_libraries(),
        ui.get_episode_cards(),
    ] {
        clear_cards(list);
    }
    for group in ui.get_shelves().iter().chain(ui.get_details().iter()) {
        clear_cards(group.cards);
    }
    let l = ui.global::<LibraryUI>();
    for list in [l.get_results(), l.get_home(), l.get_shows()] {
        for (i, mut feat) in list.iter().enumerate() {
            if feat.art.size().width > 0 {
                feat.art = Image::default();
                list.set_row_data(i, feat);
            }
        }
    }
    l.set_logo(Image::default());
    let mut h = l.get_hero();
    h.art = Image::default();
    l.set_hero(h);
    let mut f = l.get_movie();
    f.art = Image::default();
    l.set_movie(f);
    release_idle(ui);
}

pub(super) fn release_idle(ui: &WindowUI) {
    if ui.get_playing() {
        return;
    }
    let login = state(|s| s.login);
    mpv::release_idle(login);
    thread::spawn(move || {
        let _ = net::request(json!({"op":"trim-images","kind":"tray","loginID":login}));
    });
}

pub(crate) fn restore(ui: &WindowUI) {
    IDLE.with(|t| t.stop());
    ui.set_in_tray(false);
    if !ui.get_art_suspended() {
        return;
    }
    ui.set_art_suspended(false);
    // Do not re-query any media list, PlaybackInfo or the account. Rebuild
    // the image requests using the same identity guards as the original view.
    let (page, rows, resume, views) = state(|s| {
        let count =
            if ui.get_tab() == "latest" && !s.rails.fallback && ui.get_shelves().row_count() > 0 {
                0
            } else {
                s.rows.len()
            };
        (
            s.page.clone(),
            s.rows[..count].to_vec(),
            s.continuing.clone(),
            s.views.clone(),
        )
    });
    if ui.get_tab() == "latest" && !ui.get_no_banner() && ui.get_cards().row_count() > 0 {
        art::prepare_slides(ui);
    }
    detail::restore_images(ui);
    episodes::restore_images(ui);
    library::restore_images(ui);
    person_image(ui, &page);
    library_images(ui, &views);
    art::posters(ui, &resume, 1);
    art::posters(ui, &rows, if ui.get_wide() { 3 } else { 0 });
    ui.window().request_redraw();
}
