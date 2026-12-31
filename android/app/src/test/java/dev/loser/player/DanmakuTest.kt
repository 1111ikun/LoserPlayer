package dev.loser.player

import org.junit.Assert.*
import org.junit.Test

class DanmakuTest {
    @Test fun faceConversionCanBeChangedWithoutReloadingOrRewritingSource(){
        val line=DanmuLine(10,1,0x123456,"[微笑]🎉","🙂🎉")
        assertEquals("🙂🎉",line.displayed(true).text)
        assertSame(line,line.displayed(false))
        assertEquals("[微笑]🎉",line.text)
        val native=DanmuLine(10,1,0xffffff,"[doge]👨‍👧")
        assertSame(native,native.displayed(true))
    }
    @Test fun commentSizeUsesOnePercentRangePerDevice(){
        val phone=commentFont(false,false)
        val tablet=commentFont(false,true)
        val tv=commentFont(true,false)
        for(font in listOf(phone,tablet,tv)){
            assertEquals(50,font.valid("50"))
            assertEquals(font.max,font.valid(font.max.toString()))
            for(v in listOf("", "49", "50.5", "12e2", (font.max+1).toString()))assertNull(font.valid(v))
            assertEquals(100,font.restore(null,null))
            assertEquals(73,font.restore(73,18))
            assertEquals(16f,font.size(font.restore(null,16)),.2f)
        }
        assertEquals(200,phone.max)
        assertEquals(250,tv.max)
        assertTrue(tv.size(100)>tablet.size(100) && tablet.size(100)>phone.size(100))
        val line=DanmuLine(0,1,0x00ff00,"🙂")
        assertEquals(0x5500ff00,line.foreground(true,85))
        assertEquals(0x55ffffff,line.foreground(false,85))
    }

    @Test fun playbackDefaultsOnlyApplyAtTheStartOfAPlayer(){
        assertEquals("enable",firstDanmuAction(false,true))
        assertEquals("off",firstDanmuAction(false,false))
        assertEquals("auto",firstDanmuAction(true,true))
        assertEquals("auto",firstDanmuAction(true,false))
    }

    @Test fun filterWeekAndHighlightOnlyPendingBroadcasts(){
        val today="2026-12-31"
        val arrived=json("Date" to today,"Available" to true)
        val late=json("Date" to today,"Status" to "待入库")
        val next=json("Date" to "2027-01-01","Status" to "预计播出")
        val unknown=json("Date" to "")
        val rows=listOf(arrived,late,next,unknown)
        assertEquals(listOf(arrived,late),calendarRows(rows,today))
        assertEquals(listOf(next),calendarRows(rows,"2027-01-01"))
        assertEquals(next,nextBroadcast(rows,today))
        assertNull(nextBroadcast(listOf(arrived,late,unknown),today))
        assertEquals(rows,calendarRows(rows,""))
    }

    private fun line(at:Int,mode:Int)=DanmuLine(at,mode,0xffffff,"弹幕")

    private fun timeline(vararg lines:DanmuLine,lanes:Int=1,width:Float=800f)=
        DanmuTimeline(lines.map{MeasuredDanmu(it,100f)},width,lanes)

    private fun DanmuTimeline.rows(at:Double,through:Double=at)=buildList{
        forEachCue(at,through){add(it)}
    }

    @Test fun automaticTravelUsesViewportPixelsAndCurrentRefreshRate(){
        val cases=listOf(
            Triple(600,60f,8),Triple(720,60f,10),Triple(900,60f,12),Triple(1408,60f,16),
            Triple(1920,59.94f,16),Triple(1920,100f,16),Triple(1920,120f,12),
            Triple(1920,144f,12),Triple(1920,165f,10),Triple(1920,240f,8),
            Triple(2400,120f,16),Triple(2560,144f,16),Triple(3840,60f,16))
        for((width,hz,expected) in cases){
            assertEquals(expected,danmuTravelSeconds(0,width,hz))
            for(fixed in listOf(8,10,12,16))assertEquals(fixed,danmuTravelSeconds(fixed,width,hz))
        }
        for(invalid in listOf(0f,Float.NaN,Float.POSITIVE_INFINITY,-1f,1001f))
            assertEquals(10,danmuTravelSeconds(0,720,invalid))
    }

    @Test fun monitorChangePreservesScrollProgressStampsAndLaneReservations(){
        val lines=listOf(line(0,1),line(0,4),line(1759,1),line(1760,1),line(4000,5))
            .map{MeasuredDanmu(it,100f)}
        val old=DanmuTimeline(lines,800f,2,8)
        val slow=DanmuTimeline(lines,800f,2,16,old,350.0,150.0)
        val first=old.rows(0.0).first()
        val after=slow.rows(500.0).first()
        assertSame(first.item,after.item)
        assertEquals(first.lane,after.lane)
        for(t in listOf(350.0,499.0,500.0))assertEquals(old.x(first,t),slow.x(after,t),.001f)
        assertEquals(725f,slow.x(after,1000.0),.001f)
        assertEquals(listOf(0,0,1760),slow.rows(1760.0).map{it.start})
        assertEquals(listOf(0,1760,4000),slow.rows(4000.0).map{it.start})
        val fast=DanmuTimeline(lines,800f,2,8,slow,2000.0)
        assertEquals(675f,fast.x(fast.rows(2000.0).first(),2000.0),.001f)
        assertEquals(575f,fast.x(fast.rows(3000.0).first(),3000.0),.001f)
        val cancelled=DanmuTimeline(lines,800f,2,8,slow,400.0)
        assertEquals(700f,cancelled.x(cancelled.rows(1000.0).first(),1000.0),.001f)
    }

    @Test fun fixedRowsReserveTheirLaneAndReleaseOnTime(){
        val plan=timeline(line(0,5),line(0,4),line(0,1),line(3999,5),line(4000,5),lanes=3)
        val rows=plan.rows(0.0)
        assertEquals(listOf(0,2,1),rows.map{it.lane})
        assertEquals(listOf(4000.0,4000.0,9000.0),rows.map{it.end})
        assertEquals(listOf(0,4000),plan.rows(4000.0).map{it.start})
        assertEquals(350f,plan.x(rows.first(),3999.0),.01f)
    }

    @Test fun scrollingRowsRespectWidthAndWaitForTheTail(){
        val plan=timeline(line(0,1),line(1259,1),line(1260,1),line(9000,4),line(10260,4))
        assertEquals(listOf(0,1260),plan.rows(1260.0).map{it.start})
        assertEquals(listOf(10260),plan.rows(10260.0).map{it.start})
        assertTrue(timeline(line(0,1),width=0f).rows(0.0).isEmpty())
        assertTrue(timeline(line(0,1),lanes=0).rows(0.0).isEmpty())
    }

    @Test fun slowerScrollingReservesTheTailAndDoesNotStretchFixedRows(){
        for(seconds in listOf(8,10,12,16)){
            val next=seconds*125+260
            val rows=listOf(line(0,1),line(next-1,1),line(next,1)).map{MeasuredDanmu(it,100f)}
            val plan=DanmuTimeline(rows,800f,1,seconds)
            assertEquals(listOf(0,next),plan.rows(next.toDouble()).map{it.start})
            assertEquals(400f,plan.x(plan.rows(0.0).single(),seconds*500.0),.01f)
            val fixed=DanmuTimeline(listOf(MeasuredDanmu(line(0,5),100f)),800f,1,seconds)
            assertTrue(fixed.rows(4000.0).isEmpty())
        }
    }

    @Test fun seekAndCacheLookupUseTheSameLanesAtAnySpeed(){
        val plan=timeline(line(0,1),line(1260,1),line(2000,1),line(5000,4),line(11000,1))
        val initial=plan.rows(0.0)
        assertTrue(plan.rows(-500.0).isEmpty())
        assertEquals(listOf(0,1260),plan.rows(0.0,2000.0).map{it.start})
        assertEquals(listOf(1260,11000),plan.rows(9000.0,11000.0).map{it.start})
        assertTrue(plan.rows(60000.0).isEmpty())
        val replay=plan.rows(6000.0)
        assertSame(initial.single(),replay.first())
        assertEquals(200f,plan.x(replay.first(),6000.0),.01f)
        assertEquals(326f,plan.x(replay.last(),6000.0),.01f)
    }

    @Test fun cacheCoversOutgoingAndUpcomingCuesAtEveryPlaybackRate(){
        val burst=List(100){i->line(237+i/5*1320,1)}
        val plan=timeline(*burst.toTypedArray(),lanes=5)
        for(rate in listOf(.25f,1f,2f,4f)){
            val sample=10000.0
            val pending=buildList{plan.forEachPending(sample,rate){add(it)}}
            assertEquals(pending.size,pending.toSet().size)
            for(ms in -260..550 step 10){
                val active=plan.rows(sample+ms*rate)
                assertTrue(active.isNotEmpty())
                assertTrue(pending.containsAll(active))
            }
            assertFalse(pending.containsAll(plan.rows(16000.0)))
        }
    }

    @Test fun rendererHandoffKeepsThePausedPositionAndDoesNotReplayAVsync(){
        val clock=DanmuClock(DanmuSample(1000,0))
        val rounded=DanmuSample(1042,50_000_000)
        assertEquals(1050.0,clock.frame(50_000_000,rounded,1f),.001)
        assertEquals(1050.0,clock.frame(50_000_000,rounded,1f),.001)
        clock.stop()
        assertEquals(1050.0,clock.position,.001)
        assertEquals(1050.0,clock.frame(500_000_000,rounded,1f,false),.001)
        assertEquals(1050.0,clock.frame(600_000_000,rounded,2f),.001)
        assertEquals(1090.0,clock.frame(620_000_000,rounded,2f),.001)
    }

    @Test fun holdAndReleaseChangeTheNextStepWithoutRescalingTheLastPoll(){
        val plan=timeline(line(0,1),line(1260,1))
        val cue=plan.rows(0.0).single()
        val sample=DanmuSample(0,0)
        val clock=DanmuClock(sample)
        fun at(ms:Long,speed:Float)=plan.x(cue,clock.frame(ms*1_000_000L,sample,speed))
        for(t in 10L..200L step 10)at(t,1f)
        assertEquals(780f,at(200,1f),.001f)
        assertEquals(780f,at(200,4f),.001f)
        assertEquals(776f,at(210,4f),.001f)
        assertEquals(772f,at(220,4f),.001f)
        assertEquals(771.5f,at(230,.5f),.001f)
        clock.stop()
        assertEquals(771.5f,at(5230,.5f),.001f)
        assertEquals(771f,at(5240,.5f),.001f)
        // Only an explicit seek replaces the clock, even if a decoder
        // callback from another point in the video arrives first.
        val forward=DanmuSample(60000,5250000000L)
        assertTrue(plan.rows(DanmuClock(forward).frame(forward.nanos,forward,1f)).isEmpty())
        val back=DanmuSample(0,5260000000L)
        assertSame(cue,plan.rows(DanmuClock(back).frame(back.nanos,back,1f)).single())
    }

    @Test fun phonePadAndTvUseFractionalPositionsAtEveryRefreshRate(){
        for(width in listOf(720f,1280f,1920f,2560f,3840f))for(hz in listOf(24,25,30,50,60,90,100,120,144,165,240)){
            val seconds=danmuTravelSeconds(0,width.toInt(),hz.toFloat())
            val plan=DanmuTimeline(listOf(MeasuredDanmu(line(0,1),100f)),width,1,seconds)
            val cue=plan.rows(0.0).single()
            // The player polls at about 260 ms. Its reported position is quantized
            // to a 24 fps source, independent of the display refresh or the rate.
            var sample=DanmuSample(0,0)
            val clock=DanmuClock(sample)
            var x=width
            var media=0.0
            for(i in 1..hz*4){
                val ns=i*1_000_000_000L/hz
                val rate=when{ i<=hz->1f; i<=2*hz->2f; i<=3*hz->.25f; else->4f }
                media+=1000.0*rate/hz
                if(ns-sample.nanos>=260_000_000L)sample=DanmuSample((media/42).toLong()*42,ns)
                val time=clock.frame(ns,sample,rate)
                val next=plan.x(cue,time)
                assertEquals(width*rate/(seconds*hz),x-next,.001f)
                x=next
            }
            assertEquals(width*(1-7.25f/seconds),x,.01f)
        }
    }

    @Test fun missedVsyncDoesNotChangeVelocityOnTheFollowingFrames(){
        for(speed in listOf(.5f,1f,2f,4f)){
            val clock=DanmuClock(DanmuSample(0,0))
            fun frame(ms:Long)=clock.frame(ms*1_000_000L,DanmuSample((ms*speed).toLong(),ms*1_000_000L),speed)
            val start=frame(20)
            assertEquals(40.0*speed,frame(60)-start,.001)
            var now=60L
            var time=0.0
            repeat(1000){
                now+=if(it%2==0)20L else 40L
                time=frame(now)
                assertEquals(now*speed.toDouble(),time,.001)
            }
            repeat(65){now+=20;time=frame(now)}
            assertEquals(now*speed.toDouble(),time,.001)
            clock.stop()
            assertEquals(time,clock.frame((now+3000)*1_000_000L,DanmuSample(time.toLong(),(now+3000)*1_000_000L),speed),.001)
        }
    }

    @Test fun staleSamplesAndRepeatedPresentationTimesNeverReverseOrDoubleStep(){
        val sample=DanmuSample(9000,0)
        val clock=DanmuClock(sample)
        assertEquals(9020.0,clock.frame(20000000,sample,1f),.001)
        assertEquals(9020.0,clock.frame(10000000,sample,1f),.001)
        assertEquals(9020.0,clock.frame(20000000,sample,1f),.001)
        assertEquals(9040.0,clock.frame(40000000,DanmuSample(1000,40000000),1f),.001)
        val next=clock.frame(60000000,DanmuSample(9060,60000000),1f)
        assertTrue(next in 9059.9..9060.0)
        assertEquals(next,clock.frame(90000000,sample,1f,false),.001)
    }

    @Test fun idleFramesOnlyNeedRedrawingOnACueBoundary(){
        val plan=timeline(line(1000,5),line(6000,1))
        assertEquals(1000.0,plan.forEachCue(0.0){fail()},0.0)
        assertEquals(5000.0,plan.forEachCue(1200.0){assertEquals(5,it.item.line.mode)},0.0)
        assertEquals(6000.0,plan.forEachCue(5000.0){fail()},0.0)
        assertEquals(7000.0,plan.forEachCue(7000.0){assertEquals(1,it.item.line.mode)},0.0)
        assertEquals(Double.POSITIVE_INFINITY,plan.forEachCue(16000.0){fail()},0.0)
    }

    @Test fun oneLatePollDoesNotPauseAndAStallDoesNotAccumulateMotion(){
        val initial=DanmuSample(0,0)
        val clock=DanmuClock(initial)
        fun frame(ms:Long,sample:DanmuSample=initial):Double{
            val now=ms*1_000_000L
            return clock.frame(now,sample,2f,sample.fresh(now))
        }
        for(ms in 10L..540L step 10)assertEquals(ms*2.0,frame(ms),.001)
        assertEquals(1080.0,frame(550),.001)
        assertEquals(1080.0,frame(5000),.001)
        val resumed=DanmuSample(1080,5_100_000_000L)
        assertEquals(1080.0,frame(5100,resumed),.001)
        assertEquals(1100.0,frame(5110,resumed),.001)
    }

    @Test fun decoderDriftCorrectsGraduallyAndNeverReverses(){
        val clock=DanmuClock(DanmuSample(1000,0))
        var time=1000.0
        for(ms in 10L..8000L step 10){
            val target=if(ms<4000)ms+840 else ms+1010
            val next=clock.frame(ms*1_000_000L,DanmuSample(target,ms*1_000_000L),1f)
            assertTrue(next-time in 9.5..10.5)
            if(ms==3990L || ms==8000L)assertEquals(target.toDouble(),next,60.0)
            time=next
        }
    }
}
