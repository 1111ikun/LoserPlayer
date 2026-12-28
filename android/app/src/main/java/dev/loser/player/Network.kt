package dev.loser.player

import androidx.compose.foundation.*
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

@Composable internal fun Network(server:String,danmuOnly:Boolean=false,tmdbOnly:Boolean=false){
    val scope=rememberCoroutineScope()
    var model by remember{mutableStateOf(json())}
    var rules by remember{mutableStateOf(json())}
    var tmdb by remember{mutableStateOf("")}
    var danmu by remember{mutableStateOf("")}
    var dmName by remember{mutableStateOf("")}
    var editing by remember{mutableStateOf<String?>(null)}
    var dmSigned by remember{mutableStateOf(false)}
    var dmAppID by remember{mutableStateOf("")}
    var dmSecret by remember{mutableStateOf("")}
    fun editProvider(row:Json?=null){
        dmSigned=row?.b("Signed")==true
        dmAppID="";dmSecret="";danmu=""
        dmName=row?.s("Name").orEmpty()
        editing=row?.s("ID")
    }
    var link by remember{mutableStateOf("")}
    var busy by remember{mutableStateOf("")}
    var mode by remember{mutableStateOf("Page")}
    var section by remember{mutableIntStateOf(if(danmuOnly)4 else if(tmdbOnly)3 else 0)}
    var menu by remember{mutableStateOf("")}
    var help by remember{mutableStateOf(false)}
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
        val auth=if(dmSigned && (kind=="danmu-add" || kind=="danmu-edit"))
            json("AppID" to dmAppID.trim(),"AppSecret" to dmSecret.trim()) else null
        val target=if(video)"video" else "page"
        val before=rules
        val edited=if(video && draft.trim()!=rules.s("VideoOrigin") && kind in listOf("edges","probe"))
            next.copy().put("VideoOrigin",draft.trim()).put("VideoIP","") else next
        if(kind=="apply")rules=edited
        busy=kind
        key=task
        failed=false
        note=when(kind){
            "get"->"正在读取设置…"
            "danmu-test"->"正在匹配测试集，最多抽取 5 条弹幕…"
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
                    "Kind" to kind,"Via" to route.id,"Rules" to edited,"Password" to credential,"ID" to id,"Source" to target,"Text" to alias,"DanmuAuth" to auth)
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
                        if(kind=="danmu-add" || kind=="danmu-edit")editProvider()
                        if(kind.startsWith("danmu-"))menu=""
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
            editProvider();note=""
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
            if(section<3)Strip {
                for((k,title) in listOf("Page" to "页面线路","Video" to "播放线路")){
                    Pill(title,mode==k){
                        if(busy.isEmpty() && mode!=k){mode=k;results=emptyList();note="";remove=""}
                    }
                }
                Text(selectedName+"  "+rules.s(mode+"IP"),color=Lime,maxLines=1,fontSize=15.sp,fontWeight=FontWeight.SemiBold,modifier=Modifier.widthIn(max=if(tv)470.dp else 195.dp),overflow=TextOverflow.Ellipsis)
            }
            if(section<3 || note.isNotBlank())Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically){
                Text(note.ifBlank{if(section==4 || section==3)"本机所有服务器共用" else "选择后自动保存，仅影响本播放器"},Modifier.weight(1f),
                    color=if(failed)Warning else Gray,fontSize=14.sp,maxLines=2,overflow=TextOverflow.Ellipsis)
                if(canStop)Pill("停止"){cancel(key)}
            }
            if(section<3)Strip {
                Pill("线路",section==0){tab(0)}
                Pill("订阅与节点",section==1){tab(1)}
                Pill("CF 优选",section==2){tab(2)}
            }
        }
        LazyColumn(Modifier.weight(1f),state=listState,contentPadding=PaddingValues(horizontal=Inset,vertical=12.dp),
            verticalArrangement=Arrangement.spacedBy(10.dp)){
            if(section==0){
                item {
                    Column(verticalArrangement=Arrangement.spacedBy(8.dp)){
                        ReadingHint(server)
                        Strip{
                            if(video)Pill("跟随页面",selected==""){select("")}
                            val direct=if(video)"direct" else ""
                            Pill("直连",selected==direct){select(direct)}
                            Pill("测试连接"){request("probe")}
                        }
                        Toggle("仅在跨域播放时切换线路",rules.b("SameOriginPage")){same->
                            applyRule{put("SameOriginPage",same);if(same && s("VideoOrigin")==model.s("Origin"))put("VideoIP","")}
                        }
                        ReadingHint("开启后，同域播放沿用页面线路。关闭后，同一个域名也能分开设置。")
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
                        ReadingHint("链接明文显示，保存时加密。更新失败后可选 CF 优选或已有节点重试。")
                    }
                }
            }
            if(section==4){
                val providers=model.list("DanmuSources")
                val enabled=providers.count{it.b("Enabled")}
                item{DanmuHeader()}
                item{
                    Column(Modifier.padding(top=10.dp),verticalArrangement=Arrangement.spacedBy(8.dp)){
                        Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.SpaceBetween){
                            Heading("弹幕源")
                            Lead("＋ 添加来源"){if(busy.isEmpty()){editProvider();editing="";note=""}}
                        }
                        ReadingHint("本机所有服务器共用。先读本服，缺少弹幕时同时查询 $enabled 个已启用来源，优先显示首选结果。")
                    }
                }
                item{
                    Column(Modifier.fillMaxWidth().background(Tile,Shape)){
                        providers.forEachIndexed{i,row->
                            val id=row.s("ID")
                            if(i>0)androidx.compose.material3.HorizontalDivider(Modifier.padding(horizontal=15.dp),color=Gray.copy(.11f))
                            SourceRow(row,{request("danmu-toggle",id)},{menu=id;remove=""})
                            if(menu==id)RemoteAlertDialog(onDismissRequest={menu=""},title={Heading(row.s("Name"))},text={
                                Column(verticalArrangement=Arrangement.spacedBy(8.dp)){
                                    Hint(if(row.b("Custom"))"测试只抽取 1994 版《三国演义》第 1 集的前 5 条有效弹幕。" else "内置来源在本机按片名和季集号查找。")
                                    if(!row.b("Preferred"))Pill("设为首选"){request("danmu-first",id)}
                                    Pill(if(row.b("Enabled"))"停用" else "启用"){request("danmu-toggle",id)}
                                    if(row.b("Custom")){
                                        Pill("测试连接"){request("danmu-test",id)}
                                        Pill("编辑"){editProvider(row);menu="";note=""}
                                        Pill(if(remove==id)"确认移除" else "移除"){
                                            if(remove==id)request("danmu-remove",id) else remove=id
                                        }
                                    }
                                    Notice(note)
                                }
                            },confirmButton={Pill("关闭"){menu=""}})
                        }
                    }
                    editing?.let{id->
                        fun close(){if(busy.isEmpty())editProvider()}
                        RemoteAlertDialog(onDismissRequest={close()},title={Heading(if(id.isEmpty())"添加弹幕源" else "编辑弹幕源")},text={
                            Column(Modifier.verticalScroll(rememberScrollState()),verticalArrangement=Arrangement.spacedBy(11.dp)){
                                Field("名称，留空用域名",dmName){if(busy.isEmpty())dmName=it.take(24)}
                                Field(if(id.isEmpty())"服务根地址，可含 /api/v2" else "新地址，留空保留原地址",danmu,secret=true){if(busy.isEmpty())danmu=if(tv)it else it.take(2048)}
                                Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.SpaceBetween){
                                    Text("弹弹play 签名",color=TextInk)
                                    SettingSwitch(dmSigned,"弹弹play 签名"){if(busy.isEmpty()){
                                        dmSigned=it;dmAppID="";dmSecret=""
                                    }}
                                }
                                if(dmSigned){
                                    val saved=providers.any{it.s("ID")==id && it.b("Signed")}
                                    Field(if(saved)"AppId，留空保留" else "AppId",dmAppID){if(busy.isEmpty())dmAppID=it}
                                    Field(if(saved)"AppSecret，两项留空保留" else "AppSecret",dmSecret,secret=true){if(busy.isEmpty())dmSecret=it}
                                    ReadingHint("仅填写该来源分配的凭据。官方地址为 https://api.dandanplay.net。更换地址需重填两项，关闭签名并保存会移除凭据。")
                                }else ReadingHint("普通兼容源只需填写地址。官方接口或要求 AppId 的来源请打开签名。")
                                ReadingHint("启用后会发送片名、年份、季集号和搜索词。地址与签名凭据在本机加密保存。")
                                Notice(note)
                            }
                        },confirmButton={Lead(if(id.isEmpty())"添加并设为首选" else "保存修改"){
                            request(if(id.isEmpty())"danmu-add" else "danmu-edit",id)
                        }},dismissButton={Pill("取消"){close()}})
                    }
                }
                item{
                    Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.SpaceBetween){
                        Text("支持公开分集链接",color=Gray,fontSize=13.sp)
                        Pill("恢复内置"){request("danmu-defaults")}
                    }
                }
                item{
                    Column(Modifier.fillMaxWidth().action(color=Tile){help=!help}.padding(15.dp),verticalArrangement=Arrangement.spacedBy(8.dp)){
                        Hint("没匹配到弹幕？播放时打开「弹幕 → 匹配」换译名或手动选集。")
                        if(help)Hint("例如搜索「庆余年 第二季」并核对集号，也能粘贴腾讯视频、芒果 TV、爱奇艺或优酷的公开分集链接，交给公共弹幕库查询。")
                        Text(if(help)"收起" else "查看示例   ›",color=Lime,fontSize=13.sp)
                    }
                }
            }else if(section==3){
                item{ArtSchedule(model.b("TMDBEnabled"),tmdb,{if(busy.isEmpty())tmdb=it},{request(it)})}
            }else if(section==2){
                item{
                    Column(verticalArrangement=Arrangement.spacedBy(8.dp)){
                        if(video){
                            Field("播放地址（含协议和域名）",draft){if(busy!="edges"){draft=it;results=emptyList()}}
                            Strip{
                                if(model.s("Last").isNotEmpty())Pill("使用上次播放源"){origin(model.s("Last"))}
                                Pill("使用页面域名"){origin(model.s("Origin"))}
                            }
                        }else ReadingHint(model.s("Origin"))
                        ReadingHint("只测试 IPv4，按下载速度排序，每轮最多使用 200 MB。")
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

