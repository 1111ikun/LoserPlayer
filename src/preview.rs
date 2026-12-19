use crate::{mpv::Player, net};
use serde_json::{json, Value};
use std::sync::mpsc::{channel, Receiver, Sender};
use std::thread;
type ImageResult = (usize, Option<Vec<u8>>);
pub struct Preview {
    tx: Sender<ImageResult>,
    rx: Receiver<ImageResult>,
    busy: bool,
}
impl Preview {
    pub fn new() -> Self {
        let (tx, rx) = channel();
        Self {
            tx,
            rx,
            busy: false,
        }
    }
    pub fn load(&mut self, args: &Value, meta: &Value, index: usize) {
        if self.busy || index == 0 || index > 100000 {
            return;
        }
        let Some(tag) = meta["Chapters"][index - 1]["ImageTag"]
            .as_str()
            .filter(|s| !s.is_empty())
        else {
            return;
        };
        let (item, offset) = chapter_image(args, meta, index - 1);
        let q = json!({"op":"poster","loginID":args["loginID"],"id":item,"kind":"Chapter","text":tag,"offset":offset});
        let tx = self.tx.clone();
        self.busy = true;
        thread::spawn(move || {
            let image = net::image(q).and_then(bgra);
            let _ = tx.send((index, image));
        });
    }
    pub fn poll(&mut self, p: &Player, meta: &Value) {
        if let Ok((i, image)) = self.rx.try_recv() {
            self.busy = false;
            if let (Some(b), Some(path)) = (image, meta["ChapterPreview"].as_str()) {
                if !path.is_empty() && std::fs::write(path, b).is_ok() {
                    let _ = p.command(&["script-message", "lp-preview-ready", &i.to_string()]);
                    return;
                }
            }
            let _ = p.command(&["script-message", "lp-preview-ready", "0"]);
        }
    }
}
fn bgra(bytes: Vec<u8>) -> Option<Vec<u8>> {
    let mut reader = image::ImageReader::new(std::io::Cursor::new(bytes))
        .with_guessed_format()
        .ok()?;
    let mut limits = image::Limits::default();
    limits.max_image_width = Some(4096);
    limits.max_image_height = Some(4096);
    limits.max_alloc = Some(32 << 20);
    reader.limits(limits);
    let img = reader.decode().ok()?;
    let mut out = img
        .resize_to_fill(192, 108, image::imageops::FilterType::Triangle)
        .into_rgba8()
        .into_raw();
    for p in out.chunks_exact_mut(4) {
        p.swap(0, 2);
    }
    Some(out)
}

// A source may be an alternate cut. Its image indices can skip chapter
// markers, so prefer the server index to the position in the array.
fn chapter_image<'a>(args: &'a Value, meta: &'a Value, row: usize) -> (&'a Value, u64) {
    let id = &meta["ChapterItemID"];
    let item = if id.as_str().is_some_and(|s| !s.is_empty()) {
        id
    } else {
        &args["id"]
    };
    let offset = meta["Chapters"][row]["ChapterIndex"]
        .as_u64()
        .filter(|i| *i <= 100_000)
        .unwrap_or(row as u64);
    (item, offset)
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn chapter_image_follows_source_and_index() {
        let a = json!({"id":"one"});
        let m =
            json!({"ChapterItemID":"other","Chapters":[{"ChapterIndex":17},{"ChapterIndex":0},{}]});
        assert_eq!(chapter_image(&a, &m, 0), (&m["ChapterItemID"], 17));
        assert_eq!(chapter_image(&a, &m, 1), (&m["ChapterItemID"], 0));
        assert_eq!(chapter_image(&a, &m, 2), (&m["ChapterItemID"], 2));
        assert_eq!(chapter_image(&a, &Value::Null, 1), (&a["id"], 1));
    }
}
