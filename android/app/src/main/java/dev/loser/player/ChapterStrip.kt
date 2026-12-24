package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.*
import androidx.compose.ui.graphics.*
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*

internal fun chapterRequest(owner:Long,source:Json,ch:Chapter):Api.ArtRequest? {
    val id=source.s("ChapterItemID")
    if(id.isBlank() || ch.tag.isBlank() || ch.imageIndex !in 0..100000)return null
    return Api.ArtRequest(owner,id,"Chapter",ch.tag,ch.imageIndex,null)
}

@Composable internal fun ChapterStrip(source:Json,item:Json,points:List<Chapter>,position:Long,
    length:Long,seek:(Long)->Unit,dismiss:()->Unit){
    val active=points.indexOfLast{it.at<=position}
    val initial=remember(points){active.coerceAtLeast(0)}
    val selected=remember(points){FocusRequester()}
    val list=rememberLazyListState(initial)
    LaunchedEffect(points){
        list.scrollToItem(initial)
        withFrameNanos{}
        runCatching{selected.requestFocus()}
    }
    Column(Modifier.fillMaxWidth().background(Brush.verticalGradient(listOf(Color.Transparent,Color(0xe60b0c0f),Bg)))
        .safeDrawingPadding().padding(top=38.dp,bottom=18.dp),verticalArrangement=Arrangement.spacedBy(12.dp)){
        Row(Modifier.fillMaxWidth().padding(horizontal=Inset),verticalAlignment=Alignment.CenterVertically,
            horizontalArrangement=Arrangement.spacedBy(18.dp)){
            Heading("章节")
            Text(duration(position)+"  /  "+duration(length),color=Gray,fontSize=14.sp)
            Spacer(Modifier.weight(1f))
            Pill("收起",modifier=if(points.isEmpty())Modifier.focusRequester(selected)else Modifier,click=dismiss)
        }
        if(points.isEmpty())Box(Modifier.padding(horizontal=Inset)){Hint("暂无章节")}
        else LazyRow(state=list,contentPadding=PaddingValues(horizontal=Inset),horizontalArrangement=Arrangement.spacedBy(12.dp)){
            itemsIndexed(points){i,ch->
                val request=remember(source,ch){chapterRequest(Api.login,source,ch)}
                val bitmap=remember(request){mutableStateOf(request?.let{Api.cached(it)})}
                if(request!=null && bitmap.value==null)LaunchedEffect(request){
                    val picture=runCatching{Api.poster(request)}.getOrNull()
                    ensureActive()
                    bitmap.value=picture
                }
                val target=if(i==initial)Modifier.focusRequester(selected)else Modifier
                Column(target.width(181.dp).action(active==i,color=Color.Transparent){seek(ch.at);dismiss()}.padding(5.dp),
                    verticalArrangement=Arrangement.spacedBy(6.dp)){
                    Box(Modifier.fillMaxWidth().aspectRatio(16/9f).clip(Shape)){
                        val picture=bitmap.value
                        if(picture!=null)Image(picture.asImageBitmap(),null,Modifier.matchParentSize(),contentScale=ContentScale.Crop)
                        else Poster(item,true,modifier=Modifier.matchParentSize())
                        Box(Modifier.matchParentSize().background(Brush.verticalGradient(listOf(Color.Transparent,Color.Black.copy(.78f)))))
                        Text(duration(ch.at),Modifier.align(Alignment.BottomEnd).padding(9.dp),color=Color.White,fontSize=12.sp)
                        if(active==i)Text("播放中",Modifier.padding(7.dp).background(Neon,Shape).padding(horizontal=9.dp,vertical=4.dp),
                            fontSize=12.sp,color=Carbon,fontWeight=FontWeight.Bold)
                    }
                    Text(ch.display(i),Modifier.padding(horizontal=5.dp,vertical=2.dp),maxLines=1,overflow=TextOverflow.Ellipsis,
                        color=if(active==i)Neon else TextInk,fontSize=14.sp)
                }
            }
        }
    }
}
