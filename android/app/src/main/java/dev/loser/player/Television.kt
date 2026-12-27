package dev.loser.player

import android.graphics.Bitmap
import android.net.Uri
import android.os.SystemClock
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import kotlinx.coroutines.*

@Composable private fun PairingCode(text:String){
    val bitmap=remember(text){
        val bits=QRCodeWriter().encode(text,BarcodeFormat.QR_CODE,540,540)
        val pixels=IntArray(540*540){i->if(bits[i%540,i/540])android.graphics.Color.BLACK else android.graphics.Color.WHITE}
        Bitmap.createBitmap(pixels,540,540,Bitmap.Config.ARGB_8888).asImageBitmap()
    }
    Image(bitmap,"电视配对码",Modifier.size(196.dp).tvReading())
}

@Composable internal fun TVPairing(r:Router,address:String="",save:Boolean=false){
    val login=address.isNotEmpty()
    val ctx=LocalContext.current
    val owner=Api.login
    var error by remember{mutableStateOf("")}
    var pending by remember{mutableStateOf("")}
    var busy by remember{mutableStateOf(false)}
    var seconds by remember{mutableIntStateOf(120)}
    var challenge by remember{mutableStateOf<Json?>(null)}
    var refresh by remember{mutableIntStateOf(0)}
    var discoveryFailed by remember{mutableStateOf(false)}
    var standard by remember{mutableStateOf(false)}
    var visible by remember{mutableStateOf(true)}
    val link=TVRemote.link.takeUnless{login}
    var newDevice by remember{mutableStateOf(false)}
    var peerName by remember{mutableStateOf("")}
    val invite=!login && !standard && link==null && SavedRemote.loaded && (SavedRemote.saved.isEmpty() || newDevice)
    DisposableEffect(invite,standard){
        SavedRemote.pairing=invite || standard
        onDispose{SavedRemote.pairing=false}
    }
    fun loginCode(op:String,key:Json?)=json("Op" to "tv","Kind" to op,"ID" to key?.s("Code").orEmpty(),
        "Server" to address,"Password" to key?.s("Secret").orEmpty(),"LoginID" to owner,"Save" to save)
    fun lan(key:Json)=TVLink(key.s("ID"),owner,lan=true)
    fun discard(key:Json){
        appScope.launch{runCatching{
            if(login)Api.raw(loginCode("cancel",key)) else lan(key).call("leave")
        }}
    }
    DisposableEffect(Unit){onDispose{visible=false}}
    LaunchedEffect(refresh,standard,link,invite){
        pending="";error="";discoveryFailed=false;seconds=120
        if(standard||link!=null||(!login && !invite))return@LaunchedEffect
        var key:Json?=null
        try{
            val result=withContext(NonCancellable){
                if(login)Api.raw(loginCode("login",null)) as Json
                else Api.call("lan-remote","Kind" to "listen","Save" to true,"Title" to remoteName,"Server" to (localAddress(ctx)?:""),"LoginID" to owner)
            }
            key=result
            if(!isActive){discard(result);return@LaunchedEffect}
            if(login && (!result.s("Code").matches(Regex("[A-Z2-7]{10}")) || result.s("Secret").isEmpty()))error("此服务器未开启扫码登录")
            challenge=result
            val end=SystemClock.elapsedRealtime()+120000
            var lastCheck=0L
            while(isActive && challenge===result){
                val now=SystemClock.elapsedRealtime()
                seconds=((end-now+999)/1000).toInt()
                if(now>=end)error("配对码已过期，请刷新")
                if(pending.isNotEmpty()){
                    delay(1000)
                    if(!login && !busy && challenge===result)lan(result).call("status")
                    continue
                }
                if(login){
                    if(now-lastCheck>=3000){
                        lastCheck=now
                        val check=Api.raw(loginCode("check",result)) as Json
                        if(check.b("Approved"))pending=check.s("Name").ifBlank{"手机用户"}
                    }
                    delay(500)
                }else{
                    val status=lan(result).call("status")
                    pending=status.s("Code")
                    peerName=status.s("Name")
                }
            }
        }catch(e:CancellationException){throw e}
        catch(e:Exception){error=e.explain()}
        finally{
            if(key!=null && challenge===key && !busy){challenge=null;discard(key)}
        }
    }
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal=Inset,vertical=14.dp),
        horizontalAlignment=Alignment.CenterHorizontally,verticalArrangement=Arrangement.spacedBy(10.dp)){
        if(link!=null){
            Heading(if(link.lan)"已连接局域网遥控" else "已开启 Emby 遥控")
            Hint(when{
                !link.lan->"本次连接最长两小时，退出账号会断开"
                link.peer.isEmpty()->"当前为临时配对，两端均更新后可长期连接。"
                else->link.name+" · 已信任，切换账号仍可控制电视。断开会暂停自动连接。"
            })
            Pill("断开遥控"){SavedRemote.disconnect()}
            if(link.lan)SavedDeviceList()
            return@Column
        }
        if(!login)Strip{
            Pill("局域网直连",!standard){if(!busy)standard=false}
            if(owner>0)Pill("Emby 遥控",standard){if(!busy)standard=true}
        } else Heading("MG 扫码登录")
        Notice(error)
        if(!login && !standard && !invite){
            SavedDeviceList()
            Hint("手机打开应用后将自动连接。如需取消权限，可在此移除设备。")
            Lead("添加新设备"){newDevice=true}
            return@Column
        }
        val grant=challenge
        if(standard){
            Heading("通过服务器遥控")
            Hint("适用于 MG 和原版 Emby。同账号手机在「电视配对与遥控」中选择「查找可遥控设备」。")
            Hint("开启后允许同账号设备遥控本机，最长两小时。")
            Lead(if(busy)"正在连接…" else "开启 Emby 遥控"){
                if(!busy){
                    busy=true;error=""
                    appScope.launch(Dispatchers.Main.immediate){
                        try{
                            val request=TVLink("",owner)
                            val active=request.copy(code=request.call("listen").s("ID"))
                            if(!visible || Api.login!=owner)active.call("leave")
                            else{TVRemote.connect(active);r.back()}
                        }catch(e:Exception){error=e.explain()}
                        finally{busy=false}
                    }
                }
            }
        }else if(grant!=null){
            if(pending.isEmpty()){
                if(!login){
                    AnnounceTV(grant.s("Address"),grant.s("Pin")){discoveryFailed=true}
                    Heading(if(owner==0L)"手机扫码登录与遥控" else "手机扫码配对")
                }
                val qr=if(login)"loserplayer://pair/login/"+grant.s("Code")+"?server="+Uri.encode(grant.s("Server"))
                    else "loserplayer://pair/lan?address="+Uri.encode(grant.s("Address"))+"&fp="+grant.s("Pin")
                PairingCode(qr)
                if(login)Heading(grant.s("Code"))
                Hint(if(login)address else android.os.Build.MODEL+"  ·  同一局域网即可  ·  "+seconds+" 秒")
                if(discoveryFailed)Hint("无法广播设备，请直接扫码")
                Hint(if(login)"手机打开「电视配对与遥控 → MG 登录」 · $seconds 秒" else "手机打开「电视配对与遥控」扫码，核对数字后可用手机输入"+if(owner==0L)"或选择「登录电视」。" else "。")
            }else{
                Text(if(login)pending+"   ·   "+grant.s("Code") else pending,color=Lime,fontSize=36.sp,letterSpacing=3.sp)
                Hint(when{
                    login->"确认是本人登录，并核对手机账号和配对码。"
                    peerName.isNotEmpty()->"确认六位码一致后，允许「$peerName」长期遥控。退出账号后仍有效，可在此移除。"
                    else->"旧版客户端仅支持临时连接。请核对六位数字后再确认。"
                })
                val focus=remember{FocusRequester()}
                LaunchedEffect(grant){runCatching{focus.requestFocus()}}
                Lead(if(busy)"正在确认…" else if(login)"确认登录" else "允许遥控",Modifier.focusRequester(focus)){
                    if(!busy){
                        busy=true;error=""
                        appScope.launch(Dispatchers.Main.immediate){
                            try{
                                if(login){
                                    val result=Api.raw(loginCode("redeem",grant)) as Json
                                    challenge=null
                                    r.signed(result,address)
                                }else{
                                    val active=lan(grant)
                                    val info=active.call("accept",value=pending)
                                    challenge=null
                                    if(!visible)active.call("leave")
                                    else{TVRemote.connect(active.trusted(info));r.back()}
                                }
                            }catch(e:Exception){error=e.explain();if(!visible)discard(grant)}
                            finally{busy=false}
                        }
                    }
                }
            }
        }
        if(!busy)Strip{
            if(!standard)Pill("刷新配对码"){refresh++}
            Pill("取消"){r.back()}
        }
    }
}
