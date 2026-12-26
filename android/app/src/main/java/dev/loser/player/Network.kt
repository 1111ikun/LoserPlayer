package dev.loser.player

import androidx.compose.foundation.background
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

@Composable internal fun Network(server:String,danmuOnly:Boolean=false){
    val scope=rememberCoroutineScope()
    var model by remember{mutableStateOf(json())}
    var rules by remember{mutableStateOf(json())}
    var tmdb by remember{mutableStateOf("")}
    var danmu by remember{mutableStateOf("")}
    var dmName by remember{mutableStateOf("")}
    var editing by remember{mutableStateOf<String?>(null)}
    var link by remember{mutableStateOf("")}
    var busy by remember{mutableStateOf("")}
    var mode by remember{mutableStateOf("Page")}
    var section by remember{mutableIntStateOf(if(danmuOnly)4 else 0)}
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
        val credential=when(kind){"feed","node"->link.trim();"tmdb"->tmdb.trim();"danmu-add","danmu-edit"->danmu.trim();else->""}
        val alias=if(kind.startsWith("danmu-"))dmName.trim() else ""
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
            "danmu-test"->"正在测试弹幕搜索接口…"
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
                    "Kind" to kind,"Via" to route.id,"Rules" to edited,"Password" to credential,"ID" to id,"Source" to target,"Text" to alias)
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
                        if(kind=="danmu-add" || kind=="danmu-edit"){danmu="";dmName="";editing=null}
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
            editing=null;danmu="";dmName="";note=""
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
            if(section!=4)Strip {
                for((k,title) in listOf("Page" to "页面线路","Video" to "播放线路")){
                    Pill(title,mode==k){
                        if(busy.isEmpty() && mode!=k){mode=k;results=emptyList();note="";remove=""}
                    }
                }
                Text(selectedName+"  "+rules.s(mode+"IP"),color=Lime,maxLines=1,fontSize=15.sp,fontWeight=FontWeight.SemiBold,modifier=Modifier.widthIn(max=if(tv)470.dp else 195.dp),overflow=TextOverflow.Ellipsis)
            }
            Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically){
                Text(note.ifBlank{if(section==4)"当前服务器 · 设置自动保存到本机" else "选择后自动保存，仅影响本播放器"},Modifier.weight(1f),
                    color=if(failed)Warning else Gray,fontSize=14.sp,maxLines=2,overflow=TextOverflow.Ellipsis)
                if(canStop)Pill("停止"){cancel(key)}
            }
            if(!danmuOnly)Strip {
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
                val providers=model.list("DanmuSources")
                val enabled=providers.count{it.b("Enabled")}
                item{
                    Column(Modifier.fillMaxWidth().background(Panel,Shape).padding(15.dp),verticalArrangement=Arrangement.spacedBy(8.dp)){
                        Row(verticalAlignment=Alignment.CenterVertically){
                            Text("并发匹配",Modifier.weight(1f),fontSize=18.sp,fontWeight=FontWeight.Bold,color=TextInk)
                            Text("已启用 "+enabled+" 个",fontSize=14.sp,color=Lime)
                        }
                        Hint("本服没有弹幕时，会同时查询已启用的来源。优先用首选结果，播放时也能换源。")
                        if(editing==null)Strip{
                            Pill("＋ 添加弹幕源",true){if(busy.isEmpty()){dmName="";danmu="";editing=""}}
                            Pill("恢复内置"){request("danmu-defaults")}
                        }
                    }
                }
                val idEditing=editing
                if(idEditing!=null)item{
                    Column(verticalArrangement=Arrangement.spacedBy(9.dp)){
                        Heading(if(idEditing.isBlank())"添加弹幕源" else "编辑弹幕源")
                        Field("名称，留空用域名",dmName){if(busy.isEmpty())dmName=it.take(24)}
                        Field(if(idEditing.isEmpty())"服务根地址，可含令牌路径和 /api/v2" else "新地址，留空保留原地址",danmu,secret=true){if(busy.isEmpty())danmu=it.take(2048)}
                        Hint("支持弹弹play API v2 兼容服务。请使用可信的 HTTPS 地址，启用后会发送片名、原名、季集号和搜索词。地址在本机加密保存。")
                        Strip{
                            Pill(if(idEditing.isEmpty())"添加并设为首选" else "保存修改",true){
                                request(if(idEditing.isEmpty())"danmu-add" else "danmu-edit",idEditing)
                            }
                            Pill("取消"){if(busy.isEmpty()){editing=null;dmName="";danmu=""}}
                        }
                    }
                }
                if(idEditing==null)items(providers,key={"dm-"+it.s("ID")}){row->
                    val id=row.s("ID")
                    val preferred=row.b("Preferred")
                    val custom=row.b("Custom")
                    val on=row.b("Enabled")
                    Column(Modifier.fillMaxWidth().background(if(preferred)Color(0xff1d291b) else Panel,Shape).padding(13.dp),
                        verticalArrangement=Arrangement.spacedBy(5.dp)){
                        Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(8.dp)){
                            Text(row.s("Name"),Modifier.weight(1f),fontSize=17.sp,fontWeight=FontWeight.SemiBold,
                                maxLines=1,overflow=TextOverflow.Ellipsis,color=if(on)TextInk else Gray)
                            Text(if(preferred)"首选" else if(on)"已启用" else "已停用",color=if(on)Lime else Gray,fontSize=13.sp)
                        }
                        Hint(if(custom)"自定义 · 弹弹play API v2" else if(id=="bili")"内置 · 番剧、国创、影视" else "内置 · 电视剧、动画")
                        Strip{
                            if(!preferred)Pill("设为首选"){request("danmu-first",id)}
                            Pill(if(on)"停用" else "启用",!on){request("danmu-toggle",id)}
                            if(custom)Pill("测试"){request("danmu-test",id)}
                        }
                        if(custom)Strip{
                            Pill("编辑"){if(busy.isEmpty()){
                                dmName=row.s("Name");danmu="";editing=id;remove=""
                                scope.launch{listState.scrollToItem(0)}
                            }}
                            Pill(if(remove==id)"确认移除" else "移除"){
                                if(remove==id)request("danmu-remove",id) else remove=id
                            }
                        }
                    }
                }
                if(idEditing==null)item{Hint("内置来源在本机查片名。也可在「弹幕 → 匹配」粘贴公开分集链接，查询公共弹幕库。测试自定义源使用固定片名《三国演义》。")}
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

