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

    @Test fun fixedRowsReserveTheirLaneAndReleaseOnTime(){
        val plan=timeline(line(0,5),line(0,4),line(0,1),line(3999,5),line(4000,5),lanes=3)
        val rows=plan.frame(0,0,true,1f)
        assertEquals(listOf(0,2,1),rows.map{it.lane})
        assertEquals(listOf(4000.0,4000.0,9000.0),rows.map{it.end})
        assertEquals(listOf(0,4000),plan.frame(4000,4000,true,1f).map{it.item.line.at})
    }

    @Test fun scrollingRowsRespectWidthAndWaitForTheTail(){
        val plan=timeline(line(0,1),line(1259,1),line(1260,1),line(9000,4),line(10260,4))
        plan.frame(0,0,true,1f)
        assertEquals(listOf(0,1260),plan.frame(1260,1260,true,1f).map{it.item.line.at})
        assertEquals(listOf(10260),plan.frame(10260,10260,true,1f).map{it.item.line.at})
        assertTrue(timeline(line(0,1),width=0f).frame(0,0,true,1f).isEmpty())
        assertTrue(timeline(line(0,1),lanes=0).frame(0,0,true,1f).isEmpty())
    }

    @Test fun speedChangesMoveTheVideoClockButNotTheText(){
        val track=timeline(line(0,1),line(2100,1),line(2700,1))
        track.frame(0,0,true,2f)
        val first=track.frame(2000,1000,true,2f).single()
        assertEquals(700f,track.x(first),.01f)
        track.frame(2000,1000,true,.5f)
        assertEquals(700f,track.x(first),.01f)
        assertEquals(listOf(0,2700),track.frame(2700,2400,true,.5f).map{it.item.line.at})
        assertEquals(560f,track.x(first),.01f)
        track.frame(2700,2400,false,.5f)
        track.frame(2700,5400,false,.5f)
        assertEquals(560f,track.x(first),.01f)
        assertTrue(track.frame(60000,5500,true,1f).isEmpty())
        assertEquals(0,track.frame(0,5600,true,1f).single().item.line.at)
    }

    @Test fun tvMotionUsesFractionalStepsAcrossDisplayModes(){
        for(width in listOf(1280f,1920f,3840f))for(hz in listOf(24,25,30,50,60,120)){
            val track=DanmuTimeline(listOf(MeasuredDanmu(line(0,1),100f)),width,1,smoothFrames=true)
            val cue=track.frame(0,0,true,1f).single()
            var x=track.x(cue)
            for(i in 1..hz*4){
                val ns=i*1_000_000_000L/hz
                track.frameNanos(ns/1_000_000L,ns,true,1f)
                val next=track.x(cue)
                assertEquals(width/(8*hz),x-next,.001f)
                x=next
            }
            assertEquals(width/2,x,.01f)
        }
    }

    @Test fun tvMotionAbsorbsMissedFramesAndResetsOnPauseOrSeek(){
        val track=DanmuTimeline(listOf(MeasuredDanmu(line(0,1),100f)),1280f,1,smoothFrames=true)
        val cue=track.frame(0,0,true,1f).single()
        track.frame(20,20,true,1f)
        val start=track.x(cue)
        track.frame(60,60,true,1f)
        assertEquals(3.84f,start-track.x(cue),.001f)
        for(ms in 80L..1060L step 20)track.frame(ms,ms,true,1f)
        val x=track.x(cue)
        assertEquals(1280f-1060*.16f,x,.01f)
        track.frame(1060,1060,false,1f)
        track.frame(1060,2600,true,1f)
        assertEquals(x,track.x(cue),.001f)
        track.frame(1100,2640,true,1f)
        assertEquals(6.4f,x-track.x(cue),.001f)
        assertTrue(track.frame(80000,2660,true,1f).isEmpty())
    }

    @Test fun refreshRateAndVideoCadenceDoNotSetScrollingSpeed(){
        for(hz in listOf(60,90,120,144)){
            val track=timeline(line(0,1),width=1920f)
            val first=track.frame(0,0,true,1f).single()
            var x=track.x(first)
            for(frame in 1..hz*3){
                val nanos=frame*1_000_000_000L/hz
                val ms=nanos/1_000_000L
                val rate=when{ms<=1000->1f;ms<=2000->2f;else->.5f}
                val pos=when{ms<=1000->ms;ms<=2000->1000+2*(ms-1000);else->3000+(ms-2000)/2}
                val sampled=(pos/42)*42 // a source at approximately 24 fps
                assertSame(first,track.frameNanos(sampled,nanos,true,rate).single())
                val next=track.x(first)
                assertEquals(240f/hz,x-next,.001f)
                x=next
            }
            assertEquals(1200f,x,.01f)
        }
    }
}
