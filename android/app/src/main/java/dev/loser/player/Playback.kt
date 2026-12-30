@file:androidx.annotation.OptIn(androidx.media3.common.util.UnstableApi::class)
package dev.loser.player

import android.content.Context
import android.net.Uri
import android.app.ActivityManager
import android.os.SystemClock
import androidx.media3.exoplayer.analytics.AnalyticsListener
import androidx.media3.exoplayer.mediacodec.MediaCodecUtil
import android.view.SurfaceView
import androidx.media3.common.*
import androidx.media3.common.text.CueGroup
import androidx.media3.extractor.metadata.id3.ChapterFrame
import androidx.media3.extractor.metadata.id3.TextInformationFrame
import androidx.media3.extractor.text.DefaultSubtitleParserFactory
import androidx.media3.extractor.text.Subtitle
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import androidx.media3.datasource.*
import androidx.media3.exoplayer.*
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.exoplayer.upstream.DefaultAllocator
import androidx.media3.ui.AspectRatioFrameLayout
import androidx.media3.ui.SubtitleView
import java.io.File
import java.io.IOException
import java.nio.ByteBuffer

// No loopback service. ExoPlayer and libmpv operate on the same authorized
// playback session, with 64-bit offsets all the way to the Go disk cache.
internal fun containerOrder(group:String,format:String?):Int =
    group.substringAfterLast(':').toIntOrNull()
        ?:format?.substringAfterLast(':')?.toIntOrNull()?:Int.MAX_VALUE

// Only shorten the first start. DefaultLoadControl still owns steady-state
// buffering, memory limits, seeks and recovery after an underrun.
internal fun startBufferMs(bytes:Long,elapsedMs:Long,bitrate:Long,speed:Float):Int {
    if(bytes<256*1024 || elapsedMs<=0 || bitrate<=0 || speed<=0)return 650
    val ratio=bytes*8000.0/elapsedMs/bitrate/speed
    return when {ratio>=4.0->250;ratio>=2.0->400;else->650}
}

internal class FirstLoad(target:Int,private val bitrate:Long):DefaultLoadControl(
    DefaultAllocator(true,C.DEFAULT_BUFFER_SEGMENT_SIZE),6000,20000,650,1800,target,
    DEFAULT_PRIORITIZE_TIME_OVER_SIZE_THRESHOLDS,DEFAULT_BACK_BUFFER_DURATION_MS,DEFAULT_RETAIN_BACK_BUFFER_FROM_KEYFRAME
){
    private val since=SystemClock.elapsedRealtime()
    @Volatile private var bytes=0L
    @Volatile private var complete=false
    fun received(n:Int){if(!complete)bytes+=n}
    override fun shouldStartPlayback(parameters:LoadControl.Parameters):Boolean {
        val normal=super.shouldStartPlayback(parameters)
        if(complete)return normal
        if(normal || parameters.rebuffering){complete=true;return normal}
        val speed=parameters.playbackSpeed
        val minimum=startBufferMs(bytes,SystemClock.elapsedRealtime()-since,bitrate,speed)
        if(minimum<650 && parameters.bufferedDurationUs>=minimum*1000L*speed){
            complete=true
            return true
        }
        return false
    }
}

internal class EngineSource(private val key:Long,private val size:Long,private val initial:FirstLoad?=null):BaseDataSource(false){
    private var address:Uri?=null
    private var pos=0L
    private var left=0L
    private val buffer=ByteBuffer.allocateDirect(128*1024)
    override fun getUri()=address
    override fun open(spec:DataSpec):Long {
        require(spec.uri.scheme=="lpmedia")
        transferInitializing(spec)
        if(spec.position !in 0..size)throw IOException("超出文件范围")
        buffer.limit(0)
        address=spec.uri;pos=spec.position
        left=if(spec.length==C.LENGTH_UNSET.toLong())size-pos else minOf(size-pos,spec.length)
        transferStarted(spec)
        return left
    }
    override fun read(b:ByteArray,start:Int,length:Int):Int {
        if(length==0)return 0
        if(left<=0)return C.RESULT_END_OF_INPUT
        // Matroska emits many small reads (sometimes 1 byte per call). Batch JNI
        // crossings without fetching past this DataSpec or retaining data after seek.
        if(!buffer.hasRemaining()){
            buffer.clear()
            val received=Native.read(key,pos,buffer,minOf(buffer.capacity().toLong(),left).toInt())
            if(received<0)throw IOException("视频读取中断")
            if(received==0)return C.RESULT_END_OF_INPUT
            initial?.received(received)
            buffer.limit(received)
        }
        val n=minOf(buffer.remaining(),length)
        buffer.get(b,start,n);pos+=n;left-=n;bytesTransferred(n)
        return n
    }
    override fun close(){if(address!=null){address=null;transferEnded()}}
}

internal class Backend(private val ctx:Context,private val view:SurfaceView,private val aspect:AspectRatioFrameLayout,
    private val subtitles:SubtitleView, val data:Json, val mpv:Boolean,start:Long, speed:Float, paused:Boolean, forceBase:Boolean,blocked:String){
    var pos=start
    var total=data.n("Duration")/10000
    var ahead=0.0
    var loaded=false
    var buffering=true
    var ended=false
    var error=""
    var decoderFailure=false
    var videoFailure=false
    var videoName=""
    var audioName=""
    var dropped=0
    var forward=0L
    var firstFrame=false
    var renderedAt=0L
    var codecName=""
    @Suppress("DEPRECATION")
    val route=VideoRoute(view.display?:(ctx as? android.app.Activity)?.windowManager?.defaultDisplay,forceBase,blocked)
    private var lastInfo=0L
    private var readySince=0L
    private var released=false
    var embedded=emptyList<Chapter>()
        private set
    private var originalAspect=0f
    private var picture=Picture()
    private var handle=0L
    private var exo:ExoPlayer?=null
    private var pendingPlay:Boolean?=null
    private val key=data.n("Key")
    private val size=data.n("Size")
    private var sidecar:Subtitle?=null
    private var cueIndex=Int.MIN_VALUE
    private val renderText=Runnable{refreshText()}
    private var sentTrackDefaults=false
    var missingCaption=false
    private val url=Uri.parse("lpmedia://video/stream."+when(data.s("Container").lowercase()){
        "mkv","matroska"->"mkv"
        "mp4","mov","m4v"->"mp4"
        else->"bin"
    })
    init{
        if(mpv){
            aspect.setAspectRatio(0f)
            handle=Native.create(view.holder.surface,view.width,view.height,key,size,start,data.b("Software"),data.b("SDR"))
            check(handle!=0L){"兼容内核初始化失败"}
            speed(speed);pause(paused)
        }else{
            val ram=ctx.getSystemService(ActivityManager::class.java).memoryClass
            val ceiling=when(Api.tier){1->16;2->24;3->32;else->48}
            val target=(ram/5).coerceIn(12,ceiling)*1024*1024
            val bitrate=data.n("Bitrate").takeIf{it>0}?:if(total>0)(size*8000.0/total).toLong() else 0L
            val initial=if(data.b("QuickStart") && !data.b("LocalStart") && bitrate>0 && start==0L)FirstLoad(target,bitrate) else null
            val load=initial?:DefaultLoadControl.Builder().setBufferDurationsMs(6000,20000,if(data.b("LocalStart"))180 else 650,1800).setTargetBufferBytes(target).build()
            val factory=DataSource.Factory {EngineSource(key,size,initial)}
            val sources=DefaultMediaSourceFactory(DefaultDataSource.Factory(ctx,factory),route.extractors)
            val player=ExoPlayer.Builder(ctx,SystemRenderers(ctx,route)).setMediaSourceFactory(sources).setLoadControl(load).build()
            exo=player
            player.addAnalyticsListener(object:AnalyticsListener{
                override fun onVideoDecoderInitialized(eventTime:AnalyticsListener.EventTime,decoderName:String,initializedTimestampMs:Long,initializationDurationMs:Long){
                    codecName=decoderName
                    val info=runCatching{
                        sequenceOf(player.videoFormat?.sampleMimeType,MimeTypes.VIDEO_H265,MimeTypes.VIDEO_DOLBY_VISION)
                            .filterNotNull().distinct().flatMap{MediaCodecUtil.getDecoderInfos(it,false,false).asSequence()}.firstOrNull{it.name==decoderName}
                    }.getOrNull()
                    val kind=when {info?.hardwareAccelerated==true->"硬解";info?.softwareOnly==true->"软解";else->"系统解码"}
                    videoName="$kind · $decoderName"+if(route.profile>0 && info?.mimeType==MimeTypes.VIDEO_H265)" · HEVC" else ""
                }
                override fun onAudioDecoderInitialized(eventTime:AnalyticsListener.EventTime,decoderName:String,initializedTimestampMs:Long,initializationDurationMs:Long){audioName=decoderName}
                override fun onDroppedVideoFrames(eventTime:AnalyticsListener.EventTime,droppedFrames:Int,elapsedMs:Long){dropped+=droppedFrames}
                override fun onRenderedFirstFrame(eventTime:AnalyticsListener.EventTime,output:Any,renderTimeMs:Long){
                    if(!firstFrame)renderedAt=SystemClock.elapsedRealtime()
                    firstFrame=true
                }
            })
            player.addListener(object:Player.Listener{
                override fun onPlayerError(failure:PlaybackException){
                    decoderFailure=failure.errorCode in 3000..5999 || failure.errorCode==PlaybackException.ERROR_CODE_FAILED_RUNTIME_CHECK
                    videoFailure=failure.errorCode in 4000..4999 && (failure as? ExoPlaybackException)?.rendererFormat?.sampleMimeType?.let{MimeTypes.isVideo(it)}!=false
                    error="Exo · "+failure.errorCodeName
                }
                override fun onVideoSizeChanged(videoSize:VideoSize){
                    if(!released && videoSize.height>0){
                        originalAspect=videoSize.width*videoSize.pixelWidthHeightRatio/videoSize.height
                        applyPicture()
                    }
                }
                override fun onIsPlayingChanged(isPlaying:Boolean){refreshText()}
                override fun onPositionDiscontinuity(oldPosition:Player.PositionInfo,newPosition:Player.PositionInfo,reason:Int){refreshText()}
                override fun onPlaybackParametersChanged(playbackParameters:PlaybackParameters){refreshText()}
                override fun onCues(group:CueGroup){if(!released && sidecar==null)subtitles.setCues(group.cues)}
                override fun onMetadata(metadata:Metadata){if(!released)readChapters(metadata)}
                override fun onTracksChanged(tracks:Tracks){
                    if(released)return
                    for(group in tracks.groups)for(index in 0 until group.length){
                        group.getTrackFormat(index).metadata?.let(::readChapters)
                    }
                    if(tracks.containsType(C.TRACK_TYPE_VIDEO) && !tracks.isTypeSupported(C.TRACK_TYPE_VIDEO,true)){
                        decoderFailure=true;videoFailure=true;error="Exo 不支持当前视频格式"
                        return
                    }
                    if(tracks.containsType(C.TRACK_TYPE_AUDIO) && !tracks.isTypeSupported(C.TRACK_TYPE_AUDIO,true)){
                        decoderFailure=true;error="Exo 不支持当前音轨"
                        return
                    }
                    if(!sentTrackDefaults && tracks.groups.isNotEmpty()){
                        sentTrackDefaults=true
                        if(data.n("Audio")>0 && !track(false,data.n("Audio").toInt())){
                            decoderFailure=true;error="Exo 无法选择指定的音轨"
                        }
                        val sub=data.n("Subtitle").toInt()
                        if((sub>0 || sub == -1) && !track(true,sub)){
                            if(sub>ordered(C.TRACK_TYPE_TEXT).sumOf{it.length}){
                                // A stale media scan can advertise a track absent from this cut.
                                // Preserve the video and do not save "off" as a series preference.
                                track(true,-1)
                                missingCaption=true
                            }else{
                                decoderFailure=true;error="Exo 无法显示指定的字幕"
                            }
                        }
                    }
                }
            })
            player.setVideoSurfaceView(view)
            player.setMediaItem(MediaItem.fromUri(url),start)
            player.setPlaybackSpeed(speed)
            // Avoid starting audio alone during an orientation transition.
            if(view.holder.surface.isValid)player.playWhenReady=!paused else pendingPlay=!paused
            player.prepare()
        }
    }
    private fun prop(key:String)=if(handle==0L)"" else Native.property(handle,key)?.toString(Charsets.UTF_8).orEmpty()
    private fun seconds(key:String)=prop(key).toDoubleOrNull()?.takeIf{it.isFinite()}
    private fun cmd(vararg args:String){if(handle!=0L) Native.command(handle,Array(args.size){args[it].toByteArray()})}
    // Use metadata already read by Media3. Never open a second file/decoder for chapters.
    private fun readChapters(metadata:Metadata){
        val rows=ArrayList<Chapter>()
        for(i in 0 until metadata.length()){
            val entry=metadata[i] as? ChapterFrame ?:continue
            if(entry.startTimeMs<0 || rows.size>=2048)continue
            val title=(0 until entry.subFrameCount).asSequence().mapNotNull{entry.getSubFrame(it) as? TextInformationFrame}
                .firstOrNull{it.id=="TIT2"}?.values?.firstOrNull()?.trim().orEmpty()
            rows+=Chapter(entry.startTimeMs.toLong(),title,end=entry.endTimeMs.toLong())
        }
        if(rows.isNotEmpty())embedded=(embedded+rows).distinctBy{it.at}.take(2048).sortedBy{it.at}
    }
    fun applyCaption(style:CaptionStyle){
        if(released)return
        if(mpv){
            cmd("set","sub-ass-override",style.override)
            cmd("set","sub-scale",(style.scale/100f).toString())
            cmd("set","sub-color",style.foreground)
            cmd("set","sub-back-color",style.background)
            cmd("set","sub-border-style",if(style.shade>=2)"background-box" else "outline-and-shadow")
            cmd("set","sub-shadow-offset",if(style.shade>=2)"4" else "0")
        }else{
            subtitles.setApplyEmbeddedStyles(!style.custom)
            subtitles.setApplyEmbeddedFontSizes(!style.custom && style.scale==100)
            subtitles.setFractionalTextSize(SubtitleView.DEFAULT_TEXT_SIZE_FRACTION*style.scale/100f)
            subtitles.setStyle(if(style.custom)androidx.media3.ui.CaptionStyleCompat(
                android.graphics.Color.parseColor(style.foreground),android.graphics.Color.parseColor(style.background),
                android.graphics.Color.TRANSPARENT,androidx.media3.ui.CaptionStyleCompat.EDGE_TYPE_OUTLINE,
                android.graphics.Color.BLACK,null) else androidx.media3.ui.CaptionStyleCompat.DEFAULT)
        }
    }
    fun setPicture(choice:Picture){
        picture=choice
        applyPicture()
    }
    private fun applyPicture(){
        if(mpv){
            // mpv renders subtitles into the full EGL surface. Do not crop the surface itself.
            aspect.resizeMode=AspectRatioFrameLayout.RESIZE_MODE_FIT
            aspect.setAspectRatio(0f)
            cmd("set","keepaspect",if(picture.stretch)"no" else "yes")
            cmd("set","video-aspect-override",picture.ratio.mpv)
            cmd("set","panscan",if(picture.zoom)"1" else "0")
            cmd("redraw")
        }else{
            aspect.resizeMode=when{
                picture.stretch -> AspectRatioFrameLayout.RESIZE_MODE_FILL
                picture.zoom -> AspectRatioFrameLayout.RESIZE_MODE_ZOOM
                else -> AspectRatioFrameLayout.RESIZE_MODE_FIT
            }
            aspect.setAspectRatio(picture.aspect(originalAspect))
        }
    }
    fun dimensions(w:Int,h:Int){
        if(w>0 && h>0){
            pendingPlay?.let{exo?.playWhenReady=it;pendingPlay=null}
            cmd("redraw")
        }
    }
    fun playhead()=exo?.currentPosition?.coerceAtLeast(0)
        ?:seconds("time-pos")?.let{(it*1000).toLong().coerceAtLeast(0)}?:pos

    fun tick(){
        exo?.let{p->
            pos=playhead()
            if(p.duration>0)total=p.duration
            ahead=p.totalBufferedDuration/1000.0
            buffering=p.playbackState==Player.STATE_BUFFERING
            if(p.playbackState==Player.STATE_READY){
                if(readySince==0L)readySince=SystemClock.elapsedRealtime()
                if(!p.currentTracks.containsType(C.TRACK_TYPE_VIDEO) || firstFrame)loaded=true
                else if(SystemClock.elapsedRealtime()-readySince>6000){
                    decoderFailure=true;videoFailure=true;error="Exo 未能渲染首帧"
                }
            }else readySince=0
            dropped=maxOf(dropped,p.videoDecoderCounters?.droppedBufferCount?:0)
            if(p.playbackState==Player.STATE_ENDED)ended=true
        }
        if(handle==0L)return
        val flags=Native.events(handle)
        if(flags and 8!=0){decoderFailure=true;error="兼容播放失败，无法解码此文件";return}
        if(flags and 4!=0)ended=true
        if(flags and 1!=0){
            if(!data.b("Software") && prop("current-tracks/video/dolby-vision-profile")=="5")cmd("set","hwdec","no")
            val count=(prop("chapter-list/count").toIntOrNull()?:0).coerceIn(0,2048)
            embedded=(0 until count).mapNotNull{i->
                seconds("chapter-list/$i/time")?.let{Chapter(Math.round(it*1000),prop("chapter-list/$i/title").trim())}
            }
            val a=data.n("Audio").toInt()
            val s=data.n("Subtitle").toInt()
            if(a>0)track(false,a)
            if(s>0||s == -1)track(true,s)
            cmd("set","audio-delay",data.s("AudioDelay").ifBlank{"0"})
            cmd("set","sub-delay",data.s("SubDelay").ifBlank{"0"})
        }
        if(flags and 2!=0){loaded=true;firstFrame=true}
        if(loaded){
            pos=playhead()
            seconds("duration")?.let{if(it>0) total=(it*1000).toLong()}
            ahead=seconds("demuxer-cache-duration")?:0.0
            val now=SystemClock.elapsedRealtime()
            if(now-lastInfo>=1000){
                lastInfo=now
                val hw=prop("hwdec-current")
                val kind=when(hw){"no"->"软解";""->"mpv";else->"硬解 · $hw"}
                videoName=kind+" · "+prop("video-codec").ifEmpty{prop("video-format")}
                audioName=prop("audio-codec-name")
                dropped=(prop("decoder-frame-drop-count").toIntOrNull()?:0)+(prop("frame-drop-count").toIntOrNull()?:0)
                forward=prop("demuxer-cache-state/fw-bytes").toLongOrNull()?:0
            }
            buffering=prop("paused-for-cache")=="yes"||prop("seeking")=="yes"
        }
    }
    fun pause(p:Boolean){if(pendingPlay!=null)pendingPlay=!p else exo?.playWhenReady=!p;cmd("set","pause",if(p)"yes" else "no")}
    fun speed(rate:Float){exo?.setPlaybackSpeed(rate);cmd("set","speed",rate.toString());refreshText()}
    fun seek(ms:Long){
        pos=ms;buffering=true;ahead=0.0;forward=0;exo?.seekTo(ms)
        cmd("seek",(ms/1000.0).toString(),"absolute+exact")
    }
    fun delay(sub:Boolean,value:Double){cmd("set",if(sub)"sub-delay" else "audio-delay",value.toString())}
    private var lastControls:Boolean?=null
    fun overlay(visible:Boolean){
        if(lastControls==visible)return
        lastControls=visible
        subtitles.setBottomPaddingFraction(if(visible).31f else .08f)
        if(mpv)cmd("set","sub-pos",if(visible)"73" else "100")
    }
    // Media3 groups by renderer. Restore the container order when one language
    // maps to MediaCodec and another to the FFmpeg extension.
    private fun ordered(type:Int)=exo?.currentTracks?.groups.orEmpty()
        .filter{it.type==type && it.getTrackFormat(0).label!="外挂字幕"}
        .sortedBy{containerOrder(it.mediaTrackGroup.id,it.getTrackFormat(0).id)}
    fun tracks(sub:Boolean):List<String>{
        val type=if(sub)"sub" else "audio"
        if(mpv)return (0 until (prop("track-list/count").toIntOrNull()?:0).coerceIn(0,300)).mapNotNull{i->
            if(prop("track-list/$i/type")!=type || prop("track-list/$i/external")=="yes")null else
                listOf("title","lang","codec").map{prop("track-list/$i/$it")}.filter{it.isNotBlank()}.joinToString("  ")
        }
        val kind=if(sub)C.TRACK_TYPE_TEXT else C.TRACK_TYPE_AUDIO
        return ordered(kind).flatMap{g->
            (0 until g.length).map{j->g.getTrackFormat(j).run{listOfNotNull(label,language,sampleMimeType).joinToString("  ")}}
        }.orEmpty()
    }
    fun track(sub:Boolean,index:Int):Boolean{
        if(mpv){cmd("set",if(sub)"sid" else "aid",if(index<1)"no" else index.toString());return true}
        val p=exo?:return false
        val type=if(sub)C.TRACK_TYPE_TEXT else C.TRACK_TYPE_AUDIO
        val b=p.trackSelectionParameters.buildUpon().clearOverridesOfType(type).setTrackTypeDisabled(type,index<=0)
        if(index>0){
            var number=index
            var found=false
            for(group in ordered(type)){
                if(number<=group.length){
                    if(!group.isTrackSupported(number-1,true))return false
                    b.setOverrideForType(TrackSelectionOverride(group.mediaTrackGroup,number-1));found=true;break
                }
                number-=group.length
            }
            if(!found)return false
        }
        if(sub)clearText()
        data.put(if(sub)"Subtitle" else "Audio",index)
        p.trackSelectionParameters=b.build()
        return true
    }
    // Attach external text to the existing clock. Calling setMediaItem here
    // restarted the extractor and video decoder just after the first frame.
    private fun clearText(){
        if(sidecar==null)return
        subtitles.removeCallbacks(renderText)
        sidecar=null
        cueIndex=Int.MIN_VALUE
        subtitles.setCues(emptyList())
    }
    private fun refreshText(){
        val text=sidecar?:return
        val p=exo?:return
        if(released)return
        subtitles.removeCallbacks(renderText)
        val time=p.currentPosition*1000L
        val next=text.getNextEventTimeIndex(time)
        if(cueIndex!=next){
            cueIndex=next
            subtitles.setCues(text.getCues(time))
        }
        if(next>=0 && p.isPlaying){
            val wait=(text.getEventTime(next)-time)/1000.0/p.playbackParameters.speed
            subtitles.postDelayed(renderText,wait.toLong().coerceIn(15,1000))
        }
    }
    suspend fun external(path:String,active:()->Boolean):Boolean{
        require(path.startsWith(ctx.cacheDir.path+"/") && File(path).isFile){"字幕缓存不可用"}
        if(released || !active())return false
        if(mpv){cmd("sub-add",path,"select");return true}
        val mime=when(File(path).extension.lowercase()){
            "vtt"->MimeTypes.TEXT_VTT
            "ass","ssa"->MimeTypes.TEXT_SSA
            "sup"->error("SUP 图形字幕请选择兼容内核")
            else->MimeTypes.APPLICATION_SUBRIP
        }
        val parsed=withContext(Dispatchers.Default){
            val format=Format.Builder().setSampleMimeType(mime).build()
            val parser=DefaultSubtitleParserFactory().create(format)
            val data=File(path).readBytes()
            parser.parseToLegacySubtitle(data,0,data.size)
        }
        if(released || !active())return false
        check(parsed.eventTimeCount>0){"字幕内容为空或无法解析"}
        val p=exo?:return false
        clearText()
        sidecar=parsed
        data.put("Subtitle",0)
        p.trackSelectionParameters=p.trackSelectionParameters.buildUpon().clearOverridesOfType(C.TRACK_TYPE_TEXT)
            .setTrackTypeDisabled(C.TRACK_TYPE_TEXT,true).build()
        refreshText()
        return true
    }
    fun release(){
        released=true
        clearText()
        exo?.release();exo=null
        subtitles.setCues(emptyList())
        val value=handle
        handle=0
        if(value!=0L)Native.release(value)
    }
}
