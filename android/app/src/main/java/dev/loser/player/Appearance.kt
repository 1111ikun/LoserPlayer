package dev.loser.player

import android.app.Activity
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.*
import androidx.core.view.WindowCompat

internal enum class Appearance(val label:String) {
    System("跟随系统"), Day("浅色"), Night("深色");
    fun isDark(systemDark:Boolean) = when(this) {
        System -> systemDark
        Day -> false
        Night -> true
    }
    companion object {
        fun from(value:String?) = entries.firstOrNull { it.name==value } ?: System
    }
}

// The brand color is used on media, never as small text against white.
internal val Neon=Color(0xffc1f86a)
internal val Carbon=Color(0xff101309)
private val night=darkColorScheme(
    primary=Neon,onPrimary=Carbon,primaryContainer=Color(0xff29341e),onPrimaryContainer=Neon,
    secondary=Neon,background=Color(0xff0d0e11),surface=Color(0xff0d0e11),
    onBackground=Color(0xfff8f9fa),onSurface=Color(0xfff8f9fa),
    surfaceVariant=Color(0xff202226),onSurfaceVariant=Color(0xffb0b3ba),
    surfaceContainerHigh=Color(0xff1c1e22),surfaceContainer=Color(0xff17181c),
    outline=Color(0xff6f7279),outlineVariant=Color(0xff323338)
)
private val day=lightColorScheme(
    primary=Color(0xff416509),onPrimary=Color.White,primaryContainer=Color(0xffdff5bd),
    onPrimaryContainer=Color(0xff304a0e),secondary=Color(0xff436408),
    background=Color(0xfff6f7f9),surface=Color(0xfff6f7f9),
    onBackground=Color(0xff15171b),onSurface=Color(0xff15171b),
    surfaceVariant=Color(0xffe9ebef),onSurfaceVariant=Color(0xff575d68),
    surfaceContainerHigh=Color.White,surfaceContainer=Color.White,
    outline=Color(0xff777b83),outlineVariant=Color(0xffd4d8df)
)
internal val Bg:Color @Composable get()=MaterialTheme.colorScheme.background
internal val TextInk:Color @Composable get()=MaterialTheme.colorScheme.onSurface
internal val Gray:Color @Composable get()=MaterialTheme.colorScheme.onSurfaceVariant
internal val Panel:Color @Composable get()=MaterialTheme.colorScheme.surfaceVariant
internal val Lime:Color @Composable get()=MaterialTheme.colorScheme.primary
internal val Selection:Color @Composable get()=MaterialTheme.colorScheme.primaryContainer
internal val Warning:Color @Composable get()=if(Bg==night.background)Color(0xffffcf91) else Color(0xff914200)
private val LocalAppearance=compositionLocalOf<MutableState<Appearance>>{error("No app theme")}

@Composable internal fun Theme(playback:Boolean=false,body:@Composable ()->Unit){
    val context=LocalContext.current
    val preference=remember(context){mutableStateOf(Appearance.from(context.preferences.getString("appearance",null)))}
    // Always keep transport and subtitle overlays readable against video.
    val dark=playback || preference.value.isDark(isSystemInDarkTheme())
    if(!tv && !playback && context is Activity)SideEffect{
        WindowCompat.getInsetsController(context.window,context.window.decorView).run{
            isAppearanceLightStatusBars=!dark
            isAppearanceLightNavigationBars=!dark
        }
    }
    val scheme=if(dark)night else day
    MaterialTheme(colorScheme=scheme){
        CompositionLocalProvider(LocalAppearance provides preference,LocalContentColor provides scheme.onSurface,content=body)
    }
}

@Composable internal fun AppearancePicker(){
    val context=LocalContext.current
    val choice=LocalAppearance.current
    Column(Modifier.fillMaxWidth(),verticalArrangement=Arrangement.spacedBy(10.dp)){
        Text("外观",fontWeight=FontWeight.Bold,fontSize=17.sp)
        Row(Modifier.widthIn(max=470.dp).fillMaxWidth().background(Panel,CircleShape).padding(4.dp),
            horizontalArrangement=Arrangement.spacedBy(3.dp)){
            Appearance.entries.forEach { mode ->
                val active=mode==choice.value
                Box(Modifier.weight(if(mode==Appearance.System)1.42f else 1f).heightIn(min=44.dp)
                    .action(active,CircleShape,Color.Transparent){
                        choice.value=mode
                        context.preferences.edit().putString("appearance",mode.name).apply()
                    },contentAlignment=Alignment.Center){
                    Text(mode.label,fontWeight=FontWeight.SemiBold,color=if(active)Lime else TextInk,fontSize=14.sp)
                }
            }
        }
    }
}
