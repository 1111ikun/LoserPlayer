package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.foundation.lazy.grid.*
import androidx.compose.foundation.shape.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.lifecycleScope
import androidx.compose.ui.*
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.*
import androidx.compose.ui.graphics.*
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*

internal val ProtectEpisodes=compositionLocalOf{false}
internal val RevealedEpisode=compositionLocalOf{""}
@Composable internal fun maskEpisode(ep:Json)=ProtectEpisodes.current && !ep.obj("UserData").b("Played") && RevealedEpisode.current!=ep.s("Id")
@Composable internal fun HiddenEpisode(){
    Box(Modifier.fillMaxSize().background(Brush.linearGradient(listOf(Color(0xff292e34),Color(0xff1c2027)))),contentAlignment=Alignment.Center){
        Text("防剧透",color=Gray,fontSize=13.sp)
    }
}
private fun Json.show()=obj("Show")
private fun Json.episode()=obj("Next")
internal fun Router.followed(series:String)=following.list("Items").find{it.show().s("Id")==series}
internal fun showsForHome(following:List<Json>,resume:List<Json>):List<Json>{
    // Resume is only a preview. A partial episode can be outside its first eight rows.
    return following.asSequence().filter{card->
        val next=card.episode()
        val series=card.show().s("Id")
        val episode=next.s("Id")
        !card.b("Caught") && series.isNotBlank() && episode.isNotBlank() &&
            !next.obj("UserData").b("HideFromResume") &&
            resume.none{it.s("SeriesId")==series || it.s("Id")==episode}
    }.take(10).toList()
}
internal suspend fun Router.track(op:String,id:String="",offset:Int=0,force:Boolean=false,series:String="",confirmed:Boolean=false):Json{
    val owner=login
    val stamp=++followStamp
    val result=Api.call("follow","Kind" to op,"ID" to id,"LoginID" to owner,"Offset" to offset,"Refresh" to force,"Series" to series,"Save" to confirmed)
    currentCoroutineContext().ensureActive()
    if(owner==login && followStamp==stamp && !id.startsWith("lp~")){
        following=result
        if(force)posterRefresh++
    }
    return result
}
@Composable internal fun rememberTrack(r:Router):(String,String,Int)->Unit{
    // Closing the menu must not cancel its write before the list is updated.
    val scope=LocalLifecycleOwner.current.lifecycleScope
    val context=LocalContext.current.applicationContext
    return {op,id,offset->scope.launch{
        try{
            val v=r.track(op,id,offset,force=op=="refresh")
            val msg=v.s("Warning").ifEmpty{when(op){"add"->"已加入我的追剧";"remove"->"已取消追剧，保留进度和收藏";"refresh"->"已刷新追剧";else->""}}
            if(msg.isNotBlank())android.widget.Toast.makeText(context,msg,android.widget.Toast.LENGTH_SHORT).show()
        }catch(e:CancellationException){throw e}
        catch(e:Exception){android.widget.Toast.makeText(context,e.explain(),android.widget.Toast.LENGTH_LONG).show()}
    }}
}
private fun Router.openSeries(card:Json,jump:Long?=null){
    val show=card.show()
    val anchor=card.episode().copy()
    val kind=show.s("Id")
    if(jump!=null)card.list("Strip").find{it.n("Number")==jump}?.let{
        anchor.put("Id",it.s("ID")).put("IndexNumber",jump).put("Name","第 $jump 集")
        anchor.put("UserData",json("Played" to it.b("Played"),"PlaybackPositionTicks" to it.n("Position")))
    }
    go(Page("series",show.s("Name"),kind,kind,anchor=anchor,preview=show))
}
internal fun matchesFollow(row:Json,filter:Int)=when(filter){
    1->row.n("New")>0
    2->!row.b("Caught")&&(row.n("Watched")>0||row.episode().progress()>0)
    3->row.b("Caught")&&!row.b("Ended")
    4->row.b("Ended")
    else->true
}
@Composable private fun FollowDialog(r:Router,card:Json,close:()->Unit){
    val choose=rememberTrack(r)
    val id=card.show().s("Id")
    var confirm by remember{mutableStateOf(false)}
    var calendar by remember(id){mutableStateOf(false)}
    if(calendar){
        AirCalendar(r,id,close)
        return
    }
    RemoteAlertDialog(onDismissRequest=close,title={Heading(if(confirm)"取消追剧？" else card.show().s("Name"))},
        text={if(confirm)Hint("仅从追剧列表移除，观看记录与收藏会保留。")else Column(verticalArrangement=Arrangement.spacedBy(8.dp)){
            Hint("已看 ${card.n("Watched")} / ${card.n("Total")} 集")
            Pill("详情与选集"){close();r.openSeries(card)}
            if(!card.b("Ended"))Pill("播出预告"){calendar=true}
            Pill(if(card.b("Pinned"))"取消置顶" else "置顶这部剧"){choose("pin",id,0);close()}
            Pill(if(card.b("Muted"))"开启新集提醒" else "关闭新集提醒"){choose("mute",id,0);close()}
            Pill("取消追剧"){confirm=true}
        }},confirmButton={if(confirm)Pill("确认取消"){choose("remove",id,0);close()}else Pill("关闭"){close()}},
        dismissButton={if(confirm)Pill("保留"){close()}})
}
@Composable internal fun TrackButton(r:Router,id:String){
    if(id.isBlank()||id.startsWith("lp~"))return
    val card=r.followed(id)
    val choose=rememberTrack(r)
    var manage by remember(id){mutableStateOf(false)}
    if(manage&&card!=null)FollowDialog(r,card){manage=false}
    Pill(if(card==null)"＋ 追剧" else "✓ 已追剧",card!=null){if(card!=null)manage=true else choose("add",id,0)}
}
@Composable internal fun SpoilerSwitch(r:Router){
    val choose=rememberTrack(r)
    val enabled=!r.following.b("ShowSpoilers")
    Text("防剧透"+if(enabled)"  ✓" else "",Modifier.action(enabled){choose("shield","",0)}.padding(11.dp,8.dp),color=if(enabled)Lime else Gray,fontSize=13.sp)
}
@Composable internal fun ThroughButton(r:Router,item:Json,finish:()->Unit){
    val scope=rememberCoroutineScope()
    var confirm by remember{mutableStateOf(false)}
    var note by remember{mutableStateOf("")}
    var busy by remember{mutableStateOf(false)}
    if(item.n("IndexNumber")<=0||item.n("ParentIndexNumber")<=0)return
    Pill("看到这里"){confirm=true}
    if(confirm)RemoteAlertDialog(onDismissRequest={if(!busy)confirm=false},title={Heading("标记看到这里？")},text={
        Column{
            Hint("将本季第 1 集至第 ${item.n("IndexNumber")} 集一起标记为已看。")
            if(busy)LinearProgressIndicator() else Notice(note)
        }
    },confirmButton={Pill("确认标记"){if(!busy)scope.launch{
        busy=true
        try{r.track("through",item.s("Id"),series=item.s("SeriesId"),confirmed=true);confirm=false;finish()}
        catch(e:CancellationException){throw e}
        catch(e:Exception){note=e.explain()}
        finally{busy=false}
    }}},dismissButton={if(!busy)Pill("取消"){confirm=false}})
}
@Composable private fun NewEpisodes(r:Router,close:()->Unit){
    val rows=r.following.list("Items").filter{it.n("New")>0}.sortedByDescending{it.n("Updated")}
    val choose=rememberTrack(r)
    RemoteAlertDialog(onDismissRequest=close,title={Heading("新集提醒")},text={
        LazyColumn(Modifier.heightIn(max=400.dp),verticalArrangement=Arrangement.spacedBy(8.dp)){
                item{Pill(if(r.following.b("Quiet"))"解除全部静音" else "静音全部提醒"){choose("quiet","",0)}}
                item{Column(verticalArrangement=Arrangement.spacedBy(8.dp)){FollowSystemOption(r)}}
                if(rows.isEmpty())item{Hint("暂时没有新集")}
                items(rows){x->
                    Row(Modifier.fillMaxWidth().action{
                        choose("read",x.show().s("Id"),0)
                        close();r.openSeries(x)
                    }.padding(9.dp),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(12.dp)){
                        Poster(x.show(),true,modifier=Modifier.width(92.dp).aspectRatio(1.6f).clip(Shape))
                        Column(Modifier.weight(1f)){
                            Text(x.show().s("Name"),maxLines=1,fontWeight=FontWeight.SemiBold,overflow=TextOverflow.Ellipsis)
                            Text("新到 ${x.n("New")} 集　待看 ${x.n("Total")-x.n("Watched")} 集",color=if(x.b("Read")||x.b("Muted"))Gray else Lime,fontSize=13.sp)
                        }
                    }
                }
        }
    },confirmButton={Pill("关闭"){close()}},dismissButton={Pill("全部已读"){choose("read-all","",0)}})
}
internal fun calendarRows(rows:List<Json>,date:String):List<Json> =
    if(date.isBlank())rows else rows.filter{it.s("Date")==date}
internal fun nextBroadcast(rows:List<Json>,today:String)=rows.firstOrNull{
    !it.b("Available") && it.s("Date").isNotBlank() && it.s("Date")>=today && it.s("Status")!="待入库"
}

@Composable internal fun AirCalendar(r:Router,series:String="",close:()->Unit,onDates:(Json)->Unit={}){
    val owner=r.login
    var view by remember(owner,series){mutableStateOf(json())}
    var busy by remember{mutableStateOf(true)}
    var error by remember{mutableStateOf("")}
    var query by remember{mutableIntStateOf(0)}
    var day by rememberSaveable(series){mutableStateOf("")}
    val state=rememberLazyListState()
    val focus=remember{FocusRequester()}
    LaunchedEffect(owner,series,query){
        busy=true
        error=""
        try{
            suspend fun load(kind:String){
                val result=Api.call("calendar","LoginID" to owner,"ID" to series,"Kind" to kind,"Refresh" to (query>0))
                ensureActive()
                if(owner==r.login){
                    view=result
                    onDates(result.obj("Posters"))
                }
            }
            if(query==0)load("cached")
            load("auto")
            if(day.isNotBlank() && view.list("Week").none{it.s("Date")==day})day=""
        }catch(e:CancellationException){throw e}
        catch(e:Exception){error=e.explain()}
        finally{busy=false}
    }
    val week=view.list("Week")
    val rows=view.list("Items")
    val today=week.firstOrNull()?.s("Date").orEmpty()
    val next=nextBroadcast(rows,today)
    val visible=calendarRows(rows,day)
    val count=rows.count{it.s("Date")>=today && it.s("Date").isNotEmpty() && !it.b("Available") && it.s("Status")!="待入库"}
    LaunchedEffect(day){state.scrollToItem(0)}
    RemoteDialog(close,androidx.compose.ui.window.DialogProperties(usePlatformDefaultWidth=false)){
        LaunchedEffect(Unit){if(tv){withFrameNanos{};runCatching{focus.requestFocus()}}}
        Column(Modifier.padding(horizontal=if(tv)30.dp else 10.dp,vertical=12.dp)
            .widthIn(max=if(tv)700.dp else 550.dp).fillMaxWidth().heightIn(max=706.dp).fillMaxHeight(.92f)
            .clip(RoundedCornerShape(24.dp)).background(Bg).border(1.dp,Color.White.copy(.1f),RoundedCornerShape(24.dp))){
            Column(Modifier.fillMaxWidth().background(Brush.verticalGradient(listOf(Color(0xff212a1c),Bg)))
                .padding(start=14.dp,end=14.dp,top=14.dp,bottom=5.dp)){
                Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically){
                    Column(Modifier.weight(1f)){
                        Heading(if(series.isEmpty())"追剧日历" else "播出预告")
                        if(today.length==10)Text(today.take(4)+" 年 "+today.substring(5,7).trimStart('0')+" 月  ·  "+count+" 集待播",
                            color=Gray,fontSize=12.sp,maxLines=1,overflow=TextOverflow.Ellipsis)
                    }
                    IconButton({query++},enabled=!busy){Icon(Icons.Default.Refresh,"刷新排期",tint=if(busy)Gray else TextInk)}
                    IconButton(close,Modifier.background(Panel,CircleShape)){Icon(Icons.Default.Close,"关闭",tint=TextInk)}
                }
                Spacer(Modifier.height(14.dp))
                Row(Modifier.fillMaxWidth(),horizontalArrangement=Arrangement.spacedBy(4.dp)){
                    for(i in -1..6){
                        val date=week.getOrNull(i)
                        val value=date?.s("Date").orEmpty()
                        val selected=if(i<0)day.isEmpty() else day.isNotBlank() && value==day
                        val ink=if(selected)Carbon else if(i==0)Lime else TextInk
                        Column(Modifier.weight(1f).then(if(i<0)Modifier.focusRequester(focus) else Modifier)
                            .action(shape=RoundedCornerShape(12.dp),color=if(selected)Lime else Panel){
                                day=if(selected)"" else value
                            }.padding(vertical=8.dp),horizontalAlignment=Alignment.CenterHorizontally){
                            Text(if(i<0)"全部" else date?.s("Label").orEmpty(),color=if(selected)Carbon else if(i==0)Lime else Gray,
                                fontSize=11.sp,maxLines=1,fontWeight=FontWeight.Medium)
                            Text(if(i<0)rows.size.toString() else date?.s("Number").orEmpty(),color=ink,fontSize=17.sp,fontWeight=FontWeight.Bold)
                            val has=if(i<0)rows.isNotEmpty() else (date?.n("Count")?:0)>0
                            Box(Modifier.size(5.dp).background(if(has)if(selected)Carbon else Lime else Color.Transparent,CircleShape))
                        }
                    }
                }
                Spacer(Modifier.height(10.dp))
                if(busy)LinearProgressIndicator(Modifier.fillMaxWidth().height(2.dp))else Spacer(Modifier.height(2.dp))
            }
            LazyColumn(state=state,modifier=Modifier.weight(1f).fillMaxWidth(),
                contentPadding=PaddingValues(start=14.dp,end=14.dp,bottom=12.dp),verticalArrangement=Arrangement.spacedBy(8.dp)){
                if(visible.isEmpty())item{
                    Column(Modifier.fillMaxWidth().padding(vertical=36.dp),horizontalAlignment=Alignment.CenterHorizontally,
                        verticalArrangement=Arrangement.spacedBy(12.dp)){
                        Hint(if(busy)"正在查询排期…" else if(day.isNotBlank())"这一天暂无播出安排" else view.s("Notice").ifBlank{"暂时没有排期"})
                        if(day.isNotEmpty())Pill("查看全部",true){day=""}
                    }
                }
                itemsIndexed(visible){i,row->
                    val heading=row.s("Day")
                    val first=next===row
                    val card=r.followed(row.s("ShowID"))
                    if(i==0 || visible[i-1].s("Day")!=heading){
                        Text(heading,Modifier.padding(top=6.dp,bottom=8.dp),color=if(row.s("Date")==today)Lime else Gray,
                            fontSize=13.sp,fontWeight=FontWeight.SemiBold)
                    }
                    Row(Modifier.fillMaxWidth().then(if(first)Modifier.border(1.dp,Lime.copy(.48f),Shape)else Modifier)
                        .action(color=if(first)Color(0xff20291e) else Panel){
                            card?.let{close();r.openSeries(it)}
                        }.padding(10.dp),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(11.dp)){
                        if(card!=null)Poster(card.show(),modifier=Modifier.size(48.dp,68.dp).clip(RoundedCornerShape(8.dp)))
                        Column(Modifier.weight(1f),verticalArrangement=Arrangement.spacedBy(5.dp)){
                            Text(row.s("Title"),color=TextInk,fontSize=16.sp,maxLines=1,overflow=TextOverflow.Ellipsis,fontWeight=FontWeight.Bold)
                            Text(listOf(row.s("Episode"),row.s("Provider")).filter{it.isNotBlank()}.joinToString("  ·  ").ifBlank{"等待更新"},
                                color=Gray,fontSize=12.sp,maxLines=1,overflow=TextOverflow.Ellipsis)
                        }
                        Column(horizontalAlignment=Alignment.End,verticalArrangement=Arrangement.spacedBy(6.dp)){
                            val time=row.s("Time")
                            if(time.isNotBlank() || first)Text(time.ifBlank{"下一集"},color=if(first)Lime else TextInk,
                                fontSize=if(time.isBlank())12.sp else 17.sp,fontWeight=FontWeight.Bold)
                            val ink=when{row.b("Available")->Lime; row.s("Status")=="待入库"->Warning
                                row.s("Date").isNotBlank()->Color(0xffaccaff);else->Gray}
                            Text(row.s("Status"),Modifier.background(ink.copy(.1f),CircleShape).padding(horizontal=8.dp,vertical=4.dp),
                                color=ink,fontSize=11.sp,maxLines=1)
                        }
                    }
                }
            }
            HorizontalDivider(color=Color.White.copy(.09f))
            Text(error.ifEmpty{if(busy)"正在同步公开排期，已有记录可正常查看" else view.s("Notice")},
                Modifier.fillMaxWidth().padding(15.dp,11.dp),color=if(error.isEmpty())Gray else Warning,fontSize=12.sp,
                maxLines=2,overflow=TextOverflow.Ellipsis)
        }
    }
}

@Composable private fun AirBadge(air:Json,modifier:Modifier=Modifier,expanded:Boolean=false){
    val label=air.s("Label")
    if(label.isBlank())return
    val ink=if(air.b("Today"))Neon else Color(0xffe8f3ff)
    Row(modifier.clip(RoundedCornerShape(8.dp)).background(Color(0xdb0b1219))
        .border(1.dp,ink.copy(alpha=.18f),RoundedCornerShape(8.dp))
        .padding(horizontal=if(expanded)10.dp else 7.dp,vertical=if(expanded)5.dp else 3.dp),
        verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(4.dp)){
        Icon(Icons.Default.DateRange,"播出预告",tint=ink,modifier=Modifier.size(if(expanded)15.dp else 13.dp))
        val episode=air.s("Episode")
        Text(if(expanded && episode.isNotBlank())"$episode  ·  $label" else label,
            fontSize=if(expanded)13.sp else 12.sp,color=ink,fontWeight=FontWeight.SemiBold,
            maxLines=1,overflow=TextOverflow.Ellipsis)
    }
}
@Composable private fun FollowHero(r:Router,x:Json,air:Json){
    val ctx=LocalContext.current
    val ep=x.episode()
    val show=x.show()
    val focus=remember{FocusRequester()}
    var entered by rememberSaveable{mutableStateOf(false)}
    LaunchedEffect(Unit){if(tv&&!entered){withFrameNanos{};entered=runCatching{focus.requestFocus()}.getOrDefault(false)}}
    BoxWithConstraints(Modifier.fillMaxWidth()){
        val wide=maxWidth>=760.dp
        val part=ep.progress()>0
        val num=ep.n("IndexNumber")
        Box(Modifier.fillMaxWidth().height(if(tv)260.dp else if(wide)326.dp else 320.dp)){
            Backdrop(show,!wide,Modifier.matchParentSize())
            Column(Modifier.align(if(wide)Alignment.BottomStart else Alignment.BottomCenter)
                .fillMaxWidth(if(wide).53f else 1f).padding(horizontal=Inset,vertical=17.dp),
                horizontalAlignment=if(wide)Alignment.Start else Alignment.CenterHorizontally){
                TitleArt(show,center=!wide,large=wide)
                AirBadge(air,Modifier.padding(top=7.dp),expanded=true)
                Text("第 ${ep.n("ParentIndexNumber")} 季 第 $num 集    ·    "+if(part)"已看 "+duration(ep.progress()/10000)
                    else if(ep.n("RunTimeTicks")>0)duration(ep.n("RunTimeTicks")/10000)else "待看",Modifier.padding(vertical=8.dp),color=Color.White,fontSize=14.sp)
                Row(horizontalArrangement=Arrangement.spacedBy(9.dp),verticalAlignment=Alignment.CenterVertically){
                    Lead((if(part)"续播" else "播放")+"第 $num 集",Modifier.focusRequester(focus)){
                        startPlayback(ctx,ep,ticks=ep.progress(),quick=true)
                    }
                    Pill("详情选集"){r.openSeries(x)}
                }
            }
            if(wide)Column(Modifier.align(Alignment.BottomEnd).padding(end=Inset,bottom=17.dp).fillMaxWidth(.43f)
                .background(Color(0xbd14171b),Shape).border(1.dp,Color.White.copy(.14f),Shape).padding(13.dp),verticalArrangement=Arrangement.spacedBy(10.dp)){
                Row(Modifier.fillMaxWidth(),horizontalArrangement=Arrangement.SpaceBetween){
                    Text("第 ${ep.n("ParentIndexNumber")} 季",color=Color.White,fontSize=14.sp)
                    Text("已看 ${x.n("SeasonWatched")} / ${x.n("SeasonTotal")} 集",color=Color.LightGray,fontSize=13.sp)
                }
                Strip{
                    x.list("Strip").forEach{row->
                        val n=row.n("Number")
                        Text(n.toString(),Modifier.widthIn(min=32.dp).action(color=if(n==num)Neon else Color.White.copy(.10f)){r.openSeries(x,n)}
                            .padding(vertical=9.dp,horizontal=8.dp),color=if(n==num)Carbon else if(row.b("Played"))Neon else Color.White,fontSize=14.sp,fontWeight=FontWeight.Bold,
                            textAlign=androidx.compose.ui.text.style.TextAlign.Center)
                    }
                }
            }
        }
    }
}
@Composable private fun FollowingTile(r:Router,x:Json,home:Boolean,modifier:Modifier=Modifier,air:Json?=null){
    val ctx=LocalContext.current
    val show=x.show()
    val ep=x.episode()
    var more by remember(show.s("Id")){mutableStateOf(false)}
    if(more)FollowDialog(r,x){more=false}
    val state=when{
        x.n("New")>0->"新到 ${x.n("New")} 集"
        x.b("Caught")->if(x.b("Ended"))"已完结" else "已追平"
        x.b("Pinned")->"置顶"
        else->""
    }
    Column(modifier){
        Box(Modifier.fillMaxWidth().aspectRatio(16/9f).action(color=Color.Transparent){
            if(home){r.rememberCard("following",show.s("Id"),0);startPlayback(ctx,ep,ticks=ep.progress(),quick=true)}else r.openSeries(x)
        }){
            Poster(show,true,modifier=Modifier.matchParentSize())
            Box(Modifier.matchParentSize().background(Brush.verticalGradient(listOf(Color.Transparent,Color.Transparent,Color(0xbc000000)))))
            if(state!="")Text(state,Modifier.padding(8.dp).background(if(x.n("New")>0)Neon else Color(0xbc111111),RoundedCornerShape(7.dp)).padding(7.dp,3.dp),
                color=if(x.n("New")>0)Carbon else Color.White,fontSize=12.sp,fontWeight=FontWeight.SemiBold)
            val badge=air?.takeIf{it.s("Label").isNotBlank() && !x.b("Ended")}
            if(badge!=null)AirBadge(badge,Modifier.align(Alignment.BottomStart)
                .padding(start=8.dp,end=8.dp,bottom=if(x.b("Caught"))8.dp else 16.dp))
            if(!x.b("Caught")){
                val count=if(badge!=null)Modifier.align(Alignment.TopEnd).padding(8.dp)
                    .background(Color(0xb511151b),RoundedCornerShape(7.dp)).padding(6.dp,3.dp)
                    else Modifier.align(Alignment.BottomEnd).padding(end=10.dp,bottom=12.dp)
                Text("${x.n("Watched")} / ${x.n("Total")}",count,fontSize=12.sp,color=Color.White)
                Box(Modifier.align(Alignment.BottomStart).padding(9.dp).fillMaxWidth().height(3.dp).background(Color.White.copy(.35f),CircleShape)){
                    Box(Modifier.fillMaxHeight().fillMaxWidth((x.n("Watched").toFloat()/x.n("Total").coerceAtLeast(1)).coerceIn(0f,1f)).background(Neon,CircleShape))
                }
            }
        }
        Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically){
            Column(Modifier.weight(1f).padding(top=7.dp)){
                Text(show.s("Name"),fontWeight=FontWeight.SemiBold,maxLines=1,overflow=TextOverflow.Ellipsis,fontSize=15.sp)
                Text(when{ x.b("Caught")->"已看完 ${x.n("Total")} 集";else->(if(ep.progress()>0)"续播 " else "下集 ")+ep.episodeCode()},color=Gray,fontSize=12.sp,maxLines=1)
            }
            Box(Modifier.size(36.dp).action(color=Color.Transparent){more=true},contentAlignment=Alignment.Center){
                Icon(Icons.Default.MoreVert,"管理追剧",tint=Gray,modifier=Modifier.size(19.dp))
            }
        }
    }
}
@Composable internal fun FollowingShelf(r:Router,rows:List<Json>){
    Column{
        Row(Modifier.fillMaxWidth().padding(horizontal=Inset),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.SpaceBetween){
            Heading("正在追剧")
            Pill("我的追剧 ›"){r.go(Page("following","我的追剧"))}
        }
        LazyRow(contentPadding=PaddingValues(horizontal=Inset,vertical=9.dp),horizontalArrangement=Arrangement.spacedBy(15.dp)){
            items(rows,key={it.show().s("Id")}){x->FollowingTile(r,x,true,Modifier.width(if(tv||pad)215.dp else 165.dp))}
        }
    }
}
@Composable internal fun FollowingPage(r:Router){
    val state=r.following
    val rows=state.list("Items")
    val choose=rememberTrack(r)
    var filter by rememberSaveable{mutableIntStateOf(0)}
    var dialog by remember{mutableStateOf("")}
    val current=rows.filter{matchesFollow(it,filter)}
    val owner=r.login
    var dates by remember(owner){mutableStateOf(json())}
    var lastRefresh by remember(owner){mutableIntStateOf(r.posterRefresh)}
    // Load once for the whole page. Scrolling, filtering and sorting do not
    // initiate a lookup per tile. The calendar uses the same per-login cache.
    val active=rows.filterNot{it.b("Ended")}.associate{it.show().s("Id") to it.n("Total")}
    LaunchedEffect(owner,active,r.posterRefresh,r.refresh){
        if(active.isEmpty() || owner<=0){dates=json();return@LaunchedEffect}
        val force=lastRefresh!=r.posterRefresh
        lastRefresh=r.posterRefresh
        suspend fun loadDates(kind:String){
            try{
                val result=Api.call("air-posters","LoginID" to owner,"Kind" to kind,"Refresh" to force)
                ensureActive()
                if(owner==r.login)dates=result
            }catch(e:CancellationException){throw e}
            catch(_:Exception){/* Keep the last available schedule while offline. */}
        }
        loadDates("cached")
        loadDates("auto")
    }
    val h=rows.filter{!it.b("Caught")&&it.n("Total")>0}.maxByOrNull{maxOf(it.n("LastWatch"),it.n("Added"))}
    val order=listOf("最近观看","最近更新","最近加入","剧名排序")
    if(dialog=="sync")FollowSyncDialog(r){dialog=""}
    if(dialog=="news")NewEpisodes(r){dialog=""}
    if(dialog=="calendar")AirCalendar(r,close={dialog=""},onDates={dates=it})
    if(dialog=="sort")RemoteAlertDialog(onDismissRequest={dialog=""},title={Heading("排序")},text={
        Column{order.forEachIndexed{i,s->Pill(s,state.n("Sort").toInt()==i){choose("sort","",i);dialog=""}}}
    },confirmButton={Pill("关闭"){dialog=""}})
    val g=rememberLazyGridState()
    LaunchedEffect(filter){if(g.firstVisibleItemIndex>0&&filter!=0)g.scrollToItem(0)}
    val columns=if(tv)GridCells.Adaptive(180.dp)else if(currentPad!=PadLayout.Compact)GridCells.Adaptive(199.dp) else GridCells.Fixed(2)
    LazyVerticalGrid(columns,state=g,verticalArrangement=Arrangement.spacedBy(12.dp),horizontalArrangement=Arrangement.spacedBy(12.dp),contentPadding=PaddingValues(bottom=32.dp)){
        if(h!=null&&filter==0)item(span={GridItemSpan(maxLineSpan)},key="hero"){FollowHero(r,h,dates.obj(h.show().s("Id")))}
        item(span={GridItemSpan(maxLineSpan)},key="head"){
            Column(Modifier.fillMaxWidth().padding(horizontal=Inset-5.dp),verticalArrangement=Arrangement.spacedBy(7.dp)){
                Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(5.dp)){
                    Text("我的追剧",Modifier.weight(1f),fontWeight=FontWeight.Bold,fontSize=if(tv)23.sp else 19.sp,maxLines=1)
                    SpoilerSwitch(r)
                    Text(if(state.n("Unread")>0)"提醒 ${state.n("Unread")}" else "提醒",Modifier.action{dialog="news"}.padding(9.dp),color=if(state.n("Unread")>0)Lime else Gray,fontSize=13.sp)
                    IconButton({dialog="sort"},Modifier.size(34.dp)){Icon(Icons.AutoMirrored.Filled.List,"排序")}
                    IconButton({choose("refresh","",0)},Modifier.size(34.dp)){Icon(Icons.Default.Refresh,"刷新追剧")}
                }
                Strip{listOf("全部","有更新","正在看","已追平","已完结").forEachIndexed{i,t->
                    val count=if(i==0)rows.size else rows.count{matchesFollow(it,i)}
                    Text(t+(if(i<2)" $count" else ""),Modifier.action(filter==i){filter=i}.padding(11.dp,8.dp),fontWeight=FontWeight.Medium,fontSize=13.sp,color=if(filter==i)Lime else Gray)
                }}
                Strip(Modifier.fillMaxWidth()){
                    Pill("追剧日历",true){dialog="calendar"}
                    Text("局域网同步",Modifier.action{dialog="sync"}.padding(horizontal=13.dp,vertical=10.dp),color=Lime,fontSize=14.sp,fontWeight=FontWeight.Medium)
                    Text("共享追剧进度",color=Gray,fontSize=12.sp,maxLines=1)
                }
                Notice(state.s("Warning"))
            }
        }
        if(current.isEmpty())item(span={GridItemSpan(maxLineSpan)}){
            Column(Modifier.padding(Inset),verticalArrangement=Arrangement.spacedBy(14.dp)){
                Hint(if(rows.isEmpty())"在电视剧详情页点「＋ 追剧」，就可以在这里接着看。" else "这个分类暂时没有剧集")
                if(rows.isEmpty())Pill("去搜索"){r.go(Page("search","搜索"))}else Pill("查看全部"){filter=0}
            }
        }
        items(current,key={it.show().s("Id")}){x->FollowingTile(r,x,false,Modifier.padding(horizontal=5.dp),dates.obj(x.show().s("Id")))}
    }
}
