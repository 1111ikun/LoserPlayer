//! Timing shared by the Windows overlay and its platform-independent tests.
use std::sync::{Condvar, Mutex};
use std::time::{Duration, Instant};

// The source allows 18 cues per media second. Allow a 16 s crossing,
// 2 s of lookahead at 4x, partial seconds and one outgoing tail per lane.
pub const MAX_ROWS: usize = 384;

// Each update is a full snapshot. While the worker paints, keep just the
// newest one, including clears and seeks, instead of replaying stale frames.
pub struct Latest<T> {
    state: Mutex<Pending<T>>,
    wake: Condvar,
}

struct Pending<T> {
    frame: Option<T>,
    closed: bool,
}

impl<T> Default for Latest<T> {
    fn default() -> Self {
        Self {
            state: Mutex::new(Pending {
                frame: None,
                closed: false,
            }),
            wake: Condvar::new(),
        }
    }
}

impl<T> Latest<T> {
    pub fn submit(&self, frame: T) {
        self.state.lock().unwrap().frame = Some(frame);
        self.wake.notify_one();
    }

    pub fn take(&self) -> Option<T> {
        let lock = self.state.lock().unwrap();
        self.wake
            .wait_while(lock, |p| !p.closed && p.frame.is_none())
            .unwrap()
            .frame
            .take()
    }

    pub fn close(&self) {
        let mut state = self.state.lock().unwrap();
        state.closed = true;
        state.frame = None;
        self.wake.notify_one();
    }
}

pub fn sample_time(received: Instant, player_seconds: f64, sent: Option<f64>) -> Instant {
    // Both libmpv timestamps are on the same monotonic clock. An older
    // controls.lua may omit the sample time altogether.
    let age = player_seconds - sent.unwrap_or(player_seconds);
    if (0.0..=1.0).contains(&age) {
        received
            .checked_sub(Duration::from_secs_f64(age))
            .unwrap_or(received)
    } else {
        received
    }
}

// One compositor animation translates the parent of every scrolling row.
// Child coordinates stay local to that parent. Periodically move the
// origin near zero to retain subpixel precision even in multi-hour videos.
#[derive(Default)]
pub struct Motion {
    origin: f32,
    began: Option<Instant>,
    velocity: f32,
}

pub struct Step {
    pub offset: f32,
    pub shift: f32,
    pub restart: bool,
}

impl Motion {
    pub fn step(&mut self, now: Instant, velocity: f32) -> Step {
        let start = self.began.unwrap_or(now);
        let elapsed = now.saturating_duration_since(start).as_secs_f64();
        let x = (self.origin as f64 - self.velocity as f64 * elapsed) as f32;
        let shift = if x.abs() >= 16384. { x } else { 0. };
        let restart = shift != 0. || self.velocity != velocity;
        let offset = x - shift;
        if restart {
            self.origin = offset;
            self.began = Some(start.max(now));
            self.velocity = velocity;
        }
        Step {
            offset,
            shift,
            restart,
        }
    }
}

// The media position in Lua was sampled before queuing and painting.
// Convert it once to the local coordinates of the moving parent.
pub fn local_x(x: f32, sampled: Instant, now: Instant, velocity: f32, offset: f32) -> f32 {
    let age = now.saturating_duration_since(sampled).as_secs_f64();
    (x as f64 - velocity as f64 * age - offset as f64) as f32
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn latest_scene_replaces_queued_bursts_and_close_wakes_the_worker() {
        let q = Latest::default();
        for id in 1..=MAX_ROWS {
            q.submit(id);
        }
        assert_eq!(q.take(), Some(MAX_ROWS));
        q.submit(100);
        q.submit(0); // clear on seek
        assert_eq!(q.take(), Some(0));
        std::thread::scope(|s| {
            let worker = s.spawn(|| q.take());
            q.close();
            assert_eq!(worker.join().unwrap(), None);
        });
    }

    #[test]
    fn queue_and_paint_delays_do_not_change_the_entry_time() {
        let received = Instant::now();
        let sampled = sample_time(received, 1.04, Some(1.0));
        for rate in [0.25, 1., 2., 4.] {
            let v = 240. * rate;
            let mut motion = Motion::default();
            motion.step(sampled, v);
            // 40 ms in mpv, then 60 ms to draw the whole batch.
            let now = received + Duration::from_millis(60);
            let x = local_x(1920. + v * 0.5, sampled, now, v, motion.step(now, v).offset);
            assert_eq!(
                x + motion.step(now + Duration::from_millis(400), v).offset,
                1920.
            );
        }
        assert_eq!(received, sample_time(received, 1.04, None));
        assert_eq!(received, sample_time(received, 1.04, Some(1.05)));
    }

    #[test]
    fn mass_admissions_leave_the_same_animation_running() {
        let mut motion = Motion::default();
        let now = Instant::now();
        assert!(motion.step(now, 240.).restart);
        for i in 1..=1000 {
            let step = motion.step(now + Duration::from_millis(i * 20), 240.);
            assert!(!step.restart);
            assert!((step.offset + 4.8 * i as f32).abs() < 0.001);
        }
    }

    #[test]
    fn pause_resume_and_rate_changes_use_previous_velocity_until_the_switch() {
        let start = Instant::now();
        let mut motion = Motion::default();
        let mut at =
            |ms, speed| 800. + motion.step(start + Duration::from_millis(ms), speed).offset;
        assert_eq!(at(0, 100.), 800.);
        assert_eq!(at(120, 200.), 788.);
        assert_eq!(at(120, 200.), 788.);
        assert_eq!(at(320, 0.), 748.);
        assert_eq!(at(5320, 400.), 748.);
        assert_eq!(at(5340, 25.), 740.);
        assert_eq!(at(5340, 100.), 740.);
        assert_eq!(at(5341, 100.), 739.9);
    }

    #[test]
    fn origin_shift_preserves_positions_and_subpixel_steps() {
        let start = Instant::now();
        let mut motion = Motion::default();
        motion.step(start, 800.);
        let now = start + Duration::from_secs(21);
        let step = motion.step(now, 800.);
        assert!(step.restart && step.offset == 0.);
        let child = 17000. + step.shift;
        assert_eq!(child, 200.);
        assert_eq!(
            child + motion.step(now + Duration::from_micros(625), 800.).offset,
            199.5
        );
    }
}
