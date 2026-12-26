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

    @Test fun fixedRowsReserveTheirLaneAndReleaseOnTime(){
        val lines=listOf(line(0,5),line(0,4),line(0,1),line(3999,5),line(4000,5))
        val plan=danmuPlan(lines,570f,3){100f}
        assertEquals(listOf(0,2,1,0),plan.map{it.lane})
        assertEquals(listOf(4000,4000,6700,8000),plan.map{it.end})
    }

    @Test fun scrollingRowsRespectWidthAndWaitForTheTail(){
        val lines=listOf(line(0,1),line(1259,1),line(1260,1),line(6700,4),line(7960,4))
        val plan=danmuPlan(lines,570f,1){100f}
        assertEquals(listOf(0,1260,7960),plan.map{it.line.at})
        assertTrue(danmuPlan(lines,0f,1){1f}.isEmpty())
        assertTrue(danmuPlan(lines,570f,0){1f}.isEmpty())
    }
}
