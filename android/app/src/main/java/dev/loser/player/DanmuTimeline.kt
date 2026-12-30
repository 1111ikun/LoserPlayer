package dev.loser.player

import kotlin.math.abs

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
    private var trim=0.0
    private var targetTrim=0.0
    private var previousRate=0.0

    fun stop(){
        lastNanos=Long.MIN_VALUE
        trim=0.0
        targetTrim=0.0
    }

    fun frame(now:Long,latest:DanmuSample,speed:Float,running:Boolean=true):Double{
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

internal data class MeasuredDanmu(val line:DanmuLine,val width:Float)
internal class DanmuCue(val item:MeasuredDanmu,val lane:Int,val end:Double){
    val start get()=item.line.at
}

// Lay out the sorted comments once in media time. A seek, offset or speed
// change then selects the same lanes and spacing as uninterrupted playback.
internal class DanmuTimeline(lines:List<MeasuredDanmu>,private val width:Float,lanes:Int,seconds:Int=8){
    private val cues=ArrayList<DanmuCue>()
    private val travel=seconds.coerceIn(8,16)*1000.0
    private var span=0.0

    init{
        if(width>0 && lanes>0){
            val free=DoubleArray(lanes)
            val clear=DoubleArray(lanes)
            for(item in lines){
                val line=item.line
                val scroll=line.mode==1
                val order=if(line.mode==4)free.indices.reversed() else free.indices
                val lane=order.firstOrNull{line.at>=if(scroll)free[it] else clear[it]}?:continue
                val duration=if(scroll)travel*(1+item.width.toDouble()/width) else 4000.0
                val end=line.at+duration
                clear[lane]=end
                free[lane]=if(scroll)end-travel+260 else end
                span=maxOf(span,duration)
                cues.add(DanmuCue(item,lane,end))
            }
        }
    }

    fun x(cue:DanmuCue,position:Double):Float=if(cue.item.line.mode==1)
        (width*(1-(position-cue.start)/travel)).toFloat() else (width-cue.item.width)/2f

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
