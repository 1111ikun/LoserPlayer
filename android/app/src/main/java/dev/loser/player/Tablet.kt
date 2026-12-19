package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowLeft
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.*
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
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
        listOf(Color(0xff183932),Color(0xff11232b),Color(0xff0e1d22))),RoundedCornerShape(26.dp))
        .padding(30.dp),verticalArrangement=Arrangement.spacedBy(22.dp)){
        Brand()
        Canvas(Modifier.fillMaxWidth().height(205.dp)){
            val r=minOf(size.width*.26f,size.height*.39f)
            for(i in 1..4)drawCircle(Lime.copy(alpha=.23f-i*.035f),r*(1f+i*.16f),style=Stroke(1.dp.toPx()))
            drawCircle(Brush.linearGradient(listOf(Lime,Color(0xff56c4aa)),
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
    Column(Modifier.width(86.dp).fillMaxHeight().background(Color(0xff101923))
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

@Composable internal fun PadBanner(r:Router,slide:Json,current:Int,count:Int,move:(Int)->Unit) {
    val expanded=currentPad==PadLayout.Split
    val base=Color(0xff152932)
    Box(Modifier.fillMaxWidth().padding(start=Inset,end=Inset,top=16.dp)
        .height(if(expanded)278.dp else 245.dp).action(color=base){r.open(slide)}){
        Box(Modifier.align(Alignment.CenterEnd).fillMaxHeight().fillMaxWidth(if(expanded).67f else .75f)){
            Poster(slide,true,true,Modifier.fillMaxSize())
            Box(Modifier.matchParentSize().background(Brush.horizontalGradient(
                0f to base,.4f to base.copy(alpha=.36f),1f to Color.Transparent)))
        }
        Column(Modifier.fillMaxHeight().fillMaxWidth(if(expanded).54f else .72f)
            .padding(if(expanded)26.dp else 18.dp),verticalArrangement=Arrangement.Center){
            Text("最近添加",color=Lime,fontWeight=FontWeight.Bold,fontSize=14.sp)
            Spacer(Modifier.height(7.dp))
            Text(slide.display(),fontSize=if(expanded)30.sp else 24.sp,lineHeight=34.sp,
                fontWeight=FontWeight.Bold,maxLines=2,overflow=TextOverflow.Ellipsis)
            val meta=slide.metadata()
            if(meta.isNotBlank())Text(meta,color=Color(0xffd1e0e1),maxLines=1,fontSize=14.sp,overflow=TextOverflow.Ellipsis)
            if(expanded && slide.s("Overview").isNotBlank()){
                Spacer(Modifier.height(6.dp))
                Text(slide.s("Overview"),color=Gray,maxLines=2,fontSize=14.sp,lineHeight=20.sp,overflow=TextOverflow.Ellipsis)
            }
            Spacer(Modifier.height(18.dp))
            Lead("查看详情"){r.open(slide)}
        }
        if(count>1)Row(Modifier.align(Alignment.BottomEnd).padding(14.dp),
            horizontalArrangement=Arrangement.spacedBy(9.dp),verticalAlignment=Alignment.CenterVertically){
            Text("${current+1} / $count",Modifier.background(Bg.copy(alpha=.72f),CircleShape)
                .padding(horizontal=12.dp,vertical=6.dp),fontSize=13.sp)
            for(dir in listOf(-1,1)){
                Box(Modifier.size(46.dp).action(shape=CircleShape,color=Bg.copy(alpha=.76f)){move(dir)},contentAlignment=Alignment.Center){
                    Icon(if(dir<0)Icons.AutoMirrored.Filled.KeyboardArrowLeft else Icons.AutoMirrored.Filled.KeyboardArrowRight,
                        if(dir<0)"上一张" else "下一张")
                }
            }
        }
    }
}

@Composable internal fun PadDetailSidebar(item:Json,showText:()->Unit){
    val wide=item.s("Type")=="Episode"
    Column(Modifier.fillMaxHeight().fillMaxWidth(.31f).widthIn(max=400.dp)
        .verticalScroll(rememberScrollState()).padding(start=Inset,end=5.dp,top=6.dp,bottom=22.dp),
        verticalArrangement=Arrangement.spacedBy(12.dp)){
        val request=remember(item,wide){Api.imageRequest(item,wide,false)}
        val bitmap by produceState(request?.let{Api.cached(it)},request){
            value=request?.let{runCatching{Api.poster(it)}.getOrNull()}
        }
        val picture=bitmap
        val frame=Modifier.fillMaxWidth().clip(RoundedCornerShape(16.dp))
        if(picture==null)Box(frame.aspectRatio(if(wide)16/9f else 2/3f).background(Panel))
        else Image(picture.asImageBitmap(),item.display(),frame.aspectRatio(
            (picture.width.toFloat()/picture.height).coerceIn(.55f,2.4f)))
        Text(item.display(),fontSize=24.sp,lineHeight=30.sp,fontWeight=FontWeight.Bold)
        Hint(item.metadata())
        val overview=item.s("Overview")
        if(overview.isNotBlank()){
            Text(overview,Modifier.action(color=Color.Transparent,run=showText),maxLines=5,
                overflow=TextOverflow.Ellipsis,fontSize=15.sp,lineHeight=23.sp,color=Gray)
            Text("完整简介",Modifier.clickable(onClick=showText).padding(vertical=8.dp),color=Lime,fontSize=14.sp)
        }
    }
}
