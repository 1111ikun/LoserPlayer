package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.gestures.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.*
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.*
import androidx.compose.ui.draw.*
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.*
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.*
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import kotlin.math.abs

@Composable private fun RemoteKey(label:String,modifier:Modifier=Modifier,primary:Boolean=false,action:()->Unit,content:@Composable ()->Unit){
    val feedback=LocalHapticFeedback.current
    Box(modifier.size(60.dp).clip(CircleShape)
        .background(if(primary)Neon else Color(0xff262a31))
        .semantics{contentDescription=label}
        .clickable(role=Role.Button){
            feedback.performHapticFeedback(HapticFeedbackType.TextHandleMove)
            action()
        },contentAlignment=Alignment.Center){
        CompositionLocalProvider(LocalContentColor provides if(primary)Carbon else TextInk){content()}
    }
}

@Composable private fun RemotePad(touch:Boolean,modifier:Modifier){
    val feedback=LocalHapticFeedback.current
    val face=RoundedCornerShape(32.dp)
    val gesture=if(!touch)Modifier else Modifier.semantics{
        contentDescription="触控板，滑动移动，轻点确认"
        onClick("确认"){TVRemote.send("enter");true}
    }.pointerInput(Unit){
        val step=44.dp.toPx()
        val start=20.dp.toPx()
        fun press(key:String){
            feedback.performHapticFeedback(HapticFeedbackType.TextHandleMove)
            TVRemote.send(key)
        }
        awaitEachGesture{
            val first=awaitFirstDown()
            first.consume()
            var origin=first.position
            var moved=false
            var sent=0L
            while(true){
                val event=awaitPointerEvent()
                val finger=event.changes.firstOrNull{it.id==first.id}?:break
                if(finger.isConsumed || event.changes.size>1)break
                val delta=finger.position-origin
                finger.consume()
                if(!finger.pressed){
                    if(!moved && delta.getDistance()<start && finger.uptimeMillis-first.uptimeMillis<650)press("enter")
                    break
                }
                val distance=maxOf(abs(delta.x),abs(delta.y))
                if(distance>=(if(moved)step else start) && finger.uptimeMillis-sent>75){
                    press(if(abs(delta.x)>abs(delta.y))if(delta.x>0)"right" else "left" else if(delta.y>0)"down" else "up")
                    moved=true
                    origin=finger.position
                    sent=finger.uptimeMillis
                }
            }
        }
    }
    Box(modifier.clip(face)
        .background(Brush.verticalGradient(listOf(Color(0xff292d34),Color(0xff191c22))))
        .border(1.dp,Color.White.copy(alpha=.09f),face).then(gesture).padding(12.dp),contentAlignment=Alignment.Center){
        if(touch){
            Canvas(Modifier.fillMaxSize()){
                val pitch=16.dp.toPx()
                for(i in -6..6)for(j in -4..4){
                    val alpha=.22f*(1f-i*i/60f-j*j/28f).coerceAtLeast(0f)
                    drawCircle(Color.White.copy(alpha=alpha),1.dp.toPx(),center+Offset(i*pitch,j*pitch))
                }
                drawCircle(Neon,3.dp.toPx())
            }
        }else{
            RemoteKey("确认",Modifier.size(72.dp),primary=true,action={TVRemote.send("enter")}){
                Text("确认",fontWeight=FontWeight.Bold)
            }
        }
        @Composable fun arrow(key:String,label:String,align:Alignment,angle:Float){
            val mod=Modifier.align(align).size(52.dp)
            val icon:@Composable ()->Unit={
                Icon(Icons.Default.KeyboardArrowUp,null,Modifier.size(32.dp).rotate(angle),tint=if(touch)Gray.copy(alpha=.65f) else TextInk)
            }
            if(touch)Box(mod,contentAlignment=Alignment.Center){icon()}
            else RemoteKey(label,mod,action={TVRemote.send(key)},content=icon)
        }
        arrow("up","上",Alignment.TopCenter,0f)
        arrow("down","下",Alignment.BottomCenter,180f)
        arrow("left","左",Alignment.CenterStart,-90f)
        arrow("right","右",Alignment.CenterEnd,90f)
    }
}

@Composable internal fun RemotePanel(link:TVLink){
    var term by rememberSaveable{mutableStateOf("")}
    var touch by rememberSaveable{mutableStateOf(true)}
    var search by rememberSaveable{mutableStateOf(false)}
    BoxWithConstraints(Modifier.fillMaxSize(),contentAlignment=Alignment.TopCenter){
        val height=(maxHeight-if(link.lan)382.dp else 310.dp).coerceIn(218.dp,354.dp)
        Column(Modifier.widthIn(max=460.dp).fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal=Inset,vertical=8.dp),
            horizontalAlignment=Alignment.CenterHorizontally,verticalArrangement=Arrangement.spacedBy(13.dp)){
            Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(10.dp)){
                Box(Modifier.size(9.dp).background(Neon,CircleShape))
                Column(Modifier.weight(1f)){
                    Text(link.name,maxLines=1,overflow=TextOverflow.Ellipsis,color=TextInk,fontWeight=FontWeight.SemiBold,fontSize=18.sp)
                    Text(when{!link.lan->"Emby 遥控";link.peer.isNotEmpty()->"局域网直连 · 自动重连已开启";else->"局域网直连 · 临时配对"},color=Gray,fontSize=12.sp)
                }
                Pill("断开"){SavedRemote.disconnect()}
            }
            Notice(TVRemote.note)
            if(link.lan)RemoteTools(link)
            if(search){
                Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(8.dp)){
                    Field("在电视上搜索",term,Modifier.weight(1f)){term=it.take(128)}
                    Pill("发送",term.isNotBlank()){
                        if(term.isNotBlank()){TVRemote.send("search",term.trim());search=false}
                    }
                }
            }
            RemotePad(touch,Modifier.fillMaxWidth().height(height))
            Row(Modifier.fillMaxWidth(),horizontalArrangement=Arrangement.SpaceBetween,verticalAlignment=Alignment.CenterVertically){
                Hint(if(touch)"滑动移动 · 轻点确认" else "点按方向键移动")
                Pill(if(touch)"切换方向键" else "切换触控板"){touch=!touch}
            }
            Row(Modifier.fillMaxWidth(),horizontalArrangement=Arrangement.SpaceEvenly,verticalAlignment=Alignment.CenterVertically){
                RemoteKey("返回",action={TVRemote.send("back")}){Icon(Icons.AutoMirrored.Filled.ArrowBack,null)}
                RemoteKey("播放或暂停",Modifier.size(74.dp),primary=true,action={TVRemote.send("toggle")}){
                    Canvas(Modifier.size(30.dp)){
                        drawPath(Path().apply{moveTo(0f,size.height*.15f);lineTo(size.width*.49f,center.y);lineTo(0f,size.height*.85f);close()},Carbon)
                        for(i in listOf(.64f,.92f))drawLine(Carbon,Offset(size.width*i,size.height*.16f),Offset(size.width*i,size.height*.84f),3.5.dp.toPx())
                    }
                }
                RemoteKey("电视搜索",action={search=!search}){Icon(Icons.Default.Search,null)}
            }
            Row(Modifier.fillMaxWidth(),horizontalArrangement=Arrangement.SpaceEvenly,verticalAlignment=Alignment.CenterVertically){
                RemoteKey("后退十秒",action={TVRemote.send("seek",pos=-10000)}){Text("−10 s",fontWeight=FontWeight.Bold,fontSize=14.sp)}
                RemoteKey("停止",action={TVRemote.send("stop")}){Box(Modifier.size(17.dp).background(TextInk,RoundedCornerShape(3.dp)))}
                RemoteKey("前进十秒",action={TVRemote.send("seek",pos=10000)}){Text("+10 s",fontWeight=FontWeight.Bold,fontSize=14.sp)}
            }
            Hint("打开影片详情，选择「电视播放」即可投放。")
        }
    }
}
