@file:Suppress("DEPRECATION")
package dev.loser.player

import android.Manifest
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.hardware.Camera
import android.net.Uri
import android.view.*
import androidx.activity.compose.*
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import com.google.zxing.*
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.*
import kotlinx.coroutines.*

internal data class TVLink(val code:String,val secret:String,val owner:Long,val server:String="",val native:Boolean=false){
    suspend fun call(op:String,action:String="",value:String="",pos:Long=0,save:Boolean=false,origin:String="")=
        if(native && !tv && op=="leave")json() else Api.call(if(native && tv)"emby-receiver" else if(native)"emby-remote" else "tv","Kind" to op,"ID" to code,"Password" to secret,"LoginID" to owner,"Server" to server,
            "Event" to action,"Text" to value,"Position" to pos,"Save" to save,"Via" to origin)
}

internal object TVRemote{
    var link by mutableStateOf<TVLink?>(null)
    var note by mutableStateOf("")
    private var receiver:Job?=null
    private val serial=kotlinx.coroutines.sync.Mutex()
    var main:MainActivity?=null
    var player:PlayerActivity?=null
    fun close(){
        val current=link
        receiver?.cancel()
        receiver=null
        link=null
        if(current!=null)appScope.launch{runCatching{current.call("leave")}}
    }
    fun connect(grant:TVLink){
        close()
        link=grant
        note=""
        if(tv)receiver=appScope.launch(Dispatchers.Main.immediate){
            var misses=0
            while(isActive && grant===link && grant.owner==Api.login){
                val msg=try{grant.call("receive")}catch(e:CancellationException){throw e}
                catch(e:Exception){
                    if(!grant.native && ++misses<3){delay(1500);continue}
                    note=e.explain();link=null;break
                }
                misses=0
                if(grant!==link || grant.owner!=Api.login)break
                val action=msg.s("Action")
                if(action.isEmpty())continue
                val window=player?:main?:continue
                if(!window.hasWindowFocus())continue
                when(action){
                    "play","search"->if(player!=null)player?.remoteAction(msg) else main?.remoteAction(msg)
                    "pause","resume","toggle","seek","seekTo","stop"->player?.remoteAction(msg)
                    else->{
                        val key=when(action){
                            "left"->KeyEvent.KEYCODE_DPAD_LEFT
                            "right"->KeyEvent.KEYCODE_DPAD_RIGHT
                            "up"->KeyEvent.KEYCODE_DPAD_UP
                            "down"->KeyEvent.KEYCODE_DPAD_DOWN
                            "enter"->KeyEvent.KEYCODE_DPAD_CENTER
                            "back"->KeyEvent.KEYCODE_BACK
                            else->continue
                        }
                        if(action=="back")window.onBackPressedDispatcher.onBackPressed()
                        else for(edge in 0..1)window.dispatchKeyEvent(KeyEvent(edge,key))
                    }
                }
            }
        }
    }
    fun send(action:String,value:String="",pos:Long=0){
        val current=link?:return
        appScope.launch(Dispatchers.Main.immediate){
            try{
                serial.lock()
                try{if(link===current)current.call("send",action,value,pos)}finally{serial.unlock()}
                if(current===link)note="已发送到电视"
            }catch(e:Exception){
                if(link===current){note=e.explain();if(note.contains("结束") || note.contains("授权失败"))close()}
            }
        }
    }
}

@Composable internal fun TVPairing(r:Router,address:String="",save:Boolean=false){
    val mode=if(address.isEmpty())"remote" else "login"
    var open by remember{mutableStateOf(true)}
    var challenge by remember{mutableStateOf<TVLink?>(null)}
    var pending by remember{mutableStateOf("")}
    var busy by remember{mutableStateOf(false)}
    var problem by remember{mutableStateOf("")}
    var seconds by remember{mutableIntStateOf(120)}
    var qr by remember{mutableStateOf("")}
    var refresh by remember{mutableIntStateOf(0)}
    val isLinked=TVRemote.link!=null
    LaunchedEffect(refresh,isLinked){
        if(isLinked)return@LaunchedEffect
        problem="";pending="";qr=""
        val owner=Api.login
        try{
            val res=TVLink("","",owner,address).call(mode)
            val code=res.s("Code")
            if(!code.matches(Regex("[A-Z2-7]{10}")) || res.s("Secret").isBlank())error("此服务器未开启电视配对")
            val key=TVLink(code,res.s("Secret"),owner,address)
            challenge=key
            qr="loserplayer://pair/"+mode+"/"+code+"?server="+Uri.encode(res.s("Server"))
            val end=android.os.SystemClock.elapsedRealtime()+120000
            while(isActive && challenge===key){
                seconds=((end-android.os.SystemClock.elapsedRealtime())/1000).toInt()
                if(seconds<=0){problem="配对码已过期";break}
                if(seconds%4==0 && pending.isEmpty()){
                    val check=key.call("check")
                    if(check.b("Approved"))pending=check.s("Name").ifBlank{"手机用户"}
                }
                delay(1000)
            }
        }catch(e:CancellationException){throw e}
        catch(e:Exception){problem=e.explain()}
    }
    fun discard(){
        val old=challenge
        challenge=null
        if(old!=null)appScope.launch{runCatching{old.call("cancel")}}
    }
    DisposableEffect(Unit){onDispose{open=false;if(!busy)discard()}}
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(Inset),
        horizontalAlignment=Alignment.CenterHorizontally,verticalArrangement=Arrangement.spacedBy(10.dp)){
        if(isLinked){
            Heading(if(TVRemote.link?.native==true)"已开启原版 Emby 遥控" else "手机遥控已连接")
            Hint("本次连接最长两小时，退出账号会断开")
            Pill("断开遥控"){TVRemote.close();r.back()}
            return@Column
        }
        Heading(if(mode=="login")"手机扫码登录电视" else "允许手机遥控")
        Hint(address.ifEmpty{Api.server})
        Notice(problem)
        val grant=challenge
        if(problem.isEmpty() && grant!=null){
            if(pending.isEmpty() && qr.isNotEmpty()){
                val bitmap=remember(qr){
                    val bits=QRCodeWriter().encode(qr,BarcodeFormat.QR_CODE,420,420)
                    val pixels=IntArray(420*420){i->if(bits[i%420,i/420])android.graphics.Color.BLACK else android.graphics.Color.WHITE}
                    Bitmap.createBitmap(pixels,420,420,Bitmap.Config.ARGB_8888).asImageBitmap()
                }
                Image(bitmap,"电视配对码",Modifier.size(188.dp))
                Heading(grant.code+"   ·   "+seconds+" 秒")
                Hint("手机登录同一服务器，打开「我的 → 电视配对与遥控」扫码或输入上方代码")
            }else if(pending.isNotEmpty()){
                Text(pending+" · "+grant.code)
                Hint(if(mode=="login")"核对手机上的账号和配对码，仅允许本人操作。" else "允许手机控制选片、搜索和播放。")
                Lead(if(busy)"正在确认…" else if(mode=="login")"确认登录" else "允许遥控"){
                    if(!busy){
                        busy=true
                        appScope.launch(Dispatchers.Main.immediate){
                            try{
                                if(mode=="login"){
                                    val result=grant.call("redeem",save=save)
                                    challenge=null;r.signed(result,address)
                                }else{
                                    grant.call("accept")
                                    challenge=null;TVRemote.connect(grant);r.back()
                                }
                            }catch(e:Exception){problem=e.explain()}
                            finally{busy=false}
                        }
                    }
                }
            }
        }
        if(mode=="remote" && problem.isNotBlank() && challenge==null){
            Heading("原版 Emby 遥控")
            Hint("开启后，同账号且有遥控权限的设备可以操作本机，最长两小时。手机上选择「查找可遥控设备」。")
            Lead(if(busy)"正在连接…" else "开启原版 Emby 遥控"){
                if(!busy){
                    busy=true
                    val owner=Api.login
                    appScope.launch(Dispatchers.Main.immediate){
                        try{
                            val request=TVLink("","",owner,native=true)
                            val grant=request.copy(code=request.call("listen").s("ID"))
                            if(!open || Api.login!=owner)grant.call("leave")
                            else{TVRemote.connect(grant);r.back()}
                        }catch(e:Exception){problem=e.explain()}
                        finally{busy=false}
                    }
                }
            }
        }
        if(!busy)Strip{Pill("刷新配对码"){discard();refresh++};Pill("取消"){r.back()}}
    }
}

@Composable private fun QRScan(onRead:(String)->Unit,failed:()->Unit){
    var camera by remember{mutableStateOf<Camera?>(null)}
    val scope=rememberCoroutineScope()
    fun release(){camera?.let{runCatching{it.setPreviewCallback(null);it.stopPreview()};it.release()};camera=null}
    DisposableEffect(Unit){onDispose{release()}}
    AndroidView(modifier=Modifier.fillMaxWidth().height(260.dp),factory={ctx->
        SurfaceView(ctx).also{view->view.holder.addCallback(object:SurfaceHolder.Callback{
            override fun surfaceCreated(holder:SurfaceHolder){
                try{
                    val cam=Camera.open()
                    camera=cam
                    val prefs=cam.parameters
                    if(Camera.Parameters.FOCUS_MODE_CONTINUOUS_PICTURE in prefs.supportedFocusModes.orEmpty()){
                        prefs.focusMode=Camera.Parameters.FOCUS_MODE_CONTINUOUS_PICTURE;cam.parameters=prefs
                    }
                    val size=cam.parameters.previewSize
                    val info=Camera.CameraInfo();Camera.getCameraInfo(0,info)
                    cam.setDisplayOrientation((info.orientation+360-(view.display?.rotation?:0)*90)%360)
                    cam.setPreviewDisplay(holder)
                    cam.startPreview()
                    val reader=QRCodeReader()
                    val callback=object:Camera.PreviewCallback{
                        override fun onPreviewFrame(data:ByteArray?,source:Camera){
                            if(data==null || camera!==source)return
                            val next=this
                            val bytes=data.copyOf(size.width*size.height)
                            scope.launch{
                                val text=withContext(Dispatchers.Default){runCatching{
                                    val luma=PlanarYUVLuminanceSource(bytes,size.width,size.height,0,0,size.width,size.height,false)
                                    reader.decode(BinaryBitmap(HybridBinarizer(luma))).text
                                }.getOrNull()}
                                if(camera===source){
                                    if(text!=null){release();onRead(text)}
                                    else{delay(160);if(camera===source)source.setOneShotPreviewCallback(next)}
                                }
                            }
                        }
                    }
                    cam.setOneShotPreviewCallback(callback)
                }catch(e:Exception){release();failed()}
            }
            override fun surfaceChanged(holder:SurfaceHolder,format:Int,w:Int,h:Int){}
            override fun surfaceDestroyed(holder:SurfaceHolder){release()}
        })}
    })
}

@Composable internal fun PhoneRemote(r:Router){
    val scope=rememberCoroutineScope()
    var mode by remember{mutableStateOf("login")}
    var code by remember{mutableStateOf("")}
    var server by remember{mutableStateOf("")}
    var error by remember{mutableStateOf("")}
    var targets by remember{mutableStateOf(emptyList<Json>())}
    var scanning by remember{mutableStateOf(false)}
    var busy by remember{mutableStateOf(false)}
    var term by remember{mutableStateOf("")}
    val permission=rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()){allowed->
        scanning=allowed;if(!allowed)error="未开启相机权限，可手动输入配对码"
    }
    val ctx=LocalContext.current
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(Inset),
        horizontalAlignment=Alignment.CenterHorizontally,verticalArrangement=Arrangement.spacedBy(12.dp)){
        Hint(Api.server)
        Notice(error)
        Hint(TVRemote.note)
        if(TVRemote.link!=null){
            Heading("电视遥控器")
            @Composable fun button(label:String,action:String){Pill(label){TVRemote.send(action)}}
            button("↑","up")
            Strip{button("←","left");button("确认","enter");button("→","right")}
            button("↓","down")
            Strip{button("返回","back");button("播放 / 暂停","toggle");button("停止","stop")}
            Strip{Pill("后退 10 秒"){TVRemote.send("seek",pos=-10000)};Pill("前进 10 秒"){TVRemote.send("seek",pos=10000)}}
            Field(if(TVRemote.link?.native==true)"发送文字，Loser Player TV 会搜索" else "在电视上搜索",term){term=it}
            Strip{Pill(if(TVRemote.link?.native==true)"发送文字" else "发送搜索"){if(term.isNotBlank())TVRemote.send("search",term.trim())};Pill("断开"){TVRemote.close();TVRemote.note=""}}
            Hint("打开手机上的影片详情，点击「电视播放」即可选片。")
            if(TVRemote.link?.native==true)Hint("断开只停止本机发送，关闭接收请在电视上操作。")
            return@Column
        }
        if(scanning){
            QRScan({text->
                scanning=false
                val uri=Uri.parse(text)
                val parts=uri.pathSegments
                if(uri.scheme=="loserplayer" && uri.host=="pair" && parts.size==2 && parts[0] in listOf("login","remote") && !uri.getQueryParameter("server").isNullOrBlank()){
                    mode=parts[0];code=parts[1];server=uri.getQueryParameter("server").orEmpty();error=""
                }else error="无法识别，请扫描电视配对码"
            }){scanning=false;error="相机不可用，请手动输入配对码"}
            Pill("取消扫码"){scanning=false}
        }else if(!busy){
            Heading("MG 扫码配对")
            Lead("扫描电视二维码"){
                if(ctx.checkSelfPermission(Manifest.permission.CAMERA)==PackageManager.PERMISSION_GRANTED)scanning=true
                else permission.launch(Manifest.permission.CAMERA)
            }
            Strip{Pill("登录电视",mode=="login"){mode="login"};Pill("遥控电视",mode=="remote"){mode="remote"}}
            Field("电视上的 10 位配对码",code){code=it.trim().uppercase().take(10);server=""}
            val name=produceState("",Api.profile){value=runCatching{Api.call("profiles").list("Profiles").find{it.s("ID")==Api.profile}?.s("User")}.getOrNull().orEmpty()}.value
            Hint("仅批准眼前的电视，核对服务器、账号 "+name+" 和配对码。登录电视会创建独立会话。")
            Lead(if(mode=="login")"同意电视登录" else "连接这台电视"){
                if(!busy && code.matches(Regex("[A-Z2-7]{10}"))){
                    busy=true;error="";TVRemote.note=""
                    scope.launch{
                        try{
                            val key=TVLink(code,"",Api.login)
                            val res=key.call("approve",value=mode,origin=server)
                            if(mode=="login"){TVRemote.note="请在电视上确认登录";code=""}
                            else{
                                val grant=key.copy(secret=res.s("Secret"))
                                withTimeout(123000){
                                    while(!grant.call("status").b("Active"))delay(2500)
                                }
                                if(grant.owner==Api.login)TVRemote.connect(grant)
                            }
                        }catch(e:Exception){error=e.explain()}
                        finally{busy=false}
                    }
                }else error="请输入电视上的完整配对码"
            }
            HorizontalDivider()
            Heading("原版 Emby 遥控")
            Hint("仅列出同账号且已允许遥控的设备。可用按键由接收端决定。")
            Pill("查找可遥控设备"){
                scope.launch{
                    try{
                        targets=Api.call("emby-remote","Kind" to "list").list("Items")
                        error=if(targets.isEmpty())"未找到支持 Emby 遥控的在线设备" else ""
                    }catch(e:Exception){error=e.explain()}
                }
            }
            targets.forEach{row->
                Pill("连接 "+row.s("Name")){TVRemote.connect(TVLink(row.s("ID"),"",Api.login,native=true))}
            }
        }else Hint("等待电视确认…")
    }
}
