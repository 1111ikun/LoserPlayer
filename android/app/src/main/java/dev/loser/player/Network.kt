package dev.loser.player

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

// A quick back/reopen should wait for the previous local write. Long
// network operations stay cancellable and never hold this mutex.
private val routeWrites=Mutex()

private data class NodeGroup(val source:Json,val nodes:List<Json>)

@Composable internal fun Network(server:String){
    val scope=rememberCoroutineScope()
    var model by remember{mutableStateOf(json())}
    var rules by remember{mutableStateOf(json())}
    var tmdb by remember{mutableStateOf("")}
    var danmu by remember{mutableStateOf("")}
    var link by remember{mutableStateOf("")}
    var busy by remember{mutableStateOf("")}
    var mode by remember{mutableStateOf("Page")}
    var section by remember{mutableIntStateOf(0)}
    var results by remember{mutableStateOf(emptyList<Json>())}
    var checks by remember{mutableStateOf(emptyMap<String,Json>())}
    var note by remember{mutableStateOf("")}
    var failed by remember{mutableStateOf(false)}
    var key by remember{mutableLongStateOf(0)}
    var draft by remember{mutableStateOf("")}
    var remove by remember{mutableStateOf("")}
    var transfer by remember{mutableStateOf(TransferRoute())}
    var pick by remember{mutableStateOf(false)}
    var retry by remember{mutableStateOf<Pair<String,String>?>(null)}
    val video=mode=="Video"
    val listState=rememberLazyListState()
    val canStop=busy.isNotEmpty() && busy!="get" && busy!="apply"
    fun cancel(task:Long){
        appScope.launch { runCatching{ Api.call("network","Kind" to "cancel","Key" to task) } }
    }
    fun request(kind:String,id:String="",next:Json=rules,route:TransferRoute=transfer){
        if(busy.isNotEmpty())return
        val task=System.nanoTime()
        val owner=Api.login
        val credential=when(kind){"feed","node"->link.trim();"tmdb"->tmdb.trim();"danmu"->danmu.trim();else->""}
        val target=if(video)"video" else "page"
        val before=rules
        val edited=if(video && draft.trim()!=rules.s("VideoOrigin") && kind in listOf("edges","probe"))
            next.copy().put("VideoOrigin",draft.trim()).put("VideoIP","") else next
        if(kind=="apply")rules=edited
        busy=kind
        key=task
        failed=false
        note=when(kind){
            "get"->"正在读取线路…"
            "apply"->"正在保存…"
            "test-nodes"->"正在通过节点连接服务器…"
            "edges"->"正在测试 IPv4 下载速度…"
            "refresh","feed"->route.name+"  ·  正在更新订阅…"
            else->"处理中…"
        }
        val work=if(kind=="apply")appScope else scope
        work.launch(Dispatchers.Main.immediate){
            try{
                suspend fun send()=Api.call("network","Key" to task,"LoginID" to owner,"Server" to server,
                    "Kind" to kind,"Via" to route.id,"Rules" to edited,"Password" to credential,"ID" to id,"Source" to target)
                val out=if(kind=="apply" || kind=="get")routeWrites.withLock{send()} else send()
                note=out.s("Notice")
                when(kind){
                    "edges"->{
                        results=out.list("Results").filter{it.optDouble("Mbps",0.0)>0}.sortedByDescending{it.optDouble("Mbps")}
                        if(results.isEmpty())note="本次没有可用的下载结果"
                        else note="找到 ${results.size} 个 IP，点击结果即可启用"
                    }
                    "probe"->Unit
                    "test-nodes"->checks=checks+out.list("Checks").associateBy{it.s("ID")}
                    else->{
                        if(kind=="tmdb" || kind=="tmdb-clear"){tmdb="";Api.clearImages()}
                        if(kind=="danmu" || kind=="danmu-clear")danmu=""
                        model=out
                        rules=out.obj("Rules")
                        if(kind=="get" || draft==edited.s("VideoOrigin"))draft=rules.s("VideoOrigin")
                        if(kind=="apply")note="线路已自动保存"
                        if(kind=="feed" || kind=="node"){link="";section=1}
                        if(kind=="feed" || kind=="refresh")transfer=TransferRoute()
                        if(kind in listOf("remove","refresh"))checks=emptyMap()
                        remove=""
                    }
                }
            }catch(e:CancellationException){throw e}
            catch(e:Exception){
                if(kind=="apply"){rules=before;draft=before.s("VideoOrigin")}
                note=e.explain()
                if(kind in listOf("feed","refresh") && !note.contains("取消")){
                    note=route.name+"失败 · "+note
                    retry=kind to id
                    pick=true
                }
                failed=true
            }finally{busy=""}
        }
    }
    fun applyRule(change:Json.()->Unit){
        if(busy.isEmpty()){
            val next=rules.copy().apply(change)
            if(next.toString()!=rules.toString())request("apply",next=next)
        }
    }
    fun origin(value:String){
        draft=value
        results=emptyList()
        applyRule{put("VideoOrigin",value.trim());put("VideoIP","")}
    }
    LaunchedEffect(server){request("get")}
    DisposableEffect(Unit){onDispose{if(busy.isNotEmpty() && busy!="get" && busy!="apply")cancel(key)}}
    LaunchedEffect(key,canStop){
        val task=key
        while(canStop && key==task){
            delay(350)
            val status=runCatching{Api.call("network","Kind" to "edge-progress","Key" to task).s("Notice")}.getOrNull()
            if(key==task && busy.isNotEmpty() && !status.isNullOrBlank())note=status
        }
    }
    LaunchedEffect(draft,busy,video){
        if(!video || busy.isNotEmpty() || draft.trim()==rules.s("VideoOrigin"))return@LaunchedEffect
        delay(800)
        val uri=android.net.Uri.parse(draft.trim())
        if(draft.isBlank() || (uri.scheme in listOf("http","https") && !uri.host.isNullOrEmpty() &&
            uri.userInfo==null && uri.query==null && uri.fragment==null && uri.path.orEmpty() in listOf("","/")))origin(draft)
        else{failed=true;note="请输入完整播放域名，包含 http 或 https 协议"}
    }
    val sources=remember(model){model.list("Sources")}
    val selected=rules.s(mode)
    val selectedName=remember(sources,selected,video){
        sources.asSequence().flatMap{it.list("Nodes")}.find{it.s("ID")==selected}?.s("Name")
            ?:if(video && selected.isBlank())"跟随页面" else "直连"
    }
    val groups by produceState(emptyList<NodeGroup>(),sources,checks){
        value=withContext(Dispatchers.Default){
            sources.map{src->
                val nodes=src.list("Nodes")
                NodeGroup(src,if(checks.isEmpty())nodes else nodes.sortedBy {
                    val c=checks[it.s("ID")]
                    when{c==null->Long.MAX_VALUE
                        c.b("OK")->c.n("MS")
                        else->Long.MAX_VALUE-1}
                })
            }
        }
    }
    fun select(id:String){
        if(busy.isNotEmpty() || selected==id)return
        results=emptyList()
        applyRule{
            put(mode,id);put(mode+"IP","")
            if(!video && s("Video")=="")put("VideoIP","")
        }
    }
    fun tab(index:Int){
        if(busy.isEmpty()){
            section=index
            remove=""
            scope.launch{listState.scrollToItem(0)}
        }
    }
    if(pick)TransferPicker(false,retry?.let{note}.orEmpty(),{pick=false;retry=null}){chosen->
        transfer=chosen
        pick=false
        retry?.let{(kind,id)->request(kind,id,route=chosen)}
        retry=null
    }
    Column(Modifier.fillMaxSize()){
        Column(Modifier.fillMaxWidth().padding(horizontal=Inset),verticalArrangement=Arrangement.spacedBy(6.dp)){
            Strip {
                for((k,title) in listOf("Page" to "页面线路","Video" to "播放线路")){
                    Pill(title,mode==k){
                        if(busy.isEmpty() && mode!=k){mode=k;results=emptyList();note="";remove=""}
                    }
                }
                Text(selectedName+"  "+rules.s(mode+"IP"),color=Lime,maxLines=1,fontSize=15.sp,fontWeight=FontWeight.SemiBold,modifier=Modifier.widthIn(max=if(tv)470.dp else 195.dp),overflow=TextOverflow.Ellipsis)
            }
            Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically){
                Text(note.ifBlank{"选择后自动保存，仅影响本播放器"},Modifier.weight(1f),
                    color=if(failed)Warning else Gray,fontSize=14.sp,maxLines=2,overflow=TextOverflow.Ellipsis)
                if(canStop)Pill("停止"){cancel(key)}
            }
            Strip {
                Pill("线路",section==0){tab(0)}
                Pill("订阅与节点",section==1){tab(1)}
                Pill("CF 优选",section==2){tab(2)}
                Pill("横图与排期",section==3){tab(3)}
                Pill("弹幕",section==4){tab(4)}
            }
        }
        LazyColumn(Modifier.weight(1f),state=listState,contentPadding=PaddingValues(horizontal=Inset,vertical=12.dp),
            verticalArrangement=Arrangement.spacedBy(10.dp)){
            if(section==0){
                item {
                    Column(verticalArrangement=Arrangement.spacedBy(8.dp)){
                        Hint(server)
                        Strip{
                            if(video)Pill("跟随页面",selected==""){select("")}
                            val direct=if(video)"direct" else ""
                            Pill("直连",selected==direct){select(direct)}
                            Pill("测试连接"){request("probe")}
                        }
                        Toggle("仅在跨域播放时切换线路",rules.b("SameOriginPage")){same->
                            applyRule{put("SameOriginPage",same);if(same && s("VideoOrigin")==model.s("Origin"))put("VideoIP","")}
                        }
                        Hint("开启后，同域播放沿用页面线路。关闭后，同一个域名也能分开设置。")
                        if(sources.isEmpty())Pill("添加订阅或单个节点"){tab(1)}
                    }
                }
            }
            if(section==1){
                item{
                    Column(verticalArrangement=Arrangement.spacedBy(8.dp)){
                        Field("订阅 URL 或节点分享链接",link){if(busy.isEmpty())link=it}
                        Pill("本次订阅线路  ·  "+transfer.name+"   ›",true){if(busy.isEmpty())pick=true}
                        Strip{Pill("添加订阅"){request("feed")};Pill("添加单个节点"){request("node")}}
                        Hint("链接明文显示，保存时加密。更新失败后可选 CF 优选或已有节点重试。")
                    }
                }
            }
            if(section==4){
                item{
                    Column(verticalArrangement=Arrangement.spacedBy(12.dp)){
                        Heading("弹幕来源")
                        Hint(if(model.b("DanmuEnabled"))"已配置自定义服务。留空不会覆盖已保存的地址。" else "无需填写。开启后先查本服，再用内置索引和哔哩哔哩公开弹幕。也可选填弹弹play API v2 兼容地址。")
                        Field("服务地址，可含令牌路径",danmu,secret=true){if(busy.isEmpty())danmu=it}
                        Strip{
                            Pill("保存地址",true){if(danmu.isNotBlank())request("danmu")}
                            if(model.b("DanmuEnabled"))Pill("恢复自动匹配"){request("danmu-clear")}
                        }
                        Hint("地址按服务器加密保存在本机，可包含 /api/v2。优先使用 HTTPS，HTTP 会明文传输地址和片名。")
                        Hint("播放时点「弹幕」开启。自定义服务只接收匹配所需的片名、季集号和弹幕库编号，不发送视频文件或媒体库令牌。")
                        Hint("内置索引整理自 bangumi-data（CC BY 4.0）与 Wikidata。公开弹幕的可用性因片源和地区而异。")
                    }
                }
            }else if(section==3){
                item{
                    Column(verticalArrangement=Arrangement.spacedBy(12.dp)){
                        Heading("TMDB 横图与播出预告")
                        Hint(if(model.b("TMDBEnabled"))"已启用 TMDB，无法获取时自动使用媒体服务器横图。" else "当前使用媒体服务器原图。配置后优先从 TMDB 获取电影或整部剧的横图。")
                        Field("TMDB API Read Access Token 或 API Key",tmdb,secret=true){if(busy.isEmpty())tmdb=it}
                        Strip{
                            Pill("保存并启用",true){request("tmdb")}
                            if(model.b("TMDBEnabled"))Pill("移除并关闭"){request("tmdb-clear")}
                        }
                        Hint("凭据按服务器加密保存在本机。启用后按作品编号获取横图。追剧日历默认已可使用，配置后增加 TMDB 排期来源。")
                        androidx.compose.foundation.Image(androidx.compose.ui.res.painterResource(R.drawable.tmdb),"TMDB",Modifier.width(88.dp))
                        Hint("This product uses the TMDB API but is not endorsed or certified by TMDB.")
                    }
                }
            }else if(section==2){
                item{
                    Column(verticalArrangement=Arrangement.spacedBy(8.dp)){
                        if(video){
                            Field("播放地址（含协议和域名）",draft){if(busy!="edges"){draft=it;results=emptyList()}}
                            Strip{
                                if(model.s("Last").isNotEmpty())Pill("使用上次播放源"){origin(model.s("Last"))}
                                Pill("使用页面域名"){origin(model.s("Origin"))}
                            }
                        }else Hint(model.s("Origin"))
                        Hint("只测试 IPv4，按下载速度排序，每轮最多使用 200 MB。")
                        val ip=rules.s(mode+"IP")
                        Strip{
                            Pill("开始测速"){request("edges")}
                            if(ip.isNotEmpty())Pill("移除 $ip",true){applyRule{put(mode+"IP","")}}
                        }
                    }
                }
                items(results,key={it.s("IP")}){row->
                    val ip=row.s("IP")
                    Pill(ip+"   "+row.s("Colo")+"   %.2f Mbps".format(row.optDouble("Mbps")),rules.s(mode+"IP")==ip,Modifier.fillMaxWidth()){
                        applyRule{if(video)put("VideoOrigin",draft.trim());put(mode+"IP",ip)}
                    }
                }
            }else groups.forEach{group->
                val src=group.source
                val id=src.s("ID")
                item(key="group-$id",contentType="group"){
                    Column(verticalArrangement=Arrangement.spacedBy(7.dp)){
                        Heading(src.s("Name")+"  ·  "+group.nodes.size)
                        Strip{
                            Pill("测试节点"){request("test-nodes",id)}
                            if(section==1){
                                if(src.b("Remote"))Pill("更新"){request("refresh",id)}
                                Pill(if(remove==id)"确认移除" else "移除"){
                                    if(remove==id)request("remove",id) else remove=id
                                }
                            }
                        }
                    }
                }
                items(group.nodes,key={it.s("ID")},contentType={"node"}){node->
                    val check=checks[node.s("ID")]
                    val chosen=node.s("ID")==selected
                    Row(Modifier.fillMaxWidth().action(chosen){select(node.s("ID"))}.padding(horizontal=15.dp,vertical=12.dp),
                        horizontalArrangement=Arrangement.spacedBy(10.dp),verticalAlignment=Alignment.CenterVertically){
                        Text(node.s("Name"),Modifier.weight(1f),color=if(chosen)Lime else TextInk,maxLines=1,overflow=TextOverflow.Ellipsis)
                        Text(node.s("Type").uppercase(),fontSize=12.sp,color=Gray)
                        if(check!=null)Text(check.s("Status"),fontSize=14.sp,color=if(check.b("OK"))Lime else Warning)
                    }
                }
            }
        }
    }
}

