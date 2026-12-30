@file:androidx.annotation.OptIn(androidx.media3.common.util.UnstableApi::class)
package dev.loser.player

import android.app.PictureInPictureParams
import android.content.Context
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.media.*
import android.media.session.MediaSession
import android.media.session.PlaybackState
import android.os.*
import android.util.Rational
import android.view.*
import android.widget.FrameLayout
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.*
import androidx.compose.ui.focus.*
import androidx.compose.ui.graphics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.view.*
import androidx.media3.ui.*
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel

class PlayerActivity:ComponentActivity(),SurfaceHolder.Callback {
    private val scope=CoroutineScope(SupervisorJob()+Dispatchers.Main.immediate)
    private val seekPoll=Channel<Unit>(Channel.CONFLATED)
    private lateinit var view:SurfaceView
    private lateinit var aspect:AspectRatioFrameLayout
    private lateinit var caption:SubtitleView
    private var hasSurface=false
    private var backend:Backend?=null
    private var picture by mutableStateOf(Picture())
    private fun changePicture(choice:Picture){
        picture=choice
        backend?.setPicture(choice)
        preferences.edit().putString("pictureRatio",choice.ratio.name).putBoolean("pictureCrop",choice.zoom).apply()
        controls()
    }
    private var key=0L
    private var recordedStop=false
    private var generation=0
    private var media by mutableStateOf(json())
    private var serverChapters=emptyList<Chapter>()
    private var detail by mutableStateOf(json())
    private var episodes by mutableStateOf(emptyList<Json>())
    private var next by mutableIntStateOf(-1)
    private var position by mutableLongStateOf(0)
    private var danmuSample by mutableStateOf(DanmuSample(0,0))
    private var seekGeneration by mutableLongStateOf(0)
    private fun samplePosition(at:Long,force:Boolean=false){
        position=at
        if(force || at!=danmuSample.position)danmuSample=DanmuSample(at,System.nanoTime())
    }
    private fun capturePosition(){
        val b=backend?:return
        if(b.loaded && !loading && now()-jumpedAt>=700)samplePosition(b.playhead(),true)
    }
    private var length by mutableLongStateOf(0)
    private var stats by mutableStateOf(json())
    private var rate by mutableLongStateOf(0)
    private var speed by mutableFloatStateOf(1f)
    private var activeMpv by mutableStateOf(false)
    private var automatic=false
    private var swapped=false
    private var rollback:Boolean?=null
    private var forceBase=false
    private var forceSoft=false
    private var blockedCodec=""
    private var startedAt=0L
    private var fileChapters=emptyList<Chapter>()
    private var bufferEnd by mutableLongStateOf(0)
    private var measuredEnd=0L
    private var diagnosis by mutableStateOf("")
    private var videoDecoder by mutableStateOf("")
    private var audioDecoder by mutableStateOf("")
    private var videoMode by mutableStateOf("")
    private var dropped by mutableIntStateOf(0)
    private var paused by mutableStateOf(false)
    private var error by mutableStateOf("")
    private var loading by mutableStateOf(true)
    private var shown by mutableStateOf(true)
    private var menu by mutableStateOf("")
    private var mini by mutableStateOf(false)
    private var note by mutableStateOf("")
    private var noteTime=0L
    private var hideTime=0L
    private var lastTick=0L
    private var lastReport=0L
    private var lastStats=0L
    private var lastTraffic=0L
    private var watched=0L
    private var sequence=0
    private val created=SystemClock.elapsedRealtime()
    private var lastWrite:Job?=null
    private var pendingStats:Job?=null
    private var audio by mutableStateOf<Int?>(null)
    private var sub by mutableStateOf<Int?>(null)
    private var pickedAudio=false
    private var pickedSub=false
    private val sidecars=mutableMapOf<Int,String>()
    private var subRequest=0
    private var audioDelay by mutableDoubleStateOf(0.0)
    private var subDelay by mutableDoubleStateOf(0.0)
    private var timeline by mutableStateOf(Timeline(emptyList(),null,null))
    private var fromResume=false
    private var skipped=false
    private var skipIntro by mutableStateOf("")
    private var skipTail by mutableStateOf("")
    private var undoTime=0L
    private var undoPos=0L
    private var tailStart=-1L
    private var tailDone=false
    private var jumpedAt=0L
    private var ready by mutableStateOf(false)
    private var loadTime=0L
    private var firstFrameMs by mutableLongStateOf(0L)
    private var readyMs by mutableLongStateOf(0L)
    private var startupStalls by mutableIntStateOf(0)
    private var bufferingSinceReady=false
    private var askedQuota=false
    private var inForeground=false
    private var closed=false
    private var resumeFocus=false
    private var audioReq:AudioFocusRequest?=null
    private lateinit var session:MediaSession
    private val audioManager by lazy {getSystemService(AudioManager::class.java)}
    private val onFocus=AudioManager.OnAudioFocusChangeListener {change->
        if(change<0){ resumeFocus=change==AudioManager.AUDIOFOCUS_LOSS_TRANSIENT && !paused;pause(true) }
        else if(change==AudioManager.AUDIOFOCUS_GAIN && resumeFocus && inForeground){resumeFocus=false;pause(false)}
    }
    @Suppress("DEPRECATION") private fun focus(){
        if(Build.VERSION.SDK_INT>=26){
            val req=audioReq?:AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN).setAudioAttributes(
                AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_MEDIA).setContentType(AudioAttributes.CONTENT_TYPE_MOVIE).build())
                .setOnAudioFocusChangeListener(onFocus).build().also{audioReq=it}
            audioManager.requestAudioFocus(req)
        }else audioManager.requestAudioFocus(onFocus,AudioManager.STREAM_MUSIC,AudioManager.AUDIOFOCUS_GAIN)
    }
    private fun now()=SystemClock.elapsedRealtime()
    private fun controls(){shown=true;hideTime=now()+4700}
    private fun say(text:String){note=text;noteTime=now()+3000}
    private fun hideBars(){
        WindowCompat.setDecorFitsSystemWindows(window,false)
        WindowCompat.getInsetsController(window,window.decorView).run{
            systemBarsBehavior=WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
            hide(WindowInsetsCompat.Type.systemBars())
        }
    }
    override fun onCreate(savedInstanceState:Bundle?){
        super.onCreate(savedInstanceState)
        if(Api.login==0L || Api.login!=intent.getLongExtra("owner",0)){finish();return}
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        hideBars()
        volumeControlStream=AudioManager.STREAM_MUSIC
        session=MediaSession(this,"LoserPlayer").apply{
            setCallback(object:MediaSession.Callback(){
                override fun onPlay(){pause(false)}
                override fun onPause(){pause(true)}
                override fun onSeekTo(pos:Long){seek(pos)}
                override fun onStop(){finish()}
                override fun onSkipToNext(){advance()}
                override fun onFastForward(){jump(1)}
                override fun onRewind(){jump(-1)}
            })
            isActive=true
        }
        view=SurfaceView(this).also{it.holder.addCallback(this);it.isFocusable=false}
        picture=Picture.saved(preferences.getString("pictureRatio",null),preferences.getBoolean("pictureCrop",false))
        aspect=AspectRatioFrameLayout(this).apply{addView(view,FrameLayout.LayoutParams(-1,-1))}
        caption=SubtitleView(this)
        val layer=FrameLayout(this).apply{addView(aspect,FrameLayout.LayoutParams(-1,-1,Gravity.CENTER));addView(caption,FrameLayout.LayoutParams(-1,-1))}
        setContent {Theme{ RemoteFocusHost(this@PlayerActivity){ Screen(layer) } }}
        val extras=savedInstanceState?:intent.extras
        restoreSpeed=savedInstanceState?.getFloat("speed")?.takeIf{it in .25f..4f}
        fun choice(name:String)=extras?.takeIf{it.containsKey(name)}?.getInt(name)
        load(savedInstanceState?.getString("item")?:intent.getStringExtra("id").orEmpty(),
            savedInstanceState?.getString("src")?:intent.getStringExtra("src").orEmpty(),savedInstanceState?.getLong("pos")?:intent.getLongExtra("ticks",0),requestedAudio=choice("audio"),requestedSub=choice("subtitle"),
            label=savedInstanceState?.getString("label")?:intent.getStringExtra("label").orEmpty(),ticket=if(savedInstanceState==null)intent.getLongExtra("ticket",0L) else 0L,
            keepPaused=savedInstanceState?.getBoolean("paused")==true,direct=savedInstanceState==null && intent.getBooleanExtra("direct",false))
        scope.launch {
            while(isActive){
                val fast=!ready && now()-loadTime<3000L || loading && now()-jumpedAt<700
                if(withTimeoutOrNull(if(fast)32L else 260L){seekPoll.receive()}!=null)delay(24)
                try{tick()}catch(e:Exception){if(e !is CancellationException)fail(e.explain())}
            }
        }
    }
    override fun onSaveInstanceState(outState:Bundle){
        if(targetId.isNotBlank()){
            capturePosition()
            outState.putString("label",targetLabel)
            outState.putString("item",targetId);outState.putLong("pos",position*10000)
            outState.putBoolean("paused",paused);outState.putFloat("speed",speed)
            outState.putString("src",source)
            audio?.let{outState.putInt("audio",it)}
            sub?.let{outState.putInt("subtitle",it)}
        }
        super.onSaveInstanceState(outState)
    }
    private var source=""
    private var targetId=""
    private var targetLabel by mutableStateOf("")
    private var choosingVersion by mutableStateOf(false)
    private var decoderError by mutableStateOf(false)
    private var locked by mutableStateOf(false)
    private var boosting by mutableStateOf(false)
    private var restartUntil by mutableLongStateOf(0L)
    private var requestedKernel:Boolean?=null
    private var restoreSpeed:Float?=null
    private var failureNext=false
    private var failureTicks=0L
    private val effectiveSpeed get()=if(boosting)preferences.getFloat("holdSpeed",2f).coerceIn(.25f,4f) else speed
    private fun hold(active:Boolean){
        val enable=active && !paused && ready && !locked && !loading
        if(enable==boosting)return
        capturePosition()
        boosting=enable
        backend?.speed(effectiveSpeed)
        publishState()
    }
    private fun retry(mpv:Boolean?=requestedKernel){
        restoreSpeed=if(ready)speed else restoreSpeed
        load(targetId,source,if(failureNext)failureTicks else position*10000,consecutive=failureNext,
            requestedAudio=audio,requestedSub=sub,tryMpv=mpv,label=targetLabel)
    }
    private var restoringVersion=false
    private fun switchVersion(dst:Json){
        val current=detail.list("MediaSources").find{it.s("Id")==source}
        val gen=generation
        val owner=Api.login
        choosingVersion=false
        val item=detail
        val id=targetId
        val label=targetLabel
        val wasPaused=paused
        val old=source
        val oldAudio=audio
        val oldSub=sub
        capturePosition()
        val at=position*10000
        val wasSpeed=speed
        val running=key>0
        if(running && !paused)pause(true)
        scope.launch{
            try{
                val match=Api.call("match-tracks","Previous" to current,"Audio" to oldAudio,"Subtitle" to oldSub,"Text" to dst.toString())
                if(closed || generation!=gen || owner!=Api.login)return@launch
                val a=(match.opt("Audio") as? Number)?.toInt()
                val s=(match.opt("Subtitle") as? Number)?.toInt()
                val ticket=Api.beginLaunch(applicationContext,item,dst.s("Id"),at,a,s)?:error("请稍后再试")
                restoreSpeed=wasSpeed
                load(id,dst.s("Id"),at,requestedAudio=a,requestedSub=s,ticket=ticket,label=label,keepPaused=wasPaused)
                if(running)versionFallback={
                    restoreSpeed=wasSpeed
                    load(id,old,at,requestedAudio=oldAudio,requestedSub=oldSub,label=label,keepPaused=wasPaused)
                    restoringVersion=true
                }
            }catch(e:Exception){
                if(gen==generation && !closed){
                    if(running && !wasPaused)pause(false)
                    say("切换失败，已保留原版本")
                }
            }
        }
    }
    private var versionFallback:(()->Unit)?=null
    private fun load(id:String,src:String="",ticks:Long=0,consecutive:Boolean=false,
                     requestedAudio:Int?=null,requestedSub:Int?=null,tryMpv:Boolean?=null,ticket:Long=0L,label:String="",keepPaused:Boolean=false,direct:Boolean=false){
        versionFallback=null;restoringVersion=false
        stopStream(false)
        recordedStop=false
        targetId=id;source=src;targetLabel=label;requestedKernel=tryMpv
        failureNext=consecutive;failureTicks=ticks
        decoderError=false;choosingVersion=false;boosting=false;restartUntil=0;locked=false
        val gen=++generation
        if(!consecutive)sequence=0
        loadTime=now();firstFrameMs=0;readyMs=0;startupStalls=0;bufferingSinceReady=false
        ready=false;error="";loading=true;paused=keepPaused;shown=true;controls();menu=""
        media=json();serverChapters=emptyList();detail=json();stats=json();episodes=emptyList();next=-1
        watched=0;lastReport=0;lastStats=0;rate=0;lastTraffic=0;lastTick=now();jumpedAt=0
        askedQuota=false;fromResume=ticks>0;skipped=false;skipIntro="";skipTail="";tailDone=false;undoTime=0;tailStart=-1
        samplePosition(ticks/10000,true);seekGeneration++;length=0;timeline=Timeline(emptyList(),null,null)
        keepScreenAwake()
        publishState()
        swapped=false;lastWrite=null;pickedSub=requestedSub!=null;pickedAudio=requestedAudio!=null
        sidecars.clear();subRequest++
        audio=requestedAudio;sub=requestedSub;fileChapters=emptyList();rollback=null;forceBase=false;forceSoft=false;blockedCodec=""
        diagnosis="";videoDecoder="";audioDecoder="";videoMode="";dropped=0;bufferEnd=position;measuredEnd=0
        // Even if this Activity is closed before a slow authorization completes,
        // retire the new stream as soon as the engine hands it back.
        val owner=Api.login
        val handoff=Api.consumeLaunch(id,ticket)
        if(handoff!=null)loadTime=handoff.startedAt
        appScope.launch(Dispatchers.Main.immediate){
            try{
                val it=handoff?.item?.await()?:Api.detail(id)
                if(gen!=generation || closed || owner!=Api.login){
                    handoff?.let{job->Api.call("close","Key" to job.result.await().n("Key"))}
                    return@launch
                }
                detail=it
                if(direct && it.obj("UserData").b("HideFromResume")){
                    fromResume=false
                    samplePosition(0,true)
                }
                targetLabel=it.display()
                val series=if(it.s("Type")=="Episode")it.s("SeriesId") else ""
                if(series.isNotEmpty())scope.launch{
                    var rows=runCatching{episodeNeighbors(it)}.getOrDefault(emptyList())
                    if(rows.isEmpty() && gen==generation){
                        delay(800)
                        if(gen==generation)rows=runCatching{episodeNeighbors(it)}.getOrDefault(emptyList())
                    }
                    if(gen==generation){episodes=rows;next=nextIndex(rows,id);publishState()}
                }
                val sources=it.list("MediaSources")
                if(!direct && handoff==null && src.isEmpty() && sources.size>1 && !consecutive && it.s("PreferredSourceId").isBlank()){
                    choosingVersion=true
                    loading=false
                    return@launch
                }
                val version=if(src.isEmpty())it.preferredSource(resume=direct && fromResume)?:json() else
                    sources.firstOrNull{v->v.s("Id")==src}?:error("原版本已不可用，请返回详情选择其他版本")
                source=version.s("Id")
                val result=handoff?.result?.await()?:Api.authorize(applicationContext,owner,it,source,ticks,requestedAudio,requestedSub,consecutive)
                val handle=result.n("Key")
                if(gen!=generation || closed || owner!=Api.login){Api.call("close","Key" to handle);return@launch}
                key=handle;media=result
                length=result.n("Duration")/10000
                audio=result.optInt("ChosenAudio",-1).takeIf{v->v>=0}
                sub=if(result.isNull("ChosenSubtitle"))null else result.optInt("ChosenSubtitle")
                audioDelay=result.optDouble("AudioDelay",0.0);subDelay=result.optDouble("SubDelay",0.0)
                speed=restoreSpeed?:result.optDouble("Speed",1.0).toFloat().coerceIn(.25f,4f)
                restoreSpeed=null
                val prefer=preferences.getString("core","auto")
                automatic=prefer=="auto" && tryMpv==null
                serverChapters=result.chapters()
                val complete=serverChapters.any{ch->ch.marker=="introend"} && serverChapters.any{ch->ch.marker=="creditsstart"}
                activeMpv=Native.hasMpv() && (tryMpv?:(prefer=="mpv" || (automatic && !preferSystem(media,sub,complete))))
                updateTimeline()
                startBackend()
            }catch(e:Exception){if(gen==generation && !closed)fail(e.explain())}
        }
    }
    private fun updateTimeline(){
        backend?.embedded?.takeIf{it.isNotEmpty()}?.let{fileChapters=it}
        timeline=timeline(serverChapters,fileChapters,length,media.n("Intro")*1000,media.n("Credits")*1000)
    }
    private fun trackOrdinal(name:String,selected:Int?):Int{
        if(selected==null)return 0
        if(selected<0)return -1
        val indices=media.optJSONArray(name)?:return 0
        for(i in 0 until indices.length())if(indices.optInt(i)==selected)return i+1
        return 0
    }
    private fun startBackend(){
        // Exo can open the local container and select tracks while the first
        // layout/rotation creates the Surface. mpv/EGL needs a valid Surface.
        if(closed || backend!=null || key<=0 || error.isNotEmpty() || !inForeground)return
        if(!hasSurface && (activeMpv || !(media.b("LocalStart") || media.b("QuickStart"))))return
        try{
            focus()
            val current=media.copy().put("Audio",trackOrdinal("AudioTracks",audio)).put("Subtitle",trackOrdinal("SubTracks",sub))
                .put("SubDelay",subDelay).put("AudioDelay",audioDelay).put("Software",media.b("Software") || forceSoft)
            startedAt=now()
            backend=Backend(this,view,aspect,caption,current,activeMpv,position,speed,paused,forceBase,blockedCodec).also{it.setPicture(picture);it.applyCaption(CaptionStyle.read(preferences))}
            loading=true;lastTick=now()
        }catch(e:Exception){recover(e.explain(),true)}
    }
    private fun kernel(mpv:Boolean)=if(mpv)"mpv" else "Exo"
    private fun swap(){
        if(!Native.hasMpv() || key==0L){say("本设备只有系统内核");return}
        capturePosition()
        swapped=true;rollback=activeMpv
        forceBase=false;diagnosis=""
        switchTo(!activeMpv)
    }
    private fun switchTo(mpv:Boolean){
        // EGL and MediaCodec each own a producer on the Surface. Never reuse it
        // across renderers, even when the stream key and disk cache are retained.
        hasSurface=false
        view.holder.removeCallback(this)
        releaseBackend()
        aspect.removeView(view)
        activeMpv=mpv
        measuredEnd=0;bufferEnd=position;lastStats=0
        videoDecoder="";audioDecoder="";videoMode="";dropped=0
        loading=true;menu="";error="";controls();publishState()
        say(diagnosis.ifEmpty{"正在切换到 "+kernel(mpv)})
        view=SurfaceView(this).also{it.isFocusable=false;it.holder.addCallback(this)}
        aspect.setAspectRatio(0f)
        aspect.addView(view,FrameLayout.LayoutParams(-1,-1))
    }
    private fun recover(message:String,decoder:Boolean){
        val current=backend
        val restore=rollback
        if(!activeMpv && current?.route?.profile==5)forceSoft=true
        when{
            current!=null && !activeMpv && current.videoFailure && !forceBase && current.route.canRetry->{
                forceBase=true;diagnosis="原生杜比视界解码失败，尝试 HEVC 基础层"
                switchTo(false)
            }
            current!=null && !activeMpv && current.videoFailure && current.codecName.isNotEmpty() && blockedCodec.isEmpty()->{
                blockedCodec=current.codecName
                diagnosis=blockedCodec+" 解码出错，改用其他系统解码器"
                switchTo(false)
            }
            restore!=null->{
                rollback=null;diagnosis="$message，正在恢复 "+kernel(restore)
                switchTo(restore)
            }
            decoder && automatic && !swapped && Native.hasMpv()->{
                swapped=true;diagnosis="$message，尝试 "+kernel(!activeMpv)
                switchTo(!activeMpv)
            }
            else->{decoderError=decoder;fail(message)}
        }
    }
    private fun releaseBackend(){
        boosting=false
        val old=backend?:return
        backend=null
        pendingStats?.cancel();pendingStats=null
        old.release()
    }
    private fun report(event:String,completed:Boolean=false){
        if(key<=0L)return
        val k=key
        val q=json("Op" to "report","Key" to k,"Position" to position*10000,"Duration" to length*10000,"WatchedMs" to watched,
            "Paused" to paused,"Event" to event,"Completed" to completed,"Audio" to audio,"Subtitle" to sub,
            "PickedAudio" to pickedAudio,"PickedSubtitle" to pickedSub,"AudioDelay" to audioDelay,"SubDelay" to subDelay)
        val previous=lastWrite
        val owner=Api.login
        val itemId=detail.s("Id")
        lastReport=now()
        val started=ready
        val checking=media.b("LocalStart") && (stats.length()==0 || stats.b("Checking") || stats.b("Rejected"))
        lastWrite=appScope.launch{
            previous?.join()
            try{ if(event!="Stopped" || started || completed)Api.raw(q) }catch(e:Exception){
                if(event=="Stopped" && owner==Api.login && (!checking || e.explain().contains("已存本机")))Api.reportIssue(owner,itemId,e.explain())
            }
            finally{ if(event=="Stopped") runCatching{Api.call("close","Key" to k)} }
        }
    }
    // Capture once, before either the Activity or the decoder releases its
    // surface. A later onStop must not overwrite a seek or a completed play.
    private fun recordStop(completed:Boolean){
        if(recordedStop || !ready || key<=0 || stats.b("Rejected"))return
        if(!completed)capturePosition()
        recordedStop=true
        Api.trackPosition(intent.getLongExtra("owner",0L),detail,position*10000,length*10000,source,completed)
    }
    private fun stopStream(done:Boolean){
        recordStop(done)
        endPreview(false);stalledAt=0;offer=false;dismissed=false;navigating=false
        pendingStats?.cancel();pendingStats=null
        if(key!=0L)Native.cancel(key)
        releaseBackend()
        if(key!=0L)report("Stopped",done)
        key=0
    }
    private fun fail(text:String){
        if(versionFallback!=null && !ready && !closed){versionFallback?.invoke();return}
        note="";locked=false;error=text;menu="";loading=false;controls()
        if(ready)failureTicks=position*10000
        stopStream(false)
        publishState()
    }
    private fun finishPlayback(){
        position=length
        val target=episodes.getOrNull(next)
        val limit=media.n("EpisodeLimit")
        sequence++
        stopStream(true)
        if(media.b("AutoNext") && target!=null && (limit==0L || sequence<limit)){
            playEpisode(target,true)
        }else finish()
    }
    private fun tick(){
        if(closed)return
        val now=now()
        if(note.isNotEmpty() && now>=noteTime)note=""
        if(menu=="" && !paused && shown && now>=hideTime && !loading)shown=false
        val b=backend?:return
        val before=b.loaded
        val oldLength=length
        b.tick()
        if(b.missingCaption){
            b.missingCaption=false
            pickedSub=false
            sub=-1
            say("当前版本没有所选字幕，可在字幕菜单中重新选择")
        }
        if(!b.loaded && rollback!=null && now-startedAt>18000 && b.error.isEmpty())b.error="等待首帧超时"
        if(b.error.isNotEmpty()){
            val reason=stats.s("Problem")
            if(reason.isNotBlank())fail(reason)
            else recover(b.error,b.decoderFailure)
            return
        }
        val checking=media.b("LocalStart") && (stats.length()==0 || stats.b("Checking"))
        if(b.ended && !checking){finishPlayback();return}
        val wasLoading=loading
        val settled=now-jumpedAt>700 || kotlin.math.abs(position-b.pos)<1200
        loading=b.buffering || !b.loaded || !settled
        if(ready && loading && !paused && now-jumpedAt>1000 && !checking){
            if(stalledAt==0L)stalledAt=now
            offer=!dismissed && now-stalledAt>=5500
        }else{stalledAt=0;offer=false;dismissed=false}
        if(b.total>0)length=b.total
        if(b.loaded){
            versionFallback=null
            if(restoringVersion){say("新版本无法播放，已回到原版本");restoringVersion=false}
            if(settled)
                samplePosition(b.pos,wasLoading!=loading || !ready)
            if(ready && wasLoading!=loading)publishState()
            if(!before){
                if(rollback!=null){say("已切换到 "+kernel(activeMpv));rollback=null}
                else if(diagnosis.isNotEmpty()){diagnosis=diagnosis.substringBefore("，")+"，当前使用 "+kernel(activeMpv);say(diagnosis)}
            }
            if(!before || oldLength!=length || (b.embedded.isNotEmpty() && fileChapters!==b.embedded))updateTimeline()
            b.overlay(shown && menu.isEmpty() && !mini)
            videoDecoder=b.videoName;audioDecoder=b.audioName;videoMode=b.route.description;dropped=b.dropped
            val queue=if(now-jumpedAt<500)0.0 else b.ahead
            bufferEnd=bufferUntil(position,length,queue,measuredEnd)
            if(!before && sub!=null && sub!!>=0){
                media.list("Tracks").find{it.s("Type").equals("subtitle",true) && it.b("IsExternal") && it.n("Index")==sub?.toLong()}?.let{external(it)}
            }
            if(!ready){
                if(b.renderedAt>=loadTime)firstFrameMs=b.renderedAt-loadTime
                readyMs=now-loadTime;ready=true
                lastStats=0
                if(fromResume)restartUntil=now+6000
                report("Start");controls();publishState()
            }
            if(now-loadTime-readyMs<10000 && !paused && now-jumpedAt>700 && before && b.buffering && !bufferingSinceReady)startupStalls++
            bufferingSinceReady=b.buffering
            if(now>=restartUntil)restartUntil=0
            if(!paused && !loading && before && inForeground)watched+=(now-lastTick).coerceIn(0,800)
            if(now-lastReport>=12000)report("TimeUpdate")
            if(now-jumpedAt>650)actions(now)
            if(backend!==b)return
        }
        lastTick=now
        if(media.n("SleepMinutes")>0 && now-created>=media.n("SleepMinutes")*60000){finish();return}
        val interval=if(checking)200 else 1000
        if(now-lastStats>=interval && pendingStats?.isActive!=true){
            val gap=(now-lastStats).coerceAtLeast(1000);lastStats=now
            val k=key
            val seekTime=jumpedAt
            val preload=media.b("PreloadNext")
            val constrained=!inForeground || loading || now-jumpedAt<700
            val metered=preload && Api.metered(this)
            val upcoming=if(preload)episodes.getOrNull(next)?.s("Id") else null
            pendingStats=scope.launch{
                runCatching{
                    val m=Api.call("stats","Key" to k,"Paused" to paused,"Ready" to b.loaded,"Seeking" to (now-jumpedAt<500),"Duration" to length*10000,"Buffered" to b.ahead,"Forward" to b.forward,
                        "Position" to position*10000,"NextID" to upcoming,"DiskNext" to preload,
                        "Constrained" to constrained,"Metered" to metered)
                    if(key==k && backend===b && seekTime==jumpedAt){
                        if(m.b("Rejected")){
                            stats=m
                            fail(m.s("Problem").ifBlank{"缓存校验失败，请重试"})
                            return@launch
                        }
                        if(b.loaded && now-seekTime>=500 && m.has("BufferEndMs"))measuredEnd=m.n("BufferEndMs")
                        stats=m;rate=(m.n("Received")-lastTraffic).coerceAtLeast(0)*1000/gap;lastTraffic=m.n("Received")
                        if(!askedQuota && media.n("QuotaGiB")>0 && m.n("ProxyBytes")>0 && media.n("MonthProxy")+m.n("ProxyBytes")>=media.n("QuotaGiB")*1073741824L){
                            askedQuota=true;say("本月代理流量已达设置的提醒值")
                        }
                    }
                }
            }
        }
    }
    private fun actions(now:Long){
        val i=timeline.intro
        skipIntro=""
        if(undoTime>now)skipIntro="撤销跳过片头"
        else if(!skipped && !fromResume && i!=null){
            if(position>=i.end)skipped=true
            else if(i.contains(position) && (i.explicit || position<15000)){
                if(media.b("AutoIntro") && !paused && !loading)doIntro(true)
                else skipIntro=if(i.explicit)"跳过片头" else "跳过片头 +${i.end/1000} 秒"
            }
        }
        val c=timeline.credits
        skipTail=""
        if(c!=null && c.contains(position) && !tailDone){
            if(media.b("AutoCredits")){
                if(tailStart<0 || position<tailStart)tailStart=position
                val left=5000-(position-tailStart)
                if(left<=0 && !paused && !loading)doTail(true) else skipTail="取消跳片尾 ${(left.coerceAtLeast(0)+999)/1000} 秒"
            }else skipTail=when{
                c.explicit && c.end<length->"跳到彩蛋"
                c.explicit->"跳过片尾"
                else->"跳过片尾 · 估计"
            }
        }else tailStart=-1
    }
    private fun doIntro(auto:Boolean=false){
        val i=timeline.intro?:return
        if(undoTime>now()){undoTime=0;seek(undoPos);skipIntro="";return}
        skipped=true;undoPos=position
        if(auto || i.explicit)undoTime=now()+6000
        skipIntro=""
        seek(if(auto || i.explicit)i.end else minOf(position+i.end,length-1),keepUndo=true)
    }
    private fun doTail(auto:Boolean=false){
        val c=timeline.credits?:return
        skipTail="";tailDone=true
        if(!auto && media.b("AutoCredits"))return
        if(c.end>=length)finishPlayback() else seek(c.end)
    }
    private fun seek(ms:Long,keepUndo:Boolean=false){
        if(length<=0)return
        endPreview(false)
        if(!keepUndo)undoTime=0
        skipIntro="";skipTail="";restartUntil=0
        if(ms<=0 && !keepUndo){fromResume=false;skipped=false;tailDone=false}
        // Keep the last absolute endpoint until we have a settled sample.
        // Never project the previous queue forward from a new position.
        if(bufferEnd>position)measuredEnd=bufferEnd
        samplePosition(ms.coerceIn(0,(length-1).coerceAtLeast(0)),true)
        seekGeneration++;jumpedAt=now();tailStart=-1;lastStats=0
        bufferEnd=maxOf(position,measuredEnd)
        backend?.seek(position)
        // Freeze at the requested position while the decoder is seeking.
        // Poll promptly instead of advancing the overlay for another 260 ms.
        loading=true
        seekPoll.trySend(Unit)
        if(ready && now()-lastReport>650)report("Seek")
        controls();publishState()
    }
    private fun jump(sign:Int)=seek(position+sign*media.n("Jump").coerceAtLeast(1)*1000)
    private fun playEpisode(ep:Json,consecutive:Boolean=false){
        val item=Api.withPosition(ep)
        restoreSpeed=speed
        load(item.s("Id"),ticks=homeResumeTicks(item),consecutive=consecutive,label=item.display())
    }
    private fun advance(){episodes.getOrNull(next)?.let{playEpisode(it)}}
    private fun publishState(){
        if(!::session.isInitialized)return
        val actions=PlaybackState.ACTION_PLAY_PAUSE or PlaybackState.ACTION_PLAY or PlaybackState.ACTION_PAUSE or PlaybackState.ACTION_SEEK_TO or
            PlaybackState.ACTION_STOP or PlaybackState.ACTION_FAST_FORWARD or PlaybackState.ACTION_REWIND or (if(next>=0)PlaybackState.ACTION_SKIP_TO_NEXT else 0L)
        val state=when{
            error.isNotEmpty()->PlaybackState.STATE_ERROR
            paused->PlaybackState.STATE_PAUSED
            !ready || loading->PlaybackState.STATE_BUFFERING
            else->PlaybackState.STATE_PLAYING
        }
        session.setPlaybackState(PlaybackState.Builder().setActions(actions)
            .setState(state,position,if(state==PlaybackState.STATE_PLAYING)effectiveSpeed else 0f).build())
    }
    private fun keepScreenAwake(){
        if(paused)window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON) else window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
    }
    private fun pause(p:Boolean){
        if(p==paused){controls();return}
        capturePosition()
        if(p)hold(false)
        if(!p && paused)focus()
        paused=p;lastStats=0;backend?.pause(p);controls();publishState()
        keepScreenAwake()
        if(ready)report(if(p)"Pause" else "Unpause")
    }
    private fun external(t:Json){
        val k=key
        val i=t.n("Index").toInt()
        val owner=backend
        val request=++subRequest
        scope.launch{
            runCatching{
                val path=sidecars[i]?:Api.call("subtitle","Key" to k,"Offset" to i).s("Value")
                if(k==key && request==subRequest){
                    sidecars[i]=path
                    if(owner?.external(path){!closed && k==key && request==subRequest && owner===backend}==true){
                        sub=i;pickedSub=true
                    }
                }
            }.onFailure{if(k==key && request==subRequest)say(it.explain())}
        }
    }
    override fun surfaceCreated(h:SurfaceHolder){hasSurface=true;startBackend()}
    override fun surfaceChanged(h:SurfaceHolder,f:Int,w:Int,height:Int){backend?.dimensions(w,height)}
    override fun surfaceDestroyed(h:SurfaceHolder){hasSurface=false;releaseBackend()}
    internal fun remoteAction(msg:Json){
        when(msg.s("Action")){
            "play"->load(msg.s("Value"),ticks=msg.n("Position"))
            "seek"->seek(position+msg.n("Position"))
            "seekTo"->seek(msg.n("Position"))
            "toggle"->pause(!paused)
            "pause"->pause(true)
            "resume"->pause(false)
            "stop"->finish()
            "search"->say("请先停止播放再搜索")
        }
    }
    override fun onPause(){
        if(isFinishing)recordStop(false)
        SavedRemote.playerVisible=false
        if(TVRemote.player===this)TVRemote.player=null
        super.onPause()
    }
    override fun onResume(){super.onResume();SavedRemote.playerVisible=true;if(tv)TVRemote.player=this;inForeground=true;hideBars();if(::view.isInitialized)startBackend()}
    override fun finish(){
        // The previous Activity can resume before our onStop callback.
        if(!closed){
            recordStop(false)
            closed=true
            // Stop reads now. The surface and Stopped report can finish later.
            if(key>0)Native.cancel(key)
        }
        super.finish()
    }
    override fun onStop(){
        inForeground=false
        if(isFinishing){closed=true;stopStream(false)}
        else if(!mini && ::view.isInitialized)pause(true)
        super.onStop()
    }
    @Suppress("DEPRECATION") override fun onDestroy(){
        closed=true;generation++;scope.cancel();stopStream(false)
        if(::session.isInitialized){
            session.release()
            if(Build.VERSION.SDK_INT>=26)audioReq?.let{audioManager.abandonAudioFocusRequest(it)}
            else audioManager.abandonAudioFocus(onFocus)
        }
        super.onDestroy()
    }
    override fun onPictureInPictureModeChanged(isInPictureInPictureMode:Boolean,newConfig:Configuration){
        super.onPictureInPictureModeChanged(isInPictureInPictureMode,newConfig);mini=isInPictureInPictureMode
    }
    private fun pip(){
        if(Build.VERSION.SDK_INT>=26 && packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE)){
            runCatching{enterPictureInPictureMode(PictureInPictureParams.Builder().setAspectRatio(Rational(16,9)).build())}.onFailure{say("系统未允许画中画")}
        }
    }

    private var seekPreview by mutableLongStateOf(-1)
    private var seekTask:Job?=null
    private var navigating=false
    private var stalledAt=0L
    private var offer by mutableStateOf(false)
    private var dismissed=false
    private fun endPreview(commit:Boolean){
        seekTask?.cancel();seekTask=null
        val to=seekPreview
        seekPreview=-1
        if(commit && to>=0)seek(to)
    }
    private fun previewKey(e:KeyEvent):Boolean{
        if(!tv || menu.isNotEmpty() || choosingVersion || error.isNotBlank())return false
        val key=e.keyCode
        if(!shown)navigating=false
        if(e.action==KeyEvent.ACTION_DOWN){
            if(key==KeyEvent.KEYCODE_BACK && seekPreview>=0){endPreview(false);return true}
            if(key==KeyEvent.KEYCODE_DPAD_DOWN || key==KeyEvent.KEYCODE_DPAD_UP){
                val was=!shown || seekPreview>=0
                endPreview(true);navigating=true;controls()
                return was
            }
            if(seekPreview>=0 && (key==KeyEvent.KEYCODE_DPAD_CENTER || key==KeyEvent.KEYCODE_ENTER)){endPreview(true);return true}
        }
        if(navigating || !ready || length<=0 || key!=KeyEvent.KEYCODE_DPAD_RIGHT && key!=KeyEvent.KEYCODE_DPAD_LEFT)return false
        if(seekPreview<0 && !shown && (skipIntro.isNotEmpty() || skipTail.isNotEmpty() || timeline.hasNext(position,detail.s("Type")=="Episode",next)))return false
        if(e.action==KeyEvent.ACTION_DOWN){
            seekPreview=remoteTarget(if(seekPreview<0)position else seekPreview,length,media.n("Jump"),key==KeyEvent.KEYCODE_DPAD_RIGHT,e.repeatCount)
            seekTask?.cancel()
            seekTask=scope.launch{
                delay(310)
                val target=seekPreview
                seekPreview=-1
                if(target>=0 && !closed)seek(target)
            }
        }
        return true
    }
    override fun dispatchKeyEvent(event:KeyEvent):Boolean {
        if(previewKey(event))return true
        if(choosingVersion)return super.dispatchKeyEvent(event)
        val e=event
        if(e.action==KeyEvent.ACTION_DOWN && error.isBlank()){
            val hidden=!shown && menu.isEmpty()
            val prompt=skipIntro.isNotEmpty() || skipTail.isNotEmpty() || timeline.hasNext(position,detail.s("Type")=="Episode",next)
            // Leave the complete down/up pair to the focused Compose button.
            // Showing controls here used to steal focus and run the wrong action.
            if(hidden && prompt && (e.keyCode==KeyEvent.KEYCODE_DPAD_CENTER || e.keyCode==KeyEvent.KEYCODE_ENTER ||
                e.keyCode==KeyEvent.KEYCODE_DPAD_LEFT || e.keyCode==KeyEvent.KEYCODE_DPAD_RIGHT))
                return super.dispatchKeyEvent(e)
            when(e.keyCode){
                KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE,KeyEvent.KEYCODE_SPACE->{pause(!paused);return true}
                KeyEvent.KEYCODE_MEDIA_PLAY->{pause(false);return true}
                KeyEvent.KEYCODE_MEDIA_PAUSE->{pause(true);return true}
                KeyEvent.KEYCODE_MEDIA_FAST_FORWARD->{jump(1);return true}
                KeyEvent.KEYCODE_MEDIA_REWIND->{jump(-1);return true}
                KeyEvent.KEYCODE_MEDIA_NEXT->{advance();return true}
                KeyEvent.KEYCODE_MEDIA_STOP->{finish();return true}
                KeyEvent.KEYCODE_MENU,KeyEvent.KEYCODE_C->{menu=if(menu=="章节")"" else "章节";controls();return true}
                KeyEvent.KEYCODE_BACK->if(menu.isNotEmpty()){menu="";controls();return true}
                KeyEvent.KEYCODE_DPAD_LEFT,KeyEvent.KEYCODE_DPAD_RIGHT,
                KeyEvent.KEYCODE_DPAD_UP,KeyEvent.KEYCODE_DPAD_DOWN,
                KeyEvent.KEYCODE_DPAD_CENTER,KeyEvent.KEYCODE_ENTER->{
                    controls()
                    if(hidden){
                        when(e.keyCode){
                            KeyEvent.KEYCODE_DPAD_LEFT->jump(-1)
                            KeyEvent.KEYCODE_DPAD_RIGHT->jump(1)
                            KeyEvent.KEYCODE_DPAD_CENTER,KeyEvent.KEYCODE_ENTER->if(e.repeatCount==0)pause(!paused)
                        }
                        return true
                    }
                }
            }
        }
        return super.dispatchKeyEvent(e)
    }
    @OptIn(ExperimentalMaterial3Api::class)
    @Composable private fun Screen(layer:View) {
        BackHandler(menu.isBlank() && !choosingVersion && !locked && seekPreview<0){finish()}
        BackHandler(menu.isNotBlank()){menu="";controls()}
        val danmu=rememberDanmu(detail.s("Id"),ready,media.optBoolean("DanmuDefault",true))
        var sliding by remember(detail,menu,shown){mutableStateOf<Float?>(null)}
        val initial=remember{FocusRequester()}
        val inputs=androidx.compose.ui.platform.LocalInputModeManager.current
        Box(Modifier.fillMaxSize().background(Color.Black)){
            AndroidView(factory={layer},modifier=Modifier.fillMaxSize())
            if(stats.b("Rejected") || error.contains("403") || error.contains("登录"))Box(Modifier.matchParentSize().background(Color.Black))
            if(mini)return@Box
            if(ready && !choosingVersion && error.isEmpty() && !stats.b("Rejected")){
                DanmuLayer(danmu,danmuSample,!paused && !loading,effectiveSpeed,seekGeneration)
            }
            if(choosingVersion){
                fun cancel(){if(key>0 || error.isNotEmpty()){choosingVersion=false;controls()}else finish()}
                BackHandler{cancel()}
                val sources=detail.list("MediaSources")
                Column(Modifier.align(Alignment.Center).widthIn(max=440.dp).background(Panel,Shape).padding(20.dp),
                    verticalArrangement=Arrangement.spacedBy(12.dp)){
                    Heading("选择播放版本")
                    LazyColumn(Modifier.weight(1f,false),verticalArrangement=Arrangement.spacedBy(8.dp)){
                        itemsIndexed(sources){i,v->
                            val selected=source==v.s("Id") && key>0
                            Column(Modifier.fillMaxWidth().action(selected){
                                if(selected)cancel() else switchVersion(v)
                            }.padding(14.dp)){
                                Text(v.s("Name").ifBlank{"版本 "+(i+1)},color=if(selected)Lime else TextInk)
                                Hint(v.sourceSummary(detail.n("RunTimeTicks"))+"  "+v.tracksOf("Audio").firstOrNull()?.trackTitle().orEmpty())
                            }
                        }
                    }
                    Pill("返回"){cancel()}
                }
                return@Box
            }
            BackHandler(locked){locked=false;controls()}
            if(locked){
                var showUnlock by remember{mutableStateOf(true)}
                LaunchedEffect(showUnlock){if(showUnlock){delay(3000);showUnlock=false}}
                Box(Modifier.matchParentSize().clickable{showUnlock=!showUnlock})
                if(showUnlock)Pill("解除锁屏",modifier=Modifier.align(Alignment.CenterStart).safeDrawingPadding().padding(24.dp)){
                    locked=false;controls()
                }
                return@Box
            }
            PlaybackGestures(this@PlayerActivity,audioManager,!tv && menu.isEmpty() && !loading && error.isEmpty(),
                playhead={position to length},seek=::seek,skip={direction->
                    if(direction==0)pause(!paused) else jump(direction)
                },boost=::hold,zoom={inward->
                    changePicture(Picture(if(picture.stretch)PictureRatio.Original else picture.ratio,inward))
                    say(if(inward)"已铺满屏幕" else "已恢复完整画面")
                }){
                if(menu.isNotBlank()){menu="";controls()}else if(shown)shown=false else controls()
            }
            if(boosting)Text("临时 "+effectiveSpeed+"×",Modifier.align(Alignment.TopCenter)
                .padding(top=65.dp).background(Panel,Shape).padding(10.dp),color=Lime)
            if(seekPreview>=0)Text(duration(seekPreview)+" / "+duration(length)+"   ·   返回取消",
                Modifier.align(Alignment.Center).background(Panel,Shape).padding(18.dp),color=Lime)
            if(loading && (!ready || now()-jumpedAt>150) && error.isEmpty() && menu.isEmpty())Column(Modifier.align(Alignment.Center).background(Bg.copy(alpha=.80f),Shape)
                .padding(18.dp),horizontalAlignment=Alignment.CenterHorizontally,verticalArrangement=Arrangement.spacedBy(8.dp)){
                CircularProgressIndicator(Modifier.size(28.dp),strokeWidth=3.dp)
                val stage=when{
                    detail.length()==0->"正在获取影片信息"
                    key==0L->"正在获取播放授权与视频数据"
                    stats.b("Checking")->"已读取本地缓存，正在校验片源"
                    ready->"正在缓冲"+if(rate>0)" · "+bytes(rate)+"/s" else ""
                    media.b("LocalStart")->"正在读取本地缓存"
                    else->"正在准备首帧"
                }
                Text(stage,fontSize=14.sp)
                if(!ready && position>0)Hint("从 "+duration(position)+" 继续播放")
                if(!ready)Pill("取消"){finish()}
                if(offer){
                    val bit=detail.list("MediaSources").find{it.s("Id")==source}?.n("Bitrate")?:0
                    Hint(if(bit>0 && rate<bit/8)"当前下载速度低于影片码率，建议换低码率版本" else "缓冲时间较长，已保留播放位置")
                    Strip{
                        if(detail.list("MediaSources").size>1)Pill("换版本"){choosingVersion=true}
                        Pill("切换线路"){menu="线路";controls()}
                        Pill("继续等待"){dismissed=true;offer=false}
                    }
                }
            }
            if(error.isNotEmpty()){
                Column(Modifier.align(Alignment.Center).background(Bg.copy(alpha=.92f),Shape).padding(18.dp),horizontalAlignment=Alignment.CenterHorizontally,verticalArrangement=Arrangement.spacedBy(12.dp)){
                    Text(targetLabel.ifBlank{"播放失败"},maxLines=2,overflow=TextOverflow.Ellipsis)
                    Notice(playbackProblem(error,decoderError))
                    if(position>0)Hint("已保留播放位置 "+duration(position))
                    val retryFocus=remember{FocusRequester()}
                    LaunchedEffect(Unit){if(tv)runCatching{retryFocus.requestFocus()}}
                    Strip{
                        Lead("重试",Modifier.focusRequester(retryFocus)){retry()}
                        Pill("返回"){finish()}
                        if(detail.list("MediaSources").size>1)Pill("换版本"){choosingVersion=true}
                        if(Native.hasMpv() && decoderError)Pill("改用 "+kernel(!activeMpv)){
                            retry(!activeMpv)
                        }
                    }
                }
            }else if(key==0L || !ready){
                // Keep the first layout cheap while opening the file and decoder.
            }else if(shown && menu.isEmpty() && !tv){
                val kind=videoDecoder.substringBefore(" · ").takeIf{it=="硬解" || it=="软解"}.orEmpty()
                MobileControls(detail.display(),videoFormat(media.obj("Video")),kernel(activeMpv)+if(kind.isEmpty())"" else "  $kind",Native.hasMpv(),
                    detail.s("Type")=="Episode",detail.list("MediaSources").size>1,Build.VERSION.SDK_INT>=26 && packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE),
                    paused,loading,media.n("Jump").coerceAtLeast(1),effectiveSpeed,rate,position,length,bufferEnd,timeline.points,danmu,::controls,::seek){action->
                    controls()
                    when(action){
                        "返回"->finish()
                        "后退"->jump(-1)
                        "快进"->jump(1)
                        "暂停"->pause(!paused)
                        "版本"->{choosingVersion=true}
                        "内核"->swap()
                        "小窗"->pip()
                        "锁屏"->{hold(false);locked=true;shown=false}
                        else->menu=action
                    }
                }
            }else if(shown && menu.isEmpty()){
                LaunchedEffect(shown,menu){if(tv)runCatching{initial.requestFocus()}}
                Row(Modifier.align(Alignment.TopCenter).fillMaxWidth().background(Brush.verticalGradient(listOf(Bg.copy(alpha=.96f),Color.Transparent))).safeDrawingPadding().padding(horizontal=Inset,vertical=9.dp),
                    verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(8.dp)){
                    Pill("返回"){finish()}
                    Text(detail.display(),Modifier.weight(1f),fontWeight=FontWeight.SemiBold,fontSize=16.sp,maxLines=1,overflow=TextOverflow.Ellipsis)
                    if(detail.list("MediaSources").size>1)Pill("版本"){choosingVersion=true}
                    Pill("画面"){menu="画面"}
                    Pill("章节"){menu="章节"}
                    if(detail.s("Type")=="Episode")Pill("选集"){menu="选集"}
                    Pill("信息"){menu="信息"}
                }
                Column(Modifier.align(Alignment.BottomCenter).fillMaxWidth().background(Brush.verticalGradient(listOf(Color.Transparent,Color(0xd9090a0e),Bg))).safeDrawingPadding().padding(horizontal=Inset,vertical=9.dp)){
                    if(length>0)Row(verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(14.dp)){
                        Text(duration(sliding?.let{(it*length).toLong()}?:position),fontSize=13.sp)
                        Slider(value=sliding?:(position.toFloat()/length.coerceAtLeast(1)).coerceIn(0f,1f),onValueChange={controls();sliding=it},
                            onValueChangeFinished={sliding?.let{seek((it*length).toLong())};sliding=null},modifier=Modifier.weight(1f),
                            thumb={},track={state->PlayedBar(Modifier.fillMaxWidth().height(32.dp),state.value,bufferEnd.toFloat()/length.coerceAtLeast(1),timeline.points,length,sliding!=null)})
                        Text(duration(length),fontSize=13.sp)
                    }
                    Strip(Modifier.fillMaxWidth()){
                        Pill(if(paused)"播放" else "暂停",true,Modifier.focusRequester(initial)){pause(!paused)}
                        Pill("-"+media.n("Jump")+"s"){jump(-1)}
                        Pill("+"+media.n("Jump")+"s"){jump(1)}
                        Pill("字幕"){menu="字幕"}
                        Pill("弹幕",danmu.enabled){menu="弹幕"}
                        Pill("音轨"){menu="音轨"}
                        Pill("%.2f".format(java.util.Locale.ROOT,speed).trimEnd('0').trimEnd('.')+"×"){menu="倍速"}
                        Pill("线路"){menu="线路"}
                        if(Native.hasMpv())Pill(if(activeMpv)"切到 Exo" else "切到 mpv"){swap()}
                    }
                }
            }
            if(menu.isEmpty() && error.isBlank()){
                Strip(Modifier.align(Alignment.BottomEnd).safeDrawingPadding().padding(end=Inset,bottom=if(shown)128.dp else 28.dp)){
                    val prompt=remember{FocusRequester()}
                    val hasNext=timeline.hasNext(position,detail.s("Type")=="Episode",next)
                    val first=when{
                        skipIntro.isNotEmpty()->1
                        skipTail.isNotEmpty()->2
                        hasNext->3
                        else->0
                    }
                    fun target(i:Int)=if(i==first)Modifier.focusRequester(prompt) else Modifier
                    LaunchedEffect(first,shown){
                        if(tv && !shown && first>0){
                            inputs.requestInputMode(androidx.compose.ui.input.InputMode.Keyboard)
                            withFrameNanos{}
                            runCatching{prompt.requestFocus()}
                        }
                    }
                    if(first==0 && restartUntil>0 && shown)Pill("从头播放"){restartUntil=0;seek(0)}
                    if(skipIntro.isNotEmpty())Pill(skipIntro,true,target(1)){doIntro()}
                    if(skipTail.isNotEmpty())Pill(skipTail,modifier=target(2)){doTail()}
                    if(hasNext)Lead("播放下一集",target(3)){advance()}
                }
            }
            if(tv && menu=="章节" && error.isEmpty()){
                Box(Modifier.align(Alignment.BottomCenter)){
                    ChapterStrip(media,detail,timeline.points,position,length,{seek(it)}){menu="";controls()}
                }
            }else if(menu.isNotEmpty() && error.isEmpty())Box(Modifier.align(Alignment.CenterEnd)
                .padding(if(pad || tv)22.dp else 6.dp).fillMaxHeight().widthIn(max=if(tv)410.dp else 348.dp).fillMaxWidth()
                .background(Bg.copy(alpha=.92f),Shape).border(1.dp,Color.White.copy(.13f),Shape)
                .safeDrawingPadding().padding(horizontal=16.dp,vertical=10.dp)){
                PanelContent(danmu)
            }
            if(note.isNotEmpty() && error.isEmpty())Box(Modifier.align(Alignment.TopCenter).padding(top=68.dp).background(Panel,Shape).padding(10.dp)){Notice(note)}
        }
    }
    @Composable private fun PanelContent(danmu:DanmuState){
        val close=remember{FocusRequester()}
        if(menu=="选集"){EpisodePicker();return}
        val active=when(menu){
            "章节"->timeline.active(position)
            "画面"->picture.ratio.ordinal
            else->-1
        }
        val count=when(menu){"章节"->timeline.points.size;"画面"->PictureRatio.entries.size;else->-1}
        val state=rememberLazyListState()
        val selected=remember(menu,count){FocusRequester()}
        val target=remember(menu,count){active.coerceAtLeast(0)}
        LaunchedEffect(menu,count){
            if(count>0){state.scrollToItem(target);withFrameNanos{}}
            if(tv)runCatching{if(count>0)selected.requestFocus() else close.requestFocus()}.onFailure{runCatching{close.requestFocus()}}
        }
        fun done(){menu="";controls()}
        @Composable fun entry(text:String,on:Boolean=false,index:Int=-1,run:()->Unit){
            val m=if(index==target)Modifier.focusRequester(selected) else Modifier
            Text(text,m.fillMaxWidth().action(on,run=run).padding(horizontal=15.dp,vertical=13.dp),
                color=if(on)Lime else Color.White,fontSize=15.sp,maxLines=3,overflow=TextOverflow.Ellipsis)
        }
        Column(verticalArrangement=Arrangement.spacedBy(10.dp)){
            Row(Modifier.fillMaxWidth(),horizontalArrangement=Arrangement.SpaceBetween,verticalAlignment=Alignment.CenterVertically){
                Heading(menu+if(menu=="章节" && count>0)"  $count" else "")
                Pill("收起",modifier=Modifier.focusRequester(close)){done()}
            }
            if(menu=="弹幕"){
                if(media.b("DanmuDisabled"))Hint("弹幕总开关已关闭，请到「我的 → 弹幕」开启。") else DanmuPanel(danmu,scope)
                return@Column
            }
            LazyColumn(Modifier.weight(1f),state=state,verticalArrangement=Arrangement.spacedBy(7.dp)){
                when(menu){
                    "章节"->{
                        if(timeline.points.isEmpty())item{Hint("暂无章节")}
                        itemsIndexed(timeline.points){i,ch->
                            val m=if(i==target)Modifier.focusRequester(selected) else Modifier
                            Row(m.fillMaxWidth().action(active==i){seek(ch.at);done()}.padding(horizontal=14.dp,vertical=12.dp),
                                horizontalArrangement=Arrangement.spacedBy(12.dp),verticalAlignment=Alignment.CenterVertically){
                                Text(ch.display(i),Modifier.weight(1f),color=if(active==i)Lime else Color.White,
                                    fontSize=15.sp,maxLines=2,overflow=TextOverflow.Ellipsis)
                                Text(duration(ch.at),color=if(active==i)Lime else Gray,fontSize=14.sp)
                            }
                        }
                    }
                    "画面"->{
                        itemsIndexed(PictureRatio.entries){i,ratio->
                            entry(ratio.label,ratio==picture.ratio,i){changePicture(picture.select(ratio))}
                        }
                        item{
                            entry("裁切黑边并铺满    "+if(picture.zoom)"已开启" else "已关闭",picture.zoom){
                                val shape=if(picture.stretch)PictureRatio.Original else picture.ratio
                                changePicture(Picture(shape,!picture.zoom))
                            }
                        }
                        item{Hint(when{
                            picture.stretch->"拉伸到屏幕四边，人物和物体的比例可能改变。"
                            picture.zoom->"保持所选比例放大，画面边缘可能被裁切。"
                            else->"保留完整画面。选择原始比例可还原片源宽高比。"
                        })}
                    }
                    "信息"->item{
                        Column(Modifier.fillMaxWidth().focusable().padding(8.dp),verticalArrangement=Arrangement.spacedBy(11.dp)){
                            Text(if(activeMpv)"兼容播放  ·  mpv" else "系统播放  ·  ExoPlayer",color=Lime)
                            Hint(videoFormat(media.obj("Video"))+"   "+rateLabel(media,length*10000))
                            if(videoMode.isNotEmpty())Hint(videoMode)
                            Hint("视频  "+videoDecoder.ifEmpty{"等待首帧"}+"   ·   丢帧 "+dropped)
                            Hint("音频  "+audioDecoder.ifEmpty{"未检测到解码器"})
                            if(diagnosis.isNotEmpty())Notice(diagnosis)
                            Hint("已缓冲至  "+duration(bufferEnd)+"    共 "+duration(length))
                            Text("线路  "+stats.s("Route").ifBlank{"本地缓存"})
                            if(readyMs>0){
                                val frame=if(firstFrameMs>0)"首帧  "+firstFrameMs+" ms    " else ""
                                Hint(frame+"内核就绪  "+readyMs+" ms    前 10 秒再缓冲  "+startupStalls+" 次")
                                Hint("授权  "+stats.n("InfoMs")+" ms    缓存检查  "+stats.n("CacheMs")+" ms    视频首包  "+stats.n("FirstMs")+" ms")
                            }
                            if(media.b("Preloaded"))Hint("已从下一集预缓存起播")
                            if(stats.s("NextState").isNotEmpty()){
                                val quality=stats.n("NextQuality").takeIf{it>0}?.let{"${it}p "}.orEmpty()
                                val amount=stats.n("NextBytes").takeIf{it>0}?.let{"  "+bytes(it)}.orEmpty()
                                Hint("下一集 "+quality+stats.s("NextState")+amount)
                            }
                            if(stats.b("IndexHit"))Hint("已复用 MP4 尾部索引请求")
                            Hint("当前下载  "+bytes(rate)+"/s")
                            Pill("复制脱敏诊断"){
                                val snapshot=stats.copy().put("ReadyMs",readyMs).put("Rate",rate)
                                scope.launch{
                                    try{
                                        val report=Api.call("diagnostics","Text" to snapshot.toString()).s("Report")+
                                            "\n内核 "+kernel(activeMpv)+"   丢帧 "+dropped
                                        getSystemService(android.content.ClipboardManager::class.java)
                                            ?.setPrimaryClip(android.content.ClipData.newPlainText("Loser Player",report))
                                        say("已复制诊断，不含网址、影片名或账号")
                                    }catch(e:Exception){say("复制失败")}
                                }
                            }
                            Hint("本次下载  "+bytes(stats.n("Received"))+"    代理  "+bytes(stats.n("ProxyBytes")))
                            Hint("当前线路  "+bytes(stats.n("RouteBytes"))+"    本地复用  "+bytes(stats.n("Reused")))
                            Hint("读取策略  "+stats.s("ReadPolicy")+"   ·   请求 "+stats.n("Requests")+" 次")
                            if(stats.s("LastRange").isNotEmpty())Hint("最近分段  "+stats.s("LastRange"))
                            if(stats.s("CacheMode").isNotBlank()){
                                val cap=stats.n("CacheLimit")
                                Hint("缓存模式  "+cacheLabel(stats.s("CacheMode"))+if(cap>0)"    视频上限  "+bytes(cap) else "")
                            }
                            Hint("预读目标  "+bytes(stats.obj("Plan").n("Bytes"))+"    已缓冲  "+bytes(stats.n("DiskAhead")))
                            Hint("授权  "+stats.n("InfoMs")+" ms    首字节  "+stats.n("FirstMs")+" ms")
                            Notice(stats.s("CacheNotice"));Notice(stats.s("Problem"))
                        }
                    }
                    "线路"->itemsIndexed(media.optJSONArray("Lanes").strings()){i,name->
                        entry(name,stats.n("Selected")==i.toLong()){
                            val k=key
                            scope.launch{runCatching{Api.call("switch-lane","Key" to k,"Offset" to i);say("已切换线路")}.onFailure{say(it.explain())}}
                            done()
                        }
                    }
                    "倍速"->items(listOf(.5f,.75f,1f,1.25f,1.5f,1.75f,2f,2.5f,3f)){f->
                        entry("$f 倍",speed==f){capturePosition();boosting=false;speed=f;backend?.speed(f);publishState();done()}
                    }
                    "字幕样式"->{
                        item{entry("返回字幕列表"){menu="字幕"}}
                        item{CaptionControls{backend?.applyCaption(it)}}
                    }
                    "字幕","音轨"->{
                        val text=menu=="字幕"
                        val tracks=media.list("Tracks").filter{it.s("Type").equals(if(text)"subtitle" else "audio",true)}
                        val inner=tracks.filter{!it.b("IsExternal")}
                        val actual=backend?.tracks(text).orEmpty()
                        if(text)item{entry("字幕样式　›"){menu="字幕样式"}}
                        if(text)item{entry("关闭字幕",sub == -1){subRequest++;sub=-1;pickedSub=true;backend?.track(true,-1);done()}}
                        items(maxOf(inner.size,actual.size)){i->
                            val track=inner.getOrNull(i)
                            val number=track?.optInt("Index")
                            val label=track?.trackTitle().orEmpty().ifBlank{actual.getOrNull(i).orEmpty()}.ifBlank{menu+" "+(i+1)}
                            entry(label,number!=null && number==(if(text)sub else audio)){
                                if(backend?.track(text,i+1)==true){
                                    if(text){subRequest++;sub=number;pickedSub=true}else{audio=number;pickedAudio=true}
                                }else say("当前内核不支持此轨，请切换内核后再试")
                                done()
                            }
                        }
                        if(text)items(tracks.filter{it.b("IsExternal")}){track->
                            entry("外挂   "+track.s("DisplayTitle").ifBlank{track.s("Codec")},sub==track.optInt("Index")){
                                external(track);done()
                            }
                        }
                        if(activeMpv)item{
                            val delay=if(text)subDelay else audioDelay
                            fun adjust(v:Double){
                                val n=v.coerceIn(-60.0,60.0)
                                if(text)subDelay=n else audioDelay=n
                                backend?.delay(text,n)
                            }
                            Strip{Pill("-0.1"){adjust(delay-.1)};Pill("同步 %+.1f 秒".format(delay)){adjust(0.0)};Pill("+0.1"){adjust(delay+.1)}}
                        }
                    }
                }
            }
        }
    }

    @Composable private fun EpisodePicker(){
        val series=detail.s("SeriesId")
        val id=detail.s("Id")
        var sid by remember(id){mutableStateOf(detail.s("SeasonId"))}
        var seasons by remember(series){mutableStateOf(emptyList<Json>())}
        LaunchedEffect(series){runCatching{seasons=Api.browse("detail-seasons",series).list("Items")}}
        val feed=rememberFeed(series,sid,anchor=detail.takeIf{it.s("SeasonId")==sid})
        val close=remember{FocusRequester()}
        val current=remember{FocusRequester()}
        Column(verticalArrangement=Arrangement.spacedBy(9.dp)){
            Row(Modifier.fillMaxWidth(),horizontalArrangement=Arrangement.SpaceBetween,verticalAlignment=Alignment.CenterVertically){
                Heading("选集"+if(feed.total>0)"  "+feed.total else "")
                OrderButton(feed)
                Pill("收起",modifier=Modifier.focusRequester(close)){menu="";controls()}
            }
            val seasonList=rememberLazyListState()
            LaunchedEffect(sid,seasons){
                val i=seasons.indexOfFirst{it.s("Id")==sid}
                if(i>=0)seasonList.scrollToItem(i)
            }
            if(seasons.size>1 || feed.before>0 || feed.total>EPISODE_BATCH)LazyRow(state=seasonList,horizontalArrangement=Arrangement.spacedBy(6.dp)){
                item{Pill("回到本集"){
                    if(sid!=detail.s("SeasonId"))sid=detail.s("SeasonId") else feed.reset(feed.reverse)
                }}
                items(seasons){season->Pill(season.s("Name"),sid==season.s("Id")){sid=season.s("Id")}}
            }
            key(feed,feed.revision){
                val list=rememberLazyListState()
                LaunchedEffect(feed.initialId){
                    if(feed.initialId.isNotEmpty()){
                        list.scrollToItem((feed.initialIndex()-1).coerceAtLeast(0))
                        withFrameNanos{}
                        if(tv)runCatching{current.requestFocus()}.onFailure{runCatching{close.requestFocus()}}
                    }else if(tv)runCatching{close.requestFocus()}
                }
                LazyColumn(Modifier.weight(1f),state=list,verticalArrangement=Arrangement.spacedBy(5.dp)){
                    if(feed.before>0)item{EarlierEpisodes(feed)}
                    items(feed.rows,key={it.s("Id")}){ep->
                        val selected=ep.s("Id")==id
                        Text(listOf(ep.episodeCode(),ep.episodeTitle()).filter{it.isNotBlank()}.joinToString("    ")+if(selected)"    正在播放" else "",
                            Modifier.fillMaxWidth().then(if(selected)Modifier.focusRequester(current) else Modifier).action(selected && !tv){
                                menu="";controls()
                                if(!selected)playEpisode(ep)
                            }.padding(14.dp),color=if(selected)Lime else Color.White,maxLines=2,overflow=TextOverflow.Ellipsis)
                    }
                    item{EpisodeEnd(feed)}
                }
            }
        }
    }
}

internal fun remoteTarget(from:Long,length:Long,jump:Long,right:Boolean,repeat:Int):Long{
    val step=jump.coerceIn(1,600)*1000L*when{repeat>=16->6;repeat>=6->3;else->1}
    return (from+(if(right)step else -step)).coerceIn(0,(length-1).coerceAtLeast(0))
}
