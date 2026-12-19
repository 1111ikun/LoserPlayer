package dev.loser.player

import android.app.Activity
import android.media.AudioManager
import android.os.Build
import android.provider.Settings
import androidx.compose.foundation.background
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

private data class SliderFeedback(val label:String,val fraction:Float)

internal fun slideLevel(initial:Float,deltaY:Float,height:Int)=
    (initial-deltaY/(height.coerceAtLeast(1)*.72f)).coerceIn(0f,1f)

private fun Activity.currentBrightness():Float{
    val level=window.attributes.screenBrightness
    if(level>=0)return level
    return (Settings.System.getInt(contentResolver,Settings.System.SCREEN_BRIGHTNESS,128)/255f).coerceIn(0f,1f)
}

@Composable internal fun BoxScope.PlaybackGestures(activity:Activity,mixer:AudioManager,enabled:Boolean,tap:()->Unit){
    var feedback by remember{mutableStateOf<SliderFeedback?>(null)}
    var sliding by remember{mutableStateOf(false)}
    LaunchedEffect(sliding,feedback){
        if(!sliding){delay(720);feedback=null}
    }
    // The layer is below the transport controls and the seek bar. A drag
    // consumes the tap only after the initial movement is clearly vertical.
    val gesture=if(!enabled)Modifier else Modifier.pointerInput(activity,mixer){
        val stream=AudioManager.STREAM_MUSIC
        try{
            awaitEachGesture {
                val start=awaitFirstDown(requireUnconsumed=false)
                if(size.width<=size.height)return@awaitEachGesture
                val left=start.position.x<size.width/2f
                var initial=0f
                var min=0
                var max=1
                var step=-1
                var locked=false
                while(true){
                    val event=awaitPointerEvent()
                    val pointer=event.changes.singleOrNull{it.id==start.id}?:break
                    if(!pointer.pressed || event.changes.size!=1)break
                    val move=pointer.position-start.position
                    if(!sliding){
                        if(abs(move.x)<viewConfiguration.touchSlop && abs(move.y)<viewConfiguration.touchSlop)continue
                        if(abs(move.y)<=abs(move.x)*1.15f)break
                        sliding=true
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
    Box(Modifier.matchParentSize().focusProperties{canFocus=false}.then(gesture).clickable(onClick=tap))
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

