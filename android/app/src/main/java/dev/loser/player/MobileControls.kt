package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.gestures.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.*
import androidx.compose.ui.graphics.*
import androidx.compose.ui.graphics.drawscope.*
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import java.util.Locale

private val Ice=Color(0xffb8d9f5)
private val Shade=Color(0xde060b12)

private fun DrawScope.symbol(name:String,tint:Color) {
    val pen=Stroke(1.8f,cap=StrokeCap.Round,join=StrokeJoin.Round)
    fun line(x:Float,y:Float,u:Float,v:Float)=drawLine(tint,Offset(x,y),Offset(u,v),pen.width,StrokeCap.Round)
    fun rect(x:Float,y:Float,w:Float,h:Float,r:Float=2.3f)=drawRoundRect(tint,Offset(x,y),Size(w,h),CornerRadius(r),style=pen)
    fun stroke(vararg points:Int){
        for(i in 2 until points.size step 2)line(points[i-2].toFloat(),points[i-1].toFloat(),points[i].toFloat(),points[i+1].toFloat())
    }
    when(name){
        "返回"->stroke(15,4,7,12,15,20)
        "播放"->drawPath(Path().apply{moveTo(7f,3f);lineTo(21f,12f);lineTo(7f,21f);close()},tint)
        "暂停"->for(x in listOf(5f,14.4f))drawRoundRect(tint,Offset(x,4f),Size(4.6f,16f),CornerRadius(1.5f))
        "后退","快进"->scale(if(name=="后退")1f else -1f,1f,Offset(12f,12f)){
            drawArc(tint,204f,293f,false,Offset(3f,3f),Size(18f,18f),style=Stroke(1.5f,cap=StrokeCap.Round))
            stroke(4,4,4,9,8,8)
        }
        "音轨"->listOf(5,11,19,12,6).forEachIndexed{i,h->line(3f+i*4.5f,12-h/2f,3f+i*4.5f,12+h/2f)}
        "字幕"->{rect(2f,4f,20f,16f,3f);stroke(6,11,9,11);stroke(13,11,18,11);stroke(6,15,14,15);stroke(17,15,18,15)}
        "弹幕"->{rect(2f,4f,20f,16f,3f);line(6f,9f,13f,9f);line(16f,9f,18f,9f);line(9f,14f,18f,14f)}
        "倍速"->{drawArc(tint,153f,234f,false,Offset(2f,3f),Size(20f,20f),style=pen);stroke(4,18,20,18);stroke(12,13,17,8);drawCircle(tint,1.7f,Offset(12f,13f))}
        "线路"->{for(i in 0..3)line(4.5f+i*5,19f,4.5f+i*5,16f-i*4);stroke(4,9,10,3,10,6);stroke(7,3,10,3)}
        "内核"->{rect(5f,5f,14f,14f);rect(9f,9f,6f,6f,1f);for(i in listOf(9,15)){stroke(2,i,5,i);stroke(19,i,22,i);stroke(i,2,i,5);stroke(i,19,i,22)}}
        "小窗"->{rect(2f,4f,20f,16f);drawRoundRect(tint,Offset(11f,11f),Size(8f,6f),CornerRadius(1f))}
        "画面"->{rect(2f,4f,20f,16f,3f);stroke(6,11,6,8,10,8);stroke(14,16,18,16,18,13)}
        "章节"->{rect(4f,3f,16f,18f);stroke(8,3,8,12,11,10,14,12,14,3);stroke(8,17,16,17)}
        "版本"->{rect(3f,3f,15f,13f);stroke(7,20,19,20,21,18,21,8)}
        "选集"->for(x in listOf(3f,14f))for(y in listOf(3f,14f))rect(x,y,7f,7f,1.7f)
        "信息"->{drawCircle(tint,9.4f,Offset(12f,12f),style=pen);drawCircle(tint,1.2f,Offset(12f,7.5f));stroke(12,11,12,17)}
    }
}
@Composable private fun Glyph(icon:String,size:Dp=21.dp,tint:Color=Color.White) {
    Canvas(Modifier.size(size)){
        scale(this.size.width/24f,this.size.height/24f,Offset.Zero){symbol(icon,tint)}
    }
}
@Composable private fun Tool(icon:String,label:String=icon,active:Boolean=false,run:()->Unit){
    Row(Modifier.height(46.dp).clip(Shape).clickable(onClick=run).padding(horizontal=9.dp),
        horizontalArrangement=Arrangement.spacedBy(7.dp),verticalAlignment=Alignment.CenterVertically){
        Glyph(icon,tint=if(active)Neon else Color.White)
        Text(label,color=if(active)Neon else Color.White,fontSize=14.sp,fontWeight=FontWeight.Medium,maxLines=1)
    }
}
@Composable private fun Transport(icon:String,step:Long=0,run:()->Unit){
    val main=step==0L
    Box(Modifier.size(if(main)68.dp else 54.dp).clip(CircleShape)
        .background(Color.Black.copy(if(main).27f else .22f))
        .semantics{contentDescription=if(main)icon else icon+step+"秒"}.clickable(onClick=run),
        contentAlignment=Alignment.Center){
        Glyph(icon,if(main)35.dp else 39.dp,Color.White)
        if(!main)Text(step.toString(),Modifier.padding(top=2.dp),fontWeight=FontWeight.SemiBold,fontSize=12.sp)
    }
}

@Composable internal fun PlayedBar(modifier:Modifier,played:Float,buffered:Float,chapters:List<Chapter>,length:Long,drag:Boolean){
    Canvas(modifier){
        val height=(if(drag)7.dp else 4.dp).toPx()
        val y=size.height/2
        fun bar(end:Float,color:Color){
            if(end>0)drawLine(color,Offset(0f,y),Offset(size.width*end.coerceIn(0f,1f),y),height,StrokeCap.Round)
        }
        bar(1f,Color.White.copy(.28f));bar(buffered,Ice.copy(.9f));bar(played,Neon)
        if(length>0 && chapters.size<=120)for(chapter in chapters){
            val x=size.width*chapter.at/length
            if(x>4.dp.toPx() && x<size.width-4.dp.toPx())drawLine(Shade,Offset(x,y-height*.75f),Offset(x,y+height*.75f),2.dp.toPx())
        }
        val thumb=Offset(played.coerceIn(0f,1f)*size.width,y)
        drawCircle(Neon.copy(.23f),if(drag)16.dp.toPx() else 10.dp.toPx(),thumb)
        drawCircle(Neon,if(drag)9.dp.toPx() else 6.dp.toPx(),thumb)
    }
}

@Composable internal fun BoxScope.MobileControls(title:String,format:String,kernel:String,canSwitch:Boolean,
    isSeries:Boolean,multiple:Boolean,allowPip:Boolean,paused:Boolean,loading:Boolean,jump:Long,speed:Float,rate:Long,position:Long,
    length:Long,bufferEnd:Long,chapters:List<Chapter>,danmu:DanmuState,keep:()->Unit,seek:(Long)->Unit,act:(String)->Unit){
    var drag by remember{mutableStateOf<Float?>(null)}
    val played=drag?:(position.toFloat()/length.coerceAtLeast(1)).coerceIn(0f,1f)
    val buffered=bufferEnd.toFloat()/length.coerceAtLeast(1)
    val preview=drag?.let{(length*it).toLong()}?:position
    val latestSeek by rememberUpdatedState(seek)
    val latestKeep by rememberUpdatedState(keep)
    Row(Modifier.align(Alignment.TopCenter).fillMaxWidth().background(Brush.verticalGradient(listOf(Shade,Color.Black.copy(.47f),Color.Transparent)))
        .safeDrawingPadding().padding(start=14.dp,end=20.dp,top=10.dp,bottom=31.dp),verticalAlignment=Alignment.CenterVertically){
        Box(Modifier.size(46.dp).clip(CircleShape).semantics{contentDescription="返回"}.clickable{act("返回")},contentAlignment=Alignment.Center){Glyph("返回",25.dp)}
        Column(Modifier.weight(1f).padding(horizontal=8.dp)){
            Text(title.ifBlank{"正在准备播放"},maxLines=1,overflow=TextOverflow.Ellipsis,fontWeight=FontWeight.SemiBold,fontSize=18.sp)
            Text(listOf(kernel,format).filter{it.isNotBlank()}.joinToString("   ·   "),color=Color.White.copy(.78f),maxLines=1,overflow=TextOverflow.Ellipsis,fontSize=12.sp)
        }
        Text("锁屏",Modifier.clip(Shape).clickable{act("锁屏")}.padding(12.dp),fontSize=14.sp)
        Tool("章节"){act("章节")}
        if(multiple)Tool("版本"){act("版本")}
        if(isSeries)Tool("选集"){act("选集")}
        Tool("信息"){act("信息")}
    }
    if(drag==null && !loading)Row(Modifier.align(Alignment.Center).offset(y=(-9).dp),horizontalArrangement=Arrangement.spacedBy(42.dp),verticalAlignment=Alignment.CenterVertically){
        Transport("后退",jump){act("后退")}
        Transport(if(paused)"播放" else "暂停"){act("暂停")}
        Transport("快进",jump){act("快进")}
    }
    if(drag!=null)Column(Modifier.align(Alignment.Center).background(Shade,Shape).padding(horizontal=24.dp,vertical=10.dp),horizontalAlignment=Alignment.CenterHorizontally){
        Text(duration(preview),color=Neon,fontSize=26.sp,fontWeight=FontWeight.SemiBold)
        Text(chapters.lastOrNull{it.at<=preview}?.let{it.display(chapters.indexOf(it))}?:("共 "+duration(length)),maxLines=1,fontSize=13.sp)
    }
    Column(Modifier.align(Alignment.BottomCenter).fillMaxWidth().background(Brush.verticalGradient(listOf(Color.Transparent,Color.Black.copy(.53f),Shade)))
        .safeDrawingPadding().padding(horizontal=25.dp).padding(top=30.dp,bottom=7.dp)){
        if(length>0){
        Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(8.dp)){
            Text(duration(preview),fontSize=15.sp,fontWeight=FontWeight.SemiBold,color=Neon)
            Text("/  "+duration(length),fontSize=13.sp,color=Color.White.copy(.85f))
            Spacer(Modifier.weight(1f))
            if(rate>0)Text(bytes(rate)+"/s   ",fontSize=12.sp)
            Box(Modifier.size(7.dp).background(Ice,CircleShape))
            Text("已缓冲至 "+duration(bufferEnd),fontSize=12.sp,color=Ice)
        }
        PlayedBar(Modifier.fillMaxWidth().height(34.dp).semantics{
            contentDescription="播放进度"
            progressBarRangeInfo=ProgressBarRangeInfo(played,0f..1f)
            setProgress{latestSeek((it*length).toLong());true}
        }.pointerInput(length){
            if(length<=0)return@pointerInput
            awaitEachGesture{
                val down=awaitFirstDown()
                fun set(x:Float){drag=(x/size.width.coerceAtLeast(1)).coerceIn(0f,1f);latestKeep()}
                down.consume();set(down.position.x)
                try{
                    while(true){
                        val move=awaitPointerEvent().changes.firstOrNull{it.id==down.id}?:break
                        if(move.isConsumed)break
                        set(move.position.x);move.consume()
                        if(!move.pressed){latestSeek(((drag?:0f)*length).toLong());break}
                    }
                }finally{drag=null}
            }
        },played,buffered,chapters,length,drag!=null)
        }
        BoxWithConstraints(Modifier.fillMaxWidth()){
            Row(Modifier.widthIn(min=maxWidth).horizontalScroll(rememberScrollState()),horizontalArrangement=Arrangement.SpaceBetween,verticalAlignment=Alignment.CenterVertically){
                Tool("音轨"){act("音轨")}
                Tool("字幕"){act("字幕")}
                Tool("弹幕",when{danmu.busy && danmu.enabled->"匹配中";danmu.choices.isNotEmpty()->"选弹幕";else->"弹幕"},danmu.enabled){act("弹幕")}
                Tool("倍速",String.format(Locale.ROOT,"%.2f",speed).trimEnd('0').trimEnd('.')+"×"){act("倍速")}
                Tool("画面"){act("画面")}
                Tool("线路"){act("线路")}
                if(canSwitch)Tool("内核","切到 "+if(kernel.startsWith("mpv"))"Exo" else "mpv"){act("内核")}
                if(allowPip)Tool("小窗"){act("小窗")}
            }
        }
    }
}

