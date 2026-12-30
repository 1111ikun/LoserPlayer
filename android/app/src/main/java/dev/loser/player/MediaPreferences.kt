package dev.loser.player

import androidx.compose.animation.core.*
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.*
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*

@Composable internal fun DanmuHeader(){
    val p=commentPrefs()
    val prefs=LocalContext.current.preferences
    val dm=rememberDanmuStyle(prefs,"")
    var style by remember{mutableStateOf(false)}
    var preview by remember{mutableStateOf(false)}
    if(style)RemoteAlertDialog(onDismissRequest={style=false},title={Heading("样式与屏蔽词")},text={
        Column(Modifier.verticalScroll(rememberScrollState()),verticalArrangement=Arrangement.spacedBy(10.dp)){
            DanmuChoices("显示区域",listOf(25,50,75),dm.area,"%"){dm.area=it;dm.save()}
            DanmuChoices("密度",listOf(3,6,10),dm.density,"行"){dm.density=it;dm.save()}
            DanmuAppearance(dm)
            DanmuChoices("不透明度",listOf(55,70,85,100),dm.opacity,"%"){dm.opacity=it;dm.save()}
            Field("屏蔽词，用逗号分隔",dm.block){dm.block=it.take(180);dm.save()}
        }
    },confirmButton={Lead("完成"){style=false}},dismissButton={Pill("恢复默认"){
        dm.area=50;dm.scale=100;dm.colors=true;dm.faces=true;dm.opacity=85;dm.density=6;dm.travel=8;dm.block="";dm.save()
    }})
    Column(Modifier.fillMaxWidth().clip(Shape).background(Tile)){
        BoxWithConstraints(Modifier.fillMaxWidth().height(156.dp)){
            val wide=maxWidth>490.dp
            Image(painterResource(R.drawable.orbit),null,Modifier.matchParentSize(),contentScale=ContentScale.Crop,alignment=Alignment.TopEnd)
            Box(Modifier.matchParentSize().background(Brush.verticalGradient(listOf(Color.Transparent,if(wide)Color(0x60111920) else Tile))))
            val phase=if(preview)rememberInfiniteTransition(label="弹幕").animateFloat(0f,1.55f,
                infiniteRepeatable(tween(dm.travel*1550,easing=LinearEasing)),label="滚动") else null
            val width=constraints.maxWidth
            val words=dm.block.split('，',',',' ').filter{it.isNotBlank()}
            listOf("这个镜头绝了","星辰大海，出发！","这里的配乐太好听了").forEachIndexed{i,t->
                if(words.none{t.contains(it,true)} && (i==0 || dm.size<=(if(wide)30f else 20f) || (i==1 && dm.size<=(if(wide)44f else 30f)))){
                    val start=(if(wide)listOf(.49f,.72f,.45f) else listOf(.04f,.19f,.06f))[i]
                    Text(t,Modifier.offset(y=(8+i*(dm.size*1.3f).toInt()).dp).graphicsLayer{
                        val x=if(phase!=null)(start+2.1f-phase.value)%1.55f-.55f else start
                        translationX=width*x
                    },maxLines=1,softWrap=false,overflow=TextOverflow.Visible,
                        fontSize=dm.size.sp,fontWeight=FontWeight.Bold,color=(if(i==1 && dm.colors)Neon else Color.White).copy(dm.opacity/100f),
                        style=androidx.compose.ui.text.TextStyle(shadow=Shadow(Color.Black,blurRadius=6f)))
                }
            }
            Text(if(preview)"Ⅱ  暂停预览" else "▶  效果预览",Modifier.align(if(wide)Alignment.BottomEnd else Alignment.TopEnd)
                .padding(10.dp).action(color=Color(0xb810151a)){preview=!preview}.padding(10.dp,8.dp),color=Color.White,fontSize=12.sp)
            Column(Modifier.align(if(wide)Alignment.CenterStart else Alignment.BottomStart).padding(16.dp).widthIn(max=if(wide)280.dp else maxWidth)){
                Row(verticalAlignment=Alignment.CenterVertically){
                    Text("弹幕总开关",Modifier.weight(1f,fill=!wide),fontSize=18.sp,fontWeight=FontWeight.Bold)
                    Spacer(Modifier.width(10.dp))
                    if(p.values!=null)SettingSwitch(p.master,"弹幕总开关"){p.update("master",it)}
                }
                Text(if(p.master)"本设备所有视频均可使用弹幕" else "本设备不会显示或请求弹幕",color=Color(0xffc7cbd0),fontSize=13.sp)
            }
        }
        Row(Modifier.fillMaxWidth().padding(16.dp,12.dp),verticalAlignment=Alignment.CenterVertically){
            Column(Modifier.weight(1f),verticalArrangement=Arrangement.spacedBy(4.dp)){
                Text("播放时自动开启",fontWeight=FontWeight.SemiBold)
                Text(if(p.master)"关闭后，可在播放中手动打开。" else "先开启上方总开关，已保留原设置。",color=Gray,fontSize=13.sp)
            }
            if(p.values!=null)Box(Modifier.graphicsLayer{alpha=if(p.master)1f else .45f}){
                SettingSwitch(p.auto,"播放时自动开启",if(p.master)({p.update("auto",it)}) else null)
            }
        }
        HorizontalDivider(Modifier.padding(horizontal=15.dp),color=Gray.copy(.12f))
        Row(Modifier.fillMaxWidth().action(color=Color.Transparent){style=true}.padding(16.dp,17.dp),verticalAlignment=Alignment.CenterVertically){
            Text("样式与屏蔽词",Modifier.weight(1f),fontWeight=FontWeight.SemiBold)
            Text("${dm.area}% 屏幕 · ${dm.scale}%   ›",color=Gray,fontSize=13.sp)
        }
    }
    Notice(p.error)
}

@Composable internal fun SourceRow(row:Json,onToggle:()->Unit,more:()->Unit){
    val name=row.s("Name")
    val custom=row.b("Custom")
    val bili=row.s("ID")=="bili"
    Row(Modifier.padding(13.dp,12.dp),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(9.dp)){
        Box(Modifier.size(38.dp).background(when{custom->Selection;bili->Color(0xfff46699);else->Color(0xff04bb58)},Shape),contentAlignment=Alignment.Center){
            if(!custom && bili)Icon(painterResource(R.drawable.pref_bili),null,tint=Color.White)
            else Text(if(custom)name.take(1) else "iQIYI",fontSize=if(custom)16.sp else 12.sp,fontWeight=FontWeight.Bold)
        }
        Column(Modifier.weight(1f),verticalArrangement=Arrangement.spacedBy(4.dp)){
            Row(verticalAlignment=Alignment.CenterVertically){
                Text(name,Modifier.weight(1f,fill=false),fontWeight=FontWeight.SemiBold,maxLines=1,overflow=TextOverflow.Ellipsis)
                if(row.b("Preferred"))Text("首选",Modifier.padding(start=6.dp).background(Selection,Shape).padding(6.dp,2.dp),color=Lime,fontSize=11.sp)
            }
            Text(if(row.b("Signed"))"弹弹play API v2 · 已启用签名" else if(custom)"自定义 · 弹弹play API v2" else if(bili)"番剧、国创、电影" else "电视剧、动画",fontSize=13.sp,color=Gray)
        }
        SettingSwitch(row.b("Enabled"),name){onToggle()}
        Text("•••",Modifier.action(color=Color.Transparent,run=more).padding(8.dp,14.dp),fontSize=13.sp,color=Gray)
    }
}

@Composable internal fun ArtSchedule(enabled:Boolean,keyText:String,change:(String)->Unit,request:(String)->Unit){
    var edit by remember{mutableStateOf(false)}
    var help by remember{mutableStateOf(false)}
    var confirm by remember{mutableStateOf(false)}
    LaunchedEffect(enabled){edit=false;confirm=false}
    Column(Modifier.fillMaxWidth(),verticalArrangement=Arrangement.spacedBy(15.dp)){
        Box(Modifier.fillMaxWidth().height(156.dp).tvReading().clip(Shape)){
            Image(painterResource(R.drawable.horizon),null,Modifier.matchParentSize(),contentScale=ContentScale.Crop)
            Box(Modifier.matchParentSize().background(Brush.horizontalGradient(listOf(Color(0x9f08090c),Color.Transparent))))
            Column(Modifier.align(Alignment.BottomStart).padding(19.dp),verticalArrangement=Arrangement.spacedBy(7.dp)){
                Text("横图示例",fontSize=13.sp)
                Text("星际漫游",fontWeight=FontWeight.Bold,fontSize=23.sp)
                Text("12 月 29 日更新  ·  第 4 集",color=Neon,fontSize=13.sp)
            }
        }
        Row(verticalAlignment=Alignment.CenterVertically){
            Heading("当前来源")
            Spacer(Modifier.width(15.dp))
            Text("本机所有服务器共用",color=Gray,fontSize=13.sp,maxLines=1,overflow=TextOverflow.Ellipsis)
        }
        Column(Modifier.fillMaxWidth().tvReading().background(Tile,Shape).padding(15.dp),verticalArrangement=Arrangement.spacedBy(13.dp)){
            listOf("首页横图" to "影片或整部剧的横图。","追剧预告" to "有排期时显示下次播出日期。").forEachIndexed{i,pair->
                if(i==1)HorizontalDivider(color=Gray.copy(.1f))
                Row(verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(11.dp)){
                    Icon(painterResource(if(i==0)R.drawable.pref_art else R.drawable.pref_calendar),null,tint=Gray)
                    Column(Modifier.weight(1f)){
                        Text(pair.first,fontWeight=FontWeight.SemiBold)
                        Text(pair.second,fontSize=13.sp,color=Gray)
                    }
                    Text(if(enabled)if(i==0)"TMDB 优先" else "自动 + TMDB" else if(i==0)"媒体服务器" else "自动获取",fontSize=12.sp,color=if(enabled)Lime else Gray)
                }
            }
        }
        Column(Modifier.fillMaxWidth().background(Tile,Shape).padding(16.dp),verticalArrangement=Arrangement.spacedBy(12.dp)){
            Row(verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(17.dp)){
                Image(painterResource(R.drawable.tmdb),"TMDB",Modifier.width(106.dp))
                Text(if(enabled)"已连接" else "可选",color=if(enabled)Lime else Gray,fontSize=12.sp)
            }
            Text("用 TMDB 补充横图与排期",fontSize=18.sp,fontWeight=FontWeight.Bold)
            ReadingHint("凭据在本机加密保存，所有服务器共用。横图不可用时自动回退到媒体服务器。不配置也能看追剧日历。")
            if(edit)Field("API Read Access Token 或 API Key",keyText,secret=true,change=change)
            Strip{
                Lead(if(edit)"保存并启用" else if(enabled)"更换凭据" else "连接 TMDB"){if(edit)request("tmdb")else edit=true}
                Pill(if(edit)"取消" else "如何获取凭据"){if(edit){edit=false;change("")}else help=!help}
            }
            if(help)ReadingHint("登录 themoviedb.org，在个人设置 → API 申请密钥，复制 API 读取访问令牌或 API 密钥到上方。请勿公开分享。")
            if(enabled)Pill(if(confirm)"确认断开连接" else "断开连接"){if(confirm)request("tmdb-clear")else confirm=true}
        }
        ReadingHint("播出日期仅供参考。只有新集实际入库，播放器才会发出提醒。")
        ReadingHint("This product uses the TMDB API but is not endorsed or certified by TMDB.")
    }
}
