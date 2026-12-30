package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.foundation.lazy.grid.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.*
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.*
import androidx.compose.ui.focus.*
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import androidx.compose.ui.window.*
import kotlinx.coroutines.*
import java.util.Locale

// Delivery and approval of the selected version stay with its own account.
// Each long poll sleeps until a server finishes. A closed page cancels its job.
@Composable private fun Explore(kind:String,request:String,content:@Composable (Json,(String)->Unit)->Unit) {
    val owner=Api.login
    var page by remember(kind,request,owner){ mutableStateOf(json("Pending" to 1)) }
    var action by remember(kind,request,owner){mutableStateOf(kind)}
    var attempt by remember(kind,request,owner){mutableIntStateOf(0)}
    var failure by remember(kind,request,owner){mutableStateOf("")}
    val handle=remember(kind,request,owner){longArrayOf(0L)}
    DisposableEffect(kind,request,owner){
        onDispose{
            val job=handle[0]
            if(job!=0L)appScope.launch{runCatching{Api.call("explore","Kind" to "cancel","LoginID" to owner,"Job" to job)}}
        }
    }
    LaunchedEffect(kind,request,attempt,owner){
        failure=""
        try {
            var op=action
            do {
                val view=Api.call("explore","LoginID" to owner,"Kind" to op,"Job" to if(op==kind)0L else handle[0],
                    "ID" to if(kind=="versions")request else "","Text" to if(kind=="search")request else "")
                ensureActive()
                if(Api.login!=owner)return@LaunchedEffect
                handle[0]=view.n("Job")
                page=view
                op="next"
            }while(page.n("Pending")>0L)
        }catch(e:CancellationException){throw e}
        catch(e:Exception){failure=e.explain()}
    }
    if(failure.isNotEmpty())Row(verticalAlignment=Alignment.CenterVertically){
        Box(Modifier.weight(1f)){Notice(failure)}
        Pill("重试"){action=kind;attempt++}
    } else content(page){action=it;attempt++}
}

@Composable private fun ExploreStatus(page:Json,refresh:(String)->Unit) {
    val notices=page.list("Groups").filter{it.s("Notice").isNotBlank()}
    val pending=page.n("Pending")
    if(pending>0 || notices.isNotEmpty())Strip{
        if(pending>0)Hint("还有 $pending 个来源正在查询")
        notices.forEach{ g->Hint(g.s("Name")+" · "+g.s("Notice"))}
        if(pending==0L && notices.any{it.b("Failed")}) Pill("重试失败的来源"){refresh("retry")}
    }
}

@Composable internal fun AcrossServers(r:Router,term:String){
    var picker by remember(term){mutableStateOf<Json?>(null)}
    picker?.let{SourcePicker(it){picker=null}}
    Explore("search",term){page,more->
        var kind by rememberSaveable(term){mutableIntStateOf(0)}
        val results=page.list("Items")
        val rows=results.filter{when(kind){1->it.s("Type")!="Series";2->it.s("Type")=="Series";else->true}}
        Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(6.dp)){
            Text("共 ${rows.size} 部",Modifier.weight(1f),color=Gray,maxLines=1,fontSize=13.sp)
            listOf("全部","电影","剧集").forEachIndexed{i,name->
                Text(name,Modifier.action(kind==i){kind=i}.padding(11.dp,8.dp),color=if(kind==i)Lime else Gray,fontSize=13.sp)
            }
        }
        ExploreStatus(page,more)
        if(rows.isEmpty()&&page.n("Pending")==0L)Hint("没有找到相符的作品")
        LazyVerticalGrid(if(!tv&&currentPad==PadLayout.Compact)GridCells.Fixed(3)else GridCells.Adaptive(146.dp),
            contentPadding=PaddingValues(5.dp,13.dp,5.dp,32.dp),verticalArrangement=Arrangement.spacedBy(17.dp),
            horizontalArrangement=Arrangement.spacedBy(11.dp)){
            items(rows,key={it.s("CrossKey")}){row->
                val series=row.s("Type")=="Series"
                Column(verticalArrangement=Arrangement.spacedBy(5.dp)){
                    Column(Modifier.action(color=Color.Transparent){r.open(row)}){
                        Box(Modifier.fillMaxWidth().aspectRatio(.68f).clip(Shape)){
                            Poster(row,modifier=Modifier.fillMaxSize())
                        }
                        Text(row.s("Name"),Modifier.padding(top=7.dp),fontWeight=FontWeight.SemiBold,maxLines=1,overflow=TextOverflow.Ellipsis)
                        Text(listOfNotNull(row.n("ProductionYear").takeIf{it>0}?.toString(),
                            if(row.n("SourceCount")>1)"${row.n("SourceCount")} 个来源" else row.s("ServerLabel")).joinToString(" · "),color=Gray,maxLines=1,fontSize=12.sp,overflow=TextOverflow.Ellipsis)
                    }
                    Text(if(series)"选集  ›" else "选版本  ›",Modifier.action{if(series)r.open(row) else picker=row}.padding(10.dp,7.dp),
                        color=Lime,fontSize=13.sp,fontWeight=FontWeight.SemiBold)
                }
            }
            if(page.b("More")&&page.n("Pending")==0L)item(span={GridItemSpan(maxLineSpan)}){Pill("更多结果"){more("more")}}
        }
    }
}
internal fun Json.variantKey()=s("ID")+"\n"+s("Source")
private fun Json.rateDisplay()=if(n("Rate")>0)"%.1f Mbps".format(Locale.ROOT,n("Rate")/1e6) else "未提供码率"
internal fun compareRows(all:List<Json>,filter:Int,order:Int):List<Json>{
    val rows=all.filter{it.n("Rate")>0&&when(filter){
        1->it.s("Quality") in listOf("4K","8K")
        2->it.b("Mandarin")
        3->it.b("Chinese")
        4->it.n("Rate")<=20_000_000L
        else->true
    }}
    return when(order){1->rows.sortedByDescending{it.n("Rate")};2->rows.sortedBy{it.n("Rate")};else->rows}
}
@Composable private fun SourceRow(row:Json,chosen:Boolean,wide:Boolean,requester:FocusRequester?,select:()->Unit){
    val tone=if(chosen)Lime else TextInk
    val spec=listOf(row.s("Quality"),row.s("Range"),row.s("Codec")).filter{it.isNotBlank()}.joinToString("  ")
    val size=if(row.n("Size")>0)bytes(row.n("Size")) else ""
    val rate=row.n("Rate")>0
    val box=Modifier.fillMaxWidth().then(if(requester!=null)Modifier.focusRequester(requester)else Modifier)
        .then(if(chosen)Modifier.border(1.5.dp,Lime,Shape)else Modifier).action(chosen,Shape,Color(0xff21232a),select)
        .padding(if(wide)15.dp else 13.dp,12.dp)
    Column(box,verticalArrangement=Arrangement.spacedBy(5.dp)){
        Row(verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(10.dp)){
            Column(Modifier.weight(1.15f)){
                Text(row.s("Name"),fontWeight=FontWeight.Bold,fontSize=15.sp,maxLines=1,overflow=TextOverflow.Ellipsis)
                if(wide)Text(if(row.b("Current"))"当前服" else row.s("Label").ifBlank{"其他来源"},color=Gray,fontSize=12.sp,maxLines=1,overflow=TextOverflow.Ellipsis)
            }
            if(wide&&rate)Column(Modifier.weight(1f)){
                Text(row.s("Quality")+" "+row.s("Range"),fontSize=13.sp,maxLines=2)
                Text(row.s("Codec"),color=Gray,fontSize=12.sp)
            }
            if(rate)Text(row.rateDisplay(),if(wide)Modifier.weight(1f)else Modifier,color=tone,fontWeight=FontWeight.Bold,maxLines=1,fontSize=if(wide)14.sp else 16.sp)
            if(wide&&rate)Column(Modifier.weight(1f)){
                Text(row.s("Audio"),fontSize=13.sp,maxLines=2)
                Text(row.s("Sub"),color=Gray,fontSize=12.sp,maxLines=2)
            }
            if(wide&&rate)Text(size.ifBlank{"—"},Modifier.weight(.85f),fontSize=13.sp,maxLines=1)
            RadioButton(chosen,null,Modifier.size(19.dp))
        }
        if(!wide||!rate){
            Text(spec+"   "+size,fontSize=13.sp,color=TextInk)
            Text("音轨 "+row.s("Audio")+"     字幕 "+row.s("Sub"),fontSize=13.sp,color=Gray)
        }
    }
}

internal fun pickerSelection(rated:List<Json>,manual:List<Json>,choice:String,id:String,source:String):Json? =
    rated.firstOrNull{it.variantKey()==choice} ?:manual.firstOrNull{it.variantKey()==choice}
        ?:rated.firstOrNull{it.s("ID")==id && it.s("Source")==source}
        ?:rated.firstOrNull{it.b("Original")} ?:rated.firstOrNull()

@Composable internal fun SourcePicker(item:Json,source:String=item.s("PreferredSourceId"),close:()->Unit){
    val context=LocalContext.current
    val id=item.s("Id")
    val scope=rememberCoroutineScope()
    val owner=Api.login
    var error by remember(id){mutableStateOf("")}
    var busy by remember(id){mutableStateOf(false)}
    var choice by rememberSaveable(id){mutableStateOf("")}
    var selected by remember(id){mutableStateOf<Json?>(null)}
    var level by rememberSaveable(id){mutableIntStateOf(0)}
    var order by rememberSaveable(id){mutableIntStateOf(0)}
    var expanded by remember(id){mutableStateOf(false)}
    var sync by remember(id,choice){mutableStateOf(false)}
    fun play(v:Json,resume:Boolean){
        if(busy)return
        busy=true;error=""
        scope.launch{
            try{
                val actual=Api.detail(v.s("ID")).copy()
                ensureActive()
                if(Api.login!=owner)return@launch
                val src=v.s("Source")
                if(actual.s("Id")!=v.s("ID")||actual.list("MediaSources").none{it.s("Id")==src})error("版本已变化，请重新选择")
                if(sync&&v.s("MirrorID").isNotBlank())actual.put("MirrorID",v.s("MirrorID"))
                startPlayback(context,actual,src,if(resume)homeResumeTicks(actual)else 0L)
                close()
            }catch(e:CancellationException){throw e}
            catch(e:Exception){error=e.explain()}
            finally{busy=false}
        }
    }
    RemoteDialog(onDismissRequest=close,properties=DialogProperties(usePlatformDefaultWidth=false,decorFitsSystemWindows=false)){
        BoxWithConstraints(Modifier.fillMaxSize().background(Bg).safeDrawingPadding()){
            val wide=maxWidth>=806.dp && maxHeight>=404.dp
            val episode=item.s("Type")=="Episode"
            val name=if(episode)item.s("SeriesName") else item.s("Name")
            Row(Modifier.fillMaxSize()){
                if(wide)Box(Modifier.fillMaxWidth(.32f).fillMaxHeight()){
                    Backdrop(item,true,Modifier.matchParentSize())
                    IconButton(close,Modifier.padding(14.dp)){Icon(Icons.AutoMirrored.Filled.ArrowBack,"返回")}
                    Column(Modifier.align(Alignment.BottomStart).padding(25.dp),verticalArrangement=Arrangement.spacedBy(12.dp)){
                        Text(name,fontWeight=FontWeight.Bold,color=Color.White,fontSize=27.sp,maxLines=2)
                        Text(if(episode)item.episodeCode()else item.n("ProductionYear").takeIf{it>0}?.toString().orEmpty(),color=Color.White)
                        HorizontalDivider(color=Color.White.copy(.16f))
                        selected?.let{v->
                            Text("已选 · "+v.s("Name"),color=Neon,fontWeight=FontWeight.SemiBold,maxLines=1)
                            Text(listOf(v.s("Resolution"),v.s("Range"),v.s("Codec"),v.s("Container")).filter{it.isNotBlank()}.joinToString(" · "),fontSize=14.sp,color=Color.White)
                            Text("音轨  "+v.s("Audio")+"   字幕  "+v.s("Sub"),color=Color.White,fontSize=14.sp)
                        }
                    }
                }
                Column(Modifier.weight(1f).fillMaxHeight().background(Color(0xff15171c)).padding(horizontal=if(wide)26.dp else 15.dp)){
                    if(!wide)Row(Modifier.fillMaxWidth().padding(top=8.dp),verticalAlignment=Alignment.CenterVertically){
                        IconButton(close){Icon(Icons.AutoMirrored.Filled.ArrowBack,"返回")}
                        Text(name+(if(episode)" · "+item.episodeCode()else ""),Modifier.weight(1f),maxLines=1,overflow=TextOverflow.Ellipsis,fontWeight=FontWeight.Bold,fontSize=19.sp)
                    }
                    Explore("versions",id){page,retry->
                        val all=page.list("Variants")
                        val side=all.filter{it.n("Rate")<=0}
                        val manual=side.size==all.size && page.n("Pending")==0L
                        val list=compareRows(all,level,order)
                        val visibleSide=if(level==0 && (manual||expanded))side else emptyList()
                        val opt=pickerSelection(list,visibleSide,choice,id,source)
                        LaunchedEffect(opt){
                            selected=opt
                            if(opt!=null && choice!=opt.variantKey()){
                                choice=opt.variantKey()
                                sync=false
                            }
                        }
                        val first=remember{FocusRequester()}
                        var focused by remember{mutableStateOf(false)}
                        LaunchedEffect(list.isNotEmpty(),manual,all.isNotEmpty()){
                            if(tv && (list.isNotEmpty() || manual&&level==0&&side.isNotEmpty()) && !focused){
                                repeat(3){
                                    withFrameNanos{}
                                    focused=runCatching{first.requestFocus()}.getOrDefault(false)
                                    if(focused)return@LaunchedEffect
                                }
                            }
                        }
                        Row(Modifier.fillMaxWidth().padding(top=if(wide)22.dp else 6.dp,bottom=7.dp),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(10.dp)){
                            Text(if(wide)"选择播放版本" else "选版本",fontWeight=FontWeight.Bold,fontSize=if(wide)23.sp else 18.sp)
                            Text("${all.map{it.s("Name")}.distinct().size} 服 · ${all.size} 版",Modifier.weight(1f),color=Gray,fontSize=12.sp,maxLines=1)
                            if(!manual)Text(listOf("默认顺序","码率降序","码率升序")[order]+" ↕",Modifier.action{order=(order+1)%3}.padding(8.dp),fontSize=13.sp)
                        }
                        if(!manual||level!=0)Strip{listOf("全部","4K","国语","中文字幕","≤ 20 Mbps").forEachIndexed{i,t->
                            Text(t,Modifier.action(level==i){level=i}.padding(12.dp,8.dp),fontSize=13.sp,color=if(level==i)Lime else Gray)
                        }}
                        ExploreStatus(page,retry)
                        if(wide&&!manual)Row(Modifier.fillMaxWidth().padding(start=15.dp,end=15.dp,top=8.dp),horizontalArrangement=Arrangement.spacedBy(10.dp)){
                            listOf("服务器","画面 / 编码","总码率","音轨 / 字幕","文件大小").forEachIndexed{i,name->
                                Text(name,Modifier.weight(when(i){0->1.15f;4->.85f;else->1f}),fontSize=12.sp,color=Gray,maxLines=1)
                            }
                            Spacer(Modifier.width(19.dp))
                        }
                        LazyColumn(Modifier.weight(1f),verticalArrangement=Arrangement.spacedBy(9.dp),contentPadding=PaddingValues(vertical=12.dp)){
                            itemsIndexed(list,key={_,v->v.variantKey()}){i,v->
                                SourceRow(v,v==opt,wide,if(i==0)first else null){choice=v.variantKey();sync=false}
                            }
                            if(manual&&level==0&&all.isNotEmpty())item{Hint("服务器未提供总码率，请手动选择版本。")}
                            if(all.isEmpty()&&page.n("Pending")==0L)item{Hint("暂未取得版本资料，可返回详情使用原来的播放入口。")}
                            if(level!=0&&list.isEmpty())item{Pill("无匹配版本 · 清除筛选"){level=0}}
                            if(level==0&&side.isNotEmpty()){
                                if(!manual)item{Text("未提供码率 · ${side.size} 个版本　　　 "+(if(expanded)"收起 ⌃" else "展开 ›"),Modifier.fillMaxWidth().action{expanded=!expanded}.padding(13.dp),fontSize=14.sp,color=Gray)}
                                if(manual||expanded)itemsIndexed(side,key={_,v->v.variantKey()}){i,v->
                                    SourceRow(v,v==opt,wide,if(manual&&i==0)first else null){choice=v.variantKey();sync=false}
                                }
                            }
                        }
                        HorizontalDivider()
                        Notice(error)
                        if(!opt?.s("MirrorID").isNullOrEmpty())Text("同时更新当前服的追剧进度"+if(sync)"  ✓" else "",Modifier.action(sync){sync=!sync}.padding(10.dp),color=if(sync)Lime else Gray,fontSize=13.sp)
                        Row(Modifier.fillMaxWidth().padding(vertical=12.dp),horizontalArrangement=Arrangement.spacedBy(9.dp),verticalAlignment=Alignment.CenterVertically){
                            Column(Modifier.weight(1f)){
                                Text(opt?.let{it.s("Name")+" · "+it.s("Quality")} ?:"请选择版本",maxLines=1,overflow=TextOverflow.Ellipsis,fontWeight=FontWeight.Bold)
                                opt?.let{Text(it.rateDisplay(),fontSize=13.sp,color=Gray)}
                            }
                            if(busy)CircularProgressIndicator() else if(opt!=null){
                                val at=if(opt.s("ID")==id)homeResumeTicks(rememberPlayback(item)) else opt.n("Position")
                                if(at>0)Pill("从头"){play(opt,false)}
                                Lead(playLabel(at)){play(opt,true)}
                            }
                        }
                    }
                }
            }
        }
    }
}
