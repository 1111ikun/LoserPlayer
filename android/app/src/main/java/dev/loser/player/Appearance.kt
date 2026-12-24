package dev.loser.player

import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.graphics.Color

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
internal val Bg:Color @Composable get()=MaterialTheme.colorScheme.background
internal val TextInk:Color @Composable get()=MaterialTheme.colorScheme.onSurface
internal val Gray:Color @Composable get()=MaterialTheme.colorScheme.onSurfaceVariant
internal val Panel:Color @Composable get()=MaterialTheme.colorScheme.surfaceVariant
internal val Lime:Color @Composable get()=MaterialTheme.colorScheme.primary
internal val Selection:Color @Composable get()=MaterialTheme.colorScheme.primaryContainer
internal val Warning = Color(0xffffcf91)

@Composable internal fun Theme(body:@Composable ()->Unit){
    MaterialTheme(colorScheme=night){
        CompositionLocalProvider(LocalContentColor provides night.onSurface,content=body)
    }
}
