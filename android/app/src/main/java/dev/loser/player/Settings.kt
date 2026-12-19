package dev.loser.player

import android.content.Context
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.*
import java.io.File
import kotlinx.coroutines.*

@Composable internal fun SettingsIndex(r:Router,signOut:()->Unit){
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(Inset),verticalArrangement=Arrangement.spacedBy(13.dp)){
        Brand()
        Hint(Api.server)
        for ((kind,title) in listOf("history" to "播放统计","settings" to "播放设置","network" to "网络与代理","accounts" to "服务器与账号","backup" to "账号备份","updates" to "播放器更新")){
            Row(Modifier.fillMaxWidth().action{r.go(Page(kind,title,if(kind=="network")Api.server else ""))}.padding(16.dp),horizontalArrangement=Arrangement.SpaceBetween){
                Text(title);Text("›",color=Lime)
            }
        }
        Pill("退出登录",click=signOut)
        Hint(BuildConfig.VERSION_NAME+"  ·  "+if(tv)"Android TV" else "Android 手机")
    }
}

@Composable internal fun Settings(){
    val scope=rememberCoroutineScope()
    val context=LocalContext.current
    var note by remember{mutableStateOf("")}
    var settings by remember{mutableStateOf<Json?>(null)}
    var used by remember {mutableLongStateOf(0)}
    var saving by remember {mutableStateOf(false)}
    val fields=remember{mutableStateMapOf<String,String>()}
    val flags=remember{mutableStateMapOf<String,Boolean>()}
    var core by remember{mutableStateOf(context.preferences.getString("core","auto")?:"auto")}
    var metered by remember{mutableStateOf(context.preferences.getBoolean("short",true))}
    val toggles=listOf("AutoIntro" to "自动跳过片头","AutoCredits" to "自动跳过片尾","AutoNext" to "自动播放下一集","Software" to "兼容内核使用软件解码","SDR" to "兼容内核转换为 SDR")
    val numbers=listOf("Intro" to "片头秒数，0 关闭","Credits" to "片尾提前秒数，0 用最后 5%","Speed" to "默认倍速","Jump" to "快进快退秒数",
        "Percent" to "预读百分比","CacheGiB" to "视频缓存上限 GiB","MiB" to "预读大小 MiB","Seconds" to "预读时间（秒）",
        "HistoryDays" to "记录天数（7–180）","QuotaGiB" to "代理月流量提醒 GiB","SleepMinutes" to "定时停止分钟","EpisodeLimit" to "连播集数上限")
    LaunchedEffect(Unit){
        runCatching{
            val result=Api.call("settings")
            val v=result.obj("Values")
            numbers.forEach{fields[it.first]=v.s(it.first)}
            toggles.forEach{flags[it.first]=v.b(it.first)}
            note=result.s("Notice");used=result.n("VideoUsed");settings=v
        }.onFailure{note=it.explain()}
    }
    fun save(){
        val v=settings?.copy()?:return
        if(saving)return
        for((k,name) in numbers){
            val text=fields[k].orEmpty().trim().ifBlank{"0"}
            val number:Number?=if(k=="Percent" || k=="Speed")text.toDoubleOrNull()?.takeIf{it.isFinite()} else text.toLongOrNull()
            if(number==null){note="请检查"+name;return}
            v.put(k,number)
        }
        flags.forEach{(k,f)->v.put(k,f)}
        saving=true
        scope.launch{
            runCatching{
                Api.call("save-settings","Settings" to v)
                context.preferences.edit().putString("core",core).putBoolean("short",metered).apply()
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
            Heading("跳过与追剧")
            toggles.forEach{(k,t)->Toggle(t,flags[k]==true){flags[k]=it}}
            Hint("优先使用影片标记的片头和片尾。缺少标记时使用以下设置，续播不跳片头。")
            numbers.chunked(2).forEachIndexed{index,pair->
                if(index==2){
                    Heading("缓存与统计")
                    Hint("大小、时间、百分比取最大值。计费网络可使用短缓冲。")
                    Toggle("计费网络仅预读 15 秒",metered){metered=it}
                }
                Row(horizontalArrangement=Arrangement.spacedBy(9.dp)){pair.forEach{(k,label)->Field(label,fields[k].orEmpty(),Modifier.weight(1f),numeric=true){fields[k]=it}}}
            }
            Hint("应用专属缓存  ·  已使用 "+bytes(used)+"\n清理时保留正在播放的视频。定时、连播上限和月提醒设为 0 即关闭。")
            Pill("清理缓存"){scope.launch{runCatching{val res=Api.call("clear-cache");used=res.n("VideoUsed");Api.clearImages();note="缓存已清理"}.onFailure{note=it.explain()}}}
        }
        Notice(note)
        Lead(if(saving)"保存中…" else "保存设置",Modifier.fillMaxWidth().padding(vertical=8.dp)){save()}
    }
}
@Composable internal fun History(){
    var h by remember{mutableStateOf(json())}
    var offset by remember{mutableIntStateOf(0)}
    var routes by remember{mutableStateOf(false)}
    var note by remember{mutableStateOf("")}
    LaunchedEffect(offset){runCatching{h=Api.call("history","Offset" to offset)}.onFailure{note=it.explain()}}
    LazyColumn(Modifier.fillMaxSize(),contentPadding=PaddingValues(Inset),verticalArrangement=Arrangement.spacedBy(10.dp)){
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
        if(!routes)item{Strip{if(offset>0) Pill("上一页"){offset-=50};if(h.n("Count")>offset+50) Pill("下一页"){offset+=50}}}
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
