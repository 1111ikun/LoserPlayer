use super::*;
use crate::{LibraryUI, SharePeer, ShareUI};

pub(super) fn watch(ui: &WindowUI) {
    let login = state(|s| s.login);
    let w = ui.as_weak();
    thread::spawn(move || {
        let mut rev = 0;
        while let Ok(v) =
            net::request(json!({"op":"follow-sync","LoginID":login,"Kind":"watch","Job":rev}))
        {
            let next = num(&v, "Revision");
            if rev == next {
                continue;
            }
            rev = next;
            if w.upgrade_in_event_loop(move |ui| {
                if state(|s| s.login == login) {
                    refresh(&ui, login);
                }
            })
            .is_err()
            {
                break;
            }
        }
    });
}
fn refresh(ui: &WindowUI, login: i64) {
    if state(|s| s.login != login) {
        return;
    }
    if ui.global::<LibraryUI>().get_working() {
        let weak = ui.as_weak();
        slint::Timer::single_shot(std::time::Duration::from_millis(650), move || {
            if let Some(ui) = weak.upgrade() {
                refresh(&ui, login);
            }
        });
    } else {
        library::sync(ui, false);
    }
}

fn peers(v: &Value) -> ModelRc<SharePeer> {
    let mut list: Vec<_> = v
        .as_array()
        .into_iter()
        .flatten()
        .map(|p| SharePeer {
            pin: text(p, "Pin").into(),
            name: text(p, "Name").into(),
            address: text(p, "Address").into(),
            online: p["Online"] == true,
        })
        .collect();
    list.sort_by(|a, b| a.pin.as_str().cmp(b.pin.as_str()));
    Rc::new(VecModel::from(list)).into()
}

fn render(ui: &WindowUI, v: &Value) {
    let panel = ui.global::<ShareUI>();
    let paired = peers(&v["Items"]);
    let nearby = peers(&v["Nearby"]);
    if panel.get_devices().iter().ne(paired.iter()) {
        panel.set_devices(paired);
    }
    if panel.get_nearby().iter().ne(nearby.iter()) {
        panel.set_nearby(nearby);
    }
    panel.set_inviting(v["Inviting"] == true);
    panel.set_paused(v["Paused"] == true);
    panel.set_approved(v["Approved"] == true);
    panel.set_seconds(num(v, "Seconds") as i32);
    panel.set_code(text(v, "Code").into());
    panel.set_request(text(v, "Request").into());
    panel.set_address(text(v, "Address").into());
    let status = text(v, "Notice");
    panel.set_status(if status.is_empty() {
        "仅在局域网内直连。移除设备会停止同步，保留已有追剧。".into()
    } else {
        status.into()
    });
}

pub(super) fn init(ui: &WindowUI) {
    let w = ui.as_weak();
    let requests = Arc::new(AtomicUsize::new(0));
    let until = Arc::new(std::sync::Mutex::new(std::time::Instant::now()));
    ui.global::<ShareUI>().on_action(move|op,arg|{
        let ui=w.unwrap();
        let owner=state(|s|s.login);
        let lib=ui.global::<LibraryUI>();
        let panel=ui.global::<ShareUI>();
        if op=="status" && *until.lock().unwrap()>std::time::Instant::now(){return}
        let mut kind=op.to_string();
        let mut addr=String::new();
        let mut pin=arg.to_string();
        match op.as_str(){
            "show"=>{
                render(&ui,&Value::Null);
                panel.set_entry("".into());panel.set_removing("".into());
                lib.set_modal("sync".into());kind="status".into();
            }
            "close"=>lib.set_modal("".into()),
            "close-invite"=>kind="close".into(),
            "manual"=>{kind="connect".into();addr=panel.get_entry().to_string();}
            "connect"=>{
                let Some(row)=panel.get_nearby().iter().find(|r| r.pin==arg) else{return};
                addr=row.address.to_string();
            }
            "approve"=>pin.clear(),
            _=>{}
        }
        let req=json!({"op":"follow-sync","Kind":kind,"LoginID":owner,"Text":arg.as_str(),"Via":pin,"Server":addr,"Save":!panel.get_paused()});
        let weak=ui.as_weak();
        let token=requests.fetch_add(1,Ordering::Relaxed)+1;
        let requests=requests.clone();
        let until=until.clone();
        thread::spawn(move ||{
            let result=net::request(req);
            let _=weak.upgrade_in_event_loop(move |ui|{
                if state(|s|s.login!=owner)||requests.load(Ordering::Relaxed)!=token||ui.global::<LibraryUI>().get_modal()!="sync"{return}
                match result{
                    Ok(v)=>render(&ui,&v),
                    Err(e)=>{
                        ui.global::<ShareUI>().set_status(e.into());
                        *until.lock().unwrap()=std::time::Instant::now()+std::time::Duration::from_secs(3);
                    }
                }
            });
        });
    });
}
