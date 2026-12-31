//! The Windows compositor moves retained text surfaces at display refresh.
//! Lua owns timing, admission and filtering. Only scene changes cross the
//! player bridge, so video FPS and Lua scheduling do not drive the animation.
use crate::danmu_motion::{local_x, sample_time, Latest, Motion, MAX_ROWS};
use crate::mpv::Player;
use serde_json::Value;
use std::collections::HashMap;
use std::sync::{
    mpsc::{channel, Receiver, Sender, TryRecvError},
    Arc,
};
use std::{thread, time::Instant};
use windows::{
    core::{w, Interface, Result},
    Win32::{
        Foundation::{HMODULE, HWND, POINT},
        Graphics::{
            Direct2D::{
                Common::{
                    D2D1_ALPHA_MODE_PREMULTIPLIED, D2D1_COLOR_F, D2D1_COMPOSITE_MODE_SOURCE_OVER,
                    D2D1_PIXEL_FORMAT, D2D_RECT_F, D2D_SIZE_U,
                },
                *,
            },
            Direct3D::D3D_DRIVER_TYPE_HARDWARE,
            Direct3D11::*,
            DirectComposition::*,
            DirectWrite::*,
            Dxgi::{Common::*, IDXGIDevice},
        },
        System::Com::{CoInitializeEx, CoUninitialize, COINIT_MULTITHREADED},
    },
};
use windows_numerics::Vector2;

#[derive(Default)]
pub struct Overlay {
    worker: Option<Worker>,
    unavailable: bool,
}

struct Frame {
    hwnd: isize,
    player_seconds: f64,
    received: Instant,
    data: Vec<u8>,
}

impl Overlay {
    pub fn submit(&mut self, player: &Player, data: Vec<u8>) {
        if self.unavailable {
            return;
        }
        let clear = data == b"{}";
        if clear && self.worker.is_none() {
            return;
        }
        let received = Instant::now();
        let player_seconds = player.clock_seconds();
        // Only the player thread may access libmpv. The window handle is
        // validated here and never taken from the script or the server.
        let hwnd = if clear {
            0
        } else if let Some(hwnd) = player.root_window() {
            hwnd
        } else {
            return self.fallback(player);
        };
        if self.worker.is_none() {
            self.worker = Worker::start().ok();
        }
        if let Some(worker) = &self.worker {
            worker.queue.submit(Frame {
                hwnd,
                player_seconds,
                received,
                data,
            });
        } else {
            self.fallback(player);
        }
    }

    pub fn poll(&mut self, player: &Player) {
        if let Some(worker) = &self.worker {
            match worker.ready.try_recv() {
                Ok(()) => {
                    let _ = player.command(&["script-message", "lp-danmu-active"]);
                }
                Err(TryRecvError::Disconnected) => self.fallback(player),
                Err(TryRecvError::Empty) => (),
            }
        }
    }

    fn fallback(&mut self, player: &Player) {
        self.worker = None;
        self.unavailable = true;
        let _ = player.command(&["script-message", "lp-danmu-fallback"]);
    }
}

struct Worker {
    queue: Arc<Latest<Frame>>,
    ready: Receiver<()>,
    handle: Option<thread::JoinHandle<()>>,
}

impl Drop for Worker {
    fn drop(&mut self) {
        self.queue.close();
        if let Some(handle) = self.handle.take() {
            let _ = handle.join();
        }
    }
}

impl Worker {
    fn start() -> std::io::Result<Self> {
        let queue = Arc::new(Latest::default());
        let pending = queue.clone();
        let (tx, ready) = channel();
        let handle = thread::Builder::new()
            .name("Danmaku".into())
            .spawn(move || {
                // All COM resources are created and released on this thread.
                // Closing the ready channel signals a renderer failure even
                // when the player is paused and no new cues are arriving.
                if unsafe { CoInitializeEx(None, COINIT_MULTITHREADED) }.is_ok() {
                    let _ = Self::run(&pending, &tx);
                    unsafe { CoUninitialize() };
                }
            })?;
        Ok(Self {
            queue,
            ready,
            handle: Some(handle),
        })
    }

    fn run(queue: &Latest<Frame>, ready: &Sender<()>) -> Result<()> {
        let mut scene: Option<Scene> = None;
        let mut announced = false;
        while let Some(frame) = queue.take() {
            let Ok(data) = serde_json::from_slice::<Value>(&frame.data) else {
                continue;
            };
            let rows = data["rows"]
                .as_array()
                .map(Vec::as_slice)
                .unwrap_or_default();
            if rows.is_empty() {
                if let Some(scene) = &mut scene {
                    scene.clear()?;
                }
                continue;
            }
            if rows.len() > MAX_ROWS || frame.hwnd == 0 {
                return Err(windows::core::Error::empty());
            }
            if scene.as_ref().is_none_or(|s| s.hwnd != frame.hwnd) {
                drop(scene.take());
                scene = Some(Scene::new(frame.hwnd)?);
            }
            let sampled = sample_time(frame.received, frame.player_seconds, data["at"].as_f64());
            if let Some(scene) = &mut scene {
                scene.update(&data, rows, sampled)?;
            }
            if !announced {
                let _ = ready.send(());
                announced = true;
            }
        }
        Ok(())
    }
}

// Resolve this Windows 11 API dynamically to keep Windows 10 compatible.
// Pair successful boost requests with releases on idle, pause and teardown.
struct Refresh {
    module: Option<libloading::os::windows::Library>,
    active: bool,
}

impl Refresh {
    fn set(&mut self, active: bool) {
        if self.active == active {
            return;
        }
        type Boost = unsafe extern "system" fn(i32) -> windows::core::HRESULT;
        if let Some(module) = &self.module {
            unsafe {
                if let Ok(boost) = module.get::<Boost>(b"DCompositionBoostCompositorClock\0") {
                    if boost(active.into()).is_ok() {
                        self.active = active;
                    }
                }
            }
        }
    }
}

impl Drop for Refresh {
    fn drop(&mut self) {
        self.set(false);
    }
}

// Draw the original glyphs once, including color emoji. The contour is a
// centered dilation of their coverage, with no offset copies of the text.
// Both passes are baked into the same retained surface before it moves.
fn draw_stamp(
    dc: &ID2D1DeviceContext,
    rect: D2D_RECT_F,
    origin: Vector2,
    size: f32,
    pad: f32,
    layout: &IDWriteTextLayout,
    fill: &ID2D1SolidColorBrush,
    options: D2D1_DRAW_TEXT_OPTIONS,
) -> Result<()> {
    unsafe {
        let pixels = D2D_SIZE_U {
            width: rect.right as u32,
            height: rect.bottom as u32,
        };
        let target = dc.CreateCompatibleRenderTarget(
            None,
            Some(&pixels),
            Some(&D2D1_PIXEL_FORMAT {
                format: DXGI_FORMAT_B8G8R8A8_UNORM,
                alphaMode: D2D1_ALPHA_MODE_PREMULTIPLIED,
            }),
            D2D1_COMPATIBLE_RENDER_TARGET_OPTIONS_NONE,
        )?;
        target.SetDpi(96., 96.);
        target.SetTextAntialiasMode(D2D1_TEXT_ANTIALIAS_MODE_GRAYSCALE);
        target.BeginDraw();
        target.Clear(None);
        target.DrawTextLayout(Vector2 { X: pad, Y: pad }, layout, fill, options);
        target.EndDraw(None, None)?;
        let text = target.GetBitmap()?;

        let grow = dc.CreateEffect(&CLSID_D2D1Morphology)?;
        grow.SetInput(0, &text, true);
        grow.SetValue(
            D2D1_MORPHOLOGY_PROP_MODE.0 as u32,
            D2D1_PROPERTY_TYPE_ENUM,
            &D2D1_MORPHOLOGY_MODE_DILATE.0.to_ne_bytes(),
        )?;
        // Use an odd kernel so the outer edge is centered on each stem.
        let radius = (size * 0.027).round().clamp(1., 3.) as u32;
        let kernel = (radius * 2 + 1).to_ne_bytes();
        for prop in [D2D1_MORPHOLOGY_PROP_WIDTH, D2D1_MORPHOLOGY_PROP_HEIGHT] {
            grow.SetValue(prop.0 as u32, D2D1_PROPERTY_TYPE_UINT32, &kernel)?;
        }
        let outline = dc.CreateEffect(&CLSID_D2D1ColorMatrix)?;
        outline.SetInput(0, &grow.GetOutput()?, true);
        // Keep only coverage in the black contour, independent of glyph
        // color. Overall opacity is still applied by the composition root.
        let mut matrix = [[0u8; 4]; 20];
        matrix[3 * 4 + 3] = 0.80f32.to_ne_bytes();
        outline.SetValue(
            D2D1_COLORMATRIX_PROP_COLOR_MATRIX.0 as u32,
            D2D1_PROPERTY_TYPE_MATRIX_5X4,
            matrix.as_flattened(),
        )?;
        // Dilation expands the effect's bounds. Use identical source and
        // destination origins to prevent a displaced outline on the atlas.
        for image in [outline.GetOutput()?, text.cast::<ID2D1Image>()?] {
            dc.DrawImage(
                &image,
                Some(&origin),
                Some(&rect),
                D2D1_INTERPOLATION_MODE_NEAREST_NEIGHBOR,
                D2D1_COMPOSITE_MODE_SOURCE_OVER,
            );
        }
        Ok(())
    }
}

struct Sprite {
    visual: IDCompositionVisual2,
    width: f32,
    scroll: bool,
    x: f32,
    fresh: bool,
}
struct Scene {
    hwnd: isize,
    device: IDCompositionDesktopDevice,
    target: IDCompositionTarget,
    root: IDCompositionVisual2,
    track: IDCompositionVisual2,
    motion: Motion,
    text: IDWriteFactory,
    fade: IDCompositionEffectGroup,
    active: HashMap<u64, Sprite>,
    spare: HashMap<u64, Sprite>,
    font: Option<(f32, IDWriteTextFormat)>,
    refresh: Refresh,
    opacity: Option<f32>,
    clip: f32,
}
impl Drop for Scene {
    fn drop(&mut self) {
        // libmpv can keep this HWND for the next episode. Detach all
        // surfaces before returning it to the reusable player.
        unsafe {
            let _ = self.target.SetRoot(None);
            let _ = self.device.Commit();
        }
    }
}
impl Scene {
    fn new(hwnd: isize) -> Result<Self> {
        unsafe {
            let mut gpu = None;
            D3D11CreateDevice(
                None,
                D3D_DRIVER_TYPE_HARDWARE,
                HMODULE::default(),
                D3D11_CREATE_DEVICE_BGRA_SUPPORT,
                None,
                D3D11_SDK_VERSION,
                Some(&mut gpu),
                None,
                None,
            )?;
            let dxgi: IDXGIDevice = gpu.ok_or_else(windows::core::Error::empty)?.cast()?;
            let d2d = D2D1CreateDevice(&dxgi, None)?;
            let device: IDCompositionDesktopDevice = DCompositionCreateDevice2(&d2d)?;
            let target = device.CreateTargetForHwnd(HWND(hwnd as _), true)?;
            let root = device.CreateVisual()?;
            root.SetBitmapInterpolationMode(DCOMPOSITION_BITMAP_INTERPOLATION_MODE_LINEAR)?;
            let track = device.CreateVisual()?;
            root.AddVisual(&track, true, None)?;
            let fade = device.CreateEffectGroup()?;
            root.SetEffect(&fade)?;
            target.SetRoot(&root)?;
            let text = DWriteCreateFactory(DWRITE_FACTORY_TYPE_SHARED)?;
            Ok(Self {
                hwnd,
                device,
                target,
                fade,
                root,
                track,
                motion: Motion::default(),
                text,
                active: HashMap::new(),
                spare: HashMap::new(),
                font: None,
                refresh: Refresh {
                    module: libloading::os::windows::Library::open_already_loaded("dcomp.dll").ok(),
                    active: false,
                },
                opacity: None,
                clip: 0.,
            })
        }
    }
    fn clear(&mut self) -> Result<()> {
        if !self.active.is_empty() {
            unsafe {
                self.track.RemoveAllVisuals()?;
                self.track.SetOffsetX2(0.)?;
                self.motion = Motion::default();
                self.root.RemoveAllVisuals()?;
                self.root.AddVisual(&self.track, true, None)?;
                self.device.Commit()?;
            }
            self.active.clear();
            self.refresh.set(false);
        }
        Ok(())
    }
    fn sprite(&mut self, row: &Value, size: f32, monochrome: bool) -> Result<Sprite> {
        let chars: Vec<u16> = row["text"]
            .as_str()
            .unwrap_or("")
            .encode_utf16()
            .take(256)
            .collect();
        let color = row["color"].as_u64().unwrap_or(0xffffff);
        let pad = (size * 0.055).ceil().clamp(2., 8.);
        unsafe {
            if self.font.as_ref().is_none_or(|(px, _)| *px != size) {
                let font = self.text.CreateTextFormat(
                    w!("Microsoft YaHei UI"),
                    None,
                    DWRITE_FONT_WEIGHT_SEMI_BOLD,
                    DWRITE_FONT_STYLE_NORMAL,
                    DWRITE_FONT_STRETCH_NORMAL,
                    size,
                    w!("zh-CN"),
                )?;
                font.SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP)?;
                self.font = Some((size, font));
            }
            let (_, font) = self.font.as_ref().unwrap();
            let layout = self
                .text
                .CreateTextLayout(&chars, font, 16384., size * 2.)?;
            let mut metrics = DWRITE_TEXT_METRICS::default();
            layout.GetMetrics(&mut metrics)?;
            let width = metrics.width.ceil() + pad * 2.;
            let height = metrics.height.ceil() + pad * 2.;
            // One texel per physical pixel. Keep the stroke and fill in
            // the same texture and interpolate only the final translation.
            let surface = self.device.CreateSurface(
                width as u32,
                height as u32,
                DXGI_FORMAT_B8G8R8A8_UNORM,
                DXGI_ALPHA_MODE_PREMULTIPLIED,
            )?;
            let mut offset = POINT::default();
            let dc: ID2D1DeviceContext = surface.BeginDraw(None, &mut offset)?;
            // BeginDraw supplies an atlas origin and an already-open D2D
            // context. Pair it with EndDraw even if allocating a brush fails.
            let draw = (|| -> Result<()> {
                dc.SetDpi(96., 96.);
                dc.Clear(None);
                dc.SetTextAntialiasMode(D2D1_TEXT_ANTIALIAS_MODE_GRAYSCALE);
                let channel = |bits: u32| ((color >> bits) & 255) as f32 / 255.;
                let fill = dc.CreateSolidColorBrush(
                    &D2D1_COLOR_F {
                        r: channel(16),
                        g: channel(8),
                        b: channel(0),
                        a: 1.,
                    },
                    None,
                )?;
                let options = if monochrome {
                    D2D1_DRAW_TEXT_OPTIONS_NONE
                } else {
                    D2D1_DRAW_TEXT_OPTIONS_ENABLE_COLOR_FONT
                };
                let origin = Vector2 {
                    X: offset.x as f32,
                    Y: offset.y as f32,
                };
                let rect = D2D_RECT_F {
                    left: 0.,
                    top: 0.,
                    right: width,
                    bottom: height,
                };
                if draw_stamp(&dc, rect, origin, size, pad, &layout, &fill, options).is_err() {
                    // An optional effect may be unavailable on older drivers.
                    dc.DrawTextLayout(
                        Vector2 {
                            X: origin.X + pad,
                            Y: origin.Y + pad,
                        },
                        &layout,
                        &fill,
                        options,
                    );
                }
                Ok(())
            })();
            drop(dc);
            surface.EndDraw()?;
            draw?;
            let visual = self.device.CreateVisual()?;
            visual.SetContent(&surface)?;
            visual.SetOffsetY2((number(row, "y") - pad).round())?;
            Ok(Sprite {
                visual,
                width,
                scroll: row["scroll"] == true,
                x: number(row, "x"),
                fresh: true,
            })
        }
    }
    fn update(&mut self, frame: &Value, rows: &[Value], sampled: Instant) -> Result<()> {
        let width = number(frame, "width").clamp(1., 16384.);
        let size = number(frame, "size").round().clamp(8., 160.);
        let opacity = number(frame, "opacity").clamp(0., 1.);
        let clip = number(frame, "clip");
        let running = frame["running"] == true;
        let mut scrolling = false;
        let mut previous = std::mem::take(&mut self.active);
        self.active = std::mem::take(&mut self.spare);
        unsafe {
            if self.opacity != Some(opacity) {
                self.fade.SetOpacity2(opacity)?;
                self.opacity = Some(opacity);
            }
            if clip != self.clip {
                if clip > 0. {
                    self.root.SetClip2(&D2D_RECT_F {
                        left: 0.,
                        top: 0.,
                        right: clip,
                        bottom: 16384.,
                    })?;
                } else {
                    self.root.SetClip(None)?;
                }
                self.clip = clip;
            }
            for row in rows {
                let Some(id) = row["id"].as_u64() else {
                    continue;
                };
                if self.active.contains_key(&id) {
                    continue;
                }
                let sp = if let Some(old) = previous.remove(&id) {
                    old
                } else {
                    let new = self.sprite(row, size, frame["monochrome"] == true)?;
                    if new.scroll {
                        self.track.AddVisual(&new.visual, true, None)?;
                    } else {
                        new.visual
                            .SetOffsetX2(((width - new.width) * 0.5).round())?;
                        self.root.AddVisual(&new.visual, true, None)?;
                    }
                    new
                };
                scrolling |= sp.scroll;
                self.active.insert(id, sp);
            }
            for (_, old) in previous.drain() {
                let parent = if old.scroll { &self.track } else { &self.root };
                parent.RemoveVisual(&old.visual)?;
            }
            self.spare = previous;

            // Sample after the batch is ready. The same tick anchors all
            // entries and transitions, regardless of how long painting took.
            let moving = running && scrolling;
            self.refresh.set(moving);
            let velocity = if moving {
                width / number(frame, "seconds").clamp(2., 64.)
            } else {
                0.
            };
            let now = Instant::now();
            let step = self.motion.step(now, velocity);
            // Only starting a new animation needs a compositor timestamp.
            // If statistics are unavailable DWM starts it on the next frame.
            let timing = if moving && step.restart {
                self.device
                    .GetFrameStatistics()
                    .ok()
                    .filter(|t| t.currentTime > 0)
            } else {
                None
            };
            for sp in self.active.values_mut().filter(|s| s.scroll) {
                if sp.fresh {
                    sp.x = local_x(sp.x, sampled, now, velocity, step.offset);
                    sp.fresh = false;
                } else if step.shift != 0. {
                    sp.x += step.shift;
                } else {
                    continue;
                }
                sp.visual.SetOffsetX2(sp.x)?;
            }
            if step.restart {
                if moving {
                    let curve = self.device.CreateAnimation()?;
                    if let Some(t) = timing {
                        let _ = curve.SetAbsoluteBeginTime(t.currentTime);
                    }
                    // The final segment runs until we change speed, pause,
                    // shift the origin or clear the scene.
                    curve.AddCubic(0., step.offset, -velocity, 0., 0.)?;
                    self.track.SetOffsetX(&curve)?;
                } else {
                    self.track.SetOffsetX2(step.offset)?;
                }
            }
            self.device.Commit()
        }
    }
}
fn number(row: &Value, key: &str) -> f32 {
    row[key].as_f64().unwrap_or(0.) as f32
}
