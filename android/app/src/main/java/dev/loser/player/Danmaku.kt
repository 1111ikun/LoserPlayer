package dev.loser.player

import android.content.Context
import android.content.SharedPreferences
import android.hardware.display.DisplayManager
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.view.View
import kotlin.math.roundToInt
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
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*
import java.io.File

internal data class DanmuLine(val at:Int,val mode:Int,val color:Int,val text:String,val faceText:String=""){
    fun displayed(convert:Boolean)=if(convert && faceText.isNotEmpty())copy(text=faceText) else this
    fun foreground(colors:Boolean,alpha:Int)= (if(colors) color and 0xffffff else 0xffffff) or (alpha shl 24)
}

internal data class DanmuFont(val base:Int,val max:Int){
    fun valid(value:String)=value.toIntOrNull()?.takeIf{it in 50..max}
    fun restore(percent:Int?,oldSize:Int?)=when {
        percent!=null->percent.coerceIn(50,max)
        oldSize!=null && oldSize in 14..26->(oldSize*100f/base).roundToInt().coerceIn(50,max)
        else->100
    }
    fun size(percent:Int)=base*percent.coerceIn(50,max)/100f
}
internal fun commentFont(television:Boolean,tablet:Boolean)=when{
    television->DanmuFont(28,250)
    tablet->DanmuFont(20,200)
    else->DanmuFont(18,200)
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
    val font=commentFont(tv,pad)
    var scale by mutableIntStateOf(font.restore(
        if(prefs.contains("dmScale"))prefs.getInt("dmScale",100) else null,
        if(prefs.contains("dmSize"))prefs.getInt("dmSize",18) else null))
    val size get()=font.size(scale)
    var faces by mutableStateOf(prefs.getBoolean("dmFaces",true))
    var colors by mutableStateOf(prefs.getBoolean("dmColors",true))
    var opacity by mutableIntStateOf(prefs.getInt("dmOpacity",85))
    var density by mutableIntStateOf(prefs.getInt("dmDensity",6))
    // Zero saves the automatic choice, never the result on one display.
    var travel by mutableIntStateOf(prefs.getInt("dmTravel",0))
    var viewport by mutableStateOf(IntSize.Zero)
    var refreshHz by mutableFloatStateOf(0f)
    fun travelSeconds(width:Int=viewport.width)=danmuTravelSeconds(travel,width,refreshHz)
    var hardware by mutableStateOf(prefs.getBoolean("dmHardware",tv || pad))
    var block by mutableStateOf(prefs.getString("dmBlock","").orEmpty())
    private var request:Job?=null
    fun resetStyle(){
        area=50;density=6;travel=0;scale=100;colors=true;faces=true;opacity=85
        hardware=tv || pad
        save()
    }
    fun save(){
        prefs.edit().putInt("dmArea",area).putInt("dmScale",scale).remove("dmSize").putBoolean("dmFaces",faces).putBoolean("dmColors",colors).putInt("dmOpacity",opacity)
            .putInt("dmDensity",density).putInt("dmTravel",travel).putBoolean("dmHardware",hardware).putString("dmBlock",block).apply()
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
                    data to data.list("Lines").map{DanmuLine(it.optInt("At"),it.optInt("Mode"),it.optInt("Color",0xffffff),it.s("Text"),it.s("FaceText"))}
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

// Follow the display hosting the player, including external displays and
// split screen. A surface's preferred frame rate may never be granted.
@Composable private fun ObserveDanmuDisplay(dm:DanmuState){
    val view=LocalView.current
    DisposableEffect(dm,view){
        val manager=view.context.getSystemService(Context.DISPLAY_SERVICE) as DisplayManager
        val handler=Handler(Looper.getMainLooper())
        fun rate()=view.display?.refreshRate?.takeIf{it in 20f..1000f}?:0f
        val settle=Runnable{dm.refreshHz=rate()}
        fun update(){
            dm.viewport=IntSize(view.width,view.height)
            handler.removeCallbacks(settle)
            val hz=rate()
            // Ignore transient modes as Android changes the video surface
            // or lowers the display rate during a short pause.
            if(dm.refreshHz==0f)dm.refreshHz=hz
            else if(hz!=dm.refreshHz)handler.postDelayed(settle,600)
        }
        val layout=View.OnLayoutChangeListener{_,_,_,_,_,_,_,_,_->update()}
        val listener=object:DisplayManager.DisplayListener{
            override fun onDisplayChanged(displayId:Int){if(displayId==view.display?.displayId)update()}
            override fun onDisplayAdded(displayId:Int)=update()
            override fun onDisplayRemoved(displayId:Int)=update()
        }
        view.addOnLayoutChangeListener(layout)
        manager.registerDisplayListener(listener,handler)
        update()
        onDispose{
            manager.unregisterDisplayListener(listener)
            view.removeOnLayoutChangeListener(layout)
            handler.removeCallbacks(settle)
        }
    }
}

// The settings composition can survive while PlayerActivity is in front.
@Composable internal fun rememberDanmuStyle(prefs:SharedPreferences,id:String):DanmuState{
    val dm=remember(id,Api.login,prefs){DanmuState(prefs,Api.login,id)}
    ObserveDanmuDisplay(dm)
    DisposableEffect(dm){
        val listener=SharedPreferences.OnSharedPreferenceChangeListener{store,key->
            when(key){
                "dmScale"->dm.scale=store.getInt(key,100).coerceIn(50,dm.font.max)
                "dmFaces"->dm.faces=store.getBoolean(key,true)
                "dmColors"->dm.colors=store.getBoolean(key,true)
                "dmArea"->dm.area=store.getInt(key,50)
                "dmOpacity"->dm.opacity=store.getInt(key,85)
                "dmDensity"->dm.density=store.getInt(key,6)
                "dmTravel"->dm.travel=store.getInt(key,0)
                "dmHardware"->dm.hardware=store.getBoolean(key,tv || pad)
                "dmBlock"->dm.block=store.getString(key,"").orEmpty()
            }
        }
        prefs.registerOnSharedPreferenceChangeListener(listener)
        onDispose{prefs.unregisterOnSharedPreferenceChangeListener(listener)}
    }
    return dm
}

@Composable internal fun rememberDanmu(id:String,ready:Boolean,defaultOn:Boolean):DanmuState{
    val prefs=LocalContext.current.preferences
    val dm=rememberDanmuStyle(prefs,id)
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

@Composable internal fun DanmuChoices(label:String,values:List<Int>,current:Int,unit:String="",pick:(Int)->Unit){
    Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(5.dp)){
        Text(label,Modifier.width(63.dp),color=Gray,fontSize=13.sp,maxLines=1)
        values.forEach{v->
            val selected=current==v
            Box(Modifier.weight(1f).heightIn(min=if(tv)44.dp else 36.dp).action(selected){pick(v)},
                contentAlignment=Alignment.Center){
                Text(if(v==0)"自动" else v.toString()+unit,color=if(selected)Lime else TextInk,fontSize=13.sp,
                    fontWeight=if(selected)FontWeight.Bold else FontWeight.Normal,maxLines=1)
            }
        }
    }
}

@Composable internal fun DanmuAppearance(dm:DanmuState){
    var draft by remember(dm,dm.scale){mutableStateOf(dm.scale.toString())}
    val valid=dm.font.valid(draft)
    fun applyScale(n:Int){
        dm.scale=n.coerceIn(50,dm.font.max)
        draft=dm.scale.toString()
        dm.save()
    }
    Column(verticalArrangement=Arrangement.spacedBy(6.dp)){
        DanmuChoices("滚过一屏",listOf(0,8,10,12,16),dm.travel,"秒"){dm.travel=it;dm.save()}
        if(dm.viewport.width>0){
            val hz=if(dm.refreshHz>0)"${dm.refreshHz.roundToInt()} Hz" else "按 60 Hz 估算"
            Text("${dm.viewport.width} × ${dm.viewport.height} · $hz · 1 倍速 ${dm.travelSeconds()} 秒/屏",
                color=Gray,fontSize=12.sp)
        }
        Row(Modifier.fillMaxWidth().action(color=Color.Transparent){dm.hardware=!dm.hardware;dm.save()},
            verticalAlignment=Alignment.CenterVertically){
            Column(Modifier.weight(1f)){
                Text("硬件绘制弹幕",fontSize=14.sp)
                Text(if(dm.hardware)"使用硬件画布" else "使用独立线程软件绘制",fontSize=12.sp,color=Gray)
            }
            SettingSwitch(dm.hardware)
        }
        Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(6.dp)){
            Pill("−"){applyScale(dm.scale-5)}
            Field("文字大小 (%)",draft,modifier=Modifier.weight(1f),numeric=true){
                draft=it
                dm.font.valid(it)?.takeIf{n->n!=dm.scale}?.let{n->applyScale(n)}
            }
            Pill("＋"){applyScale(dm.scale+5)}
        }
        Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically){
            Text("50%–${dm.font.max}% · 当前 ${dm.scale}%",Modifier.weight(1f),fontSize=12.sp,color=if(valid==null)Warning else Gray)
        }
        if(valid==null)Notice("未应用，请输入 50 到 ${dm.font.max} 之间的整数")
        Row(Modifier.fillMaxWidth().padding(vertical=6.dp),verticalAlignment=Alignment.CenterVertically){
            Text("显示弹幕文字颜色",Modifier.weight(1f),fontSize=14.sp)
            SettingSwitch(dm.colors,"显示弹幕文字颜色"){dm.colors=it;dm.save()}
        }
        Row(Modifier.fillMaxWidth().padding(vertical=6.dp),verticalAlignment=Alignment.CenterVertically){
            Column(Modifier.weight(1f)){
                Text("转换文字表情",fontSize=14.sp)
                Text(if(dm.faces)"将 [微笑] 等标签显示为相近的 Emoji" else "保留弹幕原文和原生 Emoji",fontSize=12.sp,color=Gray)
            }
            SettingSwitch(dm.faces,"转换文字表情"){dm.faces=it;dm.save()}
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
                        item{DanmuAppearance(dm)}
                        item{DanmuChoices("不透明度",listOf(55,70,85,100),dm.opacity,"%"){dm.opacity=it;dm.save()}}
                        item{Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically){
                            Text("底部留给字幕",Modifier.weight(1f),fontSize=13.sp,color=Gray)
                            Pill("恢复默认"){dm.resetStyle()}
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
