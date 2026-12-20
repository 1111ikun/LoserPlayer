package dev.loser.player

import android.app.Activity
import android.media.AudioManager
import android.os.Build
import android.provider.Settings
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.*
import androidx.compose.ui.zIndex
import kotlinx.coroutines.delay
import kotlin.math.abs
import kotlin.math.roundToInt

internal fun swipeTarget(start:Long,total:Long,delta:Float,width:Int):Long {
    val window=minOf(total,180000L)
    return (start+window*(delta/width.coerceAtLeast(1))).toLong().coerceIn(0L,(total-1L).coerceAtLeast(0L))
}
internal fun tapDirection(x:Float,width:Int)=when{
    x<width/3f->-1
    x>width*2/3f->1
    else->0
}
private data class SliderFeedback(val label:String,val fraction:Float)

internal fun slideLevel(initial:Float,deltaY:Float,height:Int)=
    (initial-deltaY/(height.coerceAtLeast(1)*.72f)).coerceIn(0f,1f)

private fun Activity.currentBrightness():Float{
    val level=window.attributes.screenBrightness
    if(level>=0)return level
    return (Settings.System.getInt(contentResolver,Settings.System.SCREEN_BRIGHTNESS,128)/255f).coerceIn(0f,1f)
}

@Composable internal fun BoxScope.PlaybackGestures(activity:Activity,mixer:AudioManager,enabled:Boolean,
    playhead:()->Pair<Long,Long>,seek:(Long)->Unit,skip:(Int)->Unit,boost:(Boolean)->Unit,
    zoom:(Boolean)->Unit,tap:()->Unit){
    val transport by rememberUpdatedState(playhead)
    val onSeek by rememberUpdatedState(seek)
    val onSkip by rememberUpdatedState(skip)
    val onSpeed by rememberUpdatedState(boost)
    val onZoom by rememberUpdatedState(zoom)
    val onTap by rememberUpdatedState(tap)
    var feedback by remember{mutableStateOf<SliderFeedback?>(null)}
    var sliding by remember{mutableStateOf(false)}
    LaunchedEffect(sliding,feedback){
        if(!sliding){delay(720);feedback=null}
    }
    // Below the controls so the seek bar keeps its own gestures. Classify
    // the first deliberate movement before the tap/hold recognizer sees it.
    val gesture=if(!enabled)Modifier else Modifier.pointerInput(activity,mixer){
        val stream=AudioManager.STREAM_MUSIC
        try{
            awaitEachGesture {
                val start=awaitFirstDown(requireUnconsumed=false)
                var axis=0
                val (from,total)=transport()
                var target=from
                var factor=1f
                var pinched=false
                val left=start.position.x<size.width/2f
                var initial=0f
                var min=0
                var max=1
                var step=-1
                var initialized=false
                var locked=false
                while(true){
                    val event=awaitPointerEvent(PointerEventPass.Initial)
                    if(event.changes.size>1 || axis==3){
                        axis=3
                        factor*=event.calculateZoom()
                        event.changes.forEach{it.consume()}
                        if(!pinched && (factor>1.12f || factor<.88f)){
                            pinched=true
                            onZoom(factor>1f)
                        }
                        if(event.changes.none{it.pressed})break
                        continue
                    }
                    val pointer=event.changes.singleOrNull{it.id==start.id}?:break
                    if(pointer.isConsumed)break
                    if(!pointer.pressed){
                        if(axis==1){pointer.consume();onSeek(target)}
                        break
                    }
                    val move=pointer.position-start.position
                    if(axis==0){
                        if(abs(move.x)<viewConfiguration.touchSlop && abs(move.y)<viewConfiguration.touchSlop)continue
                        axis=if(abs(move.x)>abs(move.y))1 else 2
                        sliding=true
                    }
                    if(axis==1){
                        pointer.consume()
                        if(total>0){
                            target=swipeTarget(from,total,move.x,size.width)
                            feedback=SliderFeedback(duration(target)+" / "+duration(total),target.toFloat()/total)
                        }
                        continue
                    }
                    if(!initialized){
                        initialized=true
                        if(left)initial=activity.currentBrightness() else {
                            if(Build.VERSION.SDK_INT>=28)min=mixer.getStreamMinVolume(stream)
                            max=mixer.getStreamMaxVolume(stream)
                            locked=mixer.isVolumeFixed || max<=min
                            step=mixer.getStreamVolume(stream)
                            initial=(step-min).toFloat()/(max-min).coerceAtLeast(1)
                        }
                    }
                    pointer.consume()
                    val fraction=slideLevel(initial,move.y,size.height)
                    if(left){
                        val brightness=fraction.coerceAtLeast(.02f)
                        activity.window.attributes=activity.window.attributes.apply{screenBrightness=brightness}
                        feedback=SliderFeedback("亮度",brightness)
                    }else{
                        val volume=min+((max-min)*fraction).roundToInt()
                        if(!locked && volume!=step){
                            try {
                                mixer.setStreamVolume(stream,volume,0)
                                step=mixer.getStreamVolume(stream)
                            }catch(_:SecurityException){locked=true}
                        }
                        feedback=SliderFeedback(if(locked)"音量受系统限制" else "媒体音量",
                            ((step-min).toFloat()/(max-min).coerceAtLeast(1)).coerceIn(0f,1f))
                    }
                }
                sliding=false
            }
        }finally{sliding=false}
    }
    val taps=if(!enabled)Modifier.clickable(onClick=tap) else Modifier.pointerInput(activity){
        detectTapGestures(onLongPress={onSpeed(true)},onTap={onTap()},
            onDoubleTap={onSkip(tapDirection(it.x,size.width))},
            onPress={try{tryAwaitRelease()}finally{onSpeed(false)}})
    }
    Box(Modifier.matchParentSize().focusProperties{canFocus=false}.then(gesture).then(taps))
    feedback?.let{hint->
        Column(Modifier.align(Alignment.Center).zIndex(2f).width(206.dp)
            .background(Color(0xe6141d25),RoundedCornerShape(18.dp)).padding(horizontal=20.dp,vertical=15.dp),
            verticalArrangement=Arrangement.spacedBy(12.dp)){
            Row(Modifier.fillMaxWidth(),horizontalArrangement=Arrangement.SpaceBetween){
                Text(hint.label,fontWeight=FontWeight.Medium,fontSize=15.sp)
                Text("${(100*hint.fraction).roundToInt()}%",color=Lime,fontWeight=FontWeight.Bold,fontSize=15.sp)
            }
            Box(Modifier.fillMaxWidth().height(5.dp).background(Color(0x47ffffff),Shape)){
                Box(Modifier.fillMaxHeight().fillMaxWidth(hint.fraction).background(Lime,Shape))
            }
        }
    }
}

