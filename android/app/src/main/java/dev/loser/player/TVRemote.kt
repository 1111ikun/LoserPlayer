package dev.loser.player

import android.os.SystemClock
import android.view.*
import androidx.activity.ComponentActivity
import androidx.compose.foundation.focusGroup
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.*
import androidx.compose.ui.input.InputMode
import androidx.compose.ui.platform.*
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.DialogWindowProvider
import androidx.compose.material3.AlertDialog
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.BufferOverflow
import kotlinx.coroutines.channels.Channel

internal data class TVLink(
    val code:String, val owner:Long, val name:String="", val lan:Boolean=false, val peer:String=""
){
    fun valid()=lan || owner==Api.login
    suspend fun call(op:String,action:String="",value:String="",pos:Long=0,title:String="")=
        if(!lan && !tv && op=="leave")json()
        else Api.call(if(lan)"lan-remote" else if(tv)"emby-receiver" else "emby-remote",
            "Kind" to op,"ID" to code,"LoginID" to (if(lan)Api.login else owner),"Title" to title,"Event" to action,"Text" to value,"Position" to pos)
}

private data class RemotePress(val key:String,val text:String,val pos:Long,val title:String,val login:Long,val at:Long=SystemClock.elapsedRealtime())
private class RemoteFocus(val prepare:()->Unit,val move:(FocusDirection)->Boolean)
private val focusHosts=mutableMapOf<ComponentActivity,RemoteFocus>()

// A Compose dialog owns a separate window, input mode and focus tree.
// Register the actual Compose view instead of guessing the window token.
// Track nesting so closing a text editor restores its parent dialog.
private val LocalRemoteOwner=staticCompositionLocalOf<ComponentActivity?>{null}
private class RemoteWindow(val owner:ComponentActivity,val view:View,val focus:RemoteFocus,val dismiss:()->Unit)
private val dialogs=mutableListOf<RemoteWindow>()
private fun activeDialog(activity:ComponentActivity)=dialogs.lastOrNull{
    it.owner===activity && it.view.isAttachedToWindow && it.view.hasWindowFocus()
}

@Composable private fun BindRemoteWindow(onDismiss:()->Unit){
    val activity=LocalRemoteOwner.current?:return
    val view=LocalView.current
    val manager=LocalFocusManager.current
    val mode=LocalInputModeManager.current
    val dismiss by rememberUpdatedState(onDismiss)
    LaunchedEffect(view){
        if(mode.inputMode!=InputMode.Keyboard)mode.requestInputMode(InputMode.Keyboard)
    }
    DisposableEffect(activity,view,manager,mode){
        (view.parent as? DialogWindowProvider)?.window?.let{window->
            androidx.core.view.WindowCompat.getInsetsController(window,view)
                .hide(androidx.core.view.WindowInsetsCompat.Type.systemBars())
        }
        val host=RemoteFocus({
            if(mode.inputMode!=InputMode.Keyboard)mode.requestInputMode(InputMode.Keyboard)
            if(!view.hasFocus())view.requestFocusFromTouch()
        },manager::moveFocus)
        val entry=RemoteWindow(activity,view,host){dismiss()}
        dialogs.add(entry)
        onDispose{dialogs.remove(entry)}
    }
}

@Composable internal fun RemoteDialog(onDismissRequest:()->Unit,properties:DialogProperties=DialogProperties(),content:@Composable ()->Unit){
    Dialog(onDismissRequest=onDismissRequest,properties=properties){
        BindRemoteWindow(onDismissRequest)
        content()
    }
}

@Composable internal fun RemoteAlertDialog(onDismissRequest:()->Unit,title:@Composable ()->Unit,
    text:@Composable ()->Unit,confirmButton:@Composable ()->Unit,dismissButton:(@Composable ()->Unit)?=null,
    initialFocus:Boolean=true){
    AlertDialog(onDismissRequest=onDismissRequest,title={
        BindRemoteWindow(onDismissRequest)
        if(tv && initialFocus){
            val manager=LocalFocusManager.current
            val mode=LocalInputModeManager.current
            LaunchedEffect(manager){
                withFrameNanos{}
                mode.requestInputMode(InputMode.Keyboard)
                manager.moveFocus(FocusDirection.Next)
            }
        }
        title()
    },
        text=text,confirmButton=confirmButton,dismissButton=dismissButton)
}

// Enter keyboard mode before delivering a D-pad press. An Activity-level
// dispatch does not go through Android's hardware touch-mode transition.
@Composable internal fun RemoteFocusHost(activity:ComponentActivity,content:@Composable ()->Unit){
    if(!tv){content();return}
    val manager=LocalFocusManager.current
    val mode=LocalInputModeManager.current
    val view=LocalView.current
    var hasChild by remember{mutableStateOf(false)}
    DisposableEffect(activity,manager,mode,view){
        focusHosts[activity]=RemoteFocus({
            if(mode.inputMode!=InputMode.Keyboard)mode.requestInputMode(InputMode.Keyboard)
            if(!view.hasFocus())view.requestFocusFromTouch()
            if(!hasChild)manager.moveFocus(FocusDirection.Next)
        },manager::moveFocus)
        onDispose{focusHosts.remove(activity)}
    }
    CompositionLocalProvider(LocalRemoteOwner provides activity){
        Box(Modifier.fillMaxSize().onFocusChanged{hasChild=it.hasFocus}.focusGroup()){content()}
    }
}

private fun deliverKey(activity:ComponentActivity,action:String){
    val key=when(action){
        "left"->KeyEvent.KEYCODE_DPAD_LEFT
        "right"->KeyEvent.KEYCODE_DPAD_RIGHT
        "up"->KeyEvent.KEYCODE_DPAD_UP
        "down"->KeyEvent.KEYCODE_DPAD_DOWN
        "enter"->KeyEvent.KEYCODE_DPAD_CENTER
        "back"->KeyEvent.KEYCODE_BACK
        else->return
    }
    val dialog=activeDialog(activity)
    if(dialog==null && !activity.hasWindowFocus())return
    if(action=="back"){
        if(dialog!=null)dialog.dismiss() else activity.onBackPressedDispatcher.onBackPressed()
        return
    }
    val host=dialog?.focus?:focusHosts[activity]
    host?.prepare?.invoke()
    val time=SystemClock.uptimeMillis()
    fun press(edge:Int):Boolean{
        val event=KeyEvent(time,SystemClock.uptimeMillis(),edge,key,0,0,
            KeyCharacterMap.VIRTUAL_KEYBOARD,0,0,InputDevice.SOURCE_DPAD)
        return dialog?.view?.rootView?.dispatchKeyEvent(event)?:activity.dispatchKeyEvent(event)
    }
    val handled=press(KeyEvent.ACTION_DOWN)
    press(KeyEvent.ACTION_UP)
    if(!handled && host!=null){
        val direction=when(action){
            "left"->FocusDirection.Left
            "right"->FocusDirection.Right
            "up"->FocusDirection.Up
            "down"->FocusDirection.Down
            else->return
        }
        host.move(direction)
    }
}

internal object TVRemote{
    var link by mutableStateOf<TVLink?>(null)
        private set
    var tools by mutableStateOf(json())
        private set
    var editor:RemoteEditor?=null
    var note by mutableStateOf("")
    private var receiver:Job?=null
    private var presses:Channel<RemotePress>?=null
    var main:MainActivity?=null
    var player:PlayerActivity?=null
    fun close(){
        val current=link
        link=null
        tools=json()
        editor=null
        presses?.cancel()
        presses=null
        receiver?.cancel()
        receiver=null
        note=""
        if(current!=null)appScope.launch{runCatching{current.call("leave")}}
    }
    fun connect(grant:TVLink){
        close()
        if(!grant.valid()){appScope.launch{runCatching{grant.call("leave")}};return}
        link=grant
        if(grant.lan && grant.peer.isNotEmpty())SavedRemote.connected()
        val queue=Channel<RemotePress>(4,BufferOverflow.DROP_OLDEST)
        presses=queue
        receiver=appScope.launch(Dispatchers.Main.immediate){
            try{
                coroutineScope{
                    if(grant.lan && grant.peer.isNotEmpty())launch{
                        var revision=-1L
                        while(isActive && grant===link){
                            val update=grant.call("tools",pos=revision)
                            if(grant!==link)break
                            if(revision!=update.n("Revision"))tools=update
                            revision=update.n("Revision")
                        }
                    }
                    if(tv){
                        while(isActive && grant===link && grant.valid()){
                            val msg=grant.call("receive")
                            if(grant!==link || !grant.valid())break
                            val action=msg.s("Action")
                            if(action.isEmpty() || tools.s("Offer").isNotEmpty())continue
                            if(grant.lan && action=="play" && (Api.login==0L || msg.n("LoginID")!=Api.login))continue
                            if(action=="search" && Api.login==0L)continue
                            val window=player?:main?:continue
                            when(action){
                                "input","input-cancel"->if(grant.lan && activeDialog(window)!=null){
                                    editor?.takeIf{it.id==msg.n("Position")}?.finish?.invoke(if(action=="input")msg.s("Value") else null)
                                }
                                "play","search"->if(window.hasWindowFocus() || activeDialog(window)!=null){
                                    activeDialog(window)?.dismiss?.invoke()
                                    if(player!=null)player?.remoteAction(msg) else main?.remoteAction(msg)
                                }
                                "pause","resume","toggle","seek","seekTo","stop"->player?.remoteAction(msg)
                                else->deliverKey(window,action)
                            }
                        }
                    }else{
                        if(grant.lan && grant.peer.isEmpty())launch{while(isActive)grant.call("watch")}
                        for(press in queue){
                            if(grant!==link || !grant.valid())break
                            if(SystemClock.elapsedRealtime()-press.at>550)continue
                            try{
                                if(press.key=="play" && press.login!=Api.login)continue
                                grant.call("send",press.key,press.text,press.pos,press.title)
                                if(link===grant)note=""
                            }catch(e:CancellationException){throw e}
                            catch(e:Exception){
                                val reason=e.explain()
                                if(grant.lan || reason.contains("结束") || reason.contains("离线"))throw e
                                if(link===grant)note=reason
                            }
                        }
                    }
                }
            }catch(e:CancellationException){throw e}
            catch(e:Exception){if(link===grant){
                close()
                note=if(grant.lan && grant.peer.isNotEmpty())"连接中断，正在尝试恢复…" else e.explain()
            }}
        }
    }
    fun send(action:String,value:String="",pos:Long=0,title:String=""){
        if(link?.valid()==true)presses?.trySend(RemotePress(action,value,pos,title,Api.login))
    }
}
