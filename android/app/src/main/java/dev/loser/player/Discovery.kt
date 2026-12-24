package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.geometry.*
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*
import org.json.JSONArray

internal val filters=listOf(
    listOf("最近入库","首映日期","评分最高","片名 A–Z","年份最新","最早入库","片名 Z–A"),
    listOf("全部类型","电影","电视剧"),
    listOf("全部状态","已看","未看","未看完","收藏"),
    listOf("全部清晰度","4K 及以上","1080p","720p","标清")
)
internal fun filterLabels(raw:String):List<String>{
    val parts=raw.split('|')
    return filters.mapIndexed{i,list->list.getOrNull(parts.getOrNull(i)?.toIntOrNull()?:0)?:list.first()}+
        parts.drop(4).filter{it.isNotBlank()}
}
@Composable internal fun LibraryFilter(raw:String,close:()->Unit,save:(String)->Unit){
    val parts=raw.split('|')
    val chosen=remember{filters.mapIndexed{i,opts->parts.getOrNull(i)?.toIntOrNull()?.takeIf{it in opts.indices}?:0}.toMutableStateList()}
    var year by remember{mutableStateOf(parts.getOrNull(4).orEmpty())}
    var genre by remember{mutableStateOf(parts.getOrNull(5).orEmpty())}
    AlertDialog(onDismissRequest=close,title={Heading("排序与筛选")},text={
        Column(Modifier.verticalScroll(rememberScrollState()),verticalArrangement=Arrangement.spacedBy(10.dp)){
            filters.forEachIndexed{i,options->
                Strip{options.forEachIndexed{j,opt->Pill(opt,chosen[i]==j){chosen[i]=j}}}
            }
            Field("年份",year,numeric=true){year=it.filter(Char::isDigit).take(4)}
            Field("类型标签，如科幻",genre){genre=it.replace("|","").take(36)}
            Hint("设置按账号和媒体库保存。清晰度按视频宽度筛选，具体结果取决于服务器支持。")
        }
    },confirmButton={Lead("应用"){if(year.isEmpty() || year.length==4)save(chosen.joinToString("|")+"|"+year+"|"+genre.trim())}},
        dismissButton={Strip{Pill("重置"){save("")};Pill("取消"){close()}}})
}
@Composable internal fun HomeEditor(r:Router){
    val scope=rememberCoroutineScope()
    var loading by remember{mutableStateOf(true)}
    var note by remember{mutableStateOf("")}
    var banner by remember{mutableStateOf(true)}
    var resume by remember{mutableStateOf(true)}
    var recent by remember{mutableStateOf(true)}
    val rows=remember{mutableStateListOf<Json>()}
    val hidden=remember{mutableStateListOf<String>()}
    LaunchedEffect(Unit){
        try{
            val res=Api.call("home-sections","Save" to true)
            val home=res.obj("Home")
            rows.addAll(res.list("Items"));hidden.addAll(home.optJSONArray("Hidden").strings())
            banner=!home.b("NoBanner");resume=!home.b("NoResume");recent=!home.b("NoRecent")
            loading=false
        }catch(e:Exception){note=e.explain()}
    }
    Column(Modifier.fillMaxSize().padding(Inset),verticalArrangement=Arrangement.spacedBy(8.dp)){
        Notice(note)
        if(loading){if(note.isBlank())CircularProgressIndicator();return@Column}
        Strip{
            Lead("保存"){
                val data=json("Order" to JSONArray(rows.map{it.s("Id")}),"Hidden" to JSONArray(hidden),
                    "NoBanner" to !banner,"NoResume" to !resume,"NoRecent" to !recent)
                scope.launch{
                    try{Api.call("display","Kind" to "set-home","Text" to data.toString());r.refresh++;r.back()}
                    catch(e:Exception){note=e.explain()}
                }
            }
            Pill("恢复默认"){scope.launch{Api.call("display","Kind" to "set-home","Text" to "{}");r.refresh++;r.back()}}
        }
        LazyColumn(verticalArrangement=Arrangement.spacedBy(9.dp)){
            item{Toggle("首页轮播",banner){banner=it}}
            item{Toggle("继续观看",resume){resume=it}}
            item{Toggle("记录最近搜索，关闭时清除",recent){recent=it}}
            item{Hint("媒体库分区 · 隐藏仅影响首页")}
            itemsIndexed(rows,key={_,it->it.s("Id")}){i,row->
                val id=row.s("Id")
                Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(7.dp)){
                    Text(row.s("Name"),Modifier.weight(1f),maxLines=2)
                    Pill(if(id in hidden)"已隐藏" else "显示",id !in hidden){if(!hidden.remove(id))hidden.add(id)}
                    if(i>0)Pill("上移"){rows.add(i-1,rows.removeAt(i))}
                    if(i<rows.lastIndex)Pill("下移"){rows.add(i+1,rows.removeAt(i))}
                }
            }
        }
    }
}

@Composable internal fun AcrossServers(r:Router,term:String,close:()->Unit){
    var groups by remember(term){mutableStateOf(emptyList<Json>())}
    var note by remember{mutableStateOf("正在搜索已登录的服务器…")}
    val scope=rememberCoroutineScope()
    var busy by remember{mutableStateOf(false)}
    var target by remember{mutableStateOf<Pair<Json,Json>?>(null)}
    LaunchedEffect(term){
        try{groups=Api.call("find-all","Text" to term).list("Groups");note=""}
        catch(e:Exception){note=e.explain()}
    }
    AlertDialog(onDismissRequest=close,title={Heading("跨服搜索 · "+term)},confirmButton={Pill("关闭"){if(!busy)close()}},text={
        Column(verticalArrangement=Arrangement.spacedBy(10.dp)){
            Hint(note)
            val pick=target
            if(pick!=null){
                Heading(pick.second.s("Name"))
                Hint("切换到 "+pick.first.s("Name")+" 并打开详情？")
                Strip{
                    Lead("切换并打开"){
                        if(!busy){
                            busy=true
                            scope.launch{
                                try{
                                    val login=Api.call("switch","ID" to pick.first.s("Profile"))
                                    r.signed(login,pick.first.s("Server"))
                                    r.open(pick.second)
                                }catch(e:Exception){note=e.explain();busy=false}
                            }
                        }
                    }
                    Pill("取消"){if(!busy)target=null}
                }
            }else LazyColumn(verticalArrangement=Arrangement.spacedBy(7.dp)){
                groups.forEach{g->
                    val rows=g.list("Items")
                    item{Heading(g.s("Name"))}
                    if(rows.isEmpty())item{Hint(if(g.b("Failed"))"服务器不可用或需要重新登录" else "无匹配影片")}
                    items(rows){row->
                        Text(row.s("Name")+"   "+row.n("ProductionYear").takeIf{it>0}.let{it?:""},Modifier.fillMaxWidth().action{
                            if(g.s("Profile").isEmpty()){close();r.open(row)}else target=g to row
                        }.padding(14.dp))
                    }
                }
            }
        }
    })
}

@Composable internal fun Coverage(info:Json){
    val segments=info.optJSONArray("Runs")?:return
    val accent=Lime
    Hint("已缓存 "+bytes(info.n("Used"))+" / "+bytes(info.n("Size"))+"  ·  文件区间")
    Canvas(Modifier.fillMaxWidth().height(5.dp)){
        drawRect(accent.copy(.12f))
        repeat(segments.length()){i->
            val run=segments.getJSONArray(i)
            val a=run.getDouble(0).toFloat()
            val b=run.getDouble(1).toFloat()
            drawRect(accent,Offset(a*size.width,0f),Size((b-a)*size.width,size.height))
        }
    }
}
