package dev.loser.player

import android.content.Context
import android.graphics.Bitmap
import android.graphics.Paint
import android.graphics.PixelFormat
import android.graphics.PorterDuff
import android.graphics.PorterDuffColorFilter
import android.graphics.RectF
import android.graphics.Typeface
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.view.Choreographer
import android.view.Surface
import android.view.SurfaceHolder
import android.view.SurfaceView
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import kotlin.math.roundToInt
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.conflate
import kotlinx.coroutines.flow.first

// Android color emoji can ignore Paint.color. Tint their alpha mask along
// with the other glyphs in monochrome mode, reusing the same filter.
private val whiteMask by lazy { PorterDuffColorFilter(android.graphics.Color.WHITE,PorterDuff.Mode.SRC_IN) }

private fun paintCue(canvas:android.graphics.Canvas,line:DanmuLine,paint:Paint,alpha:Int,colors:Boolean,x:Float,y:Float){
    paint.style=Paint.Style.STROKE
    paint.color=android.graphics.Color.BLACK
    paint.alpha=alpha
    canvas.drawText(line.text,x,y,paint)
    paint.style=Paint.Style.FILL
    paint.color=line.foreground(colors,alpha)
    if(!colors)paint.colorFilter=whiteMask
    canvas.drawText(line.text,x,y,paint)
    if(!colors)paint.colorFilter=null
}

// Rasterize only the visible and imminent cues, off the frame callback. Filtering
// the entire stamp keeps the outline, glyphs and emoji together at fractional x.
private class CueCache(private val style:Paint,private val alpha:Int,private val colors:Boolean,private val hardware:Boolean){
    private val paint=Paint(style)
    private val filter=Paint(Paint.FILTER_BITMAP_FLAG)
    private val destination=RectF()
    private val pad=kotlin.math.ceil(paint.strokeWidth+2f).toInt()
    private val baseline=kotlin.math.ceil(-paint.fontMetrics.top).toInt()+pad
    private val height=baseline+kotlin.math.ceil(paint.fontMetrics.bottom).toInt()+pad
    private val limit=minOf(12L*1024*1024,Runtime.getRuntime().maxMemory()/16)
    var stamps by mutableStateOf<Map<MeasuredDanmu,Bitmap?>>(emptyMap())
        private set

    suspend fun prepare(timeline:DanmuTimeline,position:Double,rate:Float){
        val previous=stamps
        val brush=Paint(style)
        stamps=withContext(Dispatchers.Default){
            val next=HashMap<MeasuredDanmu,Bitmap?>()
            var used=0L
            // Reserve retained bitmaps first. A backward seek can introduce
            // earlier cues before ones already present in this window.
            timeline.forEachPending(position,rate){cue->
                used+=previous[cue.item]?.allocationByteCount?:0
            }
            timeline.forEachPending(position,rate){cue->
                ensureActive()
                // The window advances in media order. Keep each decision
                // (including an over-budget cue) until that cue leaves, so a
                // moving line never switches between two rasterizations.
                if(previous.containsKey(cue.item)){
                    next[cue.item]=previous[cue.item]
                    return@forEachPending
                }
                val width=stampWidth(cue)
                if(width !in 1..4096 || height !in 1..1024 || used+4L*width*height>limit){
                    next[cue.item]=null
                    return@forEachPending
                }
                // Keep one texel per display pixel. At 2:1 minification a
                // fractional step could sample different pairs of thin strokes.
                val bitmap=Bitmap.createBitmap(width,height,Bitmap.Config.ARGB_8888).apply{
                    density=Bitmap.DENSITY_NONE
                    val canvas=android.graphics.Canvas(this)
                    paintCue(canvas,cue.item.line,brush,alpha,colors,pad.toFloat(),baseline.toFloat())
                    if(hardware)prepareToDraw()
                }
                used+=bitmap.allocationByteCount
                next[cue.item]=bitmap
            }
            next
        }
    }

    private fun stampWidth(cue:DanmuCue)=kotlin.math.ceil(cue.item.width).toInt()+2*pad

    fun draw(canvas:android.graphics.Canvas,timeline:DanmuTimeline,position:Double,lineHeight:Float,ready:Map<MeasuredDanmu,Bitmap?>):Double{
        return timeline.forEachCue(position){cue->
            val x=timeline.x(cue,position)
            val y=((cue.lane+1)*lineHeight).roundToInt().toFloat()
            val bitmap=ready[cue.item]
            if(bitmap!=null){
                val left=x-pad
                val top=y-baseline
                destination.set(left,top,left+bitmap.width,top+height)
                canvas.drawBitmap(bitmap,null,destination,filter)
            }else if(ready.containsKey(cue.item)){
                paintCue(canvas,cue.item.line,paint,alpha,colors,x,y)
            }
        }
    }
}

// The media overlay goes above the video and below the controls. Use a
// separate frame callback so a busy Compose UI never queues up old frames.
private class DanmuSurface(context:Context,private val hardware:Boolean,private val fallback:()->Unit):
    SurfaceView(context),SurfaceHolder.Callback {
    private var scene:DanmuScene?=null
    private var loop:Loop?=null

    init{
        isFocusable=false
        setZOrderMediaOverlay(true)
        holder.setFormat(PixelFormat.TRANSLUCENT)
        holder.addCallback(this)
    }

    fun update(value:DanmuScene){
        scene=value
        loop?.request(value)
    }
    override fun surfaceCreated(holder:SurfaceHolder){
        // A video may have selected 24/30 Hz before we attached. Vote for
        // the highest rate at the current resolution during scrolling only.
        val panel=display
        val mode=panel?.mode
        var refresh=panel?.refreshRate?:60f
        if(mode!=null && !tv)for(candidate in panel.supportedModes){
            if(mode.physicalWidth==candidate.physicalWidth && mode.physicalHeight==candidate.physicalHeight)
                refresh=maxOf(refresh,candidate.refreshRate)
        }
        loop=Loop(holder.surface,hardware,maxOf(60f,refresh)){failed->
            post{if(loop===failed)fallback()}
        }
    }
    override fun surfaceChanged(holder:SurfaceHolder,format:Int,width:Int,height:Int){
        scene?.let{loop?.request(it,redraw=true)}
    }
    override fun surfaceDestroyed(holder:SurfaceHolder){
        loop?.close()
        loop=null
    }

    private class Loop(private val surface:Surface,private val hardware:Boolean,private val refresh:Float,
                       private val fallback:(Loop)->Unit):Choreographer.FrameCallback {
        private val thread=HandlerThread("Danmaku",android.os.Process.THREAD_PRIORITY_DISPLAY).apply{start()}
        private val handler=Handler(thread.looper)
        private var closed=false
        private var waiting=false
        private var scrolling=false
        private var scene:DanmuScene?=null

        private var lastDraw=Double.NEGATIVE_INFINITY
        private var nextDraw=Double.NEGATIVE_INFINITY
        fun request(next:DanmuScene,redraw:Boolean=false){
            handler.post{
                val old=scene
                if(redraw || old?.plan!==next.plan || old.offset!=next.offset || old.stamps!==next.stamps ||
                    old.cache!==next.cache || old.clock!==next.clock)nextDraw=Double.NEGATIVE_INFINITY
                scene=next
                schedule()
            }
        }
        private fun schedule(){
            if(waiting)return
            waiting=true
            // A preferred presentation deadline can change by a whole
            // refresh under load. Use the animation vsync timestamp on all APIs.
            Choreographer.getInstance().postFrameCallback(this)
        }
        // A video surface can vote for 24 Hz. Give the scrolling overlay
        // its own seamless preference, releasing it on pause and idle rows.
        private fun preferRefresh(active:Boolean){
            if(Build.VERSION.SDK_INT<30 || active==scrolling)return
            scrolling=active
            runCatching{surface.setFrameRate(if(active)refresh else 0f,Surface.FRAME_RATE_COMPATIBILITY_DEFAULT)}
        }
        @Synchronized fun close(){
            closed=true
            preferRefresh(false)
            thread.quitSafely()
        }
        @Synchronized override fun doFrame(frameTimeNanos:Long){
            if(closed)return
            waiting=false
            val state=scene?:return
            val moving=state.playing(frameTimeNanos)
            val time=state.clock.frame(frameTimeNanos,state.sample,state.speed,moving)
            if(moving)schedule()
            if(!moving)preferRefresh(false)
            if(time>=lastDraw && time<nextDraw)return
            try{
                // On phones, composite only the transparent comment strip.
                // A CPU canvas here avoids a second HWUI render queue competing
                // with video and controls. Keep wide tablet/TV layers on HWUI.
                val canvas=if(hardware)surface.lockHardwareCanvas() else surface.lockCanvas(null)
                try{
                    canvas.drawColor(android.graphics.Color.TRANSPARENT,PorterDuff.Mode.CLEAR)
                    nextDraw=state.draw(canvas,time)
                    lastDraw=time
                }finally{surface.unlockCanvasAndPost(canvas)}
                preferRefresh(moving && nextDraw<=time+.01)
            }catch(e:RuntimeException){
                // The surface can disappear during a resize or device mode change.
                close()
                fallback(this)
            }
        }
    }
}

private class DanmuScene(val sample:DanmuSample,val running:Boolean,val speed:Float,val clock:DanmuClock,
                         val offset:Int,val plan:DanmuTimeline,val lineHeight:Float,
                         val cache:CueCache,val stamps:Map<MeasuredDanmu,Bitmap?>){
    fun playing(now:Long)=running && sample.fresh(now)
    fun draw(canvas:android.graphics.Canvas,time:Double):Double=
        cache.draw(canvas,plan,time-offset,lineHeight,stamps)+offset
}

@Composable private fun DanmuCanvas(modifier:Modifier,scene:DanmuScene){
    val latest by rememberUpdatedState(scene)
    val clock=scene.clock
    val mediaTime=remember(clock){mutableDoubleStateOf(clock.position)}
    LaunchedEffect(clock,scene.running){
        if(!scene.running)clock.stop()
        else while(isActive){
            val stale=withFrameNanos{now->
                val current=latest
                val moving=current.playing(now)
                mediaTime.doubleValue=clock.frame(now,current.sample,current.speed,moving)
                if(moving)null else current.sample
            }
            if(stale!=null)snapshotFlow{latest.sample}.first{it!=stale}
        }
    }
    Canvas(modifier.graphicsLayer()){
        scene.draw(drawContext.canvas.nativeCanvas,mediaTime.doubleValue)
    }
}

@Composable internal fun BoxScope.DanmuLayer(dm:DanmuState,sample:DanmuSample,running:Boolean,speed:Float,seek:Long){
    if(!dm.enabled || dm.lines.isEmpty())return
    val px=with(LocalDensity.current){dm.size.sp.toPx()}
    val paint=remember(px){
        Paint(Paint.ANTI_ALIAS_FLAG or Paint.SUBPIXEL_TEXT_FLAG).apply{
            textSize=px
            typeface=Typeface.create("sans-serif-medium",Typeface.NORMAL)
            strokeWidth=(px*.095f).coerceAtLeast(1f)
            strokeJoin=Paint.Join.ROUND
        }
    }
    val alpha=dm.opacity*255/100
    val hardware=dm.hardware
    val cache=remember(paint,alpha,dm.colors,hardware){CueCache(paint,alpha,dm.colors,hardware)}
    BoxWithConstraints(Modifier.matchParentSize()){
        val width=constraints.maxWidth.toFloat()
        val lineHeight=px*1.32f
        val lanes=minOf(dm.density,(constraints.maxHeight*dm.area/100f/lineHeight).toInt().coerceAtLeast(1))
        var measured by remember(dm.lines,px,dm.block,dm.faces){mutableStateOf(emptyList<MeasuredDanmu>())}
        LaunchedEffect(px,dm.lines,dm.block,dm.faces){
            val convert=dm.faces
            val words=dm.block.split('，',',',' ').filter{it.isNotBlank()}
            val lines=dm.lines
            val metric=Paint(paint)
            measured=withContext(Dispatchers.Default){
                lines.mapNotNull{line->
                    ensureActive()
                    val shown=line.displayed(convert)
                    if(words.any{line.text.contains(it,true) || (line!==shown && shown.text.contains(it,true))}) null
                    else MeasuredDanmu(shown,metric.measureText(shown.text))
                }
            }
        }
        if(measured.isEmpty())return@BoxWithConstraints
        val offset=dm.offset
        val travel=dm.travelSeconds(constraints.maxWidth)
        // A seek gets a fresh media clock. A new preset keeps both the
        // surface and the existing clock while the new lanes are prepared.
        val clock=remember(seek){DanmuClock(sample)}
        var original by remember(measured,width,lanes){mutableStateOf<DanmuTimeline?>(null)}
        var timeline by remember(measured,width,lanes,seek,offset){
            mutableStateOf(original?.takeIf{it.seconds==travel})
        }
        LaunchedEffect(measured,width,lanes,seek,offset,travel){
            val current=timeline
            if(current?.seconds==travel)return@LaunchedEffect
            val next=withContext(Dispatchers.Default){
                DanmuTimeline(measured,width,lanes,travel,current,clock.position-offset,
                    if(running)150.0*speed else 0.0)
            }
            if(!next.adjusted)original=next
            timeline=next
        }
        val plan=timeline?:return@BoxWithConstraints
        // Finish a batch even when the next player poll arrives during a
        // large first fill. A seek, new layout or style cancels obsolete work.
        val latestSample by rememberUpdatedState(sample)
        val latestSpeed by rememberUpdatedState(speed)
        LaunchedEffect(cache,plan,offset,seek){
            snapshotFlow{latestSample.position to latestSpeed}.conflate().collect{(ms,rate)->
                cache.prepare(plan,(ms-offset).toDouble(),rate)
            }
        }
        val scene=DanmuScene(sample,running,speed,clock,offset,plan,lineHeight,cache,cache.stamps)
        val height=with(LocalDensity.current){(lanes*lineHeight+paint.fontMetrics.bottom+paint.strokeWidth+2f).toDp()}
        val modifier=Modifier.fillMaxWidth().height(height)
        // A buffer queue locked for CPU access cannot switch producers.
        // Recreate just this overlay when the viewer changes the renderer.
        key(hardware){
            var fallback by remember{mutableStateOf(false)}
            if(fallback)DanmuCanvas(modifier,scene)
            else AndroidView(factory={ctx->DanmuSurface(ctx,hardware){fallback=true}},modifier=modifier,update={it.update(scene)})
        }
    }
}
