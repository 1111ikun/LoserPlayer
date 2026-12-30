//! The Windows compositor moves retained text surfaces at display refresh.
//! Lua owns timing, admission and filtering. Only scene changes cross the
//! player bridge, so video FPS and Lua scheduling do not drive the animation.
use crate::mpv::Player;
use serde_json::Value;
use std::collections::HashMap;
use windows::{
    core::{w, Interface, Result},
    Win32::{
        Foundation::{HMODULE, HWND, POINT},
        Graphics::{
            Direct2D::{
                Common::{D2D1_COLOR_F, D2D_RECT_F},
                *,
            },
            Direct3D::D3D_DRIVER_TYPE_HARDWARE,
            Direct3D11::*,
            DirectComposition::*,
            DirectWrite::*,
            Dxgi::{Common::*, IDXGIDevice},
        },
    },
};
use windows_numerics::{Matrix3x2, Vector2};

#[derive(Default)]
pub struct Overlay {
    scene: Option<Scene>,
    unavailable: bool,
}

impl Overlay {
    pub fn present(&mut self, player: &Player, frame: &Value) -> bool {
        if self.unavailable {
            return false;
        }
        // All COM objects live on the player thread. The HWND is validated
        // by Player, never taken from a script or a service response.
        if self.update(player, frame).is_err() {
            self.scene = None;
            self.unavailable = true;
            return false;
        }
        true
    }
    fn update(&mut self, player: &Player, frame: &Value) -> Result<()> {
        let rows = frame["rows"]
            .as_array()
            .map(Vec::as_slice)
            .unwrap_or_default();
        if rows.is_empty() {
            if let Some(scene) = self.scene.as_mut() {
                scene.clear()?;
            }
            return Ok(());
        }
        let Some(hwnd) = player.root_window() else {
            return Err(windows::core::Error::empty());
        };
        if self.scene.as_ref().is_none_or(|s| s.hwnd != hwnd) {
            self.scene = None;
            self.scene = Some(Scene::new(hwnd)?);
        }
        self.scene
            .as_mut()
            .ok_or_else(windows::core::Error::empty)?
            .update(frame, rows)
    }
}
struct Sprite {
    visual: IDCompositionVisual2,
    width: f32,
    origin: f32,
    began: i64,
    velocity: f32,
}
struct Scene {
    hwnd: isize,
    device: IDCompositionDesktopDevice,
    target: IDCompositionTarget,
    root: IDCompositionVisual2,
    text: IDWriteFactory,
    fade: IDCompositionEffectGroup,
    active: HashMap<u64, Sprite>,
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
                text,
                active: HashMap::new(),
            })
        }
    }
    fn clear(&mut self) -> Result<()> {
        if !self.active.is_empty() {
            unsafe {
                self.root.RemoveAllVisuals()?;
                self.device.Commit()?;
            }
            self.active.clear();
        }
        Ok(())
    }
    fn sprite(&self, row: &Value, size: f32, monochrome: bool) -> Result<Sprite> {
        let chars: Vec<u16> = row["text"]
            .as_str()
            .unwrap_or("")
            .encode_utf16()
            .take(256)
            .collect();
        let color = row["color"].as_u64().unwrap_or(0xffffff);
        let pad = (size * 0.055).ceil().clamp(2., 8.);
        unsafe {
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
            let layout = self
                .text
                .CreateTextLayout(&chars, &font, 16384., size * 2.)?;
            let mut metrics = DWRITE_TEXT_METRICS::default();
            layout.GetMetrics(&mut metrics)?;
            let width = metrics.width.ceil() + pad * 2.;
            // Preserve the shape of thin stems at fractional screen positions.
            // Only scrolling text needs extra samples along the motion axis.
            let samples = if row["scroll"] == true && width <= 4096. {
                2.
            } else {
                1.
            };
            let surface = self.device.CreateSurface(
                (width * samples) as u32,
                (metrics.height.ceil() + pad * 2.) as u32,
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
                let edge = dc.CreateSolidColorBrush(
                    &D2D1_COLOR_F {
                        r: 0.,
                        g: 0.,
                        b: 0.,
                        a: 0.6,
                    },
                    None,
                )?;
                dc.SetTransform(&Matrix3x2 {
                    M11: samples,
                    M22: 1.,
                    M31: offset.x as f32,
                    M32: offset.y as f32,
                    ..Default::default()
                });
                let (x, y) = (pad, pad);
                let border = (size * 0.045).round().clamp(1., 5.);
                for (dx, dy) in [
                    (-1., 0.),
                    (1., 0.),
                    (0., -1.),
                    (0., 1.),
                    (-0.7, -0.7),
                    (0.7, 0.7),
                    (0.7, -0.7),
                    (-0.7, 0.7),
                ] {
                    dc.DrawTextLayout(
                        Vector2 {
                            X: x + dx * border,
                            Y: y + dy * border,
                        },
                        &layout,
                        &edge,
                        D2D1_DRAW_TEXT_OPTIONS_NONE,
                    );
                }
                dc.DrawTextLayout(
                    Vector2 { X: x, Y: y },
                    &layout,
                    &fill,
                    if monochrome {
                        D2D1_DRAW_TEXT_OPTIONS_NONE
                    } else {
                        D2D1_DRAW_TEXT_OPTIONS_ENABLE_COLOR_FONT
                    },
                );
                Ok(())
            })();
            drop(dc);
            surface.EndDraw()?;
            draw?;
            let visual = self.device.CreateVisual()?;
            if samples > 1. {
                // Keep the parent animation in physical screen pixels.
                let ink = self.device.CreateVisual()?;
                ink.SetContent(&surface)?;
                ink.SetTransform2(&Matrix3x2 {
                    M11: 1. / samples,
                    M22: 1.,
                    ..Default::default()
                })?;
                visual.AddVisual(&ink, true, None)?;
            } else {
                visual.SetContent(&surface)?;
            }
            visual.SetOffsetY2((number(row, "y") - pad).round())?;
            Ok(Sprite {
                visual,
                width,
                origin: 0.,
                began: 0,
                velocity: 0.,
            })
        }
    }
    fn update(&mut self, frame: &Value, rows: &[Value]) -> Result<()> {
        let width = number(frame, "width").clamp(1., 16384.);
        let size = number(frame, "size").round().clamp(8., 160.);
        let opacity = number(frame, "opacity").clamp(0., 1.);
        // A screen takes 8–16 media seconds, from 4x down to 0.25x.
        let speed = width / number(frame, "seconds").clamp(2., 64.);
        let running = frame["running"] == true;
        let mut previous = std::mem::take(&mut self.active);
        unsafe {
            // Apply opacity after fill and outline have been composited.
            // Overlapping outline strokes must not darken translucent text.
            self.fade.SetOpacity2(opacity)?;
            let clip = number(frame, "clip");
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
            let timing = self
                .device
                .GetFrameStatistics()
                .ok()
                .filter(|s| s.currentTime > 0 && s.timeFrequency > 0);
            for row in rows.iter().take(64) {
                let Some(id) = row["id"].as_u64() else {
                    continue;
                };
                let scroll = row["scroll"] == true;
                let velocity = if running && scroll { speed } else { 0. };
                let mut sp = match previous.remove(&id) {
                    Some(old) if old.velocity == velocity => {
                        self.active.insert(id, old);
                        continue;
                    }
                    Some(old) => old,
                    None => {
                        let new = self.sprite(row, size, frame["monochrome"] == true)?;
                        self.root.AddVisual(&new.visual, true, None)?;
                        new
                    }
                };
                // A script message can sit in the mpv queue. At a pause or
                // speed change continue from the compositor's current position,
                // even if that message carries an older video timestamp.
                let x = if let Some(t) = timing.as_ref().filter(|_| sp.began > 0 && scroll) {
                    let age = (t.currentTime - sp.began).max(0) as f64 / t.timeFrequency as f64;
                    (sp.origin - sp.velocity * age as f32).max(-sp.width)
                } else if scroll {
                    number(row, "x")
                } else {
                    ((width - sp.width) * 0.5).round()
                };
                sp.origin = x;
                sp.began = timing.as_ref().map_or(0, |t| t.currentTime);
                if velocity > 0. && x > -sp.width {
                    let curve = self.device.CreateAnimation()?;
                    if sp.began > 0 && curve.SetAbsoluteBeginTime(sp.began).is_err() {
                        sp.began = 0;
                    }
                    curve.AddCubic(0., x, -velocity, 0., 0.)?;
                    curve.End(((x + sp.width) / velocity) as f64, -sp.width)?;
                    sp.visual.SetOffsetX(&curve)?;
                } else {
                    sp.visual.SetOffsetX2(x)?;
                }
                sp.velocity = velocity;
                self.active.insert(id, sp);
            }
            for old in previous.values() {
                self.root.RemoveVisual(&old.visual)?;
            }
            self.device.Commit()
        }
    }
}
fn number(row: &Value, key: &str) -> f32 {
    row[key].as_f64().unwrap_or(0.) as f32
}
