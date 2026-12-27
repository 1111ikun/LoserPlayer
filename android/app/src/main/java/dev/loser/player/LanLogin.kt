package dev.loser.player

import android.widget.Toast
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.focus.*
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.*

@Composable internal fun RemoteEntry(open:()->Unit){
    val link=TVRemote.link
    Row(Modifier.fillMaxWidth().action(color=Tile,run=open).padding(horizontal=16.dp,vertical=12.dp),
        horizontalArrangement=Arrangement.spacedBy(12.dp),verticalAlignment=Alignment.CenterVertically){
        Icon(painterResource(R.drawable.pref_remote),null,Modifier.size(27.dp),tint=Lime)
        Column(Modifier.weight(1f),verticalArrangement=Arrangement.spacedBy(3.dp)){
            Text(when{
                link!=null->"已连接 · "+link.name
                tv->"手机登录与遥控"
                else->"电视配对与遥控"
            },color=Lime,fontWeight=FontWeight.Bold,fontSize=16.sp,maxLines=1,overflow=TextOverflow.Ellipsis)
            Text(when{
                !tv && link!=null->"打开遥控器，用手机键盘填写电视登录信息"
                link!=null && TVRemote.tools.b("Supported")->"选中输入框后用手机填写，或在手机上选择「登录电视」"
                tv->"同一局域网扫码，支持原版 Emby 和 MG"
                else->"无需登录，扫码即可使用手机键盘和遥控器"
            },color=Gray,fontSize=13.sp,lineHeight=18.sp)
        }
        Text("›",color=TextInk,fontSize=22.sp)
    }
}

internal class RemoteEditor(val id:Long,val finish:(String?)->Unit)
private val nextEditor=AtomicLong()

@Composable internal fun TVPhoneEditor(link:TVLink,label:String,secret:Boolean,numeric:Boolean,
                                     keyboard:()->Unit,finish:(String?)->Unit){
    val id=remember(link){nextEditor.incrementAndGet()}
    val reply by rememberUpdatedState(finish)
    val fallback by rememberUpdatedState(keyboard)
    LaunchedEffect(id){
        val kind=when{secret->"edit-secret";numeric->"edit-number";else->"edit"}
        val target=RemoteEditor(id){reply(it)}
        TVRemote.editor=target
        try{
            link.call("input-open",kind,label,id)
            awaitCancellation()
        }catch(e:CancellationException){throw e}
        catch(e:Exception){fallback()}
        finally{
            if(TVRemote.editor===target)TVRemote.editor=null
            withContext(NonCancellable){runCatching{link.call("input-close",pos=id)}}
        }
    }
    RemoteAlertDialog(onDismissRequest={finish(null)},title={Heading(label)},text={
        Column(verticalArrangement=Arrangement.spacedBy(10.dp)){
            Text("请在手机上输入",color=Lime,fontSize=18.sp,fontWeight=FontWeight.Bold)
            Hint("打开「"+link.name+"」上的遥控器，发送后会替换此项。原内容不会传给手机。")
        }
    },confirmButton={Pill("使用电视键盘",click=keyboard)},dismissButton={Pill("取消"){finish(null)}})
}

@Composable internal fun TVLoginApproval(r:Router){
    val link=TVRemote.link?:return
    val state=TVRemote.tools
    val offer=state.s("Offer")
    if(!link.lan || offer.isEmpty())return
    val server=state.s("Server")
    val ctx=LocalContext.current
    var save by remember(offer){mutableStateOf(false)}
    var busy by remember(offer){mutableStateOf(false)}
    val deny=remember(offer){FocusRequester()}
    fun answer(accept:Boolean){
        if(busy)return
        busy=true
        appScope.launch(Dispatchers.Main.immediate){
            try{
                if(accept){
                    val result=Api.call("lan-remote","Kind" to "login-accept","ID" to link.code,"Text" to offer,"Save" to save)
                    r.signed(result,server)
                    if(result.s("Notice").isNotEmpty())Toast.makeText(ctx,result.s("Notice"),Toast.LENGTH_LONG).show()
                }else link.call("login-decline",value=offer)
            }catch(e:Exception){
                Toast.makeText(ctx,e.explain(),Toast.LENGTH_LONG).show()
                busy=false
            }
        }
    }
    RemoteAlertDialog(initialFocus=false,onDismissRequest={answer(false)},title={Heading("允许手机登录这台电视？")},text={
        Column(Modifier.verticalScroll(rememberScrollState()),verticalArrangement=Arrangement.spacedBy(8.dp)){
            Text(state.s("Name")+"  ·  "+link.name,color=Lime,fontSize=17.sp,fontWeight=FontWeight.Bold)
            Text(server,Modifier.fillMaxWidth().tvReading().padding(5.dp),color=TextInk,fontSize=14.sp)
            if(server.startsWith("http://"))Notice("此服务器使用明文 HTTP，登录凭据可能被读取。")
            Hint("请用电视遥控器确认。此账号与手机共享会话，手机退出后可能需重新登录。")
            Toggle("在电视上保存登录",save){if(!busy)save=it}
        }
    },confirmButton={Lead(if(busy)"请稍候…" else "允许登录"){answer(true)}},
        dismissButton={
            Pill("拒绝",modifier=Modifier.focusRequester(deny)){answer(false)}
            LaunchedEffect(offer){withFrameNanos{};deny.requestFocus()}
        })
}
