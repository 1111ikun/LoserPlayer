package dev.loser.player

import androidx.compose.animation.Crossfade
import androidx.compose.foundation.*
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowLeft
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.*
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.*
import androidx.compose.ui.graphics.*
import androidx.compose.ui.input.key.*
import androidx.compose.ui.input.InputMode
import androidx.compose.ui.platform.LocalInputModeManager
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*

internal fun bannerIndex(index:Int,delta:Int,count:Int)=if(count<1)0 else ((index%count)+count+delta)%count

internal fun Json.metadata():String=listOfNotNull(
    n("ProductionYear").takeIf{it>0}?.toString(),
    optDouble("CommunityRating").takeIf{it>0}?.let{"★ %.1f".format(it)},
    n("RunTimeTicks").takeIf{it>0 && s("Type")!="Series"}?.let{duration(it/10000)},
    optJSONArray("Genres").strings().take(3).joinToString(" / ").ifBlank{null}
).joinToString("   ·   ")

@Composable internal fun HomeBanner(r:Router,items:List<Json>,resumeError:Boolean=false){
    if(items.isEmpty())return
    var index by rememberSaveable{mutableIntStateOf(0)}
    val current=index%items.size
    val slide=items[current]
    var held by remember{mutableStateOf(false)}
    var manual by remember{mutableStateOf(false)}
    fun move(delta:Int){manual=true;index=bannerIndex(current,delta,items.size)}
    LaunchedEffect(items,current){
        if (items.size < 2) return@LaunchedEffect
        // On small sticks keep the visible slide and only the next one warm.
        if (Api.tier == 1) delay(350)
        val directions = if (Api.tier == 1 || items.size == 2) listOf(1) else listOf(1,-1)
        directions.forEach { direction ->
            val pos = bannerIndex(current,direction,items.size)
            launch { runCatching { Api.poster(items[pos],true,true) } }
        }
    }
    LaunchedEffect(items,current,held,manual){
        if((!held || !manual) && items.size>1){delay(6500);index=bannerIndex(current,1,items.size)}
    }
    if(currentPad!=PadLayout.Compact){
        PadBanner(r,slide,current,items.size,::move)
        return
    }
    if(!tv){
        Box(Modifier.padding(horizontal=Inset).fillMaxWidth().height(212.dp).action{r.open(slide)}){
            Crossfade(slide,label="hero"){Poster(it,true,true,Modifier.fillMaxSize())}
            Box(Modifier.matchParentSize().background(Brush.verticalGradient(listOf(Color.Transparent,Color(0xe5091117)))))
            Column(Modifier.align(Alignment.BottomStart).padding(17.dp).fillMaxWidth(.88f)){
                Text("最近添加",color=Lime,fontWeight=FontWeight.Bold,fontSize=13.sp)
                Text(slide.display(),fontSize=21.sp,fontWeight=FontWeight.Bold,maxLines=2,overflow=TextOverflow.Ellipsis)
            }
            if(items.size>1)Row(Modifier.align(Alignment.TopEnd).padding(8.dp),horizontalArrangement=Arrangement.spacedBy(6.dp)){
                Pill("‹"){move(-1)}
                Pill("›"){move(1)}
            }
        }
        return
    }
    val input=LocalInputModeManager.current
    val focus=remember{FocusRequester()}
    var entered by rememberSaveable{mutableStateOf(false)}
    LaunchedEffect(Unit){
        if(!entered && r.returnToResume.isEmpty()){
            entered=true
            input.requestInputMode(InputMode.Keyboard)
            focus.requestFocus()
        }
    }
    val shape=RoundedCornerShape(19.dp)
    val base=Color(0xff142933)
    Box(Modifier.padding(horizontal=Inset).fillMaxWidth().height(224.dp)
        .focusRequester(focus).onFocusChanged{held=it.isFocused}
        .onPreviewKeyEvent{event->
            if(event.key==Key.DirectionDown && event.type==KeyEventType.KeyDown && (Api.resumeRows.isNotEmpty() || resumeError)){
                val moved=runCatching{r.resumeFirst.requestFocus()}.getOrDefault(false)
                if(moved)return@onPreviewKeyEvent true
            }
            val direction=when(event.key){
                Key.DirectionLeft->-1
                Key.DirectionRight->1
                else->0
            }
            if(direction==0 || items.size==1)false
            else{
                if(event.type==KeyEventType.KeyDown && event.nativeKeyEvent.repeatCount%4==0)move(direction)
                true
            }
        }.clip(shape).background(Brush.horizontalGradient(listOf(Color(0xff18353b),base,base)))
        .then(if(held)Modifier.border(2.dp,Lime,shape)else Modifier)
        .clickable{r.open(slide)}
    ){
        Box(Modifier.align(Alignment.CenterEnd).fillMaxHeight().aspectRatio(16/9f)){
            Poster(slide,true,true,Modifier.fillMaxSize(),fit=true)
            Box(Modifier.matchParentSize().background(Brush.horizontalGradient(
                0f to base,.23f to Color.Transparent,1f to Color.Transparent)))
        }
        Column(Modifier.align(Alignment.CenterStart).fillMaxWidth(.49f).padding(start=25.dp,end=7.dp)){
            Text("最近添加    /    "+when(slide.s("Type")){"Series","Episode"->"剧集";else->"电影"},
                color=Lime,fontSize=13.sp,fontWeight=FontWeight.SemiBold)
            Spacer(Modifier.height(4.dp))
            Text(slide.display(),maxLines=1,overflow=TextOverflow.Ellipsis,fontSize=28.sp,fontWeight=FontWeight.Bold)
            Text(slide.metadata(),color=Color(0xffd1e0e1),fontSize=13.sp,maxLines=1,overflow=TextOverflow.Ellipsis)
            if(slide.s("Overview").isNotBlank()){
                Spacer(Modifier.height(7.dp))
                Text(slide.s("Overview"),color=Gray,maxLines=2,lineHeight=20.sp,fontSize=14.sp,overflow=TextOverflow.Ellipsis)
            }
            Spacer(Modifier.height(14.dp))
            Row(verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(10.dp)){
                Text("查看详情",Modifier.background(if(held)Lime else Panel,CircleShape).padding(horizontal=18.dp,vertical=9.dp),
                    color=if(held)Bg else Color.White,fontWeight=FontWeight.Bold,fontSize=14.sp)
                if(items.size>1){
                    // Pointer support without extra focusable children on TV.
                    val change by rememberUpdatedState<(Int)->Unit>{move(it)}
                    for(dir in listOf(-1,1))Box(Modifier.size(37.dp).background(Color(0x24ffffff),CircleShape)
                        .pointerInput(dir){detectTapGestures{change(dir)}},contentAlignment=Alignment.Center){
                        Icon(if(dir<0)Icons.AutoMirrored.Filled.KeyboardArrowLeft else Icons.AutoMirrored.Filled.KeyboardArrowRight,
                            if(dir<0)"上一张" else "下一张",tint=Color.White)
                    }
                    Row(horizontalArrangement=Arrangement.spacedBy(5.dp)){
                        repeat(items.size){pos->
                            Box(Modifier.width(if(pos==current)20.dp else 5.dp).height(5.dp)
                                .background(if(pos==current)Lime else Color(0x55ffffff),CircleShape))
                        }
                    }
                }
            }
        }
    }
}

@Composable internal fun TelevisionHeader(item:Json){
    val episode=item.s("Type")=="Episode"
    Box(Modifier.fillMaxWidth().height(213.dp).padding(horizontal=Inset).clip(Shape)
        .background(Brush.horizontalGradient(listOf(Panel,Color(0xff10232c))))){
        Box(Modifier.align(Alignment.CenterEnd).fillMaxHeight().aspectRatio(16/9f)){
            Poster(item,true,true,Modifier.fillMaxSize(),fit=true)
            Box(Modifier.matchParentSize().background(Brush.horizontalGradient(0f to Color(0xff14242d),.18f to Color.Transparent)))
        }
        Row(Modifier.fillMaxHeight().fillMaxWidth(.54f).padding(14.dp),verticalAlignment=Alignment.CenterVertically,
            horizontalArrangement=Arrangement.spacedBy(18.dp)){
            if(!episode)Poster(item,modifier=Modifier.fillMaxHeight().aspectRatio(2f/3f).clip(RoundedCornerShape(9.dp)),fit=true)
            Column(Modifier.weight(1f),verticalArrangement=Arrangement.spacedBy(8.dp)){
                Text(when(item.s("Type")){"Episode"->item.episodeCode();"Series"->"电视剧";else->"电影"},
                    color=Lime,fontSize=14.sp,fontWeight=FontWeight.Bold)
                Text(item.display(),maxLines=2,overflow=TextOverflow.Ellipsis,fontWeight=FontWeight.Bold,fontSize=24.sp,lineHeight=30.sp)
                Text(item.metadata(),maxLines=2,fontSize=14.sp,lineHeight=21.sp,color=Gray,overflow=TextOverflow.Ellipsis)
            }
        }
    }
}
