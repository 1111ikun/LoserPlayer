package dev.loser.player

import android.content.Context
import android.content.res.Configuration
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.focus.*
import androidx.compose.ui.platform.*
import androidx.compose.ui.unit.*
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.delay
import kotlin.math.roundToInt

internal const val TV_SCALE_KEY="tvPageScale"

// Keep enough logical space for the TV navigation and action rows, even
// on boxes which already advertise a large system display density.
internal fun tvScale(value:Int,width:Int,height:Int):Int {
    if(value !in 85..120 || value%5!=0)return 100
    val maxPercent=minOf(120,width*100/800,height*100/450).coerceAtLeast(100)
    return value.coerceAtMost(maxPercent/5*5)
}

internal class TvDisplayState(private val context:Context){
    var saved by mutableIntStateOf(context.preferences.getInt(TV_SCALE_KEY,100))
        private set
    var preview by mutableStateOf<Int?>(null)
    fun save(percent:Int){
        saved=percent
        preview=null
        context.preferences.edit().putInt(TV_SCALE_KEY,percent).apply()
    }
}

private val LocalScale=staticCompositionLocalOf<TvDisplayState?>{null}
private val LocalBaseDensity=staticCompositionLocalOf<Density?>{null}
private val LocalBaseScreen=staticCompositionLocalOf<Configuration?>{null}

// This provider wraps the library only. PlayerActivity, its video surface,
// subtitle renderer and playback controls keep their original density.
@Composable internal fun TVBrowserDisplay(state:TvDisplayState,content:@Composable ()->Unit){
    val base=LocalDensity.current
    val screen=LocalConfiguration.current
    val percent=tvScale(state.preview?:state.saved,screen.screenWidthDp,screen.screenHeightDp)
    val density=remember(base,percent){Density(base.density*percent/100f,base.fontScale)}
    val logical=remember(screen,percent){Configuration(screen).apply{
        screenWidthDp=(screen.screenWidthDp*100f/percent).roundToInt()
        screenHeightDp=(screen.screenHeightDp*100f/percent).roundToInt()
    }}
    CompositionLocalProvider(LocalScale provides state,LocalBaseDensity provides base,
        LocalBaseScreen provides screen,LocalDensity provides density,LocalConfiguration provides logical,content=content)
}

@Composable internal fun TvZoomOption(){
    val state=LocalScale.current?:return
    val base=LocalBaseDensity.current?:return
    val screen=LocalBaseScreen.current?:return
    fun safe(value:Int)=tvScale(value,screen.screenWidthDp,screen.screenHeightDp)
    val value=safe(state.preview?:state.saved)
    val max=safe(120)
    var open by remember{mutableStateOf(false)}
    val launch=remember{FocusRequester()}
    Row(Modifier.fillMaxWidth().focusRequester(launch).action{open=true}.padding(horizontal=17.dp,vertical=15.dp),
        horizontalArrangement=Arrangement.SpaceBetween){
        Text("页面缩放")
        Text("$value%    ›",color=Lime)
    }
    if(!open)return
    fun close(){
        state.preview=null
        open=false
        runCatching{launch.requestFocus()}
    }
    DisposableEffect(state){onDispose{state.preview=null}}
    var seconds by remember{mutableIntStateOf(15)}
    LaunchedEffect(state.preview){
        if(state.preview==null)return@LaunchedEffect
        seconds=15
        while(seconds>0){delay(1000);seconds--}
        close()
    }
    // The recovery controls must never shrink or enlarge with the preview.
    CompositionLocalProvider(LocalDensity provides base,LocalConfiguration provides screen){
        RemoteDialog(onDismissRequest={close()},properties=DialogProperties(usePlatformDefaultWidth=false)){
            val reset=remember{FocusRequester()}
            LaunchedEffect(Unit){withFrameNanos{};runCatching{reset.requestFocus()}}
            Surface(Modifier.padding(16.dp).widthIn(max=510.dp).fillMaxWidth(),color=Bg,shape=Shape){
                Column(Modifier.verticalScroll(rememberScrollState()).padding(22.dp),
                    verticalArrangement=Arrangement.spacedBy(12.dp),horizontalAlignment=Alignment.CenterHorizontally){
                    Heading("页面缩放   $value%")
                    Hint("只调整浏览页面。长按电视菜单键可恢复默认大小。")
                    Row(verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(10.dp)){
                        Pill("缩小"){if(value>85)state.preview=safe(value-5)}
                        Pill("恢复 100%",modifier=Modifier.focusRequester(reset)){state.save(100);close()}
                        Pill("放大"){if(value<max)state.preview=safe(value+5)}
                    }
                    Hint(if(state.preview==null)"可调范围 85% – $max%" else "预览中，$seconds 秒后自动还原")
                    Row(horizontalArrangement=Arrangement.spacedBy(10.dp)){
                        Pill("取消"){close()}
                        Lead("保留 $value%"){state.save(value);close()}
                    }
                }
            }
        }
    }
}
