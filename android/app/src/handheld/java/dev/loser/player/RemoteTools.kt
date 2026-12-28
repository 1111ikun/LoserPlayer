package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.focus.*
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.*
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*

@Composable internal fun RemoteTools(link:TVLink){
    val state=TVRemote.tools
    if(!state.b("Supported")){
        var show by remember(link){mutableStateOf(false)}
        LaunchedEffect(link){delay(1800);show=true}
        if(show)Hint("更新电视端并重新配对，即可使用手机键盘和局域网登录。")
        return
    }
    val editor=state.obj("Editor")
    if(editor.n("Position")>0)key(link,editor.n("Position")){PhoneKeyboard(link,editor)}
    val owner=Api.login
    if(owner==0L){
        Hint("在电视上选中输入框并按确认，手机会自动弹出键盘。")
        return
    }
    val scope=rememberCoroutineScope()
    var identity by remember(link,owner){mutableStateOf<Json?>(null)}
    var busy by remember(link,owner){mutableStateOf(false)}
    var error by remember(link,owner){mutableStateOf("")}
    val waiting=state.s("Offer").isNotBlank()
    fun request(send:Boolean){
        if(busy || waiting)return
        busy=true
        error=""
        scope.launch{
            try{
                val result=Api.call("lan-remote","Kind" to if(send)"login-offer" else "login-info","ID" to link.code,"LoginID" to owner)
                if(!send)identity=result
            }catch(e:CancellationException){throw e}
            catch(e:Exception){error=e.explain()}
            finally{busy=false}
        }
    }
    Row(Modifier.fillMaxWidth().background(Tile,Shape).padding(horizontal=12.dp,vertical=7.dp),
        horizontalArrangement=Arrangement.spacedBy(8.dp),verticalAlignment=Alignment.CenterVertically){
        Column(Modifier.weight(1f)){
            Text(if(waiting)"等待电视确认" else "手机键盘已就绪",fontSize=14.sp,fontWeight=FontWeight.Bold,color=Lime)
            Text(when{
                waiting->"请用电视遥控器确认，90 秒内有效"
                error.isNotEmpty()->error
                else->when(state.s("Result")){
                    "success"->"电视已登录"
                    "busy"->"请先退出电视账号或关闭输入框"
                    "denied"->"电视已拒绝本次登录"
                    "failed"->"登录失败，可用手机填写账号密码"
                    "expired"->"请求已过期，可重新发起"
                    else->"在电视输入框按确认即可输入"
                }
            },color=Gray,fontSize=12.sp,lineHeight=17.sp)
        }
        if(waiting)CircularProgressIndicator(Modifier.size(22.dp),color=Lime,strokeWidth=2.dp)
        else Pill("登录电视",true){request(false)}
    }
    identity?.let{account->
        AlertDialog(onDismissRequest={identity=null},title={Heading("登录到「"+link.name+"」？")},text={
            Column(Modifier.verticalScroll(rememberScrollState()),verticalArrangement=Arrangement.spacedBy(10.dp)){
                Text(account.s("Name"),color=Lime,fontWeight=FontWeight.Bold,fontSize=18.sp)
                Text(account.s("Server"))
                Hint("电视确认后，将通过加密连接共享当前登录会话。电视可以使用此账号，手机退出登录后电视也可能需要重新登录。")
                if(account.s("Server").startsWith("http://"))Notice("电视访问此服务器使用明文 HTTP。")
            }
        },confirmButton={Lead("发送登录请求"){identity=null;request(true)}},dismissButton={Pill("取消"){identity=null}})
    }
}

@Composable private fun PhoneKeyboard(link:TVLink,editor:Json){
    val id=editor.n("Position")
    val secret=editor.s("Action")=="edit-secret"
    val kind=when(editor.s("Action")){
        "edit-secret"->KeyboardType.Password
        "edit-number"->KeyboardType.Decimal
        else->KeyboardType.Text
    }
    // Never persist a draft in saved state or initialise it from TV contents.
    val context=LocalContext.current
    var draft by remember{mutableStateOf(TextFieldValue())}
    val text=draft.text
    var busy by remember{mutableStateOf(false)}
    var error by remember{mutableStateOf("")}
    val scope=rememberCoroutineScope()
    fun paste(){
        // Read only on a user gesture. Leave the selection and draft intact on failure.
        val clip=runCatching{
            context.getSystemService(android.content.ClipboardManager::class.java)?.primaryClip
                ?.takeIf{it.itemCount>0}?.getItemAt(0)
        }.getOrNull()
        val value=(clip?.text?.toString()?:clip?.uri?.takeIf{it.scheme=="https" || it.scheme=="http"}?.toString())
            ?.trimEnd('\r','\n').orEmpty()
        if(value.isEmpty()){
            error="剪贴板中没有可粘贴的文字"
            return
        }
        val start=draft.selection.min
        val next=text.replaceRange(start,draft.selection.max,value)
        if(next.any{it=='\n' || it=='\r' || it=='\u0000'} || next.codePointCount(0,next.length)>4096){
            error="请粘贴不超过 4096 字的单行内容"
            return
        }
        draft=TextFieldValue(next,TextRange(start+value.length))
        error=""
    }
    fun reply(value:String?){
        if(busy)return
        busy=true
        scope.launch{
            try{
                link.call(if(value==null)"input-cancel" else "input-send",value=value.orEmpty(),pos=id)
                // The matching TV editor closes only after applying this reply.
                delay(3000)
                error="电视尚未确认，请重试或使用电视键盘"
            }catch(e:CancellationException){throw e}
            catch(e:Exception){error=e.explain()}
            finally{busy=false}
        }
    }
    AlertDialog(onDismissRequest={reply(null)},title={Heading("输入到电视")},text={
        val focus=remember{FocusRequester()}
        val keyboard=LocalSoftwareKeyboardController.current
        LaunchedEffect(id){
            focus.requestFocus()
            withFrameNanos{}
            keyboard?.show()
        }
        Column(Modifier.verticalScroll(rememberScrollState()),verticalArrangement=Arrangement.spacedBy(8.dp)){
            OutlinedTextField(draft,{draft=it;error=""},modifier=Modifier.fillMaxWidth().focusRequester(focus),
                enabled=!busy,trailingIcon={TextButton(onClick={paste()},enabled=!busy){Text("粘贴",color=Neon)}},
                label={Text(editor.s("Value"))},shape=Shape,singleLine=true,
                visualTransformation=if(secret)PasswordVisualTransformation() else VisualTransformation.None,
                keyboardOptions=KeyboardOptions(keyboardType=kind,imeAction=ImeAction.Done,autoCorrectEnabled=false),
                keyboardActions=KeyboardActions(onDone={if(text.isNotEmpty())reply(text)}))
            Hint("将替换「"+link.name+"」上的这一项。")
            Notice(error)
        }
    },confirmButton={Lead(if(busy)"发送中…" else if(text.isEmpty())"清空此项" else "发送"){reply(text)}},
        dismissButton={Pill("取消"){reply(null)}})
}
