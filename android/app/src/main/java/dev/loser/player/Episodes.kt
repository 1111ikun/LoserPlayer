package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.gestures.ScrollableState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.foundation.lazy.grid.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.*
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.*
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import java.util.Locale
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

internal const val EPISODE_BATCH=20
internal data class Chunk(val first:Int,val limit:Int)

internal fun window(total:Int, seen:Int, reverse:Boolean):Chunk {
    val left=if(total>0)(total-seen).coerceAtLeast(0) else EPISODE_BATCH
    val limit=minOf(EPISODE_BATCH,left)
    return Chunk(if(reverse && total>0)left-limit else seen,limit)
}

private val genericName=Regex("""(?i)^(?:S\d+\s*E\d+|E(?:P)?\s*\d+|第\s*\d+\s*[集话話]|Episode\s+\d+)$""")
internal fun Json.episodeCode():String {
    val n=n("IndexNumber")
    return if(n<=0 && !has("IndexNumber"))"" else String.format(Locale.ROOT,"S%02dE%02d",n("ParentIndexNumber"),n)
}
internal fun Json.episodeTitle()=s("Name").trim().takeUnless {
    it.isBlank() || genericName.matches(it) || it==s("SeriesName")
}.orEmpty()

internal data class EpisodePage(val items:List<Json>,val total:Int)
internal suspend fun episodePage(series:String,season:String,at:Int,limit:Int=EPISODE_BATCH):EpisodePage {
    val result=Api.browse("episode-page",season,series,limit.coerceIn(1,EPISODE_BATCH).toString(),at.coerceAtLeast(0))
    val rows=result.list("Items")
    return EpisodePage(rows,result.optInt("TotalRecordCount",0).coerceAtLeast(0))
}

// Resume can name a physical file while the playlist uses a grouped item.
internal fun alignCurrentEpisode(rows:List<Json>,item:Json):List<Json> {
    val id=item.s("Id")
    if(id.isEmpty() || item.n("IndexNumber")<=0 || rows.any{it.s("Id")==id})return rows
    val i=rows.indexOfFirst{
        it.s("SeriesId")==item.s("SeriesId") && it.n("IndexNumber")==item.n("IndexNumber") &&
            it.n("ParentIndexNumber")==item.n("ParentIndexNumber") &&
            (item.s("SeasonId").isEmpty() || it.s("SeasonId").isEmpty() || item.s("SeasonId")==it.s("SeasonId"))
    }
    return if(i<0)rows else rows.toMutableList().also{it[i]=item}
}

// Find the successor without downloading a 200+ episode playlist at startup.
// Series with skipped numbers may need a binary search by actual episode number.
internal suspend fun episodeNeighbors(item:Json):List<Json>{
    val series=item.s("SeriesId")
    val season=item.s("SeasonId")
    val id=item.s("Id")
    val number=item.n("IndexNumber")
    val seasonNumber=item.n("ParentIndexNumber")
    if(series.isEmpty() || id.isEmpty())return emptyList()
    var start=(number-1).coerceIn(0,Int.MAX_VALUE.toLong()).toInt()
    var low=0
    var high=Int.MAX_VALUE
    repeat(18){
        val page=episodePage(series,season,start,3)
        val rows=alignCurrentEpisode(page.items,item)
        val i=rows.indexOfFirst{it.s("Id")==id}
        if(i>=0){
            if(i<rows.lastIndex)return rows
            if(page.total>start+rows.size || (page.total==0 && rows.size>=3)){
                val next=episodePage(series,season,start+rows.size,1).items
                if(next.isNotEmpty())return rows+next
            }
            if(seasonNumber<=0 || season.isEmpty())return rows
            val nextSeason=Api.browse("detail-seasons",series).list("Items")
                .filter{it.n("IndexNumber")>seasonNumber}.minByOrNull{it.n("IndexNumber")}
            return if(nextSeason==null)rows else rows+episodePage(series,nextSeason.s("Id"),0,1).items
        }
        if(page.total>0)high=minOf(high,page.total-1)
        val first=rows.firstOrNull()
        if(first==null || first.n("ParentIndexNumber")>seasonNumber ||
            (first.n("ParentIndexNumber")==seasonNumber && first.n("IndexNumber")>number)) high=minOf(high,start-1)
        else low=start+rows.size
        if(low>high || high==Int.MAX_VALUE)return emptyList()
        start=low+(high-low)/2
    }
    return emptyList()
}

internal fun episodeAnchor(requested:Json?,resume:List<Json>,series:String):Json? =
    requested?.takeIf{it.s("SeriesId")==series && it.s("Id").isNotBlank()}
        ?:resume.firstOrNull{it.s("SeriesId")==series && homeResumeTicks(it)>0}

internal fun episodeSeason(seasons:List<Json>,anchor:Json?):String {
    val number=anchor?.optInt("ParentIndexNumber",-1)
    return (seasons.firstOrNull{it.s("Id")==anchor?.s("SeasonId")}
        ?:seasons.firstOrNull{it.optInt("IndexNumber",-2)==number}
        ?:seasons.firstOrNull{it.n("IndexNumber")>0 && it.obj("UserData").optInt("UnplayedItemCount",-1)>0}
        ?:seasons.firstOrNull{it.n("IndexNumber")>0}?:seasons.firstOrNull())?.s("Id").orEmpty()
}

internal data class SeriesStart(val season:String,val anchor:Json?)

// Resume can arrive after the user has already picked a season. Never
// replace that choice with an episode from a different season.
internal suspend fun seriesStart(series:String,requested:Json?,seasons:List<Json>,
    selected:()->String,resume:suspend ()->List<Json>):SeriesStart? {
    val before=selected()
    if(before.isNotBlank() && seasons.any{it.s("Id")==before})return null
    val rows=if(requested==null)resume() else emptyList()
    if(selected()!=before)return null
    val anchor=episodeAnchor(requested,rows,series)
    return SeriesStart(episodeSeason(seasons,anchor),anchor)
}

internal fun episodeStart(number:Long)=((number-1).coerceIn(0,Int.MAX_VALUE.toLong()-EPISODE_BATCH)/EPISODE_BATCH*EPISODE_BATCH).toInt()

// Episode numbers can skip and special episodes can be interleaved. An
// estimated offset is only a hint. Verify the ID and search actual pages.
internal suspend fun anchoredPage(anchor:Json,fetch:suspend(Int)->EpisodePage):Pair<Int,EpisodePage>{
    val number=anchor.n("IndexNumber")
    val id=anchor.s("Id")
    var start=episodeStart(number)
    var low=0
    var high=Int.MAX_VALUE
    for(probe in 0 until 18){
        val page=fetch(start)
        if(page.items.any{it.s("Id")==id})return start to page
        if(page.total>0)high=minOf(high,(page.total-1)/EPISODE_BATCH)
        val first=page.items.firstOrNull()
        if(first==null || first.n("IndexNumber")>number)high=minOf(high,start/EPISODE_BATCH-1)
        else low=start/EPISODE_BATCH+1
        if(low>high || high==Int.MAX_VALUE)break
        start=(low+(high-low)/2)*EPISODE_BATCH
    }
    return 0 to fetch(0)
}

// Keep both sides reachable when the first loaded page is in the middle.
internal class EpisodeFeed(val series:String,val season:String,private val anchor:Json?=null) {
    var total by mutableIntStateOf(0)
    var reverse by mutableStateOf(false)
    var rows by mutableStateOf(emptyList<Json>())
    var loading by mutableStateOf(false)
    var finished by mutableStateOf(false)
    var error by mutableStateOf("")
    var revision by mutableIntStateOf(0)
    var before by mutableIntStateOf(0)
    var initialId by mutableStateOf("")
    private var jump:Int?=null
    private var seen=0
    fun reset(desc:Boolean,at:Int?=null){
        revision++
        jump=at
        reverse=desc;rows=emptyList();seen=0;before=0;initialId="";loading=false;finished=false;error=""
    }
    suspend fun more(earlier:Boolean=false){
        if(loading || (if(earlier)before<=0 else finished) || series.isEmpty())return
        val run=revision
        loading=true;error=""
        try {
            val initial=rows.isEmpty()
            var offset=if(earlier)(before-EPISODE_BATCH).coerceAtLeast(0) else seen
            var request=window(total,offset,reverse)
            if(earlier && before<EPISODE_BATCH)request=Chunk(if(reverse)total-before else 0,before)
            if(request.limit==0){finished=true;return}
            val target=anchor?.takeIf{initial && jump==null}
            val result=if(target!=null || (initial && jump!=null)){
                val (start,page)=if(target!=null)anchoredPage(target){episodePage(series,season,it)}
                    else jump!! to episodePage(series,season,jump!!)
                if(run!=revision)return
                if(page.total>0)total=page.total
                if(reverse && total==0)reverse=false
                offset=if(reverse)(total-start-page.items.size).coerceAtLeast(0) else start
                request=Chunk(start,EPISODE_BATCH)
                page
            }else{
                var page=episodePage(series,season,request.first,request.limit)
                if(run!=revision)return
                if(page.total>0)total=page.total
                if(reverse && initial && total>0){
                    val last=window(total,0,true)
                    if(last.first!=request.first){
                        request=last
                        page=episodePage(series,season,last.first,last.limit)
                    }
                }
                page
            }
            if(run!=revision)return
            val incoming=if(reverse)result.items.asReversed() else result.items
            val ids=rows.mapTo(hashSetOf()){it.s("Id")}
            val unique=incoming.filter{it.s("Id").isNotEmpty() && ids.add(it.s("Id"))}
            if(initial){
                before=offset
                initialId=target?.s("Id").orEmpty()
            }
            if(earlier){
                before=if(unique.isEmpty())0 else offset
                rows=unique+rows
            }else{
                rows=rows+unique
                seen=offset+incoming.size
                finished=unique.isEmpty() || if(total>0)seen>=total else incoming.size<request.limit
            }
        }catch(e:CancellationException){throw e}
        catch(e:Exception){if(run==revision)error=e.explain()}
        finally{if(run==revision)loading=false}
    }
}

@Composable internal fun rememberFeed(series:String,season:String,initialDesc:Boolean=false,anchor:Json?=null):EpisodeFeed {
    var reverse by rememberSaveable(series,season){mutableStateOf(initialDesc)}
    val feed=remember(series,season,anchor?.s("Id")){EpisodeFeed(series,season,anchor).apply{reset(reverse)}}
    LaunchedEffect(feed,feed.revision){
        reverse=feed.reverse
        if(feed.rows.isEmpty())feed.more()
    }
    return feed
}
@Composable internal fun EarlierEpisodes(feed:EpisodeFeed){
    val scope=rememberCoroutineScope()
    Pill(if(feed.error.isNotEmpty())"重试上一段" else "上一段"){scope.launch{feed.more(true)}}
}
internal fun EpisodeFeed.initialIndex()=rows.indexOfFirst{it.s("Id")==initialId}.let{
    if(it<0)0 else it+if(before>0)1 else 0
}

@Composable internal fun EpisodeEnd(feed:EpisodeFeed){
    if(feed.finished)return
    var retry by remember(feed){mutableIntStateOf(0)}
    LaunchedEffect(feed,feed.rows.size,feed.reverse,retry){if(retry>0 || feed.error.isEmpty())feed.more()}
    Box(Modifier.padding(12.dp),contentAlignment=Alignment.Center){
        if(feed.error.isNotEmpty())Pill("加载失败 · 重试"){retry++}
        else CircularProgressIndicator(Modifier.size(22.dp),strokeWidth=2.dp)
    }
}
@Composable internal fun OrderButton(feed:EpisodeFeed) {
    var choosing by remember{mutableStateOf(false)}
    if(feed.total>EPISODE_BATCH)Pill("分段"){choosing=true}
    if(choosing)RemoteAlertDialog(onDismissRequest={choosing=false},title={Heading("选择剧集区间")},text={
        LazyColumn{
            items((feed.total-1)/EPISODE_BATCH+1){i->
                val start=i*EPISODE_BATCH
                Text("${start+1} – ${minOf(start+EPISODE_BATCH,feed.total)}",Modifier.fillMaxWidth().action{
                    feed.reset(feed.reverse,start);choosing=false
                }.padding(14.dp))
                Spacer(Modifier.height(6.dp))
            }
        }
    },confirmButton={Pill("关闭"){choosing=false}})
    Pill(if(feed.reverse)"↓ 倒序" else "↑ 正序",feed.reverse){feed.reset(!feed.reverse)}
}

@Composable private fun EpisodeCard(row:Json,selected:Boolean,modifier:Modifier,choose:()->Unit){
    val ep=rememberPlayback(row)
    // On TV the highlight belongs to the remote focus, even before confirming.
    val highlight=selected && !tv
    Column(modifier.action(highlight,Shape,if(highlight)Panel else Color.Transparent,choose).padding(4.dp)){
        val corner=RoundedCornerShape(10.dp)
        Box(Modifier.fillMaxWidth().aspectRatio(16/9f).clip(corner)
            .then(if(highlight)Modifier.border(2.dp,Lime,corner) else Modifier)){
            if(maskEpisode(ep))HiddenEpisode() else Poster(ep,true,modifier=Modifier.matchParentSize())
            Box(Modifier.matchParentSize().background(Brush.verticalGradient(listOf(Color.Transparent,Color(0xbb000000)))))
            if(tv && selected)Text("已选",Modifier.align(Alignment.TopStart).padding(7.dp).background(Bg.copy(.72f),Shape).padding(4.dp),color=Neon,fontSize=11.sp)
            Text("第 "+ep.n("IndexNumber")+" 集",Modifier.align(Alignment.BottomStart).padding(9.dp),
                color=if(selected)Neon else Color.White,fontSize=14.sp,fontWeight=FontWeight.SemiBold)
            val d=ep.n("RunTimeTicks")
            if(d>0)Text(duration(d/10000),Modifier.align(Alignment.BottomEnd).padding(9.dp),color=Color.White,fontSize=11.sp)
            if(ep.obj("UserData").b("Played"))Text("已看",Modifier.align(Alignment.TopEnd).padding(7.dp).background(Bg.copy(.72f),Shape).padding(4.dp),fontSize=11.sp)
            val at=homeResumeTicks(ep)
            if(at>0 && d>0) Box(Modifier.align(Alignment.BottomStart).fillMaxWidth((at.toFloat()/d).coerceIn(.01f,1f)).height(3.dp).background(Neon))
        }
        val title=if(maskEpisode(ep))"" else ep.episodeTitle()
        if(title.isNotBlank())Text(title,Modifier.padding(5.dp),fontSize=13.sp, maxLines=1,overflow=TextOverflow.Ellipsis,color=if(selected)Lime else Gray)
    }
}

// Stop only the vertical remainder after the episode list has scrolled.
// At either edge (including a pending page) it can still scroll the other way.
// If the entire season fits, leave the gesture to the details page.
internal class EpisodeScrollBoundary(private val state:ScrollableState):NestedScrollConnection {
    private val scrollable get()=state.canScrollBackward || state.canScrollForward

    override fun onPostScroll(consumed:Offset,available:Offset,source:NestedScrollSource):Offset =
        if(scrollable)Offset(0f,available.y) else Offset.Zero

    override suspend fun onPostFling(consumed:Velocity,available:Velocity):Velocity =
        if(scrollable)Velocity(0f,available.y) else Velocity.Zero
}

@Composable internal fun EpisodeShelf(r:Router,feed:EpisodeFeed,selected:String,seasonTitle:String,select:(Json)->Unit){
    Column(verticalArrangement=Arrangement.spacedBy(6.dp)){
        Row(Modifier.fillMaxWidth().padding(horizontal=Inset),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(8.dp)){
            Box(Modifier.weight(1f)){Heading(if(feed.total>0)"选集 · "+feed.total+" 集" else "选集")}
            OrderButton(feed)
            Pill("全部  ›"){r.go(Page("season",seasonTitle,feed.season,feed.series,desc=feed.reverse,anchor=feed.rows.find{it.s("Id")==selected}))}
        }
        key(feed,feed.revision){
            val state=rememberLazyListState()
            LaunchedEffect(feed.initialId){
                if(feed.initialId.isNotEmpty())state.scrollToItem(feed.initialIndex())
            }
            if(!tv){
                val viewport=if(pad){
                    Modifier.heightIn(max=if(currentPad==PadLayout.Split)540.dp else 370.dp)
                }else{
                    // Leave room to scroll the page outside the list on short screens.
                    Modifier.heightIn(max=minOf(370.dp,LocalConfiguration.current.screenHeightDp.dp*.6f))
                        .nestedScroll(remember(state){EpisodeScrollBoundary(state)})
                }
                LazyColumn(Modifier.fillMaxWidth().then(viewport),
                    state=state,contentPadding=PaddingValues(horizontal=Inset),verticalArrangement=Arrangement.spacedBy(8.dp)){
                    if(feed.before>0)item{EarlierEpisodes(feed)}
                    items(feed.rows,key={it.s("Id")}){row->
                        val ep=rememberPlayback(row)
                        val on=ep.s("Id")==selected
                        Row(Modifier.fillMaxWidth().action(on,color=Color.Transparent){select(ep)}.padding(6.dp),
                            horizontalArrangement=Arrangement.spacedBy(12.dp),verticalAlignment=Alignment.CenterVertically){
                            Box(Modifier.fillMaxWidth(.42f).aspectRatio(16/9f).clip(Shape).then(if(on)Modifier.border(2.dp,Lime,Shape) else Modifier)){
                                if(maskEpisode(ep))HiddenEpisode() else Poster(ep,true,modifier=Modifier.matchParentSize())
                                val ticks=ep.n("RunTimeTicks")
                                val at=homeResumeTicks(ep)
                                if(ticks>0 && at>0)Box(Modifier.align(Alignment.BottomStart).fillMaxWidth((at.toFloat()/ticks).coerceIn(0f,1f)).height(3.dp).background(Neon))
                            }
                            Column(Modifier.weight(1f),verticalArrangement=Arrangement.spacedBy(3.dp)){
                                Text("第 "+ep.n("IndexNumber")+" 集",color=if(on)Lime else TextInk,fontSize=15.sp,fontWeight=FontWeight.Bold)
                                Text(if(maskEpisode(ep))"未观看" else ep.episodeTitle(),maxLines=1,overflow=TextOverflow.Ellipsis,fontSize=14.sp)
                                val ticks=ep.n("RunTimeTicks")
                                if(ticks>0)Text((if(ep.obj("UserData").b("Played"))"已看  ·  " else "")+duration(ticks/10000),color=Gray,fontSize=12.sp)
                            }
                        }
                    }
                    if(!feed.finished)item{EpisodeEnd(feed)}
                }
            }else LazyRow(Modifier.fillMaxWidth(),state=state,contentPadding=PaddingValues(horizontal=Inset-4.dp),horizontalArrangement=Arrangement.spacedBy(5.dp)){
                if(feed.before>0)item{EarlierEpisodes(feed)}
                items(feed.rows,key={it.s("Id")}){ep->
                    EpisodeCard(ep,ep.s("Id")==selected,Modifier.width(if(tv || pad)213.dp else 164.dp)){select(ep)}
                }
                if(!feed.finished)item{EpisodeEnd(feed)}
            }
        }
        if(feed.finished && feed.rows.isEmpty())Box(Modifier.padding(horizontal=Inset)){Hint("本季暂无可播放的剧集")}
    }
}

@Composable internal fun SeasonGrid(r:Router,p:Page){
    val feed=rememberFeed(p.series,p.id,p.desc,remember(p.nonce){p.chosen?:p.anchor})
    Column(Modifier.fillMaxSize()){
        Row(Modifier.fillMaxWidth().padding(horizontal=Inset),verticalAlignment=Alignment.CenterVertically){
            Box(Modifier.weight(1f)){Hint(if(feed.total>0)"共 "+feed.total+" 集" else "选集")}
            OrderButton(feed)
        }
        if(feed.finished && feed.rows.isEmpty())Box(Modifier.padding(Inset)){Hint("暂无剧集")}
        key(feed.revision){
            val state=rememberLazyGridState()
            val current=remember{FocusRequester()}
            LaunchedEffect(feed.initialId){
                if(feed.initialId.isNotEmpty()){
                    state.scrollToItem(feed.initialIndex())
                    if(tv){withFrameNanos{};runCatching{current.requestFocus()}}
                }
            }
            LazyVerticalGrid(GridCells.Adaptive(if(tv || pad)200.dp else 144.dp),state=state,contentPadding=PaddingValues(Inset-4.dp,10.dp),
                verticalArrangement=Arrangement.spacedBy(7.dp),horizontalArrangement=Arrangement.spacedBy(6.dp)){
                if(feed.before>0)item(span={GridItemSpan(maxLineSpan)}){EarlierEpisodes(feed)}
                items(feed.rows,key={it.s("Id")}){ep->
                    val on=ep.s("Id")==(p.chosen?:p.anchor)?.s("Id")
                    EpisodeCard(ep,on,if(on)Modifier.fillMaxWidth().focusRequester(current) else Modifier.fillMaxWidth()){r.chooseEpisode(ep);r.open(ep)}
                }
                if(!feed.finished)item(span={GridItemSpan(maxLineSpan)}){EpisodeEnd(feed)}
            }
        }
    }
}

