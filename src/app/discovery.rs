use super::*;

fn choices(ui: &WindowUI, rows: Vec<Value>) {
    let labels = rows
        .iter()
        .map(|v| {
            if let Some(t) = v.as_str() {
                t.to_owned()
            } else if let Some(title) = v["Caption"].as_str() {
                title.to_owned()
            } else {
                format!(
                    "{}　{}",
                    if v["Hidden"] == true {
                        "隐藏"
                    } else {
                        "显示"
                    },
                    text(v, "Name")
                )
            }
        })
        .collect();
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
       "all"=>{
           if ui.get_query().trim().is_empty(){ui.set_notice("请先输入片名".into());return}
           cmd=json!({"op":"find-all","text":ui.get_query().trim()});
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
              "all" if !row["Id"].is_null()=>{
                  if row["Profile"]==""{ui.set_dialog("".into());open_item(&ui,row,page);}
                  else{
                      ui.set_notice(text(&row,"Caption").into());
                      choices(&ui,vec![row]);ui.set_dialog("cross".into());
                  }
              }
              _=>{}
           }
           return
       }
       "switch" if !ui.get_playing() && row["Profile"].is_string()=>{
           state(|s|s.cross_open=Some(row.clone()));
           accounts::account_action(&ui,json!({"op":"switch","id":row["Profile"]}),"switch");
           return;
       }
       _=>return
    }
    let dest=dest.to_owned();
    let login=state(|s|s.login);
    cmd["loginID"]=json!(login);
    ui.set_busy(true);
    let weak=ui.as_weak();
    thread::spawn(move||{
       let result=net::request(cmd);
       let _=weak.upgrade_in_event_loop(move|ui|{
           if state(|s|s.login)!=login{return}
           ui.set_busy(false);
           let v=match result{Ok(v)=>v,Err(e)=>{ui.set_status(e.clone().into());ui.set_notice(e.into());return}};
           match dest.as_str(){
              "apply"=>{ui.set_dialog("".into());load(&ui,Page{offset:0,..page},"replace");return}
              "save"=>{ui.set_dialog("".into());navigate(&ui,"latest");return}
              "filter"=>{
                 let raw=text(&v,"Filter");
                 let parts=raw.split('|').collect::<Vec<_>>();
                 let ix=|i:usize|parts.get(i).and_then(|s|s.parse::<i32>().ok()).unwrap_or_default();
                 ui.set_filter_sort(ix(0));ui.set_filter_type(ix(1));ui.set_filter_played(ix(2));ui.set_filter_size(ix(3));
                 ui.set_filter_year(parts.get(4).copied().unwrap_or("").into());ui.set_filter_genre(parts.get(5).copied().unwrap_or("").into());
              }
              "diagnose"=>ui.set_report(text(&v,"Report").into()),
              "layout"=>{
                  let home=&v["Home"];
                  ui.set_allow_banner(home["NoBanner"]!=true);
                  ui.set_allow_continue(home["NoResume"]!=true);
                  ui.set_allow_recent(home["NoRecent"]!=true);
                  let mut rows=v["Items"].as_array().cloned().unwrap_or_default();
                  for r in &mut rows{r["Hidden"]=json!(home["Hidden"].as_array().is_some_and(|a|a.contains(&r["Id"])))}
                  choices(&ui,rows);
                  ui.set_notice("点击分区名称切换显示。关闭搜索记录会清空记录。".into());
              }
              "recent"=>choices(&ui,v["Recent"].as_array().cloned().unwrap_or_default()),
              "all"=>{
                  let mut rows=vec![];
                  for g in v["Groups"].as_array().into_iter().flatten(){
                      let name=text(g,"Name");
                      if g["Items"].as_array().is_none_or(|a|a.is_empty()){
                         let status=if g["Failed"]==true{"需要重新登录或暂时不可用"}else{"无匹配影片"};
                         rows.push(json!({"Caption":format!("{name}　·　{status}")}));
                      }
                      for item in g["Items"].as_array().into_iter().flatten(){
                          let mut row=item.clone();
                          row["Caption"]=json!(format!("{}　·　{}　{}",name,text(item,"Name"),num(item,"ProductionYear")));
                          row["Profile"]=g["Profile"].clone();rows.push(row)
                      }
                  }
                  choices(&ui,rows);
              }
              _=>{}
           }
           ui.set_dialog(dest.into());
       });
    });
 });
}
