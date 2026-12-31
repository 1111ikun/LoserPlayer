package dev.loser.player

import kotlin.math.abs

// Same presets as controls.lua. Target 1.2 output pixels per refresh at
// normal speed. Video frame rate and playback speed do not select a preset.
internal fun danmuTravelSeconds(preference:Int,widthPixels:Int,refreshHz:Float):Int{
    if(preference==8 || preference==10 || preference==12 || preference==16)return preference
    val hz=refreshHz.takeIf{it in 20f..1000f}?:60f
    val seconds=widthPixels/(1.2*hz)
    return when{
        seconds<9 -> 8
        seconds<11 -> 10
        seconds<14 -> 12
        else -> 16
    }
}

// Both the frame clock and the player sample use System.nanoTime's time base.
// Only a new player sample can correct the clock. In particular, changing the
// speed must not rescale the time since the last (up to 260 ms old) sample.
internal data class DanmuSample(val position:Long,val nanos:Long){
    // Allow one missed player poll before freezing on an unreported stall.
    fun fresh(now:Long)=now-nanos<550_000_000L
}

// Use the same time base for the whole visible row. Smoothing elapsed
// intervals makes the text slow down after a missed refresh and then speed
// up for several good frames. Correct only persistent A/V phase error.
internal class DanmuClock(initial:DanmuSample) {
    private var sample=initial
    private var lastNanos=initial.nanos
    private var mediaMs=initial.position.toDouble()
    @get:Synchronized val position get()=mediaMs
    private var trim=0.0
    private var targetTrim=0.0
    private var previousRate=0.0

    @Synchronized fun stop(){
        lastNanos=Long.MIN_VALUE
        trim=0.0
        targetTrim=0.0
    }

    // The overlay can move between render threads while the media keeps
    // playing. Carry both the phase and the last vsync across that handoff.
    @Synchronized fun frame(now:Long,latest:DanmuSample,speed:Float,running:Boolean=true):Double{
        if(!running){stop();return mediaMs}
        if(lastNanos!=Long.MIN_VALUE && now<=lastNanos)return mediaMs
        val rate=speed.toDouble().coerceIn(.25,4.0)
        val elapsed=if(lastNanos==Long.MIN_VALUE)0.0 else (now-lastNanos)/1_000_000.0
        lastNanos=now
        if(previousRate!=rate){
            trim=0.0
            targetTrim=0.0
            previousRate=rate
        }
        // One skipped vsync accounts for two display periods, then we are
        // exactly back to normal. Do not replay time spent stalled or paused.
        if(elapsed<550){
            trim+=(targetTrim-trim)*minOf(1.0,elapsed/250)
            mediaMs+=elapsed*rate*(1+trim)
        }
        if(latest.nanos>sample.nanos && latest.nanos<=now){
            sample=latest
            val target=latest.position+(now-latest.nanos)/1_000_000.0*rate
            val drift=target-mediaMs
            // Ignore normal frame quantisation (including 24 fps video).
            // An old decoder timestamp must never push text back to the right.
            // A real seek creates a new clock, including when paused.
            targetTrim=when{
                abs(drift)<=60 -> 0.0
                else -> (drift/(2400*rate)).coerceIn(-.03,.03)
            }
        }
        return mediaMs
    }
}

// Identity stays the same when a refresh-rate change reschedules a line.
internal class MeasuredDanmu(val line:DanmuLine,val width:Float)
internal class DanmuCue(val item:MeasuredDanmu,val lane:Int,val end:Double){
    val start get()=item.line.at
}

// A change of display rate keeps the visible lanes and their exact progress.
// Build ahead of the switch so a busy layout worker cannot move the text
// backwards. The finished timeline does not retain the previous one.
internal class DanmuTimeline(lines:List<MeasuredDanmu>,private val width:Float,lanes:Int,val seconds:Int=8,
                             previous:DanmuTimeline?=null,now:Double=0.0,lead:Double=0.0){
    private val cues=ArrayList<DanmuCue>()
    private val travel=seconds.coerceIn(8,16)*1000.0
    private val pending:Boolean=previous!=null && now<previous.change
    private val change:Double=when{
        previous==null -> Double.NEGATIVE_INFINITY
        pending -> previous!!.change
        else -> now+lead
    }
    private val oldTravel:Double=if(pending)previous!!.oldTravel else previous?.travel?:travel
    val adjusted get()=change.isFinite()
    private var span=0.0

    init{
        if(width>0 && lanes>0){
            val free=DoubleArray(lanes)
            val clear=DoubleArray(lanes)
            fun reserve(cue:DanmuCue){
                clear[cue.lane]=cue.end
                free[cue.lane]=if(cue.item.line.mode==1)cue.end-travel+260 else cue.end
                span=maxOf(span,cue.end-cue.start)
                cues.add(cue)
            }
            previous?.forEachCue(now,change){cue->
                if(cue.item.line.mode==1 && cue.end>change){
                    val end=change+(cue.end-change)*travel/previous.travel
                    reserve(DanmuCue(cue.item,cue.lane,end))
                }else reserve(cue)
            }
            for(item in lines){
                val line=item.line
                if(line.at<=change)continue
                val scroll=line.mode==1
                val order=if(line.mode==4)free.indices.reversed() else free.indices
                val lane=order.firstOrNull{line.at>=if(scroll)free[it] else clear[it]}?:continue
                val duration=if(scroll)travel*(1+item.width.toDouble()/width) else 4000.0
                reserve(DanmuCue(item,lane,line.at+duration))
            }
        }
    }

    fun x(cue:DanmuCue,position:Double):Float{
        if(cue.item.line.mode!=1)return (width-cue.item.width)/2f
        // Distance to the trailing edge in screen widths, including the
        // part of the flight that still uses the old velocity.
        val split=maxOf(position,minOf(change,cue.end))
        val remaining=(split-position)/oldTravel+(cue.end-split)/travel
        return (width*remaining-cue.item.width).toFloat()
    }

    // Keep the outgoing tail for a player poll and prepare beyond the
    // next two polls. Playback speed also scales the tail in media time.
    inline fun forEachPending(position:Double,rate:Float,visit:(DanmuCue)->Unit){
        forEachCue(position-300*maxOf(1f,rate),position+650*rate+200,visit)
    }

    // Return when the next visual change is due. A fixed-only or empty
    // frame can stay on the surface until a cue arrives or expires.
    inline fun forEachCue(from:Double,through:Double=from,visit:(DanmuCue)->Unit):Double{
        var change=Double.POSITIVE_INFINITY
        var lo=0
        var hi=cues.size
        val earliest=from-span
        while(lo<hi){
            val mid=(lo+hi)/2
            if(cues[mid].start<earliest)lo=mid+1 else hi=mid
        }
        while(lo<cues.size){
            val cue=cues[lo++]
            if(cue.start>through)return minOf(change,cue.start.toDouble())
            if(cue.end>from){
                visit(cue)
                change=if(cue.item.line.mode==1)from else minOf(change,cue.end)
            }
        }
        return change
    }
}
