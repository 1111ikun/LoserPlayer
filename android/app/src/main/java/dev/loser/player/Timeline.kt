package dev.loser.player

import java.util.Locale
import kotlin.math.abs

internal data class Chapter(val at:Long,val name:String,val type:String="Chapter",val end:Long=0,val tag:String="",val imageIndex:Int=-1) {
    val marker get()=type.lowercase(Locale.ROOT).replace("_","").replace("-","").replace(" ","")
    val label get()=when(marker){
        "introstart"->"片头开始"
        "introend"->"片头结束"
        "creditsstart","outrostart"->"片尾开始"
        "creditsend","outroend"->"片尾结束"
        else->""
    }
    val title get()=name.trim().takeUnless{it.isBlank() || numbered.matches(it) || it.equals(type,true)}.orEmpty()
    fun display(index:Int):String {
        val text=title
        val key=label.ifBlank{when {
            opening.matches(text) || text.equals("intro",true)->"片头"
            closing.matches(text)->"片尾"
            else->""
        }}
        return when {
            key.isBlank()->text.ifBlank{"章节 "+(index+1)}
            text.isBlank() || key==text || key.startsWith(text) || text.equals("IntroDB",true)->key
            else->"$key  ·  $text"
        }
    }
}
internal fun Json.chapters()=list("Chapters").mapIndexedNotNull { i,it->
    if(!it.has("StartPositionTicks") || it.n("StartPositionTicks")<0)return@mapIndexedNotNull null
    val tag=it.s("ImageTag")
    Chapter(it.n("StartPositionTicks")/10000,sequenceOf("Name","Title","DisplayTitle").map{key->it.s(key).trim()}
        .firstOrNull{value->value.isNotEmpty() && !numbered.matches(value) && !value.equals(it.s("MarkerType"),true)}.orEmpty(),it.s("MarkerType"),it.n("EndPositionTicks")/10000,
        tag,if(tag.isEmpty())-1 else it.optInt("ChapterIndex",i))
}

internal data class Window(val start:Long,val end:Long,val explicit:Boolean) {
    fun contains(t:Long)=t>=start && t<end
}
internal data class Timeline(val points:List<Chapter>,val intro:Window?,val credits:Window?) {
    fun active(ms:Long)=points.indexOfLast{it.at<=ms}
    fun hasNext(ms:Long,episode:Boolean,next:Int)=episode && next>=0 && credits?.contains(ms)==true
}

private val opening=Regex("""(op[0-9]*|opening( credits)?|片头曲?|片頭曲?|オープニング)([\s\p{Punct}]+\d+)?""",RegexOption.IGNORE_CASE)
private val closing=Regex("""(ed[0-9]*|ending( credits)?|end credits|credits|outro|片尾曲?|エンディング)([\s\p{Punct}]+\d+)?""",RegexOption.IGNORE_CASE)
private val numbered=Regex("""(?:(?:chapter|章节|章節)[\s.#_-]*\d+|第\d+章|\d+(?::\d{2}){1,2}(?:[.,]\d+)?|\d+)""",RegexOption.IGNORE_CASE)

private fun markers(rows:List<Chapter>,d:Long):Pair<Window?,Window?> {
    var op:Chapter?=null
    var intro:Chapter?=null
    var first:Chapter?=null
    var last:Long?=null
    var credits:Chapter?=null
    var ending:Chapter?=null
    var finish:Long?=null
    var boundary=d
    for(i in rows.indices.reversed()) {
        val entry=rows[i]
        val next=rows.getOrNull(i+1)
        if(next!=null && next.at>entry.at) boundary=next.at
        val row=entry.copy(end=if(entry.end>entry.at) minOf(entry.end,boundary) else boundary)
        val name=row.name.lowercase(Locale.ROOT)
        when {
            row.marker=="introstart" ->first=row
            row.marker=="introend"->last=row.at
            row.marker in listOf("creditsstart","outrostart")->credits=row
            row.marker in listOf("creditsend","outroend")->finish=row.at
            name in listOf("片头结束","片頭結束","intro end")->last=row.at
            name in listOf("片尾结束","片尾結束","credits end")->finish=row.at
            row.at<d*0.4 && row.end-row.at<=360000 && row.end<d*0.55 -> {
                if(opening.matches(name))op=row else if(name=="intro")intro=row
            }
            row.at>d*0.6 && closing.matches(name)->ending=row
        }
    }
    val preferred=first?:op?:intro
    val start=preferred?.at?:0L
    val stop=last?:preferred?.end?:0L
    val i=if(stop>start && stop<d*0.55 && (last!=null || stop-start<=360000)) Window(start,stop,true) else null
    val c=(credits?:ending)?.let{ val end=finish?:it.end
        if(it.at>d*0.5 && it.at<end) Window(it.at,end,true) else null }
    return i to c
}
internal fun timeline(server:List<Chapter>,file:List<Chapter>,d:Long,head:Long,tail:Long):Timeline {
    fun clean(rows:List<Chapter>)=rows.filter{it.at>=0 && (d<=0 || it.at<d)}.sortedBy{it.at}
    val a=clean(server)
    val b=clean(file)
    val points=ArrayList<Chapter>()
    fun rank(c:Chapter)=(if(c.label.isNotEmpty())8 else 0)+(if(c.title.isEmpty())0 else 6)
    for(r in (a+b).sortedBy{it.at}) {
        val prev=points.lastOrNull()
        if(prev==null || r.at-prev.at>50)points+=r
        else {
            val best=if(rank(r)>rank(prev))r else prev
            val other=if(best===r)prev else r
            val art=if(best.tag.isNotBlank())best else other
            points[points.lastIndex]=best.copy(name=best.title.ifBlank{other.title},tag=art.tag,imageIndex=art.imageIndex)
        }
    }
    if(d<=0)return Timeline(points,null,null)
    val (si,sc)=markers(a,d)
    val (fi,fc)=markers(b,d)
    val credits=when {
        sc!=null && fc!=null && abs(sc.start-fc.start)<=2000 ->sc.copy(end=minOf(sc.end,fc.end))
        else ->sc?:fc?:Window(if(tail in 1 until d) d-tail else d*95/100,d,false)
    }
    val intro=si?:fi?:if(head in 1 until credits.start)Window(0,head,false) else null
    return Timeline(points,intro,credits)
}
internal fun Json.afterWatch(mark:Boolean)=copy().also{row->
    val data=row.obj("UserData")
    row.put("LocalPositionTicks",0L)
    if(mark)data.put("Played",true).put("PlaybackPositionTicks",0L)
    else data.put("HideFromResume",true)
    row.put("UserData",data)
}

internal fun localResumeTicks(item:Json):Long{
    if(item.obj("UserData").b("HideFromResume"))return 0L
    val length=item.n("RunTimeTicks")
    return item.n("LocalPositionTicks").takeIf{it>0 && (length<=0 || it<length)}?:0L
}

// All primary actions start at the same position. Detail also offers the
// server position when a report is still pending.
internal fun homeResumeTicks(item:Json):Long{
    return localResumeTicks(item).takeIf{it>0}?:resumeTicks(item)
}

internal fun playLabel(ticks:Long,suffix:String="")=
    if(ticks>0)"继续播放  "+duration(ticks/10000) else "立即播放"+suffix

internal fun resumeTicks(item:Json):Long{
    val ticks=item.progress()
    val length=item.n("RunTimeTicks")
    return if(ticks>0 && (length<=0 || ticks<length) && !item.obj("UserData").b("Played"))ticks else 0L
}

internal fun playbackProblem(message:String,decoder:Boolean):String=when{
    message.contains("校验失败")->message
    message.contains("HTTP 401") || message.contains("HTTP 403") || message.contains("登录")->"请检查登录状态和播放权限 · $message"
    message.contains("HTTP 5")->"服务器暂时不可用，请稍后重试 · $message"
    decoder->"当前内核解码失败 · $message"
    message.contains("IO_") || message.contains("节点")->"视频读取中断，请检查网络或线路 · $message"
    else->message
}
internal fun nextIndex(episodes:List<Json>,id:String):Int {
    val i=episodes.indexOfFirst{it.s("Id")==id}
    if(i<0)return -1
    val thisSeason=episodes[i].n("ParentIndexNumber")
    val thisEpisode=episodes[i].n("IndexNumber")
    for(j in i+1..episodes.lastIndex){
        val other=episodes[j]
        val season=other.n("ParentIndexNumber")
        val number=other.n("IndexNumber")
        if(thisSeason==0L && season!=0L)return -1
        if(season>thisSeason || (season==thisSeason && number>thisEpisode))return j
    }
    return -1
}

// The last engine sample includes both the packet queue and contiguous
// disk data. Use the live queue if it has already passed that endpoint.
internal fun bufferUntil(position:Long,length:Long,queue:Double,measuredEnd:Long):Long{
    if(length<=0)return position
    val queued=if(queue.isFinite())queue.coerceAtLeast(0.0)*1000 else 0.0
    return maxOf((position+queued).toLong(),measuredEnd).coerceIn(position.coerceAtMost(length),length)
}
