package dev.loser.player

import android.content.Context
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.material3.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.*
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.*
import java.io.File
import kotlinx.coroutines.*

@Composable internal fun Identity(subtitle:String){
    Column(Modifier.fillMaxWidth().background(Brush.horizontalGradient(listOf(Selection,Panel)),Shape)
        .padding(19.dp),verticalArrangement=Arrangement.spacedBy(7.dp)){
        Brand()
        Text(subtitle,color=Gray,fontSize=13.sp,maxLines=2,overflow=TextOverflow.Ellipsis)
    }
}

@Composable internal fun SettingsIndex(r:Router,signOut:()->Unit){
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(Inset),verticalArrangement=Arrangement.spacedBy(13.dp)){
        Identity(Api.server)
        if(tv)TvZoomOption()
        for ((kind,title) in listOf("home-editor" to "首页与搜索偏好","remote" to (if(tv && TVRemote.link!=null)"已连接手机 · 断开遥控" else "电视配对与遥控"),"history" to "播放统计","settings" to "播放设置","danmu-sources" to "弹幕源","network" to "网络与代理","accounts" to "服务器与账号","backup" to "账号备份","updates" to "播放器更新")){
            Row(Modifier.fillMaxWidth().action{r.go(Page(kind,title,if(kind=="network"||kind=="danmu-sources")Api.server else ""))}.padding(horizontal=17.dp,vertical=15.dp),
                verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(14.dp)){
                Icon(when(kind){
                    "history"->Icons.AutoMirrored.Filled.List
                    "settings"->Icons.Default.PlayArrow
                    "danmu-sources"->Icons.AutoMirrored.Filled.List
                    "network"->Icons.Default.Settings
                    "accounts"->Icons.Default.Person
                    "backup"->Icons.Default.Lock
                    else->Icons.Default.Refresh
                },null,Modifier.size(21.dp),tint=Gray)
                Text(title,Modifier.weight(1f),fontWeight=FontWeight.Medium)
                Text("›",color=Gray,fontSize=18.sp)
            }
        }
        Pill("退出登录",click=signOut)
        Hint(BuildConfig.VERSION_NAME+"  ·  "+deviceName)
    }
}

@Composable internal fun Settings(){
    val scope=rememberCoroutineScope()
    val context=LocalContext.current
    var note by remember{mutableStateOf("")}
    var settings by remember{mutableStateOf<Json?>(null)}
    var used by remember {mutableLongStateOf(0)}
    var mode by remember {mutableStateOf("smart")}
    var capacity by remember {mutableStateOf(json())}
    var refresh by remember {mutableIntStateOf(0)}
    var saving by remember {mutableStateOf(false)}
    val fields=remember{mutableStateMapOf<String,String>()}
    val flags=remember{mutableStateMapOf<String,Boolean>()}
    var core by remember{mutableStateOf(context.preferences.getString("core","auto")?:"auto")}
    var boost by remember{mutableFloatStateOf(context.preferences.getFloat("holdSpeed",2f))}
    var instant by remember{mutableStateOf(context.preferences.getBoolean("instantResume",true))}
    var metered by remember{mutableStateOf(context.preferences.getBoolean("short",true))}
    val toggles=listOf("AutoIntro" to "自动跳过片头","AutoCredits" to "自动跳过片尾","AutoNext" to "自动播放下一集",
        "PreloadNext" to "播到 70% 预缓存下一集",
        "Software" to "兼容内核使用软件解码","SDR" to "兼容内核转换为 SDR")
    val numbers=listOf("Intro" to "片头秒数，0 关闭","Credits" to "片尾提前秒数，0 用最后 5%","Speed" to "默认倍速","Jump" to "快进快退秒数",
        "Percent" to "预读百分比","Seconds" to "预读时间（秒）","MiB" to "预读大小 MiB","CacheMiB" to "视频上限 MiB（至少 64）",
        "HistoryDays" to "记录天数（7–180）","QuotaGiB" to "代理月流量提醒 GiB","SleepMinutes" to "定时停止分钟","EpisodeLimit" to "连播集数上限")
    LaunchedEffect(Unit){
        runCatching{
            val result=Api.call("settings")
            val v=result.obj("Values")
            numbers.forEach{fields[it.first]=v.s(it.first)}
            mode=v.s("CacheMode").ifBlank{"smart"}
            capacity=result.obj("Cache")
            val initialLimit=v.n("CacheMiB").takeIf{it>0} ?: (v.n("CacheGiB")*1024)
            fields["CacheMiB"]=initialLimit.toString()
            toggles.forEach{flags[it.first]=v.b(it.first)}
            flags["DanmuDefault"]=v.optBoolean("DanmuDefault",true)
            note=result.s("Notice");used=result.n("VideoUsed");settings=v
        }.onFailure{note=it.explain()}
    }
    val manual=fields["CacheMiB"]?.trim()?.toLongOrNull()?.takeIf{it in 64L..4194304L}
    LaunchedEffect(settings,mode,manual,refresh){
        val preview=settings?.copy()?:return@LaunchedEffect
        preview.put("CacheMode",mode)
        if(mode=="manual"){
            preview.put("CacheMiB",manual?:return@LaunchedEffect)
            delay(250)
        }
        if(refresh==0 && mode!="manual" && capacity.s("Mode")==mode)return@LaunchedEffect
        runCatching{Api.call("cache-info","Settings" to preview)}.onSuccess{
            capacity=it.obj("Cache")
            used=it.n("VideoUsed")
        }.onFailure{if(it is CancellationException)throw it else note=it.explain()}
    }
    fun save(){
        val v=settings?.copy()?:return
        if(saving)return
        if(mode=="manual" && manual==null){note="请填写 64 到 4194304 之间的整数，单位 MiB";return}
        v.put("CacheMode",mode)
        for((k,name) in numbers){
            if(k=="CacheMiB" && mode!="manual")continue
            if(mode=="memory" && k in listOf("MiB","Seconds","Percent"))continue
            val text=fields[k].orEmpty().trim().ifBlank{"0"}
            val number:Number?=if(k=="Percent" || k=="Speed")text.toDoubleOrNull()?.takeIf{it.isFinite()} else text.toLongOrNull()
            if(number==null){note="请检查"+name;return}
            v.put(k,number)
        }
        flags.forEach{(k,f)->v.put(k,f)}
        saving=true
        scope.launch{
            runCatching{
                val saved=Api.call("save-settings","Settings" to v)
                settings=saved
                refresh++
                context.preferences.edit().putString("core",core).putBoolean("short",metered).putBoolean("instantResume",instant).putFloat("holdSpeed",boost).apply()
                note="已保存，下次播放生效"
            }.onFailure{note=it.explain()}
            saving=false
        }
    }
    Column(Modifier.fillMaxSize().padding(horizontal=Inset)){
        Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(vertical=10.dp),verticalArrangement=Arrangement.spacedBy(11.dp)){
            Heading("播放内核")
            Strip{listOf("mpv" to "兼容 mpv","auto" to "自动","exo" to "系统 Exo").forEach{(id,title)->Pill(title,core==id){core=id}}}
            Hint("自动模式优先为高分辨率视频选择 Exo 硬解，复杂字幕或内封章节可选 mpv。切换失败会尝试恢复原内核。")
            Heading("字幕样式")
            CaptionControls()
            Heading("弹幕")
            Toggle("默认开启弹幕",flags["DanmuDefault"]!=false){flags["DanmuDefault"]=it}
            Hint("播放时自动匹配弹幕，可能访问公开来源或你设置的服务。播放中临时切换会沿用到本次连播结束。")
            if(!tv){
                Heading("手势")
                Hint("双击两侧快退或快进，双击中间暂停或播放。横滑定位，双指开合切换铺满或原比例。长按临时倍速，松手恢复。")
                Strip{listOf(1.5f,2f,2.5f,3f).forEach{rate->Pill("长按 ${rate}×",rate==boost){boost=rate}}}
            }
            Heading("跳过与追剧")
            toggles.forEach{(k,t)->
                Toggle(t,flags[k]==true){flags[k]=it}
                if(k=="PreloadNext" && flags[k]==true){
                    Hint(if(mode=="memory")"请在播放缓存中选择智能或手动模式，纯内存模式不预缓存下一集。"
                        else "非计费网络下支持本地和网盘。单独保存一集，不占视频缓存额度，清理缓存时一起删除。命中时先播放并同步校验，会产生额外流量。")
                }
            }
            Hint("优先使用影片标记的片头和片尾。缺少标记时使用以下设置，续播不跳片头。")
            numbers.chunked(2).forEachIndexed{index,pair->
                if(index==2){
                    Heading("播放缓存")
                    Strip{listOf("smart","manual","memory").forEach{id->Pill(cacheLabel(id),mode==id){mode=id}}}
                    if(mode=="manual"){
                        Field("视频上限 MiB（至少 64）",fields["CacheMiB"].orEmpty(),Modifier.fillMaxWidth(),numeric=true){fields["CacheMiB"]=it}
                    }
                    CacheSummary(mode,capacity,used,mode!="manual" || manual!=null)
                    Pill("清理缓存"){scope.launch{runCatching{
                        val res=Api.call("clear-cache")
                        used=res.n("VideoUsed")
                        Api.clearImages()
                        refresh++
                        note=if(res.n("Kept")>0)"已清理，保留播放中或占用的文件" else "缓存已清理"
                    }.onFailure{note=it.explain()}}}
                    if(mode!="memory")Hint("按大小、时间和百分比中的最大值预读，实际用量受设备和空间限制。")
                    if(mode!="memory"){
                        Toggle("优先从本地缓存起播",instant){instant=it}
                        Hint("从头播放和续播都可先读缓存。校验失败会停播。如需每次先等授权，请同时关闭下一集预缓存。")
                    }
                    Toggle("计费网络仅预读 15 秒",metered){metered=it}
                }
                if(index==4)Heading("统计与定时")
                if(index !in 2..3 || mode!="memory"){
                    Row(horizontalArrangement=Arrangement.spacedBy(9.dp)){
                        pair.filterNot{it.first=="CacheMiB"}.forEach{(k,label)->Field(label,fields[k].orEmpty(),Modifier.weight(1f),numeric=true){fields[k]=it}}
                    }
                }
            }
            Hint("定时、连播上限和月提醒设为 0 即关闭。")
        }
        Notice(note)
        Lead(if(saving)"保存中…" else "保存设置",Modifier.fillMaxWidth().padding(vertical=8.dp)){save()}
    }
}
@Composable private fun CacheSummary(mode:String,info:Json,used:Long,valid:Boolean){
    val free=info.n("FreeBytes")
    val limit=info.n("VideoBytes")
    val reserve=info.n("ReserveBytes")
    val ram=info.n("MemoryBytes")
    Column(Modifier.fillMaxWidth().background(Panel,Shape).padding(14.dp),verticalArrangement=Arrangement.spacedBy(5.dp)){
        Text("可用空间  "+(if(free<0)"未知" else bytes(free))+"   ·   已缓存视频  "+bytes(used),color=Lime)
        when {
            !valid -> Hint("视频缓存上限为 64 到 4194304 MiB")
            info.s("Mode")!=mode -> Hint("正在计算可用空间…")
            mode=="memory" -> Hint("仅内存  ·  视频缓冲最多 "+bytes(ram)+"。不读写视频和图片磁盘缓存，已保存的文件会保留。")
            limit==0L -> Hint("当前仅用内存缓冲，新视频不写入磁盘。已有缓存仍可读取，预留空间 "+bytes(reserve)+"。")
            else -> {
                Hint(cacheLabel(mode)+"  ·  视频实际上限 "+bytes(limit)+"   ·   图片上限 "+bytes(info.n("ImageBytes")))
                Hint("预读最多 "+bytes(info.n("AheadBytes"))+"，为系统预留 "+bytes(reserve)+"。达到上限后循环使用空间。")
            }
        }
    }
}
@Composable internal fun History(){
    var h by remember{mutableStateOf(json())}
    var offset by remember{mutableIntStateOf(0)}
    var routes by remember{mutableStateOf(false)}
    var note by remember{mutableStateOf("")}
    val historyScroll=rememberLazyListState()
    LaunchedEffect(offset){
        note=""
        try{ h=Api.call("history","Offset" to offset); offset=h.n("Offset").toInt(); historyScroll.scrollToItem(0) }
        catch(e:kotlinx.coroutines.CancellationException){throw e}
        catch(e:Exception){note=e.explain()}
    }
    LazyColumn(Modifier.fillMaxSize(),state=historyScroll,contentPadding=PaddingValues(Inset),verticalArrangement=Arrangement.spacedBy(10.dp)){
        item{
            Column(Modifier.fillMaxWidth().background(Panel,Shape).padding(16.dp),verticalArrangement=Arrangement.spacedBy(7.dp)){
                Text("近 "+h.n("Days")+" 天  ·  "+h.n("Count")+" 次播放",color=Lime)
                Heading(duration(h.n("WatchedMs")))
                Hint("下载 "+bytes(h.n("Received"))+"   代理 "+bytes(h.n("Proxied"))+"   本地复用 "+bytes(h.n("Reused")))
                Hint("本月代理流量 "+bytes(h.n("MonthProxy")))
                Notice(note)
            }
        }
        item{Strip{Pill("播放记录",!routes){routes=false};Pill("线路用量",routes){routes=true}}}
        val rows=h.list(if(routes)"Routes" else "Rows")
        if(rows.isEmpty())item{Hint("暂无记录")}
        items(rows){row->
            Column(Modifier.fillMaxWidth().background(Panel,Shape).focusable().padding(14.dp),verticalArrangement=Arrangement.spacedBy(5.dp)){
                if(routes){Text(row.s("Name"));Hint(bytes(row.n("Bytes")))}
                else {
                    Text(row.s("Title"))
                    Hint(row.s("Date")+"   ·   观看 "+duration(row.n("WatchedMs"))+"   ·   下载 "+bytes(row.n("Received")))
                    Hint(row.s("Route"))
                }
            }
        }
        if(!routes)item{Strip{if(offset>0) Pill("上一页"){offset-=20};Text("第 ${offset/20+1} / ${maxOf(1L,(h.n("Count")+19)/20)} 页");if(h.n("Count")>offset+20) Pill("下一页"){offset+=20}}}
    }
}
@Composable internal fun Backup(){
    val ctx=LocalContext.current
    val scope=rememberCoroutineScope()
    var pass by remember{mutableStateOf("")}
    var notice by remember{mutableStateOf("")}
    var busy by remember{mutableStateOf(false)}
    fun transfer(uri:android.net.Uri?,write:Boolean){
        if(uri==null || busy)return
        busy=true
        scope.launch {
            runCatching{withContext(Dispatchers.IO){
                val file=File(ctx.cacheDir,"transfer.lpvault")
                try{
                    if(!write)ctx.contentResolver.openInputStream(uri)!!.use{stream->
                        file.outputStream().use{dest->
                            val block=ByteArray(32768);var total=0
                            while(true){val n=stream.read(block);if(n<0)break;total+=n;require(total<=5*1024*1024){"备份文件太大"};dest.write(block,0,n)}
                        }
                    }
                    val result=Api.call(if(write)"export" else "import","Password" to pass)
                    if(write)ctx.contentResolver.openOutputStream(uri,"wt")!!.use{dest->file.inputStream().use{it.copyTo(dest)}}
                    result.s("Notice")
                }finally{file.delete()}
            }}.onSuccess{notice=it;pass=""}.onFailure{notice=it.explain()}
            busy=false
        }
    }
    val save=rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument("application/octet-stream")){transfer(it,true)}
    val load=rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()){transfer(it,false)}
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(Inset),verticalArrangement=Arrangement.spacedBy(12.dp)){
        Hint("备份包含登录令牌。使用单独的长口令，妥善保存文件和口令。支持导入 Windows 版加密备份。")
        Field("备份口令，至少 10 个字符",pass,secret=true){pass=it}
        Strip{Pill("导出备份"){runCatching{require(pass.length>=10){"口令至少 10 个字符"};save.launch("LoserPlayer.lpvault")}.onFailure{notice=it.explain()}}
            Pill("导入备份"){runCatching{load.launch(arrayOf("*/*"))}.onFailure{notice=it.explain()}}}
        Notice(if(busy)"处理中…" else notice)
    }
}
