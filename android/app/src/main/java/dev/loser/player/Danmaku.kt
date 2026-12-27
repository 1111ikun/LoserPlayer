package dev.loser.player

import android.content.Context
import android.content.SharedPreferences
import android.graphics.Paint
import android.net.Uri
import android.os.SystemClock
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.foundation.shape.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*
import java.io.File

internal data class DanmuLine(val at:Int,val mode:Int,val color:Int,val text:String)
internal data class MeasuredDanmu(val line:DanmuLine,val width:Float)
internal data class DanmuCue(val item:MeasuredDanmu,val lane:Int,val start:Double,val end:Double)

// Video time selects cues. Travel and lane occupancy use unpaused real time,
// so a speed change (including temporary fast-forward) never moves a cue.
internal class DanmuTimeline(private val lines:List<MeasuredDanmu>,private val width:Float,lanes:Int){
    private val free=DoubleArray(lanes)
    private val clear=DoubleArray(lanes)
    private val active=ArrayList<DanmuCue>()
    private val travel=8000.0
    private val span=travel*(1+(lines.maxOfOrNull{it.width}?:0f)/width.coerceAtLeast(1f))
    private var cursor=0
    private var lastTime=-1L
    private var lastPos=0L
    private var playing=false
    private var elapsed=0.0

    fun x(cue:DanmuCue):Float=if(cue.item.line.mode==1)
        (width*(1-(elapsed-cue.start)/travel)).toFloat() else (width-cue.item.width)/2f

    fun frame(pos:Long,now:Long,running:Boolean,speed:Float):List<DanmuCue>{
        if(width<=0 || free.isEmpty() || lines.isEmpty())return emptyList()
        val rate=speed.toDouble().coerceIn(.25,4.0)
        val dt=(now-lastTime).coerceAtLeast(0)
        // Sampled positions can lag an extrapolated frame when pause or speed changes.
        // Explicit seeks already start a fresh timeline.
        val advanced=if(running && playing)dt*rate else 0.0
        if(lastTime<0 || (pos!=lastPos && kotlin.math.abs(pos-lastPos-advanced)>maxOf(1600.0,400*rate))){
            free.fill(Double.NEGATIVE_INFINITY)
            clear.fill(Double.NEGATIVE_INFINITY)
            active.clear()
            elapsed=0.0
            var lo=0
            var hi=lines.size
            val earliest=pos-span*rate
            while(lo<hi){
                val mid=(lo+hi)/2
                if(lines[mid].line.at<earliest)lo=mid+1 else hi=mid
            }
            cursor=lo
        }else if(running && playing)elapsed+=dt
        lastTime=now;lastPos=pos;playing=running
        for(i in active.lastIndex downTo 0)if(active[i].end<=elapsed)active.removeAt(i)
        while(cursor<lines.size && lines[cursor].line.at<=pos){
            val item=lines[cursor++]
            val line=item.line
            val start=elapsed-(pos-line.at)/rate
            val scroll=line.mode==1
            val lane=free.indices.let{if(line.mode==4)it.reversed() else it}.firstOrNull{
                start>=if(scroll)free[it] else clear[it]
            }?:continue
            val end=start+if(scroll)travel*(1+item.width.toDouble()/width) else 4000.0
            clear[lane]=end
            free[lane]=if(scroll)end-travel+260 else end
            if(end>elapsed)active.add(DanmuCue(item,lane,start,end))
        }
        return active
    }
}

internal class DanmuState(private val prefs:SharedPreferences,val owner:Long,val id:String){
    var enabled by mutableStateOf(false)
    var busy by mutableStateOf(false)
    var custom by mutableStateOf(false)
    var sources by mutableStateOf(emptyList<Json>())
    var selected by mutableStateOf("")
    var note by mutableStateOf("")
    var origin by mutableStateOf("")
    var lines by mutableStateOf(emptyList<DanmuLine>())
    var choices by mutableStateOf(emptyList<Json>())
    var query by mutableStateOf("")
    var offset by mutableIntStateOf(0)
    var area by mutableIntStateOf(prefs.getInt("dmArea",50))
    var size by mutableIntStateOf(prefs.getInt("dmSize",18))
    var opacity by mutableIntStateOf(prefs.getInt("dmOpacity",85))
    var density by mutableIntStateOf(prefs.getInt("dmDensity",6))
    var block by mutableStateOf(prefs.getString("dmBlock","").orEmpty())
    private var request:Job?=null
    fun save(){
        prefs.edit().putInt("dmArea",area).putInt("dmSize",size).putInt("dmOpacity",opacity)
            .putInt("dmDensity",density).putString("dmBlock",block).apply()
    }
    private suspend fun importDocument(ctx:Context,uri:Uri):Json=withContext(Dispatchers.IO){
        val file=File.createTempFile("lp-dm-",".tmp",ctx.cacheDir)
        try{
            val input=ctx.contentResolver.openInputStream(uri)?:error("无法读取弹幕文件")
            input.use{stream->
                file.outputStream().use{out->
                    val buf=ByteArray(32768)
                    var bytes=0
                    while(true){
                        ensureActive()
                        val n=stream.read(buf)
                        if(n<0)break
                        bytes+=n
                        require(bytes<=6*1024*1024){"弹幕文件不能超过 6 MiB"}
                        out.write(buf,0,n)
                    }
                }
            }
            Api.call("danmaku","LoginID" to owner,"ID" to id,"Kind" to "file","Text" to file.name)
        }finally{file.delete()}
    }
    fun load(scope:CoroutineScope,kind:String,source:String="",document:Pair<Context,Uri>?=null){
        if(id.isEmpty() || owner!=Api.login)return
        request?.cancel()
        if(kind=="off"){lines=emptyList();choices=emptyList();enabled=false;note="";origin=""}
        else if(kind!="auto" && kind!="file")enabled=true
        busy=true
        val search=if(kind=="search" || kind=="link")query.trim() else ""
        request=scope.launch{
            try{
                val (data,comments)=withContext(Dispatchers.Default){
                    val data=if(document!=null)importDocument(document.first,document.second)
                        else Api.call("danmaku","LoginID" to owner,"ID" to id,"Kind" to kind,"Source" to source,"Text" to search)
                    data to data.list("Lines").map{DanmuLine(it.optInt("At"),it.optInt("Mode"),it.optInt("Color"),it.s("Text"))}
                }
                ensureActive()
                if(owner!=Api.login)return@launch
                enabled=data.b("Enabled")
                custom=data.b("Custom")
                sources=data.list("Sources").filter{it.b("Enabled")}
                selected=data.s("Selected")
                note=data.s("Note")
                if(comments.isNotEmpty() || lines.isEmpty())origin=data.s("Origin")
                choices=data.list("Choices")
                if(kind=="auto" || comments.isNotEmpty())lines=comments
            }catch(e:CancellationException){throw e}
            catch(e:Exception){note=e.explain()}
            finally{if(isActive)busy=false}
        }
    }
}

internal fun firstDanmuAction(started:Boolean,defaultOn:Boolean)=when{
    started->"auto"
    defaultOn->"enable"
    else->"off"
}

@Composable internal fun rememberDanmu(id:String,ready:Boolean,defaultOn:Boolean):DanmuState{
    val prefs=LocalContext.current.preferences
    val dm=remember(id,Api.login){DanmuState(prefs,Api.login,id)}
    // The Activity survives episode and source changes. Apply the saved
    // default once, then respect the viewer's temporary choice during playback.
    var started by remember(Api.login){mutableStateOf(false)}
    var entered by remember(dm){mutableStateOf(false)}
    val scope=key(dm){rememberCoroutineScope()}
    LaunchedEffect(dm,ready){
        if(ready && dm.id.isNotBlank() && !entered){
            entered=true
            if(!dm.busy && !dm.enabled)dm.load(scope,firstDanmuAction(started,defaultOn))
            started=true
        }
    }
    return dm
}

@Composable internal fun BoxScope.DanmuLayer(dm:DanmuState,position:Long,running:Boolean,speed:Float,seek:Long){
    if(!dm.enabled || dm.lines.isEmpty())return
    val px=with(LocalDensity.current){dm.size.sp.toPx()}
    val paint=remember(px){
        Paint(Paint.ANTI_ALIAS_FLAG).apply{textSize=px;isFakeBoldText=true;strokeWidth=px*.11f;strokeJoin=Paint.Join.ROUND}
    }
    val sampledAt=remember(position,running,speed,seek){SystemClock.elapsedRealtime()}
    val frameTime=remember{mutableLongStateOf(sampledAt)}
    LaunchedEffect(sampledAt,running){
        frameTime.longValue=sampledAt
        while(isActive && running && frameTime.longValue-sampledAt<350){
            withFrameNanos{frameTime.longValue=SystemClock.elapsedRealtime()}
        }
    }
    BoxWithConstraints(Modifier.matchParentSize()){
        val width=constraints.maxWidth.toFloat()
        val lineHeight=px*1.32f
        val lanes=minOf(dm.density,(constraints.maxHeight*dm.area/100f/lineHeight).toInt().coerceAtLeast(1))
        var measured by remember(dm.lines,px,dm.block){mutableStateOf(emptyList<MeasuredDanmu>())}
        LaunchedEffect(px,dm.lines,dm.block){
            val words=dm.block.split('，',',',' ').filter{it.isNotBlank()}
            val lines=dm.lines
            val metric=Paint(paint)
            measured=withContext(Dispatchers.Default){
                lines.filter{line->words.none{line.text.contains(it,true)}}.map{MeasuredDanmu(it,metric.measureText(it.text))}
            }
        }
        val timeline=remember(measured,width,lanes,dm.offset,seek){DanmuTimeline(measured,width,lanes)}
        Canvas(Modifier.fillMaxSize()){
            val now=maxOf(frameTime.longValue,sampledAt)
            val dt=if(running)(now-sampledAt).coerceAtMost(350) else 0L
            val pos=position-dm.offset+(dt*speed).toLong()
            val canvas=drawContext.canvas.nativeCanvas
            for(cue in timeline.frame(pos,now,running,speed)){
                val line=cue.item.line
                val x=timeline.x(cue)
                val y=(cue.lane+1)*lineHeight
                paint.style=Paint.Style.STROKE
                paint.color=android.graphics.Color.BLACK
                paint.alpha=dm.opacity*255/100
                canvas.drawText(line.text,x,y,paint)
                paint.style=Paint.Style.FILL
                paint.color=line.color or (dm.opacity*255/100 shl 24)
                canvas.drawText(line.text,x,y,paint)
            }
        }
    }
}

@Composable internal fun DanmuChoices(label:String,values:List<Int>,current:Int,unit:String="",pick:(Int)->Unit){
    Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(5.dp)){
        Text(label,Modifier.width(63.dp),color=Gray,fontSize=13.sp,maxLines=1)
        values.forEach{v->
            val selected=current==v
            Box(Modifier.weight(1f).heightIn(min=if(tv)44.dp else 36.dp).action(selected){pick(v)},
                contentAlignment=Alignment.Center){
                Text(v.toString()+unit,color=if(selected)Lime else TextInk,fontSize=13.sp,
                    fontWeight=if(selected)FontWeight.Bold else FontWeight.Normal,maxLines=1)
            }
        }
    }
}

@Composable internal fun DanmuPanel(dm:DanmuState,scope:CoroutineScope){
    val list=rememberLazyListState()
    val ctx=LocalContext.current
    var tab by remember(dm){mutableIntStateOf(0)}
    val picker=rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()){uri->
        if(uri!=null && !dm.busy)dm.load(scope,"file",document=ctx to uri)
    }
    fun importFile(){
        runCatching{picker.launch(arrayOf("*/*"))}.onFailure{dm.note="设备没有可用的文件选择器"}
    }
    LaunchedEffect(dm.choices,dm.note){
        if(dm.choices.isNotEmpty() || (dm.enabled && dm.lines.isEmpty() && dm.note.isNotBlank()))tab=1
        list.scrollToItem(0)
    }
    LaunchedEffect(tab){list.scrollToItem(0)}
    Column(verticalArrangement=Arrangement.spacedBy(6.dp)){
        Row(Modifier.fillMaxWidth().action(color=if(dm.enabled)Color(0xff25331d)else Panel){
            if(dm.enabled || !dm.busy)dm.load(scope,if(dm.enabled)"off" else "enable")
        }.padding(start=13.dp,end=9.dp,top=4.dp,bottom=4.dp),
            verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(7.dp)){
            Column(Modifier.weight(1f),verticalArrangement=Arrangement.spacedBy(3.dp)){
                val status=when{
                    !dm.enabled->"开启弹幕"
                    dm.busy->"正在匹配…"
                    dm.lines.isNotEmpty()->dm.origin.ifBlank{"已开启"}+"  ·  "+dm.lines.size+" 条"
                    dm.choices.isNotEmpty()->if(dm.choices.first().s("ID").startsWith("cid:"))"选择分集" else "选择对应的作品"
                    else->"弹幕已开启"
                }
                Text(status,color=if(dm.enabled)Lime else TextInk,fontSize=15.sp,fontWeight=FontWeight.Bold,maxLines=1)
                val sub=when{
                    dm.busy && dm.enabled->"匹配期间可以继续播放"
                    !dm.enabled && dm.custom->"按片名与集数查询自定义服务"
                    !dm.enabled->"优先本服，缺失时并发匹配已启用的来源"
                    dm.lines.isNotEmpty() && dm.choices.isEmpty()->if(dm.origin=="本地文件")"仅当前视频有效" else "跟随播放进度 · 切集自动匹配"
                    else->dm.note
                }
                if(sub.isNotEmpty())Text(sub,color=Gray,fontSize=12.sp,maxLines=2,overflow=TextOverflow.Ellipsis)
            }
            Switch(checked=dm.enabled,onCheckedChange=null)
        }
        if(dm.busy && dm.enabled)LinearProgressIndicator(Modifier.fillMaxWidth().height(2.dp))
        if(!dm.enabled){
            LazyColumn(verticalArrangement=Arrangement.spacedBy(8.dp)){
                if(dm.note.isNotBlank())item{Notice(dm.note)}
                item{
                    Text("导入本地弹幕",Modifier.fillMaxWidth().action{if(!dm.busy)importFile()}.padding(14.dp),
                        color=TextInk,fontWeight=FontWeight.SemiBold)
                }
                item{Hint("支持 XML 和 JSON，最大 6 MiB。只导入本地文件不会开启联网匹配。")}
            }
        }else{
            Row(Modifier.fillMaxWidth().background(Panel,Shape).padding(3.dp),horizontalArrangement=Arrangement.spacedBy(3.dp)){
                listOf("样式","匹配","同步与过滤").forEachIndexed{i,title->
                    Box(Modifier.weight(if(i==2)1.35f else 1f).heightIn(min=if(tv)44.dp else 35.dp)
                        .action(tab==i){tab=i},contentAlignment=Alignment.Center){
                        Text(title,color=if(tab==i)Lime else Gray,fontSize=14.sp,fontWeight=FontWeight.SemiBold)
                    }
                }
            }
            LazyColumn(state=list,verticalArrangement=Arrangement.spacedBy(if(tab==0)5.dp else 8.dp)){
                when(tab){
                    0->{
                        item{DanmuChoices("显示区域",listOf(25,50,75),dm.area,"%"){dm.area=it;dm.save()}}
                        item{DanmuChoices("密度",listOf(3,6,10),dm.density,"行"){dm.density=it;dm.save()}}
                        item{DanmuChoices("字号",listOf(14,18,22,26),dm.size){dm.size=it;dm.save()}}
                        item{DanmuChoices("不透明度",listOf(55,70,85,100),dm.opacity,"%"){dm.opacity=it;dm.save()}}
                        item{Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically){
                            Text("底部留给字幕",Modifier.weight(1f),fontSize=13.sp,color=Gray)
                            Pill("恢复默认"){dm.area=50;dm.density=6;dm.size=18;dm.opacity=85;dm.save()}
                        }}
                    }
                    1->{
                        if(dm.sources.isNotEmpty())item{Strip{
                            Pill("全部来源",dm.selected.isEmpty()){if(!dm.busy)dm.load(scope,"pick")}
                            dm.sources.forEach{src->
                                Pill(src.s("Name"),src.s("ID")==dm.selected,Modifier.widthIn(max=188.dp)){
                                    if(!dm.busy)dm.load(scope,"pick",src.s("ID"))
                                }
                            }
                        }}
                        if(dm.choices.isNotEmpty()){
                            item{Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically){
                                Text("匹配结果  "+dm.choices.size,Modifier.weight(1f),color=Lime,fontSize=14.sp)
                                Pill("返回搜索"){dm.choices=emptyList();dm.note=""}
                            }}
                            items(dm.choices){row->
                                Text(row.s("Label"),Modifier.fillMaxWidth().action{
                                    if(!dm.busy)dm.load(scope,"select",row.s("ID"))
                                }.padding(12.dp),color=TextInk,fontSize=14.sp)
                            }
                        }else{
                            if(dm.note.isNotBlank() && dm.lines.isNotEmpty())item{Hint(dm.note)}
                            item{Strip{
                                Pill("重新匹配",true){if(!dm.busy)dm.load(scope,"pick",dm.selected)}
                                Pill("尝试本服"){if(!dm.busy)dm.load(scope,"local")}
                                Pill("导入文件"){if(!dm.busy)importFile()}
                            }}
                            item{Field("片名、公开分集链接或 B 站编号",dm.query){dm.query=it.take(512)}}
                            val link=dm.query.contains("://") && !dm.query.contains("bilibili.com/",ignoreCase=true)
                            if(link)item{Hint("仅向 danmu.zxz.ee 发送去掉参数的公开分集链接，支持爱奇艺、腾讯视频、优酷、芒果 TV。")}
                            item{Pill(when{
                                link->"从公共弹幕库获取"
                                dm.query.isBlank()->"用当前片名搜索"
                                dm.selected.isEmpty()->"搜索全部来源"
                                else->"搜索所选来源"
                            },true,Modifier.fillMaxWidth()){
                                if(!dm.busy)dm.load(scope,if(link)"link" else "search")
                            }}
                            item{Hint("「我的 → 弹幕源」可添加或停用来源。支持 B 站 ss、md、ep 编号和公开分集链接。")}
                        }
                    }
                    2->{
                        item{
                            Row(Modifier.fillMaxWidth().padding(vertical=3.dp),verticalAlignment=Alignment.CenterVertically){
                                Text("时间偏移",Modifier.weight(1f),fontSize=14.sp,color=Gray)
                                Text((if(dm.offset>0)"+" else "")+(dm.offset/1000f)+" 秒",color=Lime,fontWeight=FontWeight.Bold)
                            }
                        }
                        item{Strip{
                            Pill("提前 0.5 秒"){dm.offset=(dm.offset-500).coerceAtLeast(-120000)}
                            Pill("延后 0.5 秒"){dm.offset=(dm.offset+500).coerceAtMost(120000)}
                            Pill("重置"){dm.offset=0}
                        }}
                        item{Field("屏蔽词，用逗号分隔",dm.block){dm.block=it.take(180);dm.save()}}
                        item{Hint("偏移只对当前视频生效。屏蔽词会在本机保留。")}
                    }
                }
            }
        }
    }
}
