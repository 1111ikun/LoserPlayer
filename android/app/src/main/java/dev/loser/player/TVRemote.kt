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
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.BufferOverflow
import kotlinx.coroutines.channels.Channel

internal data class TVLink(
    val code:String, val owner:Long, val name:String="", val lan:Boolean=false
){
    suspend fun call(op:String,action:String="",value:String="",pos:Long=0)=
        if(!lan && !tv && op=="leave")json()
        else Api.call(if(lan)"lan-remote" else if(tv)"emby-receiver" else "emby-remote",
            "Kind" to op,"ID" to code,"LoginID" to owner,"Event" to action,"Text" to value,"Position" to pos)
}

private data class RemotePress(val key:String,val text:String,val pos:Long,val at:Long=SystemClock.elapsedRealtime())
private class RemoteFocus(val prepare:()->Unit,val move:(FocusDirection)->Boolean)
private val focusHosts=mutableMapOf<ComponentActivity,RemoteFocus>()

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
    Box(Modifier.fillMaxSize().onFocusChanged{hasChild=it.hasFocus}.focusGroup()){content()}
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
    val dialog=if(activity.hasWindowFocus())null else {
        if(android.os.Build.VERSION.SDK_INT<29)return
        android.view.inspector.WindowInspector.getGlobalWindowViews().lastOrNull{
            it.hasWindowFocus() && it.applicationWindowToken==activity.window.decorView.applicationWindowToken
        }?:return
    }
    if(action=="back" && dialog==null){activity.onBackPressedDispatcher.onBackPressed();return}
    val host=if(dialog==null)focusHosts[activity] else null
    host?.prepare?.invoke()
    if(dialog!=null && !dialog.hasFocus())dialog.requestFocusFromTouch()
    val time=SystemClock.uptimeMillis()
    fun press(edge:Int):Boolean{
        val event=KeyEvent(time,SystemClock.uptimeMillis(),edge,key,0,0,
            KeyCharacterMap.VIRTUAL_KEYBOARD,0,0,InputDevice.SOURCE_DPAD)
        return dialog?.dispatchKeyEvent(event)?:activity.dispatchKeyEvent(event)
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
    var note by mutableStateOf("")
    private var receiver:Job?=null
    private var presses:Channel<RemotePress>?=null
    var main:MainActivity?=null
    var player:PlayerActivity?=null
    fun close(){
        val current=link
        link=null
        presses?.cancel()
        presses=null
        receiver?.cancel()
        receiver=null
        note=""
        if(current!=null)appScope.launch{runCatching{current.call("leave")}}
    }
    fun connect(grant:TVLink){
        close()
        if(grant.owner!=Api.login){appScope.launch{runCatching{grant.call("leave")}};return}
        link=grant
        val queue=Channel<RemotePress>(4,BufferOverflow.DROP_OLDEST)
        presses=queue
        receiver=appScope.launch(Dispatchers.Main.immediate){
            try{
                if(tv){
                    while(isActive && grant===link && grant.owner==Api.login){
                        val msg=grant.call("receive")
                        if(grant!==link || grant.owner!=Api.login)break
                        val action=msg.s("Action")
                        if(action.isEmpty())continue
                        val window=player?:main?:continue
                        when(action){
                            "play","search"->if(window.hasWindowFocus()){
                                if(player!=null)player?.remoteAction(msg) else main?.remoteAction(msg)
                            }
                            "pause","resume","toggle","seek","seekTo","stop"->player?.remoteAction(msg)
                            else->deliverKey(window,action)
                        }
                    }
                }else coroutineScope{
                    if(grant.lan)launch{while(isActive)grant.call("watch")}
                    for(press in queue){
                        if(grant!==link || grant.owner!=Api.login)break
                        if(SystemClock.elapsedRealtime()-press.at>550)continue
                        try{
                            grant.call("send",press.key,press.text,press.pos)
                            if(link===grant)note=""
                        }catch(e:CancellationException){throw e}
                        catch(e:Exception){
                            val reason=e.explain()
                            if(grant.lan || reason.contains("结束") || reason.contains("离线"))throw e
                            if(link===grant)note=reason
                        }
                    }
                }
            }catch(e:CancellationException){throw e}
            catch(e:Exception){if(link===grant){close();note=e.explain()}}
        }
    }
    fun send(action:String,value:String="",pos:Long=0){
        if(link?.owner==Api.login)presses?.trySend(RemotePress(action,value,pos))
    }
}
