package dev.loser.player

import android.Manifest
import android.content.pm.PackageManager
import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.*

@Composable internal fun PhoneRemote(r:Router){
    val ctx=LocalContext.current
    val scope=rememberCoroutineScope()
    val owner=Api.login
    val link=TVRemote.link
    if(link!=null){RemotePanel(link);return}
    var mode by remember{mutableStateOf("nearby")}
    var nearby by remember{mutableStateOf(emptyList<NearbyTV>())}
    var targets by remember{mutableStateOf(emptyList<Json>())}
    var refresh by remember{mutableIntStateOf(0)}
    var unavailable by remember{mutableStateOf(false)}
    var code by remember{mutableStateOf("")}
    var server by remember{mutableStateOf("")}
    var busy by remember{mutableStateOf(false)}
    var error by remember{mutableStateOf("")}
    var scanning by remember{mutableStateOf(false)}
    var checking by remember{mutableStateOf("")}
    var waiting by remember{mutableStateOf<Job?>(null)}
    DisposableEffect(mode,busy,scanning){
        SavedRemote.pairing=mode!="nearby" || busy || scanning
        onDispose{SavedRemote.pairing=false}
    }
    fun request(block:suspend ()->Unit){
        if(busy)return
        TVRemote.note="";error="";busy=true
        waiting=scope.launch{
            try{block()}
            catch(e:CancellationException){throw e}
            catch(e:Exception){error=e.explain()}
            finally{busy=false;checking="";waiting=null}
        }
    }
    fun pair(device:NearbyTV)=request{
        val local=localAddress(ctx,device.address)?:error("请将手机和电视连接到同一局域网")
        val result=withContext(NonCancellable){
            Api.call("lan-remote","Kind" to "dial","Save" to true,"Title" to remoteName,"Server" to device.address,"Via" to device.pin,
                "Source" to local,"LoginID" to owner)
        }
        val key=TVLink(result.s("ID"),owner,device.name,true)
        var connected=false
        try{
            checking=result.s("Code")
            while(currentCoroutineContext().isActive){
                val state=key.call("status")
                if(state.b("Active")){
                    TVRemote.connect(key.trusted(state))
                    connected=true
                    break
                }
            }
        }finally{
            if(!connected)appScope.launch{runCatching{key.call("leave")}}
        }
    }
    fun read(text:String?){
        if(!scope.isActive)return
        scanning=false;busy=false
        if(text==null)return
        val uri=Uri.parse(text)
        if(text.length>1024 || uri.scheme!="loserplayer" || uri.authority!="pair"){
            error="无法识别，请扫描电视配对码";return
        }
        val parts=uri.pathSegments
        when{
            parts==listOf("lan")->{
                val addr=uri.getQueryParameter("address").orEmpty()
                val pin=uri.getQueryParameter("fp").orEmpty()
                pair(NearbyTV("Loser TV",addr,pin))
            }
            parts.size==2 && parts[0]=="login" && parts[1].matches(Regex("[A-Z2-7]{10}")) && !uri.getQueryParameter("server").isNullOrBlank()->{
                code=parts[1];server=uri.getQueryParameter("server").orEmpty()
                if(owner==0L)error="手机登录后才能为电视授权登录" else{mode="login";error=""}
            }
            else->error="请在电视上开启局域网直连或扫码登录"
        }
    }
    val permission=rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()){allowed->
        scanning=allowed
        if(!allowed)error="未开启相机权限，可选择附近电视或手动输入登录码"
    }
    fun fallback(){
        if(!scope.isActive)return
        busy=false
        if(ctx.checkSelfPermission(Manifest.permission.CAMERA)==PackageManager.PERMISSION_GRANTED)scanning=true
        else permission.launch(Manifest.permission.CAMERA)
    }
    fun scan(){
        if(busy)return
        error="";TVRemote.note="";busy=true
        systemScan(ctx,::read,::fallback)
    }
    if(mode=="nearby" && !busy && !scanning){
        DisposableEffect(refresh){onDispose{nearby=emptyList()}}
        NearbyDevices(refresh,{nearby=it}){unavailable=true}
    }
    Box(Modifier.fillMaxSize(),contentAlignment=Alignment.TopCenter){
        Column(Modifier.widthIn(max=540.dp).fillMaxWidth().verticalScroll(rememberScrollState()).padding(Inset),
            horizontalAlignment=Alignment.CenterHorizontally,verticalArrangement=Arrangement.spacedBy(14.dp)){
            Notice(error)
            Hint(TVRemote.note)
            when{
                scanning->{
                    Heading("将电视二维码放入取景框")
                    QRScan(::read){scanning=false;error="相机不可用，请选择附近电视或手动输入登录码"}
                    Pill("取消扫码"){scanning=false}
                }
                busy->{
                    if(checking.isNotEmpty()){
                        Heading("请核对电视上的配对码")
                        Text(checking,style=MaterialTheme.typography.displayMedium,color=Lime)
                        Hint("核对数字后在电视上允许遥控。两端均更新后，下次打开应用会自动连接。")
                    }else{
                        CircularProgressIndicator(color=Lime)
                        Hint("正在连接…")
                    }
                    if(waiting!=null)Pill("取消"){waiting?.cancel()}
                }
                else->{
                    Strip{
                        Pill("局域网",mode=="nearby"){mode="nearby";error=""}
                        if(owner>0L)Pill("Emby 遥控",mode=="emby"){mode="emby";error=""}
                        if(owner>0L)Pill("MG 登录",mode=="login"){if(owner==0L)error="手机登录后才能为电视授权登录" else{mode="login";error=""}}
                    }
                    when(mode){
                        "nearby"->{
                            SavedDeviceList()
                            Heading(if(SavedRemote.saved.isEmpty())"局域网直连" else "添加其他电视")
                            Hint("电视打开「手机登录与遥控」，扫码或选择附近电视。配对后可用手机键盘，已登录的手机还可授权原版 Emby 或 MG 登录。")
                            nearby.forEach{device->Pill(device.name,true,Modifier.fillMaxWidth()){pair(device)}}
                            if(nearby.isEmpty())Hint(if(unavailable)"当前网络无法发现设备，请扫码配对" else "正在搜索附近的电视…")
                            Lead("扫描电视二维码",Modifier.fillMaxWidth()){scan()}
                            Strip{
                                Pill("重新搜索"){nearby=emptyList();unavailable=false;refresh++}
                                Pill("应用内扫码"){fallback()}
                            }
                        }
                        "emby"->{
                            Heading("通过服务器遥控")
                            Hint(Api.server)
                            Hint("MG 和原版 Emby 通用。请先在电视上开启 Emby 遥控，仅显示同账号允许遥控的在线设备。")
                            Lead("查找可遥控设备",Modifier.fillMaxWidth()){
                                request{
                                    targets=emptyList()
                                    targets=Api.call("emby-remote","Kind" to "list","LoginID" to owner).list("Items")
                                    if(targets.isEmpty())error="未找到已开启遥控的设备"
                                }
                            }
                            targets.forEach{row->
                                Pill("连接 "+row.s("Name"),true,Modifier.fillMaxWidth()){
                                    request{
                                        val device=TVLink(row.s("ID"),owner,row.s("Name"))
                                        device.call("connect")
                                        TVRemote.connect(device)
                                    }
                                }
                            }
                        }
                        else->{
                            val name=produceState("",Api.profile){
                                value=runCatching{Api.call("profiles").list("Profiles").find{it.s("ID")==Api.profile}?.s("User")}.getOrNull().orEmpty()
                            }.value
                            Heading("MG 扫码登录")
                            Hint(Api.server+"  ·  "+name)
                            Hint("核对服务器和配对码。登录会在电视上创建独立会话。")
                            Strip{Pill("扫描电视二维码"){scan()};Pill("应用内扫码"){fallback()}}
                            Field("电视上的 10 位登录码",code){code=it.trim().uppercase().take(10);server=""}
                            Lead("同意电视登录",Modifier.fillMaxWidth()){
                                request{
                                    if(!code.matches(Regex("[A-Z2-7]{10}")))error("请输入电视上的完整登录码")
                                    Api.call("tv","Kind" to "approve","ID" to code,"Text" to "login","Via" to server,"LoginID" to owner)
                                    TVRemote.note="请在电视上确认登录"
                                    code="";server=""
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}
