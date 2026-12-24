@file:OptIn(androidx.compose.foundation.ExperimentalFoundationApi::class)
package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.foundation.lazy.layout.LazyLayoutPrefetchState
import androidx.compose.foundation.lazy.layout.NestedPrefetchScope
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.platform.LocalDensity
import android.graphics.Bitmap
import android.graphics.BitmapShader
import android.graphics.Matrix
import android.graphics.Paint
import android.graphics.Shader
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit


// The remote moves focus before scrolling starts. Give Compose idle frames to
// measure the adjacent shelves even when no touch scroll has taken place.
private class TvPrefetch:LazyListPrefetchStrategy {
    private val pending=mutableMapOf<Int,LazyLayoutPrefetchState.PrefetchHandle>()
    override fun LazyListPrefetchScope.onVisibleItemsUpdated(layoutInfo:LazyListLayoutInfo){
        val visible=layoutInfo.visibleItemsInfo
        if(visible.isEmpty())return
        val before=visible.first().index-1
        val after=visible.last().index+1
        val remove=pending.keys.filter{it!=before && it!=after}
        for(i in remove)pending.remove(i)?.cancel()
        if(after<layoutInfo.totalItemsCount)pending.getOrPut(after){schedulePrefetch(after)}
        if(before>=0)pending.getOrPut(before){schedulePrefetch(before)}
    }
    override fun LazyListPrefetchScope.onScroll(delta:Float,layoutInfo:LazyListLayoutInfo) {}
    override fun NestedPrefetchScope.onNestedPrefetch(firstVisibleItemIndex:Int) {}
}

// Focus only changes the frame. Keep artwork, text measurement and the other
// cards out of the recomposition path on each D-pad movement.
@Composable internal fun Modifier.tvCard(item:Json,click:()->Unit):Modifier {
    val frame=TextInk
    val fill=Selection
    var focused by remember(item){mutableStateOf(false)}
    val scope=rememberCoroutineScope()
    val warm=remember(item){mutableStateOf<Job?>(null)}
    DisposableEffect(item){onDispose{warm.value?.cancel()}}
    return onFocusChanged{state->
        if(focused!=state.isFocused){
            focused=state.isFocused
            warm.value?.cancel()
            if(focused && (item.s("Type")=="Movie" || item.s("Type")=="Episode")){
                warm.value=scope.launch{delay(420);runCatching{Api.call("warm-detail","ID" to item.s("Id"))}}
            }
        }
    }.drawWithContent{
        if(focused)drawRoundRect(fill,cornerRadius=CornerRadius(14.dp.toPx()))
        drawContent()
        if(focused){
            val inset=1.dp.toPx()
            drawRoundRect(frame,Offset(inset,inset),Size(size.width-2*inset,size.height-2*inset),
                CornerRadius(13.dp.toPx()),Stroke(2*inset))
        }
    }.clickable(interactionSource=null,indication=null,onClick=click)
}

// Rasterize the fixed TV shelf size during decoding. Retain only this small
// bitmap in the shared size-bounded LRU, never an additional copy per shelf.
internal fun tvThumbnail(art:Bitmap,density:Float):Bitmap {
    val width=(137*density+.5f).toInt().coerceIn(1,480)
    val height=(width/.68f+.5f).toInt()
    val out=Bitmap.createBitmap(width,height,Bitmap.Config.ARGB_8888)
    val scale=maxOf(width.toFloat()/art.width,height.toFloat()/art.height)
    val brush=Paint(Paint.ANTI_ALIAS_FLAG or Paint.FILTER_BITMAP_FLAG).apply{
        shader=BitmapShader(art,Shader.TileMode.CLAMP,Shader.TileMode.CLAMP).apply{
            setLocalMatrix(Matrix().apply{
                setScale(scale,scale)
                postTranslate((width-art.width*scale)/2,(height-art.height*scale)/2)
            })
        }
    }
    val radius=width*11f/137f
    android.graphics.Canvas(out).drawRoundRect(0f,0f,width.toFloat(),height.toFloat(),radius,radius,brush)
    return out
}


@Composable internal fun TvPoster(req:Api.ArtRequest?,name:String,modifier:Modifier,corner:Dp=0.dp){
    val placeholder=Panel
    val initial=remember(req){req?.let{Api.cached(it)}}
    val image=remember(req){mutableStateOf(initial)}
    if(req!=null && initial==null)LaunchedEffect(req){
        val bitmap=runCatching{Api.poster(req)}.getOrNull()
        ensureActive()
        image.value=bitmap
    }
    Spacer(modifier.semantics{contentDescription=name}.drawWithCache{
        val art=image.value
        val radius=corner.toPx()
        val prepared=req?.card==true && art!=null
        val bounds=android.graphics.RectF(0f,0f,size.width,size.height)
        val brush=if(prepared || art==null)null else Paint(Paint.ANTI_ALIAS_FLAG or Paint.FILTER_BITMAP_FLAG).apply{
            val scale=maxOf(size.width/art.width,size.height/art.height)
            shader=BitmapShader(art,Shader.TileMode.CLAMP,Shader.TileMode.CLAMP).apply{
                setLocalMatrix(Matrix().apply{
                    setScale(scale,scale)
                    postTranslate((size.width-art.width*scale)/2,(size.height-art.height*scale)/2)
                })
            }
        }
        onDrawBehind{
            if(prepared)drawContext.canvas.nativeCanvas.drawBitmap(art,null,bounds,null)
            else if(brush==null)drawRoundRect(placeholder,cornerRadius=CornerRadius(radius))
            else drawContext.canvas.nativeCanvas.drawRoundRect(0f,0f,size.width,size.height,radius,radius,brush)
        }
    })
}

@Composable internal fun TvRow(items:List<Json>,width:Dp,library:Boolean=false,more:(()->Unit)?=null,card:@Composable (Json,Modifier)->Unit){
    val inset=if(library)Inset else Inset-4.dp
    val gap=if(library)12.dp else 6.dp
    val fit=((LocalConfiguration.current.screenWidthDp.dp-2*inset+gap)/(width+gap)).toInt().coerceIn(1,9)
    @Composable fun moreCard(){
        if(more!=null)Box(Modifier.width(width).aspectRatio(1.78f).action(run=more),contentAlignment=androidx.compose.ui.Alignment.Center){
            Hint("查看全部  ›")
        }
    }
    if(items.size+(if(more!=null)1 else 0)<=fit){
        Row(Modifier.padding(horizontal=inset).focusGroup(),horizontalArrangement=Arrangement.spacedBy(gap)){
            items.forEach{card(it,Modifier.width(width))}
            moreCard()
        }
        return
    }
    val strategy=remember(fit){LazyListPrefetchStrategy(nestedPrefetchItemCount=fit+1)}
    val state=rememberLazyListState(prefetchStrategy=strategy)
    val ids=remember(items){
        val seen=HashSet<String>()
        items.mapIndexed{i,item->item.s("Id").let{if(it.isNotBlank() && seen.add(it))it else "duplicate:$i:$it"}}
    }
    LazyRow(state=state,contentPadding=PaddingValues(horizontal=inset),horizontalArrangement=Arrangement.spacedBy(gap)){
        itemsIndexed(items,key={i,_->ids[i]},contentType={_,_->if(library)"view" else "card"}){_,item->
            card(item,Modifier.width(width))
        }
        if(more!=null)item{moreCard()}
    }
}

// Keep the skeleton and a two-line shelf the same height. D-pad navigation
// must not change the position of every row below one arriving response.
@Composable internal fun tvPosterRowHeight()=with(LocalDensity.current){
    137.dp/.68f + 23.dp + 24.sp.toDp() + 38.sp.toDp()
}

private class TvSection(library:Json){
    val id=library.s("Id")
    val label=library.s("Name")+" · 最近添加"
    var items by mutableStateOf<List<Json>?>(null)
}

@Composable internal fun TvHome(r:Router,latest:List<Json>,resume:List<Json>,libs:List<Json>,loading:Boolean,error:String,resumeError:String,overlay:(Boolean)->Unit,retry:()->Unit){
    val sections=remember(libs.map{it.s("Id") to it.s("Name")}){libs.distinctBy{it.s("Id")}.take(14).map{TvSection(it)}}
    val state=rememberLazyListState(prefetchStrategy=remember{TvPrefetch()})
    val banners=remember(latest){latest.take(5)}
    val onOverlay by rememberUpdatedState(overlay)
    LaunchedEffect(state,banners.isNotEmpty(),error){
        snapshotFlow{banners.isNotEmpty() && error.isEmpty() && state.firstVisibleItemIndex==0 && state.firstVisibleItemScrollOffset<35}
            .collect{onOverlay(it)}
    }
    val cards=((LocalConfiguration.current.screenWidthDp-72)/151+1).coerceIn(3,10)
    val first=(if(resumeError.isNotEmpty())1 else 0)+(if(banners.isEmpty())0 else 1)+(if(resume.isEmpty())0 else 1)+
        (if(latest.isEmpty())0 else 1)+(if(libs.isEmpty())0 else 1)+
        (if(error.isEmpty())0 else 1)+(if(loading && latest.isEmpty())1 else 0)
    val artwork=remember{Semaphore(if(Api.tier<=2)1 else 2)}
    suspend fun warm(item:Json,wide:Boolean){
        artwork.withPermit{
            withContext(Dispatchers.Default){
                ensureActive()
                runCatching{Api.tvPosterRequest(item,wide)?.let{Api.poster(it)}}
            }
        }
    }
    LaunchedEffect(latest,libs,cards){
        delay(180)
        latest.take(cards).forEach{launch{warm(it,false)}}
        libs.take(5).forEach{launch{warm(it,true)}}
    }
    // Load only the window the remote is approaching. Each section has its
    // own state, so arriving data cannot invalidate already visible shelves.
    val requests=remember(sections){Semaphore(2)}
    val firstRow by rememberUpdatedState(first)
    LaunchedEffect(state,sections,cards,r.refresh){
        val requested=mutableSetOf<String>()
        snapshotFlow{(state.layoutInfo.visibleItemsInfo.lastOrNull()?.index?:0)-firstRow}.collect{last->
            val through=(last+2).coerceAtMost(sections.lastIndex)
            for(i in maxOf(0,through-4)..through){
                val section=sections[i]
                if(!requested.add(section.id))continue
                launch{
                    val items=requests.withPermit{
                        ensureActive()
                        runCatching{Api.browse("shelf",section.id).list("Items")}.getOrElse{section.items.orEmpty()}
                    }
                    ensureActive()
                    // Delay structural remeasure until the D-pad scroll settles if we have a row.
                    if(section.items!=null && state.isScrollInProgress)
                        snapshotFlow{state.isScrollInProgress}.first{!it}
                    section.items=items
                    items.take(cards).forEach{launch{warm(it,false)}}
                }
            }
        }
    }
    LazyColumn(Modifier.fillMaxSize(),state=state,verticalArrangement=Arrangement.spacedBy(18.dp),contentPadding=PaddingValues(top=if(banners.isEmpty() || error.isNotEmpty())68.dp else 0.dp,bottom=90.dp)){
        if(loading && latest.isEmpty())item("loading","loading"){Box(Modifier.padding(Inset)){androidx.compose.material3.CircularProgressIndicator()}}
        if(error.isNotEmpty())item("error","error"){Column(Modifier.padding(horizontal=Inset)){Notice(error);Pill("重试"){r.refresh++}}}
        if(banners.isNotEmpty())item("hero","hero"){HomeBanner(r,banners,resumeError.isNotEmpty(),state)}
        if(resumeError.isNotEmpty())item("resumeError","error"){ResumeError(resumeError,retry,if(resume.isEmpty())Modifier.focusRequester(r.resumeFirst) else Modifier)}
        if(resume.isNotEmpty())item("resume","resume"){Shelf(r,"继续观看",resume,true)}
        if(latest.isNotEmpty())item("latest","shelf"){Shelf(r,"最近添加",latest)}
        if(libs.isNotEmpty())item("libraries","libraries"){TvRow(libs,212.dp,true){it,m->LibraryTile(r,it,m)}}
        items(sections,key={"lib-"+it.id},contentType={"shelf"}){section->
            val rows=section.items
            if(rows==null){
                Column(Modifier.fillMaxWidth().height(tvPosterRowHeight()).padding(horizontal=Inset)){
                    Heading(section.label)
                    Spacer(Modifier.height(12.dp))
                    Row(horizontalArrangement=Arrangement.spacedBy(14.dp)){
                        repeat(cards){Box(Modifier.size(137.dp,202.dp).background(Panel,Shape))}
                    }
                }
            }else if(rows.isNotEmpty())Shelf(r,section.label,rows)
        }
        if(!loading && latest.isEmpty() && libs.isEmpty() && resume.isEmpty() && error.isBlank()){
            item("empty","empty"){Box(Modifier.padding(Inset)){Hint("暂无可用媒体")}}
        }
    }
}
