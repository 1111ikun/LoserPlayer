package dev.loser.player

import org.junit.Assert.*
import org.junit.Test

class DanmakuTest {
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
}
