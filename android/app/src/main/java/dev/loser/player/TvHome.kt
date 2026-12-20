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
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlin.math.roundToInt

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
    var focused by remember(item){mutableStateOf(false)}
    val scope=rememberCoroutineScope()
    var warm by remember(item){mutableStateOf<Job?>(null)}
    DisposableEffect(item){onDispose{warm?.cancel()}}
    return onFocusChanged{state->
        if(focused!=state.isFocused){
            focused=state.isFocused
            warm?.cancel()
            if(focused && (item.s("Type")=="Movie" || item.s("Type")=="Episode")){
                warm=scope.launch{delay(420);runCatching{Api.call("warm-detail","ID" to item.s("Id"))}}
            }
        }
    }.drawWithContent{
        if(focused)drawRoundRect(Color(0xff344b3d),cornerRadius=CornerRadius(14.dp.toPx()))
        drawContent()
        if(focused){
            val inset=1.dp.toPx()
            drawRoundRect(Lime,Offset(inset,inset),Size(size.width-2*inset,size.height-2*inset),
                CornerRadius(13.dp.toPx()),Stroke(2*inset))
        }
    }.clickable(interactionSource=null,indication=null,onClick=click)
}

// A completed poster invalidates its draw pass only. The image and placeholder
// have the same dimensions throughout focus search and scrolling.
@Composable internal fun TvPoster(req:Api.ArtRequest?,name:String,modifier:Modifier){
    var image by remember(req){mutableStateOf(req?.let{Api.cached(it)}?.asImageBitmap())}
    LaunchedEffect(req){
        if(req!=null && image==null){
            val bitmap=runCatching{Api.poster(req)}.getOrNull()
            ensureActive()
            image=bitmap?.asImageBitmap()
        }
    }
    Canvas(modifier.semantics{contentDescription=name}){
        val art=image
        if(art==null){drawRect(Panel);return@Canvas}
        if(size.minDimension<=0f)return@Canvas
        val scale=maxOf(size.width/art.width,size.height/art.height)
        val w=(size.width/scale).roundToInt().coerceIn(1,art.width)
        val h=(size.height/scale).roundToInt().coerceIn(1,art.height)
        drawImage(art,srcOffset=IntOffset((art.width-w)/2,(art.height-h)/2),srcSize=IntSize(w,h),
            dstSize=IntSize(size.width.roundToInt(),size.height.roundToInt()))
    }
}

@Composable internal fun TvRow(items:List<Json>,width:Dp,library:Boolean=false,card:@Composable (Json,Modifier)->Unit){
    val inset=if(library)Inset else Inset-4.dp
    val gap=if(library)12.dp else 6.dp
    val fit=((LocalConfiguration.current.screenWidthDp.dp-2*inset+gap)/(width+gap)).toInt().coerceIn(1,9)
    if(items.size<=fit){
        Row(Modifier.padding(horizontal=inset),horizontalArrangement=Arrangement.spacedBy(gap)){
            items.forEach{card(it,Modifier.width(width))}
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
    }
}

private class TvSection(library:Json){
    val id=library.s("Id")
    val label=library.s("Name")+" · 最近添加"
    var items by mutableStateOf<List<Json>?>(null)
}

@Composable internal fun TvHome(r:Router,latest:List<Json>,resume:List<Json>,libs:List<Json>,loading:Boolean,error:String){
    val sections=remember(libs,r.refresh){libs.distinctBy{it.s("Id")}.take(14).map{TvSection(it)}}
    val state=rememberLazyListState(prefetchStrategy=remember{TvPrefetch()})
    val banners=remember(latest){latest.take(6)}
    val cards=((LocalConfiguration.current.screenWidthDp-56)/151+1).coerceIn(3,10)
    val first=(if(banners.isEmpty())0 else 1)+(if(resume.isEmpty())0 else 1)+
        (if(latest.isEmpty())0 else 1)+(if(libs.isEmpty())0 else 1)+
        (if(error.isEmpty())0 else 1)+(if(loading && latest.isEmpty())1 else 0)
    val artwork=remember{Semaphore(if(Api.tier<=2)1 else 2)}
    suspend fun warm(item:Json,wide:Boolean){
        artwork.withPermit{currentCoroutineContext().ensureActive();runCatching{Api.poster(item,wide)}}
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
    LaunchedEffect(state,sections,cards){
        val requested=mutableSetOf<String>()
        snapshotFlow{(state.layoutInfo.visibleItemsInfo.lastOrNull()?.index?:0)-firstRow}.collect{last->
            val through=(last+2).coerceAtMost(sections.lastIndex)
            for(i in maxOf(0,through-4)..through){
                val section=sections[i]
                if(section.items!=null || !requested.add(section.id))continue
                launch{
                    val items=requests.withPermit{
                        ensureActive()
                        runCatching{Api.browse("shelf",section.id).list("Items")}.getOrDefault(emptyList())
                    }
                    ensureActive()
                    section.items=items
                    items.take(cards).forEach{launch{warm(it,false)}}
                }
            }
        }
    }
    LazyColumn(Modifier.fillMaxSize(),state=state,verticalArrangement=Arrangement.spacedBy(18.dp),contentPadding=PaddingValues(bottom=22.dp)){
        if(loading && latest.isEmpty())item("loading","loading"){Box(Modifier.padding(Inset)){androidx.compose.material3.CircularProgressIndicator()}}
        if(error.isNotEmpty())item("error","error"){Column(Modifier.padding(horizontal=Inset)){Notice(error);Pill("重试"){r.refresh++}}}
        if(banners.isNotEmpty())item("hero","hero"){HomeBanner(r,banners)}
        if(resume.isNotEmpty())item("resume","resume"){Shelf(r,"继续观看",resume,true)}
        if(latest.isNotEmpty())item("latest","shelf"){Shelf(r,"最近添加",latest)}
        if(libs.isNotEmpty())item("libraries","libraries"){TvRow(libs,212.dp,true){it,m->LibraryTile(r,it,m)}}
        items(sections,key={"lib-"+it.id},contentType={"shelf"}){section->
            val rows=section.items
            if(rows==null){
                Column(Modifier.fillMaxWidth().height(292.dp).padding(horizontal=Inset)){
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
