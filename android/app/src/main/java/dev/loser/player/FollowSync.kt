package dev.loser.player

import android.content.Context
import android.net.*
import android.os.Handler
import android.os.Looper
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*

private suspend fun share(login:Long,kind:String,vararg args:Pair<String,Any?>) =
    Api.call("follow-sync","Kind" to kind,"LoginID" to login,"Title" to remoteName,*args)

// Wait for changes in the local engine. This does not contact Emby or MG.
@Composable internal fun ObserveFollowing(r:Router){
    val owner=r.login
    if(owner<=0L)return
    val ctx=LocalContext.current.applicationContext
    var network by remember(owner){mutableIntStateOf(0)}
    DisposableEffect(owner){
        val cm=ctx.getSystemService(ConnectivityManager::class.java)
        val ui=Handler(Looper.getMainLooper())
        val cb=object:ConnectivityManager.NetworkCallback(){
            override fun onLost(n:Network){ui.post{network++}}
            override fun onLinkPropertiesChanged(n:Network,l:LinkProperties){ui.post{network++}}
            override fun onAvailable(n:Network){ui.post{network++}}
        }
        val registered=runCatching{
            cm.registerNetworkCallback(NetworkRequest.Builder().addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
                .addTransportType(NetworkCapabilities.TRANSPORT_ETHERNET).build(),cb)
        }.isSuccess
        onDispose{if(registered)runCatching{cm.unregisterNetworkCallback(cb)}}
    }
    val ip=remember(owner,network,SavedRemote.mainVisible){localAddress(ctx)?:"offline"}
    LaunchedEffect(owner,ip){
        runCatching{share(owner,"network","Source" to ip)}
    }
    LaunchedEffect(owner){
        var revision=0L
        while(isActive && r.login==owner){
            try{
                val n=share(owner,"watch","Job" to revision).n("Revision")
                ensureActive()
                if(r.login==owner && revision!=n){
                    r.track("list")
                    revision=n
                }
            }catch(e:CancellationException){throw e}
            catch(_:Exception){delay(12000)}
        }
    }
}

@Composable internal fun FollowSyncDialog(r:Router,dismiss:()->Unit){
    val ctx=LocalContext.current.applicationContext
    val owner=r.login
    var state by remember(owner){mutableStateOf(json())}
    var manual by remember{mutableStateOf(false)}
    var entry by remember{mutableStateOf("")}
    var confirm by remember{mutableStateOf("")}
    var busy by remember{mutableStateOf(false)}
    var error by remember{mutableStateOf("")}
    val scope=rememberCoroutineScope()
    fun request(kind:String,pin:String="",address:String=""){
        if(busy)return
        busy=true
        error=""
        scope.launch{
            try{
                if(kind=="open"){
                    val ip=localAddress(ctx)?:error("请先连接 Wi-Fi 或有线局域网")
                    share(owner,"network","Source" to ip)
                }
                state=share(owner,kind,"Via" to pin,"Server" to address,"Text" to state.s("Code"),"Save" to !state.b("Paused"))
                confirm=""
            }catch(e:CancellationException){throw e}
            catch(e:Exception){error=e.explain()}
            finally{busy=false}
        }
    }
    DisposableEffect(owner){
        onDispose{appScope.launch{runCatching{share(owner,"close")}}}
    }
    if(state.b("Inviting"))DisposableEffect(ctx){
        val lock=ctx.multicast()
        onDispose{lock?.release()}
    }
    LaunchedEffect(owner){
        while(isActive){
            if(!busy)try{
                val v=share(owner,"status")
                if(!busy)state=v
            }catch(e:CancellationException){throw e}
            catch(e:Exception){error=e.explain()}
            delay(950)
        }
    }
    val code=state.s("Code")
    val adding=state.b("Inviting")
    val saved=state.list("Items")
    RemoteAlertDialog(onDismissRequest=dismiss,title={Heading("局域网追剧同步")},text={
        key(code,adding){
            Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()),verticalArrangement=Arrangement.spacedBy(10.dp)){
                if(code.isNotEmpty()){
                    Hint("请与「"+state.s("Request")+"」核对配对码")
                    Text(code,color=Lime,fontSize=32.sp,fontWeight=FontWeight.Bold,letterSpacing=4.sp)
                    Hint(if(state.b("Approved"))"等待另一台设备确认…" else "仅在两端数字一致时确认，配对后会合并追剧列表和观看进度。")
                    Strip{
                        if(!state.b("Approved"))Pill("确认配对",true){request("approve")}
                        Pill("取消"){request("reject")}
                    }
                }else{
                    Hint("同步同一服务器和账号的追剧、进度、置顶、静音和已读。两端都点「添加设备」，再从一端发起连接。")
                    if(state.b("Paused"))Hint("已暂停自动同步")
                    if(adding){
                        Text("本机  "+state.s("Address"),color=Lime,fontSize=15.sp)
                        Hint("等待配对 · "+state.n("Seconds")+" 秒")
                        val nearby=state.list("Nearby").sortedBy{it.s("Pin")}
                        if(nearby.isEmpty())Hint("正在查找附近设备…")
                        nearby.forEach{peer->
                            key(peer.s("Pin")){
                                Pill(peer.s("Name")+" · "+peer.s("Address"),true,Modifier.fillMaxWidth()){
                                    request("connect",peer.s("Pin"),peer.s("Address"))
                                }
                            }
                        }
                        Strip{
                            Pill(if(manual)"收起输入" else "手动输入地址"){manual=!manual}
                            Pill("停止添加"){request("close")}
                        }
                        if(manual){
                            Field("对方 IP 和端口",entry){entry=it.take(28)}
                            Pill("连接"){request("connect",address=entry.trim())}
                        }
                    }else Strip{
                        if(!state.b("Paused"))Pill("添加设备",true){manual=false;request("open")}
                        if(saved.isNotEmpty()||state.b("Paused"))Pill(if(state.b("Paused"))"恢复同步" else "暂停同步"){request("pause")}
                    }
                    Hint(state.s("Notice"))
                    if(saved.isNotEmpty())Text("已配对设备",color=TextInk,fontWeight=FontWeight.Bold)
                    saved.forEach{peer->
                        val pin=peer.s("Pin")
                        key(pin){
                            Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically){
                                Column(Modifier.weight(1f)){
                                    Text(peer.s("Name"),color=TextInk,maxLines=1,overflow=TextOverflow.Ellipsis)
                                    Hint((if(peer.b("Online"))"在线 · " else "离线 · ")+peer.s("Address"))
                                }
                                if(confirm!=pin)Pill("移除"){confirm=pin}
                            }
                            if(confirm==pin){
                                Hint("移除后停止同步，保留已有追剧。")
                                Strip{Pill("取消"){confirm=""};Pill("确认移除"){request("forget",pin)}}
                            }
                        }
                    }
                }
                Notice(error)
            }
        }
    },confirmButton={Pill("关闭"){dismiss()}})
}
