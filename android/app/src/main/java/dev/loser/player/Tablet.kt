package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.*
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.*

internal enum class PadLayout { Compact, Rail, Split }
internal fun padLayout(isPad:Boolean, width:Int):PadLayout = when {
    !isPad || width<600 -> PadLayout.Compact
    width<840 -> PadLayout.Rail
    else -> PadLayout.Split
}
internal val currentPad:PadLayout
    @Composable get() = padLayout(pad,LocalConfiguration.current.screenWidthDp)

@Composable internal fun PadWelcome(){
    Column(Modifier.fillMaxWidth().padding(end=28.dp).background(Brush.linearGradient(
        listOf(Selection,Panel,Bg)),RoundedCornerShape(26.dp))
        .padding(30.dp),verticalArrangement=Arrangement.spacedBy(22.dp)){
        Brand()
        val green=Lime
        Canvas(Modifier.fillMaxWidth().height(205.dp)){
            val r=minOf(size.width*.26f,size.height*.39f)
            for(i in 1..4)drawCircle(green.copy(alpha=.23f-i*.035f),r*(1f+i*.16f),style=Stroke(1.dp.toPx()))
            drawCircle(Brush.linearGradient(listOf(green,Color(0xff56c4aa)),
                center-Offset(0f,r),center+Offset(0f,r)),r)
            drawPath(Path().apply {
                moveTo(center.x-r*.25f,center.y-r*.45f)
                lineTo(center.x+r*.49f,center.y)
                lineTo(center.x-r*.25f,center.y+r*.45f)
                close()
            },Color(0xff132a2d))
        }
        Text("好戏，即刻开场。",fontSize=29.sp,lineHeight=36.sp,fontWeight=FontWeight.Bold)
    }
}

@Composable internal fun PadRail(nav:List<Triple<String,String,ImageVector>>,active:String,select:(String,String)->Unit){
    Column(Modifier.width(76.dp).fillMaxHeight().background(MaterialTheme.colorScheme.surfaceContainer)
        .verticalScroll(rememberScrollState()).padding(vertical=18.dp,horizontal=10.dp),
        horizontalAlignment=Alignment.CenterHorizontally,verticalArrangement=Arrangement.spacedBy(9.dp)){
        Image(painterResource(R.drawable.launcher),"Loser Player",Modifier.size(37.dp))
        Spacer(Modifier.height(12.dp))
        nav.forEach{(kind,title,icon)->
            val on=kind==active
            Column(Modifier.fillMaxWidth().action(on,color=Color.Transparent){select(kind,title)}
                .padding(vertical=12.dp),horizontalAlignment=Alignment.CenterHorizontally,
                verticalArrangement=Arrangement.spacedBy(5.dp)){
                Icon(icon,null,tint=if(on)Lime else Gray,modifier=Modifier.size(24.dp))
                Text(title,color=if(on)Lime else Gray,fontSize=13.sp,fontWeight=FontWeight.SemiBold)
            }
        }
    }
}
