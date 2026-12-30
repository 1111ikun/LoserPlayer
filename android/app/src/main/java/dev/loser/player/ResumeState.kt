package dev.loser.player

import androidx.compose.runtime.*

private const val REPORT_WINDOW_MS=30_000L

// Stopped can finish after MainActivity.onResume. The detail button and the
// list must observe the same snapshot, even if no network request finishes.
internal class ResumeState(private val now:()->Long){
    private var stops by mutableStateOf(emptyList<Stop>())
    internal class Stop(val owner:Long,val item:Json,val ticks:Long,val duration:Long,
                        val source:String,val completed:Boolean,val at:Long,val serverBefore:Long){
        val id=item.s("Id")
    }

    fun clear(){stops=emptyList()}
    fun forget(owner:Long,id:String){stops=stops.filterNot{it.owner==owner && it.id==id}}
    fun latest(owner:Long)=stops.firstOrNull{it.owner==owner}
    fun find(owner:Long,id:String)=stops.firstOrNull{it.owner==owner && it.id==id}

    fun record(owner:Long,item:Json,ticks:Long,duration:Long,source:String,completed:Boolean,
               serverBefore:Long=item.progress()){
        val id=item.s("Id")
        if(owner<=0 || id.isBlank() || ticks<0 || (ticks==0L && !completed))return
        // Cache only the fields needed for a resume card. Never put a
        // playback URL, track list or cross-server authorization in a row.
        val card=json()
        for(key in listOf("Id","Type","Name","SeriesId","SeriesName","SeasonId","IndexNumber",
            "ParentIndexNumber","ProductionYear","RunTimeTicks","ImageTags","PrimaryImageTag",
            "ParentThumbItemId","ParentThumbImageTag","SeriesPrimaryImageTag")){
            if(!item.isNull(key))card.put(key,item.opt(key))
        }
        val length=duration.takeIf{it>0}?:item.n("RunTimeTicks")
        val done=completed || length>0 && ticks>=length
        val stop=Stop(owner,card,if(done)0L else ticks,length,source,done,now(),serverBefore)
        stops=listOf(stop)+stops.filter{it.owner==owner && it.id!=id}.take(7)
    }

    fun apply(owner:Long,row:Json):Json{
        val stop=find(owner,row.s("Id"))?:return row
        val user=row.obj("UserData")
        val local=localResumeTicks(row)
        // A server can keep returning zero or the exact pre-play position
        // even after a successful Stopped. Don't use max() here: a deliberate
        // rewind or a newer position from another device may be earlier.
        val server=row.progress()
        if(now()-stop.at>=REPORT_WINDOW_MS && (local>0 || server>0 && server!=stop.serverBefore ||
                user.b("Played") || user.b("HideFromResume")))return row
        if(!user.b("HideFromResume") && user.b("Played")==stop.completed &&
            (stop.duration<=0 || row.n("RunTimeTicks")==stop.duration) &&
            (stop.source.isBlank() || row.s("ResumeSourceId")==stop.source) &&
            homeResumeTicks(row)==stop.ticks && (!stop.completed || row.progress()==0L && local==0L))return row
        val copy=row.copy()
        if(stop.duration>0)copy.put("RunTimeTicks",stop.duration)
        if(stop.source.isNotBlank())copy.put("ResumeSourceId",stop.source)
        val data=copy.obj("UserData").put("HideFromResume",false).put("Played",stop.completed)
        if(local>0 && stop.ticks>0){
            // Keep the server choice separate when the last report failed.
            copy.put("LocalPositionTicks",stop.ticks)
        }else{
            copy.remove("LocalPositionTicks")
            data.put("PlaybackPositionTicks",stop.ticks)
        }
        return copy.put("UserData",data)
    }

    fun resume(owner:Long,server:List<Json>,firstPage:Boolean=true):List<Json>{
        val rows=server.associateBy{it.s("Id")}
        val recent=if(firstPage)stops.filter{it.owner==owner && it.ticks>0 &&
            !it.id.startsWith("lp~") && it.item.s("Type") in listOf("Movie","Episode","Video") &&
            (it.id !in rows || now()-it.at<REPORT_WINDOW_MS)} else emptyList()
        val ordered=recent.map{rows[it.id]?:it.item}+server
        return ordered.distinctBy{it.s("Id")}.map{apply(owner,it)}.filter{
            !it.obj("UserData").b("HideFromResume") && !it.obj("UserData").b("Played") &&
                (homeResumeTicks(it)>0 || find(owner,it.s("Id"))==null)
        }
    }
}

@Composable internal fun rememberPlayback(item:Json):Json{
    val stop=Api.playback.find(Api.login,item.s("Id"))
    return remember(item,stop,Api.login){Api.withPosition(item)}
}
