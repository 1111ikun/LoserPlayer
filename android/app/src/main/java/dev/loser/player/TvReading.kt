package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.foundation.layout.*
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.input.key.*
import androidx.compose.ui.unit.*
import kotlinx.coroutines.launch

// Read-only content is otherwise skipped by spatial D-pad navigation.
// Keep these targets off touch layouts and out of actionable rows.
@Composable internal fun Modifier.tvReading():Modifier {
    if(!tv)return this
    var focused by remember{mutableStateOf(false)}
    return onFocusChanged{focused=it.isFocused}
        .border(2.dp,if(focused)Lime else androidx.compose.ui.graphics.Color.Transparent,Shape)
        .focusable()
}

@Composable internal fun ReadingHint(text:String){
    if(!tv){Hint(text);return}
    if(text.isNotEmpty())Text(text,Modifier.fillMaxWidth().tvReading().padding(9.dp,6.dp),
        color=Gray,fontSize=14.sp,lineHeight=21.sp)
}

@Composable internal fun TvReadingPane(text:String,modifier:Modifier){
    val scroll=rememberScrollState()
    val scope=rememberCoroutineScope()
    LaunchedEffect(text){scroll.scrollTo(0)}
    Column(modifier.onPreviewKeyEvent{event->
        if(event.type!=KeyEventType.KeyDown)return@onPreviewKeyEvent false
        val direction=when{
            event.key==Key.DirectionUp && scroll.canScrollBackward->-1
            event.key==Key.DirectionDown && scroll.canScrollForward->1
            else->return@onPreviewKeyEvent false
        }
        scope.launch{scroll.scrollBy(direction*scroll.viewportSize*.55f)}
        true
    }.tvReading().background(Tile,Shape).padding(14.dp,10.dp)){
        if(scroll.maxValue>0)Text(when{
            !scroll.canScrollBackward->"↓  向下阅读"
            !scroll.canScrollForward->"↑  已到底部"
            else->"↑ ↓  滚动查看"
        },color=Lime,fontSize=12.sp)
        Text(text,Modifier.fillMaxWidth().verticalScroll(scroll),color=TextInk,fontSize=14.sp,lineHeight=22.sp)
    }
}
