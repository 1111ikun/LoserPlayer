use super::*;

fn choices(ui: &WindowUI, rows: Vec<Value>) {
    let labels = rows
        .iter()
        .map(|v| {
            v.as_str()
                .map(str::to_owned)
                .unwrap_or_else(|| text(v, "Name"))
        })
        .collect();
    ui.set_choice_hidden(
        Rc::new(VecModel::from(
            rows.iter().map(|v| v["Hidden"] == true).collect::<Vec<_>>(),
        ))
        .into(),
    );
    state(|s| s.screen_data = rows);
    ui.set_choices(strings(labels));
}

pub(super) fn init(ui: &WindowUI) {
    let weak = ui.as_weak();
    ui.on_discover(move|op,i|{
    let ui=weak.unwrap();
    if ui.get_busy(){return}
    let action=op.as_str();
    let page=state(|s|s.page.clone());
    let row=state(|s|s.screen_data.get(i as usize).cloned().unwrap_or_default());
    ui.set_notice("".into());
    let mut cmd=json!({"op":"display","id":page.id});
    let mut dest=action;
    match action{
       "apply"=>{
          let year=ui.get_filter_year();
          if i>=0 && !year.is_empty() && !matches!(year.parse::<i32>(),Ok(1880..=9999)){
             ui.set_notice("请输入有效的四位年份".into());return
          }
          let raw=if i<0{String::new()}else{format!("{}|{}|{}|{}|{}|{}",ui.get_filter_sort(),ui.get_filter_type(),ui.get_filter_played(),ui.get_filter_size(),year,ui.get_filter_genre().replace('|',""))};
          cmd["kind"]=json!("set-filter");cmd["text"]=json!(raw);
       }
       "filter"|"recent"=>{},
       "layout"=>cmd=json!({"op":"home-sections","save":true}),
       "diagnose"=>cmd=json!({"op":"diagnostics","text":state(|s|s.snapshot.to_string())}),
       "remove"=>{cmd["kind"]=json!("remove");cmd["text"]=json!(row.as_str().unwrap_or_default());dest="recent";}
       "save"=>{
           let rows=state(|s|s.screen_data.clone());
           let data=json!({"NoRecent":!ui.get_allow_recent(),"NoResume":!ui.get_allow_continue(),"NoBanner":!ui.get_allow_banner(),
             "Order":rows.iter().map(|v|&v["Id"]).collect::<Vec<_>>(),
             "Hidden":rows.iter().filter(|v|v["Hidden"]==true).map(|v|&v["Id"]).collect::<Vec<_>>()});
           cmd=json!({"op":"display","kind":"set-home","text":data.to_string()});
       }
       "search-now"=>{navigate(&ui,"search");return}
       "all"=>{
           if ui.get_query().trim().is_empty(){ui.set_notice("请先输入片名".into());return}
           library::search(&ui);return
       }
       "pick"|"up"|"down"=>{
           if row.is_null(){return}
           match ui.get_dialog().as_str(){
              "recent"=>{ui.set_dialog("".into());ui.set_query(row.as_str().unwrap_or("").into());navigate(&ui,"search");}
              "layout"=>{
                 let mut rows=state(|s|s.screen_data.clone());
                 let n=i as usize;
                 if action=="pick"{rows[n]["Hidden"]=json!(rows[n]["Hidden"]!=true)}
                 else if action=="up" && n>0{rows.swap(n,n-1)}
                 else if action=="down" && n+1<rows.len(){rows.swap(n,n+1)}
                 choices(&ui,rows);
              }
              _=>{}
           }
           return
       }
       _=>return
    }
    let dest=dest.to_owned();
    let origin=ui.get_dialog().to_string();
    let login=state(|s|s.login);
    cmd["loginID"]=json!(login);
    ui.set_busy(true);
    let weak=ui.as_weak();
    thread::spawn(move||{
       let result=net::request(cmd);
       let _=weak.upgrade_in_event_loop(move|ui|{
           if state(|s|s.login)!=login{return}
           ui.set_busy(false);
           if ui.get_dialog()!=origin.as_str(){return}
           let v=match result{Ok(v)=>v,Err(e)=>{ui.set_status(e.clone().into());ui.set_notice(e.into());return}};
           match dest.as_str(){
              "apply"=>{ui.set_dialog("".into());load(&ui,Page{offset:0,..page},"replace");return}
              "save"=>{
                  let settings=ui.get_settings_parent();
                  ui.invoke_dismiss_child();
                  if !settings || (page.kind=="latest" && !ui.get_drawer() && ui.global::<crate::LibraryUI>().get_page().is_empty()){
                      navigate(&ui,"latest");
                  }
                  return
              }
              "filter"=>{
                 let raw=text(&v,"Filter");
                 let parts=raw.split('|').collect::<Vec<_>>();
                 let ix=|i:usize|parts.get(i).and_then(|s|s.parse::<i32>().ok()).unwrap_or_default();
                 ui.set_filter_sort(ix(0));ui.set_filter_type(ix(1));ui.set_filter_played(ix(2));ui.set_filter_size(ix(3));
                 ui.set_filter_year(parts.get(4).copied().unwrap_or("").into());ui.set_filter_genre(parts.get(5).copied().unwrap_or("").into());
              }
              "diagnose"=>{
                  let snapshot=state(|s|s.snapshot.clone());
                  ui.set_diagnostic_times(strings(["InfoMs","ConnectMs","FirstMs","ReadyMs"].iter().map(|k|{
                      snapshot[k].as_i64().map(|ms|format!("{ms} ms")).unwrap_or_else(||"—".to_owned())
                  }).collect()));
                  ui.set_report(text(&v,"Report").into());
              }
              "layout"=>{
                  let home=&v["Home"];
                  ui.set_allow_banner(home["NoBanner"]!=true);
                  ui.set_allow_continue(home["NoResume"]!=true);
                  ui.set_allow_recent(home["NoRecent"]!=true);
                  let mut rows=v["Items"].as_array().cloned().unwrap_or_default();
                  for r in &mut rows{r["Hidden"]=json!(home["Hidden"].as_array().is_some_and(|a|a.contains(&r["Id"])))}
                  choices(&ui,rows);

              }
              "recent"=>{
                  ui.set_allow_recent(v["Home"]["NoRecent"]!=true);
                  choices(&ui,v["Recent"].as_array().cloned().unwrap_or_default());
              }
              _=>{}
           }
           if origin=="playback" { ui.set_settings_parent(true); }
           ui.set_dialog(dest.into());
       });
    });
 });
}
