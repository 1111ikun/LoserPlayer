package dev.loser.player

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.os.Build
import androidx.compose.foundation.layout.*
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.*

internal const val REMOTE_SHORTCUT="dev.loser.player.REMOTE"
internal val remoteName get()=Build.MODEL.take(40).ifBlank{if(tv)"Loser TV" else "Loser Player"}

internal data class SavedPeer(val pin:String,val name:String,val address:String)

internal object SavedRemote{
    private const val PAUSED="remote.auto.paused"
    private lateinit var app:Context
    var saved by mutableStateOf(emptyList<SavedPeer>())
        private set
    var selected by mutableStateOf("")
        private set
    var loaded by mutableStateOf(false)
        private set
    var paused by mutableStateOf(false)
        private set
    var mainVisible by mutableStateOf(false)
    var playerVisible by mutableStateOf(false)
    var pairing by mutableStateOf(false)
    var retry by mutableIntStateOf(0)
        private set
    var refresh by mutableIntStateOf(0)
        private set
    var status by mutableStateOf("")
    private var revision=0

    fun start(context:Context){
        app=context.applicationContext
        paused=app.preferences.getBoolean(PAUSED,false)
    }
    fun connected(){
        savePause(false)
        status=""
        refresh++
    }
    private fun savePause(value:Boolean){
        paused=value
        app.preferences.edit().putBoolean(PAUSED,value).apply()
    }
    fun disconnect(){
        if(TVRemote.link?.lan==true)savePause(true)
        TVRemote.close()
    }
    fun allow(value:Boolean){
        savePause(!value)
        TVRemote.note=""
        retry++
    }
    fun change(op:String,pin:String=""){
        val request=++revision
        if(op!="devices")savePause(true)
        appScope.launch(Dispatchers.Main.immediate){
            try{
                val current=TVRemote.link
                val data=Api.call("lan-remote","Kind" to op,"Via" to pin,"ID" to current?.code.orEmpty())
                if(request!=revision)return@launch
                saved=data.list("Items").map{SavedPeer(it.s("Pin"),it.s("Name"),it.s("Address"))}
                selected=data.s("Selected")
                if(op!="devices"){
                    if(current?.lan==true && current===TVRemote.link)TVRemote.close()
                    allow(op=="select" || tv || selected.isNotEmpty())
                }
            }catch(e:Exception){if(request==revision)TVRemote.note=e.explain()}
            finally{if(request==revision)loaded=true}
        }
    }
}

internal fun TVLink.trusted(status:Json)=copy(name=status.s("Name").ifEmpty{name},peer=status.s("Pin"))

@Composable internal fun RememberedRemotes(){
    val ctx=LocalContext.current.applicationContext
    val auto=SavedRemote
    LaunchedEffect(auto.refresh){auto.change("devices")}
    val target=auto.saved.find{it.pin==auto.selected}
    val visible=auto.mainVisible||auto.playerVisible
    if(!visible || !auto.loaded || auto.saved.isEmpty() || auto.paused || auto.pairing ||
        TVRemote.link?.lan==false || (!tv && target==null))return

    // Network callbacks are local and cost no requests to the media server.
    var network by remember{mutableIntStateOf(0)}
    DisposableEffect(ctx){
        val cm=ctx.getSystemService(ConnectivityManager::class.java)
        val handler=android.os.Handler(android.os.Looper.getMainLooper())
        val cb=object:ConnectivityManager.NetworkCallback(){
            override fun onAvailable(n:Network){handler.post{network++}}
            override fun onLost(n:Network){handler.post{network++}}
            override fun onLinkPropertiesChanged(n:Network,l:android.net.LinkProperties){handler.post{network++}}
        }
        val ok=runCatching{
            val filter=NetworkRequest.Builder().addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
                .addTransportType(NetworkCapabilities.TRANSPORT_ETHERNET).build()
            cm.registerNetworkCallback(filter,cb)
        }.isSuccess
        onDispose{if(ok)runCatching{cm.unregisterNetworkCallback(cb)}}
    }
    val local=remember(network,auto.retry){localAddress(ctx)}
    var previous by remember{mutableStateOf(local)}
    LaunchedEffect(local){
        if(local!=previous && TVRemote.link?.lan==true)TVRemote.close()
        previous=local
    }
    if(TVRemote.link!=null)return
    if(local==null){
        LaunchedEffect(Unit){auto.status="等待连接 Wi-Fi 或有线网络"}
        return
    }

    var broadcast by remember{mutableStateOf<NearbyTV?>(null)}
    var discovered by remember(local,auto.selected){mutableStateOf("")}
    var discover by remember(local,auto.selected){mutableStateOf(false)}
    if(tv)broadcast?.let{device->
        AnnounceTV(device.address,device.pin,true){auto.status="无法广播，可通过上次的地址重连"}
    }else if(discover){
        NearbyDevices(auto.retry,{rows->discovered=rows.find{it.pin==auto.selected}?.address.orEmpty()},true){}
    }

    LaunchedEffect(local,target,discovered,auto.retry){
        var wait=900L
        var count=0
        while(isActive && TVRemote.link==null && !auto.pairing && !auto.paused){
            var opened:TVLink?=null
            var retained=false
            try{
                auto.status=if(tv)"等待已授权的设备连接" else "正在连接 "+target!!.name+"…"
                val address=if(tv)local else discovered.ifEmpty{target!!.address}
                val source=if(tv)local else localAddress(ctx,address)?:error("等待同一局域网")
                val result=withContext(NonCancellable){
                    Api.call("lan-remote","Kind" to (if(tv)"host" else "resume"),
                        "Title" to remoteName,"Server" to address,"Source" to source,
                        "Via" to target?.pin.orEmpty())
                }
                val grant=TVLink(result.s("ID"),Api.login,target?.name.orEmpty(),true)
                opened=grant
                ensureActive()
                if(tv)broadcast=NearbyTV("",result.s("Address"),result.s("Pin"))
                while(isActive){
                    val state=grant.call("status")
                    if(state.b("Active")){
                        ensureActive()
                        if(TVRemote.link==null && !auto.paused && !auto.pairing && (tv || target?.pin==auto.selected)){
                            TVRemote.connect(grant.trusted(state))
                            retained=true
                        }
                        return@LaunchedEffect
                    }
                }
            }catch(e:CancellationException){throw e}
            catch(_:Exception){
                if(!tv)discover=true
                auto.status=if(tv)"正在恢复直连服务…" else "等待 "+target!!.name+" 在线，稍后自动重试"
            }finally{
                broadcast=null
                val old=opened
                if(!retained && old!=null)withContext(NonCancellable){runCatching{old.call("leave")}}
            }
            delay(wait)
            wait=(wait*2).coerceAtMost(30000)
            if(!tv && ++count%4==0)discovered=""
        }
    }
}

@Composable internal fun SavedDeviceList(){
    val auto=SavedRemote
    var confirming by remember{mutableStateOf<SavedPeer?>(null)}
    if(auto.saved.isEmpty())return
    Column(Modifier.widthIn(max=500.dp).fillMaxWidth(),verticalArrangement=Arrangement.spacedBy(8.dp)){
        Heading(if(tv)"已授权的手机与平板" else "我的电视")
        Hint(when{
            auto.paused->"已暂停自动连接"
            TVRemote.link?.lan==true->"已连接，重新打开应用时会自动恢复"
            !tv && auto.selected.isEmpty()->"选择一台电视自动连接"
            else->auto.status
        })
        auto.saved.forEach{peer->
            val active=if(tv)TVRemote.link?.peer==peer.pin else auto.selected==peer.pin
            Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(8.dp)){
                Column(Modifier.weight(1f)){
                    Text(peer.name,color=if(active)Lime else TextInk,maxLines=1,overflow=TextOverflow.Ellipsis)
                    Hint("设备 "+peer.pin.take(6)+(if(active && !tv)" · 默认" else ""))
                }
                if(!tv)Pill(if(active && !auto.paused)"重试" else "连接"){auto.change("select",peer.pin)}
                Pill(if(tv)"移除" else "忘记"){confirming=peer}
            }
        }
        if(TVRemote.link==null && (tv || auto.selected.isNotEmpty()))Strip{
            Pill(if(auto.paused)"恢复自动连接" else "暂停自动连接"){auto.allow(auto.paused)}
        }
    }
    confirming?.let{peer->
        RemoteAlertDialog(onDismissRequest={confirming=null},title={Heading("移除配对设备？")},
            text={Hint("移除「"+peer.name+"」后，需要重新核对六位码才能连接。")},
            confirmButton={Pill("移除"){confirming=null;auto.change("forget",peer.pin)}},
            dismissButton={Pill("取消"){confirming=null}})
    }
}
