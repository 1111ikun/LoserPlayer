package dev.loser.player

import android.content.Context
import android.content.SharedPreferences
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

private val inkLabels=listOf("原色","白色","明黄","浅青","浅绿")
private val inkValues=listOf("#FFFFFF","#FFFFFF","#FFE066","#83E9FF","#AAFFBB")
private val shadeLabels=listOf("默认","透明","半透黑","深黑","纯黑")
private val shadeValues=listOf("#00000000","#00000000","#80000000","#BF000000","#FF000000")

internal data class CaptionStyle(val scale:Int=100,val ink:Int=0,val shade:Int=0){
    val foreground get()=inkValues[ink]
    val background get()=shadeValues[shade]
    val custom get()=ink!=0 || shade!=0
    val override get()=when{custom->"force";scale!=100->"scale";else->"no"}
    fun save(context:Context){
        context.preferences.edit().putInt("caption.scale",scale).putInt("caption.ink",ink)
            .putInt("caption.shade",shade).apply()
    }
    companion object{
        fun read(p:SharedPreferences)=CaptionStyle(
            p.getInt("caption.scale",100).takeIf{it in 60..200 && it%10==0}?:100,
            p.getInt("caption.ink",0).takeIf{it in inkValues.indices}?:0,
            p.getInt("caption.shade",0).takeIf{it in shadeValues.indices}?:0)
    }
}

@Composable internal fun CaptionControls(applyLive:(CaptionStyle)->Unit={}){
    val ctx=LocalContext.current
    val prefs=ctx.preferences
    var style by remember(prefs){mutableStateOf(CaptionStyle.read(prefs))}
    DisposableEffect(prefs){
        val listener=SharedPreferences.OnSharedPreferenceChangeListener{p,k->
            if(k?.startsWith("caption.")==true)style=CaptionStyle.read(p)
        }
        prefs.registerOnSharedPreferenceChangeListener(listener)
        onDispose{prefs.unregisterOnSharedPreferenceChangeListener(listener)}
    }
    fun set(next:CaptionStyle){
        if(next==style)return
        style=next
        next.save(ctx)
        applyLive(next)
    }
    Column(verticalArrangement=Arrangement.spacedBy(8.dp)){
        Box(Modifier.fillMaxWidth().tvReading().background(Color(0xff353e49),Shape).padding(8.dp),contentAlignment=androidx.compose.ui.Alignment.Center){
            Text("字幕预览",Modifier.background(Color(android.graphics.Color.parseColor(style.background))).padding(horizontal=6.dp),
                textAlign=TextAlign.Center,color=Color(android.graphics.Color.parseColor(style.foreground)),fontSize=(style.scale*.17f).sp)
        }
        Strip{
            Pill("－"){set(style.copy(scale=(style.scale-10).coerceAtLeast(60)))}
            Text("${style.scale}%",color=Lime,modifier=Modifier.align(androidx.compose.ui.Alignment.CenterVertically))
            Pill("＋"){set(style.copy(scale=(style.scale+10).coerceAtMost(200)))}
            Pill("重置"){set(CaptionStyle())}
        }
        Hint("文字颜色")
        Strip{inkLabels.forEachIndexed{i,s->Pill(s,style.ink==i){set(style.copy(ink=i))}}}
        Hint("字幕背景")
        Strip{shadeLabels.forEachIndexed{i,s->Pill(s,style.shade==i){set(style.copy(shade=i))}}}
        ReadingHint("自动保存到本机。硬字幕无法调整，图形字幕和内嵌特效可能保留原样。")
    }
}
