package dev.loser.player

import androidx.compose.animation.core.animateDpAsState
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.*
import androidx.compose.ui.graphics.*
import androidx.compose.ui.focus.*
import androidx.compose.ui.input.key.*
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.state.ToggleableState
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

internal val Tile=Color(0xff1b1d21)

@Composable internal fun PreferenceBanner(icon:Int,title:String,detail:String){
    Row(Modifier.fillMaxWidth().tvReading().background(Brush.horizontalGradient(listOf(Selection,Tile,Tile)),Shape)
        .border(1.dp,Color.White.copy(.055f),Shape).padding(16.dp),verticalAlignment=Alignment.CenterVertically,
        horizontalArrangement=Arrangement.spacedBy(14.dp)){
        if(icon==R.drawable.launcher)Image(painterResource(icon),null,Modifier.size(44.dp))
        else Box(Modifier.size(44.dp).background(Lime.copy(.085f),Shape),contentAlignment=Alignment.Center){
            Icon(painterResource(icon),null,Modifier.size(24.dp),tint=Lime)
        }
        Column(Modifier.weight(1f),verticalArrangement=Arrangement.spacedBy(4.dp)){
            Text(title,color=TextInk,fontSize=18.sp,fontWeight=FontWeight.SemiBold,maxLines=2,overflow=TextOverflow.Ellipsis)
            Text(detail,color=Gray,fontSize=13.sp,lineHeight=19.sp,maxLines=3,overflow=TextOverflow.Ellipsis)
        }
    }
}

@Composable internal fun SettingSwitch(checked:Boolean,label:String="",change:((Boolean)->Unit)?=null){
    val left by animateDpAsState(if(checked)21.dp else 3.dp,label="switch")
    val mod=if(change==null)Modifier else Modifier.action(color=Color.Transparent){change(!checked)}
    Box(mod.semantics{
        role=Role.Switch
        toggleableState=ToggleableState(checked)
        if(label.isNotEmpty())contentDescription=label
    }.size(48.dp,44.dp),contentAlignment=Alignment.Center){
        Box(Modifier.size(43.dp,25.dp).background(if(checked)Neon else Color(0xff52565e),CircleShape)){
            Box(Modifier.offset(left,3.dp).size(19.dp).background(if(checked)Carbon else Color.White,CircleShape))
        }
    }
}

@Composable internal fun settingServer():String {
    val host=remember(Api.server){android.net.Uri.parse(Api.server).host.orEmpty()}
    val name by produceState(host,Api.profile,Api.login){
        if(Api.profile.isNotBlank())runCatching{
            Api.call("profiles").list("Profiles").firstOrNull{it.s("ID")==Api.profile}?.s("Name")?.takeIf{it.isNotBlank()}?.let{value=it}
        }
    }
    return name.ifBlank{"当前服务器"}
}

private val dmWrites=Mutex()
internal class CommentPrefs{
    var values by mutableStateOf<Json?>(null)
    var error by mutableStateOf("")
    var busy by mutableStateOf(false)
    val master get()=values?.b("DanmuDisabled")==false
    val auto get()=values?.optBoolean("DanmuDefault",true)!=false
    fun update(kind:String="",on:Boolean=false){
        if(busy || kind.isNotEmpty() && values==null)return
        busy=true;error=""
        // Finish local changes even when the user immediately backs out.
        appScope.launch(Dispatchers.Main.immediate){
            try{values=dmWrites.withLock{Api.call("danmu-settings","Kind" to kind,"Save" to on)}}
            catch(e:Exception){error=e.explain()}
            finally{busy=false}
        }
    }
}
@Composable internal fun commentPrefs():CommentPrefs {
    val state=remember{CommentPrefs()}
    LaunchedEffect(state){state.update()}
    return state
}

private data class Option(val id:String,val title:String,val detail:String,val icon:Int,val tags:String="")
private fun options()=listOf(
    listOf(
        Option("danmu-sources","弹幕","来源、显示样式与屏蔽词",R.drawable.pref_dm,"匹配 弹弹play 哔哩哔哩 爱奇艺 字号 透明度 开关"),
        Option("tmdb","横图与排期","TMDB 横图、剧集预告日期",R.drawable.pref_art,"海报 日历 API Key Token"),
        Option("settings","播放与解码","默认倍速、自动连播、硬件解码",R.drawable.pref_play,"跳过 片头 片尾 下一集 预缓存 定时 兼容 mpv Exo SDR"),
        Option("captions","字幕","字号、文字颜色与背景",R.drawable.pref_sub),
        Option("follow-options","追剧与提醒","入库通知、防剧透、追剧日历",R.drawable.pref_calendar)
    ),
    listOf(
        Option("home-editor","首页与搜索","轮播内容、最近搜索与跨服搜索",R.drawable.pref_home),
        Option("cache","缓存与流量","预读策略、存储空间与流量提醒",R.drawable.pref_cache,"清理 记录 天数 统计 内存"),
        Option("network","网络与代理","页面与播放线路、订阅、节点和 CF 优选",R.drawable.pref_net,"测速 IP"),
        if(!tv)Option("gestures","手势与操作","快进快退、长按倍速",R.drawable.pref_keys)
        else Option("remote","电视遥控","手机配对与遥控",R.drawable.pref_remote)
    ),
    listOf(
        Option("accounts","账号与设备","添加或切换服务器、管理登录",R.drawable.pref_user),
        Option("backup","账号备份","加密导出与恢复",R.drawable.pref_server),
        Option("updates","关于与更新",deviceName+"  ·  "+BuildConfig.VERSION_NAME,R.drawable.pref_info,"版本 升级")
    )
)

@Composable private fun PrefSearch(value:String,change:(String)->Unit){
    if(tv){Field("搜索设置",value,change=change);return}
    Row(Modifier.fillMaxWidth().background(Tile,Shape).border(1.dp,Gray.copy(.1f),Shape)
        .padding(horizontal=12.dp).height(46.dp),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(9.dp)){
        Icon(Icons.Default.Search,null,Modifier.size(20.dp),tint=Gray)
        BasicTextField(value,change,Modifier.weight(1f),textStyle=TextStyle(color=TextInk,fontSize=15.sp),
            singleLine=true,cursorBrush=SolidColor(Lime),decorationBox={entry->
                Box(Modifier.fillMaxWidth().height(44.dp),contentAlignment=Alignment.CenterStart){
                    if(value.isEmpty())Text("搜索设置",fontSize=14.sp,color=Gray)
                    entry()
                }
            })
        if(value.isNotEmpty())IconButton(onClick={change("")},Modifier.size(35.dp)){Icon(Icons.Default.Close,"清除")}
    }
}

@Composable internal fun SettingsIndex(r:Router,signOut:()->Unit){
    val split=tv || currentPad==PadLayout.Split
    var query by rememberSaveable{mutableStateOf("")}
    var current by rememberSaveable{mutableStateOf("danmu-sources")}
    val groups=remember{options()}
    val contentTop=remember{FocusRequester()}
    val updateAction=remember{FocusRequester()}
    val shortcut=listOf(Option("history","播放统计","观看记录、下载与缓存流量",R.drawable.pref_history),
        Option("remote","电视遥控","手机配对与遥控",R.drawable.pref_remote))
    val prefs=commentPrefs()
    val server=settingServer()
    fun inline(o:Option)=split && o.id !in listOf("accounts","remote","home-editor")
    fun select(o:Option){
        if(inline(o))current=o.id
        else r.go(Page(o.id,o.title,Api.server))
    }
    Row(Modifier.fillMaxSize()){
        val side=if(split)Modifier.width(if(tv)240.dp else 220.dp) else Modifier.fillMaxWidth()
        Column(side.fillMaxHeight().verticalScroll(rememberScrollState()).padding(horizontal=if(tv)21.dp else 18.dp,vertical=14.dp),
            verticalArrangement=Arrangement.spacedBy(if(split)8.dp else 14.dp)){
            Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically){
                if(tv)Brand() else{
                    Text("我的",Modifier.weight(1f),fontSize=26.sp,fontWeight=FontWeight.Bold)
                    Row(Modifier.widthIn(max=if(split)125.dp else 190.dp).action(color=Color.Transparent){select(groups.last().first())}
                        .padding(6.dp),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(6.dp)){
                        Image(painterResource(R.drawable.launcher),null,Modifier.size(24.dp))
                        Text(server,Modifier.weight(1f,fill=false),fontSize=14.sp,maxLines=1,overflow=TextOverflow.Ellipsis)
                        Icon(Icons.Default.ArrowDropDown,null,Modifier.size(19.dp))
                    }
                }
            }
            PrefSearch(query){query=it}
            if(!split && query.isBlank())Row(horizontalArrangement=Arrangement.spacedBy(11.dp)){
                for(o in shortcut)Row(Modifier.weight(1f).height(50.dp).action(color=Tile){select(o)},
                    horizontalArrangement=Arrangement.Center,verticalAlignment=Alignment.CenterVertically){
                    Icon(painterResource(o.icon),null,Modifier.size(20.dp),tint=Lime)
                    Spacer(Modifier.width(10.dp))
                    Text(o.title,fontSize=15.sp,fontWeight=FontWeight.SemiBold)
                }
            }
            Notice(prefs.error)
            var matches=0
            for((i,group) in groups.withIndex()){
                val extra=if(i!=0)emptyList() else if(split)shortcut.take(if(tv)1 else 2) else if(query.isNotBlank())shortcut else emptyList()
                val rows=(group+extra).filter{(it.title+it.detail+it.tags).contains(query.trim(),true)}
                if(rows.isEmpty())continue
                matches+=rows.size
                Text(listOf("观看体验","通用","服务与支持")[i],Modifier.padding(start=5.dp,top=5.dp),fontSize=13.sp,color=Gray)
                Column(Modifier.fillMaxWidth().background(if(split)Color.Transparent else Tile,Shape)){
                    rows.forEachIndexed{idx,o->
                        val active=split && current==o.id
                        Row(Modifier.fillMaxWidth().heightIn(min=if(split)41.dp else 72.dp)
                            .onPreviewKeyEvent{
                                if(tv && inline(o) && it.type==KeyEventType.KeyDown && it.key==Key.DirectionRight){
                                    current=o.id
                                    contentTop.requestFocus();true
                                }else false
                            }.action(active,color=Color.Transparent){select(o)}.padding(horizontal=if(split)11.dp else 15.dp,vertical=6.dp),
                            verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(12.dp)){
                            Icon(painterResource(o.icon),null,Modifier.size(if(split)18.dp else 21.dp),tint=if(active || !split && o.id=="danmu-sources")Lime else Gray)
                            Column(Modifier.weight(1f),verticalArrangement=Arrangement.spacedBy(4.dp)){
                                Text(o.title,color=if(active)Lime else TextInk,fontSize=if(split)15.sp else 16.sp,fontWeight=FontWeight.SemiBold)
                                if(!split)Text(o.detail,fontSize=13.sp,color=Gray)
                            }
                            if(!split && o.id=="danmu-sources" && prefs.values!=null){
                                SettingSwitch(prefs.master,"弹幕总开关"){prefs.update("master",it)}
                                Box(Modifier.size(1.dp,17.dp).background(Gray.copy(.2f)))
                            }
                            if(o.id=="tmdb")Text(if(split)"TMDB" else "可选",color=Gray,fontSize=11.sp)
                            if(!split)Text("›",color=Gray,fontSize=20.sp)
                        }
                        if(!split && idx<rows.lastIndex)HorizontalDivider(Modifier.padding(start=50.dp,end=14.dp),color=Gray.copy(.1f))
                    }
                }
            }
            if(matches==0)Hint("没找到相关设置，试试「缓存」或「弹幕」。")
            if(tv)TvZoomOption()
            if(query.isBlank())Pill("退出登录",modifier=Modifier.fillMaxWidth(),click=signOut)
        }
        if(split){
            Box(Modifier.width(1.dp).fillMaxHeight().background(Gray.copy(.09f)))
            Column(Modifier.weight(1f).fillMaxHeight()){
                val option=(groups.flatten()+shortcut).first{it.id==current}
                Column(Modifier.fillMaxWidth().padding(horizontal=Inset,vertical=4.dp)
                    .focusRequester(contentTop).focusProperties{if(tv && current=="updates")down=updateAction}.tvReading().padding(horizontal=8.dp,vertical=6.dp)){
                    Heading(option.title)
                    Hint(option.detail)
                }
                key(current){
                    when(current){
                        "danmu-sources"->Network(Api.server,danmuOnly=true)
                        "tmdb"->Network(Api.server,tmdbOnly=true)
                        "network"->Network(Api.server)
                        "history"->History()
                        "captions"->CaptionPage()
                        "follow-options"->FollowPageOptions(r)
                        "backup"->Backup()
                        "updates"->Updates(updateAction)
                        else->Settings(current)
                    }
                }
            }
        }
    }
}

@Composable internal fun CaptionPage(){
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(Inset),verticalArrangement=Arrangement.spacedBy(12.dp)){
        CaptionControls()
    }
}

@Composable internal fun FollowPageOptions(r:Router){
    val choose=rememberTrack(r)
    var calendar by remember{mutableStateOf(false)}
    if(calendar)AirCalendar(r,close={calendar=false})
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(Inset),verticalArrangement=Arrangement.spacedBy(14.dp)){
        Column(Modifier.fillMaxWidth().background(Tile,Shape).padding(12.dp)){
            Toggle("新集入库提醒",!r.following.b("Quiet")){choose("quiet","",0)}
            Toggle("防剧透",!r.following.b("ShowSpoilers")){choose("shield","",0)}
        }
        FollowSystemOption(r)
        Pill("查看追剧日历   ›"){calendar=true}
        ReadingHint("播出预告仅供参考，只有新集入库才会提醒。看完的剧集会保留在追剧列表中。")
    }
}
