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

internal fun Json.preferredSource():Json? {
    val sources=list("MediaSources")
    val id=s("PreferredSourceId")
    return sources.firstOrNull{id.isNotEmpty() && it.s("Id")==id}?:sources.firstOrNull()
}

internal fun startPlayback(context:Context,item:Json,src:String="",ticks:Long=item.progress(),audio:Int?=null,subtitle:Int?=null,quick:Boolean=false){
    val id=item.s("Id")
    val known=if(quick)Api.recentDetail(id) else item
    val source=src.ifEmpty{known?.preferredSource()?.s("Id").orEmpty()}
    val cmd=Intent(context,PlayerActivity::class.java).putExtra("id",id).putExtra("src",source)
        .putExtra("ticks",ticks).putExtra("owner",Api.login).putExtra("label",item.display())
    audio?.let{cmd.putExtra("audio",it)}
    subtitle?.let{cmd.putExtra("subtitle",it)}
    val ticket=if(known!=null)Api.beginLaunch(context,known,source,ticks,audio,subtitle)?:return else 0L
    try{context.startActivity(cmd.putExtra("ticket",ticket))}
    catch(e:android.content.ActivityNotFoundException){
        Api.discardLaunch(ticket)
        android.widget.Toast.makeText(context,"找不到播放窗口",android.widget.Toast.LENGTH_SHORT).show()
    }
}

@Composable internal fun PlayOptions(item:Json,allEpisodes:(()->Unit)?=null,extra:@Composable RowScope.()->Unit){
    val context=LocalContext.current
    val id=item.s("Id")
    val sources=item.list("MediaSources")
    val ticks=item.n("RunTimeTicks")
    var version by rememberSaveable(id){mutableStateOf("")}
    val src=sources.firstOrNull{version.isNotEmpty() && it.s("Id")==version}?:item.preferredSource()
    val sid=src?.s("Id").orEmpty()
    key(id,sid){
        var audio by rememberSaveable{mutableStateOf<Int?>(null)}
        var subtitle by rememberSaveable{mutableStateOf<Int?>(null)}
        var dialog by remember{mutableStateOf("")}
        var enriched by remember(src){mutableStateOf<Json?>(null)}
        var meta by remember(src){mutableStateOf("")}
        var attempt by remember{mutableIntStateOf(0)}
        LaunchedEffect(src,attempt){
            if(src!=null && sid.isNotEmpty() && src.tracksOf("Audio").isEmpty() && src.tracksOf("Subtitle").isEmpty()){
                meta="正在读取音轨与字幕"
                runCatching{Api.call("source-info","ID" to id,"Source" to sid)}.onSuccess{fresh->
                    val copy=src.copy()
                    for(k in listOf("Bitrate","Size","RunTimeTicks","MediaStreams","Container","DefaultAudioStreamIndex","DefaultSubtitleStreamIndex")){
                        if(!fresh.isNull(k) && (k=="MediaStreams" || fresh.s(k).isNotBlank() && fresh.s(k)!="0"))copy.put(k,fresh.get(k))
                    }
                    enriched=copy
                    meta=""
                }.onFailure{meta="读取失败，点此重试"}
            }
        }
        val selected=enriched?:src?:json()
        val audioList=selected.tracksOf("Audio")
        val subList=selected.tracksOf("Subtitle")
        fun label(tracks:List<Json>,choice:Int?,default:String):String{
            if(choice == -1)return "关闭字幕"
            if(tracks.isEmpty())return "暂无信息"
            val value=choice?:selected.optInt(default,-1)
            val named=tracks.find{it.optInt("Index")==value}?:tracks.find{it.b("IsDefault")}
            return if(choice==null)named?.let{"自动 · "+it.trackTitle()}?:"自动" else named?.trackTitle()?:"自动"
        }
        fun play(from:Long)=startPlayback(context,item,sid,from,audio,subtitle)
        val initial=remember{FocusRequester()}
        var entered by rememberSaveable{mutableStateOf(false)}
        LaunchedEffect(Unit){
            if(tv && !entered && (allEpisodes!=null || resumeTicks(item)>0L)){
                entered=true
                runCatching{initial.requestFocus()}
            }
        }
        val ep=if(item.s("Type")=="Episode")" · 第 "+item.n("IndexNumber")+" 集" else ""
        val resume=resumeTicks(item)
        val local=item.n("LocalPositionTicks")
        val label=if(resume>0L)(if(local>0)"服务器  " else "续播  ")+duration(resume/10000) else "立即播放"+ep
        Column(verticalArrangement=Arrangement.spacedBy(10.dp)){
            if(local>0L){
                Hint("本机进度尚未同步，选择这次从哪里继续")
                Pill("本机  "+duration(local/10000)){play(local)}
            }
            if(!tv && allEpisodes!=null){
                Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(10.dp)){
                    Lead(label,Modifier.weight(1f)){play(resume)}
                    Pill("选集",click=allEpisodes)
                }
            }
            Strip{
                if(tv || allEpisodes==null)Lead(label,Modifier.focusRequester(initial)){play(resume)}
                if(tv && allEpisodes!=null)Pill("全部剧集",click=allEpisodes)
                if(resume>0L)Pill("从头播放"){play(0)}
                extra()
            }
            if(src!=null){
                Row(Modifier.widthIn(max=740.dp).fillMaxWidth(),horizontalArrangement=Arrangement.spacedBy(8.dp)){
                    Choice("版本",src.s("Name").ifBlank{"原画"}){dialog="版本"}
                    Choice("音轨",label(audioList,audio,"DefaultAudioStreamIndex"),if(audioList.isNotEmpty()){{dialog="音轨"}}else null)
                    Choice("字幕",label(subList,subtitle,"DefaultSubtitleStreamIndex")){dialog="字幕"}
                }
                val specs=selected.specs(ticks)
                if(specs.isNotBlank())Text(specs,fontSize=12.sp,lineHeight=18.sp,color=Gray)
                if(meta.isNotEmpty())Text(meta,Modifier.action{attempt++}.padding(13.dp),fontSize=13.sp,color=Gray)
            }
        }
        if(dialog.isNotBlank()){
            val isAudio=dialog=="音轨"
            val choice=if(isAudio)audio else subtitle
            fun select(index:Int?){if(isAudio)audio=index else subtitle=index;dialog=""}
            AlertDialog(onDismissRequest={dialog=""},title={Heading("选择"+dialog)},confirmButton={Pill("收起"){dialog=""}},text={
                @Composable fun option(text:String,checked:Boolean,run:()->Unit){
                    Text(text,Modifier.fillMaxWidth().action(checked,run=run).padding(14.dp),
                        fontSize=14.sp,lineHeight=21.sp,color=if(checked)Lime else TextInk)
                }
                LazyColumn(Modifier.heightIn(max=390.dp),verticalArrangement=Arrangement.spacedBy(6.dp)){
                    if(dialog=="版本"){
                        itemsIndexed(sources){i,v->
                            option(v.s("Name").ifBlank{"版本 "+(i+1)}+"\n"+v.specs(ticks),sid==v.s("Id")){
                                version=v.s("Id");dialog=""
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

