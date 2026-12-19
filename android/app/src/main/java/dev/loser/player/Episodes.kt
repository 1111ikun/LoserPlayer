package dev.loser.player

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.foundation.lazy.grid.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.*
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import java.util.Locale
import kotlinx.coroutines.CancellationException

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
        val rows=page.items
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

// Ask for ascending slices from the end. Some servers ignore SortOrder on /Episodes.
internal class EpisodeFeed(val series:String,val season:String) {
    var total by mutableIntStateOf(0)
    var reverse by mutableStateOf(false)
    var rows by mutableStateOf(emptyList<Json>())
    var loading by mutableStateOf(false)
    var finished by mutableStateOf(false)
    var error by mutableStateOf("")
    private var seen=0
    private var revision=0
    fun reset(desc:Boolean){
        revision++
        reverse=desc;rows=emptyList();seen=0;loading=false;finished=false;error=""
    }
    suspend fun more(){
        if(loading||finished||series.isEmpty())return
        val run=revision
        loading=true;error=""
        try {
            var request=window(total,seen,reverse)
            if(request.limit==0){finished=true;return}
            var result=episodePage(series,season,request.first,request.limit)
            if(run!=revision)return
            if(seen==0 && result.total>0)total=result.total
            if(reverse && seen==0 && total>0){
                val last=window(total,0,true)
                if(last.first!=request.first) {
                    request=last
                    result=episodePage(series,season,last.first,last.limit)
                    if(run!=revision)return
                }
            }
            val incoming=if(reverse)result.items.asReversed() else result.items
            val ids=rows.mapTo(hashSetOf()){it.s("Id")}
            val unique=incoming.filter{it.s("Id").isNotEmpty() && ids.add(it.s("Id"))}
            rows=rows+unique
            seen+=incoming.size
            finished=unique.isEmpty() || if(total>0)seen>=total else incoming.size<request.limit
        }catch(e:CancellationException){throw e}
        catch(e:Exception){if(run==revision)error=e.explain()}
        finally{if(run==revision)loading=false}
    }
}

@Composable internal fun rememberFeed(series:String,season:String,initialDesc:Boolean=false):EpisodeFeed {
    var reverse by rememberSaveable(series,season){mutableStateOf(initialDesc)}
    val feed=remember(series,season){EpisodeFeed(series,season).apply{reset(reverse)}}
    LaunchedEffect(feed,feed.reverse){
        reverse=feed.reverse
        if(feed.rows.isEmpty())feed.more()
    }
    return feed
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
    Pill(if(feed.reverse)"↓ 倒序" else "↑ 正序",feed.reverse){feed.reset(!feed.reverse)}
}

@Composable private fun EpisodeCard(ep:Json,selected:Boolean,modifier:Modifier,choose:()->Unit){
    Column(modifier.action(selected,Shape,if(selected)Panel else Color.Transparent,choose).padding(4.dp)){
        val corner=RoundedCornerShape(10.dp)
        Box(Modifier.fillMaxWidth().aspectRatio(16/9f).clip(corner)
            .then(if(selected)Modifier.border(2.dp,Lime,corner) else Modifier)){
            Poster(ep,true,modifier=Modifier.matchParentSize())
            Box(Modifier.matchParentSize().background(Brush.verticalGradient(listOf(Color.Transparent,Color(0xbb000000)))))
            Text("第 "+ep.n("IndexNumber")+" 集",Modifier.align(Alignment.BottomStart).padding(9.dp),
                color=if(selected)Lime else Color.White,fontSize=14.sp,fontWeight=FontWeight.SemiBold)
            val d=ep.n("RunTimeTicks")
            if(d>0)Text(duration(d/10000),Modifier.align(Alignment.BottomEnd).padding(9.dp),fontSize=11.sp)
            if(ep.obj("UserData").b("Played"))Text("已看",Modifier.align(Alignment.TopEnd).padding(7.dp).background(Bg.copy(.72f),Shape).padding(4.dp),fontSize=11.sp)
            if(ep.progress()>0 && d>0) Box(Modifier.align(Alignment.BottomStart).fillMaxWidth((ep.progress().toFloat()/d).coerceIn(.01f,1f)).height(3.dp).background(Lime))
        }
        val title=ep.episodeTitle()
        if(title.isNotBlank())Text(title,Modifier.padding(5.dp),fontSize=13.sp, maxLines=1,overflow=TextOverflow.Ellipsis,color=if(selected)Lime else Gray)
    }
}

@Composable internal fun EpisodeShelf(r:Router,feed:EpisodeFeed,selected:String,seasonTitle:String,select:(Json)->Unit){
    Column(verticalArrangement=Arrangement.spacedBy(6.dp)){
        Row(Modifier.fillMaxWidth().padding(horizontal=Inset),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(8.dp)){
            Box(Modifier.weight(1f)){Heading(if(feed.total>0)"选集 · "+feed.total+" 集" else "选集")}
            OrderButton(feed)
            Pill("全部  ›"){r.go(Page("season",seasonTitle,feed.season,feed.series,desc=feed.reverse))}
        }
        key(feed,feed.reverse){
            LazyRow(Modifier.fillMaxWidth(),contentPadding=PaddingValues(horizontal=Inset-4.dp),horizontalArrangement=Arrangement.spacedBy(5.dp)){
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
    val feed=rememberFeed(p.series,p.id,p.desc)
    Column(Modifier.fillMaxSize()){
        Row(Modifier.fillMaxWidth().padding(horizontal=Inset),verticalAlignment=Alignment.CenterVertically){
            Box(Modifier.weight(1f)){Hint(if(feed.total>0)"共 "+feed.total+" 集" else "选集")}
            OrderButton(feed)
        }
        if(feed.finished && feed.rows.isEmpty())Box(Modifier.padding(Inset)){Hint("暂无剧集")}
        key(feed.reverse){
            LazyVerticalGrid(GridCells.Adaptive(if(tv || pad)200.dp else 144.dp),contentPadding=PaddingValues(Inset-4.dp,10.dp),
                verticalArrangement=Arrangement.spacedBy(7.dp),horizontalArrangement=Arrangement.spacedBy(6.dp)){
                items(feed.rows,key={it.s("Id")}){ep->EpisodeCard(ep,false,Modifier.fillMaxWidth()){r.open(ep)}}
                if(!feed.finished)item(span={GridItemSpan(maxLineSpan)}){EpisodeEnd(feed)}
            }
        }
    }
}

