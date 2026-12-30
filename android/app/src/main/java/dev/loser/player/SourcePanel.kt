package dev.loser.player

import android.content.Intent
import android.content.Context
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.*
import androidx.compose.ui.graphics.*
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import java.util.Locale
import kotlinx.coroutines.CancellationException

private fun String.language()=when(lowercase(Locale.ROOT)){
    "zho","zh","chi","cmn"->"中文"
    "chs","zh-cn","zh-hans"->"简体中文"
    "cht","zh-tw","zh-hant"->"繁体中文"
    "eng","en"->"英语"
    "jpn","ja"->"日语"
    "kor","ko"->"韩语"
    "yue"->"粤语"
    "und"->""
    else->this
}
internal fun Json.trackTitle():String {
    val audio=s("Type").equals("Audio",true)
    val label=s("DisplayTitle").ifBlank{s("Title")}
    val codec=s("Codec").uppercase(Locale.ROOT).replace("HDMV_PGS_SUBTITLE","PGS").replace("PGSSUB","PGS").replace("SUBRIP","SRT")
    val channels=when(val c=n("Channels").toInt()){
        0->"";1->"单声道";2->"立体声";6->"5.1";8->"7.1";else->"$c 声道"
    }
    val parts=listOf(label,s("Language").language(),codec,channels,if(b("IsExternal"))"外挂" else "",if(b("IsForced"))"强制" else "")
    return parts.fold(mutableListOf<String>()){result,text->
        if(text.isNotBlank() && result.none{it.contains(text,true)})result.add(text)
        result
    }.joinToString(" · ").ifBlank{(if(audio)"音轨 " else "字幕 ")+n("Index")}
}

internal fun rateLabel(src:Json,runTimeTicks:Long):String{
    val ticks=src.n("RunTimeTicks").takeIf{it>0}?:runTimeTicks
    val declared=src.n("Bitrate").coerceAtLeast(src.n("BitRate"))
    val size=src.n("Size")
    val rate=when{
        declared>0->declared.toDouble()
        ticks>0 && size>0 -> size.toDouble()*8e7/ticks
        else ->return "码率未知"
    }
    return (if(declared>0)"" else "约 ")+if(rate>=1e6)"%.1f Mbps".format(Locale.ROOT,rate/1e6) else "%.0f kbps".format(Locale.ROOT,rate/1000)
}
internal fun videoFormat(t:Json):String{
    val w=t.n("Width")
    val h=t.n("Height")
    val pixel=if(w>0 && h>0)"$w×$h" else ""
    val hdr=t.s("VideoRangeType").ifBlank{t.s("VideoRange")}.takeUnless{it.equals("SDR",true)}.orEmpty()
    val depth=t.n("BitDepth").takeIf{it>0}?.let{"$it bit"}.orEmpty()
    return listOf(pixel,t.s("Codec").uppercase(Locale.ROOT),depth,hdr).filter{it.isNotBlank()}.joinToString(" · ")
}

internal fun Json.specs(ticks:Long):String{
    val v=list("MediaStreams").firstOrNull{it.s("Type").equals("Video",true)}
    return listOf(s("Container").uppercase(Locale.ROOT),v?.let{videoFormat(it)}.orEmpty(),rateLabel(this,ticks),
        n("Size").takeIf{it>0}?.let{bytes(it)}.orEmpty()).filter{it.isNotBlank()}.joinToString("   ·   ")
}
internal fun Json.tracksOf(kind:String)=list("MediaStreams").filter{
    it.s("Type").equals(kind,true) && it.optInt("Index",-1)>=0
}.distinctBy{it.n("Index")}

@Composable private fun RowScope.Choice(name:String,value:String,action:(()->Unit)?){
    val control=if(action==null)Modifier.background(Panel,Shape) else Modifier.action(run=action)
    Column(Modifier.weight(1f).then(control).heightIn(min=66.dp).padding(horizontal=11.dp,vertical=9.dp),
        verticalArrangement=Arrangement.spacedBy(3.dp)){
        Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.SpaceBetween){
            Text(name,color=Gray,fontSize=12.sp)
            if(action!=null)Text("⌄",fontSize=14.sp,color=Gray)
        }
        Text(value,fontSize=13.sp,fontWeight=FontWeight.Medium,maxLines=1,overflow=TextOverflow.Ellipsis)
    }
}

internal fun Json.preferredSource(resume:Boolean=false):Json? {
    val sources=list("MediaSources")
    if(resume){
        val previous=s("ResumeSourceId")
        if(previous.isNotBlank())sources.firstOrNull{it.s("Id")==previous}?.let{return it}
    }
    val id=s("PreferredSourceId")
    return sources.firstOrNull{id.isNotEmpty() && it.s("Id")==id}?:sources.firstOrNull()
}

internal fun startPlayback(context:Context,item:Json,src:String="",ticks:Long=homeResumeTicks(item),audio:Int?=null,subtitle:Int?=null,quick:Boolean=false,direct:Boolean=false){
    val id=item.s("Id")
    val known=if(quick)Api.recentDetail(id)?.let(Api::withPosition) else item
    val start=if(direct && (known?:item).obj("UserData").b("HideFromResume"))0L else ticks
    val source=src.ifEmpty{known?.preferredSource(resume=direct && start>0)?.s("Id").orEmpty()}
    val cmd=Intent(context,PlayerActivity::class.java).putExtra("id",id).putExtra("src",source)
        .putExtra("ticks",start).putExtra("direct",direct).putExtra("owner",Api.login).putExtra("label",item.display())
    audio?.let{cmd.putExtra("audio",it)}
    subtitle?.let{cmd.putExtra("subtitle",it)}
    val ticket=if(known!=null || direct)Api.beginLaunch(context,known?:item,source,start,audio,subtitle,fetchDetail=known==null)?:return else 0L
    try{context.startActivity(cmd.putExtra("ticket",ticket))}
    catch(e:android.content.ActivityNotFoundException){
        Api.discardLaunch(ticket)
        android.widget.Toast.makeText(context,"找不到播放窗口",android.widget.Toast.LENGTH_SHORT).show()
    }
}

internal fun Json.qualityBadge():String{
    val video=list("MediaStreams").firstOrNull{it.s("Type").equals("Video",true)}?:return ""
    val width=video.n("Width")
    val height=video.n("Height")
    return when{
        width>=7000 || height>=4000->"8K"
        width>=3500 || height>=2000->"4K"
        width>=2400 || height>=1350->"1440p"
        width>=1800 || height>=1000->"1080p"
        width>=1200 || height>=700->"720p"
        height>0->"${height}p"
        else->""
    }
}

internal fun Json.sourceSummary(ticks:Long):String{
    val length=n("RunTimeTicks").takeIf{it>0}?:ticks
    val parts=mutableListOf(qualityBadge(),specs(ticks))
    val video=list("MediaStreams").firstOrNull{it.s("Type")=="Video"}
    val fps=video?.optDouble("AverageFrameRate")?.takeIf{it>0 && it.isFinite()}
        ?:video?.optDouble("RealFrameRate")?.takeIf{it>0 && it.isFinite()}
    if(fps!=null)parts+="%.3f".format(Locale.ROOT,fps).trimEnd('0').trimEnd('.')+" fps"
    if(length>0)parts+=duration(length/10000)
    val tracks=list("MediaStreams")
    val audio=tracks.count{it.s("Type")=="Audio"}
    val subs=tracks.count{it.s("Type")=="Subtitle"}
    if(audio>0)parts+="$audio 条音轨"
    if(subs>0)parts+="$subs 条字幕"
    return parts.filter{it.isNotBlank()}.joinToString("   ·   ")
}

internal fun Json.mergeVersion(other:Json):Json {
    if(s("Id").isEmpty() || s("Id")!=other.s("Id"))return this
    val copy=copy()
    for(k in listOf("Bitrate","Size","RunTimeTicks","Container","DefaultAudioStreamIndex","DefaultSubtitleStreamIndex")){
        if(!other.isNull(k) && other.s(k).isNotBlank() && (k.startsWith("Default") || other.s(k)!="0"))copy.put(k,other.get(k))
    }
    val newer=other.list("MediaStreams")
    if(newer.isNotEmpty()){
        val combined=newer.map{it.copy()}.toMutableList()
        for(old in list("MediaStreams")){
            val match=combined.firstOrNull{
                it.s("Type")==old.s("Type") && (it.s("Type")=="Video" || it.n("Index")==old.n("Index"))
            }
            if(match==null)combined.add(old)
            else for(k in listOf("Width","Height","BitDepth","Codec","VideoRangeType","VideoRange","AverageFrameRate","RealFrameRate","DisplayTitle","Language")){
                if(!old.isNull(k) && (match.s(k).isBlank() || match.s(k)=="0"))match.put(k,old.get(k))
            }
        }
        copy.put("MediaStreams",org.json.JSONArray(combined))
    }
    return copy
}

internal fun Json.trackLabel(kind:String,choice:Int?):String{
    if(choice == -1)return "关闭字幕"
    val tracks=tracksOf(kind)
    if(tracks.isEmpty())return "暂无信息"
    val index=choice?:optInt("Default"+kind+"StreamIndex",-1)
    val named=tracks.find{it.optInt("Index")==index}?:tracks.find{it.b("IsDefault")}
    return if(choice==null)named?.let{"自动 · "+it.trackTitle()}?:"自动" else named?.trackTitle()?:"自动"
}

// This state belongs to the detail screen. Scrolling the controls off screen
// must not cancel metadata loading or change the selected streams.
internal class EditionSelection(val sources:List<Json>,val current:Json?,
    private val audioState:MutableState<Int?>,private val subState:MutableState<Int?>,
    val status:String,val retry:()->Unit,val select:(String)->Unit){
    var audio by audioState
    var subtitle by subState
}

internal fun preferredEdition(sources:List<Json>,picked:String,preferred:String)=
    sources.firstOrNull{picked.isNotBlank() && it.s("Id")==picked}
        ?:sources.firstOrNull{preferred.isNotBlank() && it.s("Id")==preferred}?:sources.firstOrNull()

@Composable internal fun rememberEditions(item:Json?,id:String):EditionSelection{
    val account=Api.login
    var picked by rememberSaveable(id,account){mutableStateOf("")}
    val enriched=remember(item,account){mutableStateMapOf<String,Json>()}
    val sources=item?.list("MediaSources").orEmpty().map{enriched[it.s("Id")]?:it}
    val previous=item?.takeIf{homeResumeTicks(it)>0}?.s("ResumeSourceId").orEmpty()
    val src=preferredEdition(sources,picked.ifBlank{previous},item?.s("PreferredSourceId").orEmpty())
    val sid=src?.s("Id").orEmpty()
    val draft=item?.optJSONObject("Draft")?.takeIf{it.s("Source")==sid}
    val audio=rememberSaveable(id,sid,account){mutableStateOf((draft?.opt("Audio") as? Number)?.toInt())}
    val subtitle=rememberSaveable(id,sid,account){mutableStateOf((draft?.opt("Subtitle") as? Number)?.toInt())}
    var status by remember(item,sid,account){mutableStateOf("")}
    var attempt by remember(item,sid,account){mutableIntStateOf(0)}
    LaunchedEffect(item,sid,account,attempt){
        if(src!=null && sid.isNotEmpty() && sid !in enriched &&
            (src.qualityBadge().isBlank() || src.tracksOf("Audio").isEmpty() && src.tracksOf("Subtitle").isEmpty())){
            status="正在读取版本信息"
            try{
                val fresh=Api.call("source-info","ID" to id,"Source" to sid,"LoginID" to account)
                if(fresh.s("Id")==sid && Api.login==account)enriched[sid]=src.mergeVersion(fresh)
                status=""
            }catch(e:CancellationException){throw e}
            catch(_:Exception){status="读取失败，点此重试"}
        }
    }
    return EditionSelection(sources,src,audio,subtitle,status,{attempt++},{picked=it})
}

@Composable internal fun EditionCard(source:Json,index:Int,ticks:Long,versions:EditionSelection,coverage:Json?=null){
    val selected=source===versions.current
    Column(Modifier.fillMaxWidth().padding(horizontal=Inset).action(selected){versions.select(source.s("Id"))}.padding(15.dp),
        verticalArrangement=Arrangement.spacedBy(7.dp)){
        Row(verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(12.dp)){
            Text(source.s("Name").ifBlank{"版本 "+(index+1)},Modifier.weight(1f),fontWeight=FontWeight.Bold,
                fontSize=15.sp,lineHeight=21.sp,color=if(selected)Lime else TextInk,maxLines=2,overflow=TextOverflow.Ellipsis)
            Text(if(selected)"✓  当前版本" else "选择版本  ›",color=if(selected)Lime else Gray,fontSize=13.sp)
        }
        Text(source.sourceSummary(ticks),fontSize=13.sp,lineHeight=21.sp,color=Gray)
        if(coverage!=null)Coverage(coverage)
        if(selected)Text("音轨  "+source.trackLabel("Audio",versions.audio)+"    ·    字幕  "+source.trackLabel("Subtitle",versions.subtitle),
            fontSize=13.sp,lineHeight=21.sp,color=Lime)
    }
}

@Composable internal fun PlayOptions(item:Json,versions:EditionSelection,
    allEpisodes:(()->Unit)?=null,watch:@Composable RowScope.()->Unit,extra:@Composable RowScope.()->Unit){
    val context=LocalContext.current
    val id=item.s("Id")
    val sources=versions.sources
    val src=versions.current
    val ticks=item.n("RunTimeTicks")
    val sid=src?.s("Id").orEmpty()
    key(id,sid){
        val audio=versions.audio
        val subtitle=versions.subtitle
        var dialog by remember{mutableStateOf("")}
        val audioList=src?.tracksOf("Audio").orEmpty()
        val subList=src?.tracksOf("Subtitle").orEmpty()
        fun play(from:Long)=startPlayback(context,item,sid,from,audio,subtitle)
        val initial=remember{FocusRequester()}
        var entered by rememberSaveable{mutableStateOf(false)}
        val hidden=item.obj("UserData").b("HideFromResume")
        val played=item.obj("UserData").b("Played")
        var previous by remember{mutableStateOf(hidden to played)}
        LaunchedEffect(hidden,played){
            val changed=previous!=(hidden to played)
            previous=hidden to played
            if(tv && (changed || !entered)){
                entered=true
                withFrameNanos{}
                runCatching{initial.requestFocus()}
            }
        }
        val ep=if(item.s("Type")=="Episode")" · 第 "+item.n("IndexNumber")+" 集" else ""
        val server=resumeTicks(item)
        val local=localResumeTicks(item)
        val resume=homeResumeTicks(item)
        Column(verticalArrangement=Arrangement.spacedBy(10.dp)){
            if(local>0L)Hint("继续播放使用本机进度，尚未同步到服务器")
            Strip{
                Lead(playLabel(resume,ep),Modifier.focusRequester(initial)){play(resume)}
                if(local>0 && server>0 && server!=local)Pill("服务器  "+duration(server/10000)){play(server)}
                watch()
                if(allEpisodes!=null)Pill(if(tv)"全部剧集" else "选集",click=allEpisodes)
                if(resume>0L)Pill("从头播放"){play(0)}
                extra()
            }
            if(src!=null){
                Row(Modifier.widthIn(max=740.dp).fillMaxWidth(),horizontalArrangement=Arrangement.spacedBy(8.dp)){
                    Choice("版本",src.s("Name").ifBlank{"原画"}){dialog="版本"}
                    Choice("音轨",src.trackLabel("Audio",audio),if(audioList.isNotEmpty()){{dialog="音轨"}}else null)
                    Choice("字幕",src.trackLabel("Subtitle",subtitle)){dialog="字幕"}
                }
                if(versions.status.isNotEmpty())Text(versions.status,Modifier.action(run=versions.retry).padding(13.dp),fontSize=13.sp,color=Gray)
            }
        }
        if(dialog.isNotBlank()){
            val isAudio=dialog=="音轨"
            val choice=if(isAudio)audio else subtitle
            fun select(index:Int?){if(isAudio)versions.audio=index else versions.subtitle=index;dialog=""}
            RemoteAlertDialog(onDismissRequest={dialog=""},title={Heading("选择"+dialog)},confirmButton={Pill("收起"){dialog=""}},text={
                @Composable fun option(text:String,checked:Boolean,run:()->Unit){
                    Text(text,Modifier.fillMaxWidth().action(checked,run=run).padding(14.dp),
                        fontSize=14.sp,lineHeight=21.sp,color=if(checked)Lime else TextInk)
                }
                LazyColumn(Modifier.heightIn(max=390.dp),verticalArrangement=Arrangement.spacedBy(6.dp)){
                    if(dialog=="版本"){
                        itemsIndexed(sources){i,v->
                            option(v.s("Name").ifBlank{"版本 "+(i+1)}+"\n"+v.specs(ticks),sid==v.s("Id")){
                                versions.select(v.s("Id"));dialog=""
                            }
                        }
                    }else{
                        item{option("自动选择",choice==null){select(null)}}
                        if(!isAudio)item{option("关闭字幕",choice == -1){select(-1)}}
                        items(if(isAudio)audioList else subList){tr->
                            val index=tr.optInt("Index")
                            option(tr.trackTitle(),choice==index){select(index)}
                        }
                    }
                }
            })
        }
    }
}

