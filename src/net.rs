//! Private ABI with the Go network/cache module. Strings are copied and freed
//! by the allocator which created them. The DLL lives for the whole process.
use libloading::Library;
use serde_json::Value;
use std::{
    ffi::{c_char, CStr, CString},
    path::PathBuf,
    sync::OnceLock,
};

pub fn beside_exe(file: &str) -> Result<PathBuf, String> {
    let mut p = std::env::current_exe().map_err(|e| e.to_string())?;
    p.set_file_name(file);
    Ok(p)
}
pub type Read = unsafe extern "C" fn(i64, i64, *mut c_char, i32) -> i32;
pub type Cancel = unsafe extern "C" fn(i64);
pub struct Api {
    _lib: Library,
    call: unsafe extern "C" fn(*const c_char) -> *mut c_char,
    image: unsafe extern "C" fn(*const c_char, *mut i32) -> *mut c_char,
    free: unsafe extern "C" fn(*mut c_char),
    pub read: Read,
    pub cancel: Cancel,
}
pub fn api() -> Result<&'static Api, String> {
    static DLL: OnceLock<Result<Api, String>> = OnceLock::new();
    DLL.get_or_init(|| unsafe {
        let name = if cfg!(windows) {
            "loser_net.dll"
        } else {
            "libloser_net.so"
        };
        let lib = Library::new(beside_exe(name)?)
            .map_err(|_| format!("未能加载 {name}，请解压完整安装包"))?;
        let bad = |_: libloading::Error| "网络组件版本不匹配".to_string();
        Ok(Api {
            call: *lib.get(b"LPCall\0").map_err(bad)?,
            image: *lib.get(b"LPImage\0").map_err(bad)?,
            free: *lib.get(b"LPFree\0").map_err(bad)?,
            read: *lib.get(b"LPRead\0").map_err(bad)?,
            cancel: *lib.get(b"LPCancel\0").map_err(bad)?,
            _lib: lib,
        })
    })
    .as_ref()
    .map_err(Clone::clone)
}

pub fn request(args: Value) -> Result<Value, String> {
    let api = api()?;
    let q = CString::new(args.to_string()).map_err(|_| "无法生成请求")?;
    let decoded = unsafe {
        let p = (api.call)(q.as_ptr());
        if p.is_null() {
            return Err("网络模块没有响应".into());
        }
        let v = serde_json::from_slice::<Value>(CStr::from_ptr(p).to_bytes());
        (api.free)(p);
        v.map_err(|_| "网络模块响应格式错误")?
    };
    if let Some(msg) = decoded["error"].as_str() {
        return Err(msg.to_owned());
    }
    Ok(decoded)
}

pub fn image(args: Value) -> Option<Vec<u8>> {
    let api = api().ok()?;
    let q = CString::new(args.to_string()).ok()?;
    let mut len = 0;
    unsafe {
        let p = (api.image)(q.as_ptr(), &mut len);
        if p.is_null() {
            return None;
        }
        let result = (1..=6 * 1024 * 1024)
            .contains(&len)
            .then(|| std::slice::from_raw_parts(p.cast::<u8>(), len as usize).to_vec());
        (api.free)(p);
        result
    }
}
