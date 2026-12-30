package dev.loser.player

import androidx.compose.runtime.derivedStateOf
import org.junit.Assert.*
import org.junit.Test

class ResumeStateTest {
    private var clock=100L
    private val state=ResumeState{clock}
    private val second=10_000_000L
    private val owner=91L
    private fun movie(id:String="m",at:Int=0)=json("Id" to id,"Type" to "Movie",
        "RunTimeTicks" to 90*second,"UserData" to json("PlaybackPositionTicks" to at*second))
    private fun stop(at:Int,item:Json=movie(),done:Boolean=false){
        state.record(owner,item,at*second,90*second,"edition",done)
    }

    @Test fun stopAfterDetailHasAlreadyResumedUpdatesTheAction(){
        val server=movie()
        val button=derivedStateOf{playLabel(homeResumeTicks(state.apply(owner,server)))}
        assertEquals("立即播放",button.value)
        stop(8)
        assertEquals("继续播放  00:08",button.value)
        assertEquals(0L,server.progress())
        assertEquals("edition",state.apply(owner,server).s("ResumeSourceId"))
        stop(63)
        assertEquals("继续播放  01:03",button.value)
        stop(5)
        assertEquals("继续播放  00:05",button.value)
    }

    @Test fun missingFirstServerPositionSurvivesReopeningThePage(){
        stop(8)
        clock+=31_000
        assertEquals(8*second,homeResumeTicks(state.apply(owner,movie())))
        assertEquals(8*second,homeResumeTicks(state.resume(owner,emptyList()).single()))
        assertEquals(3*second,homeResumeTicks(state.apply(owner,movie(at=3))))
        assertEquals(0L,homeResumeTicks(state.apply(owner,movie(at=6).afterWatch(false))))
        assertEquals(0L,homeResumeTicks(state.apply(owner,movie(at=6).afterWatch(true))))
    }

    @Test fun unchangedServerPositionDoesNotUndoProgressOrAnIntentionalRewind(){
        val stale=movie(at=12)
        stop(20,stale)
        clock+=45_000
        assertEquals(20*second,homeResumeTicks(state.apply(owner,stale)))
        assertEquals(20*second,homeResumeTicks(state.resume(owner,listOf(stale)).single()))
        stop(5,stale)
        clock+=45_000
        assertEquals(5*second,homeResumeTicks(state.apply(owner,stale)))
        assertEquals(3*second,homeResumeTicks(state.apply(owner,movie(at=3))))
        assertEquals(44*second,homeResumeTicks(state.apply(owner,movie(at=44))))
        stop(90,stale,done=true)
        clock+=45_000
        assertTrue(state.resume(owner,listOf(stale)).isEmpty())
    }

    @Test fun localOnlyAndDivergingServerProgressBothOfferContinue(){
        val row=movie().put("LocalPositionTicks",15*second)
        assertEquals("继续播放  00:15",playLabel(homeResumeTicks(row)))
        row.obj("UserData").put("PlaybackPositionTicks",20*second)
        stop(11)
        val active=state.apply(owner,row)
        assertEquals(11*second,homeResumeTicks(active))
        assertEquals(20*second,resumeTicks(active))
        assertEquals(15*second,localResumeTicks(row))
        assertEquals("立即播放",playLabel(homeResumeTicks(active.afterWatch(false))))
    }

    @Test fun staleFlagsAndWrongDurationCannotHideReplayButCompletionClearsIt(){
        val row=movie(at=12).afterWatch(true).afterWatch(false).put("RunTimeTicks",4*second)
        stop(15)
        val replay=state.resume(owner,listOf(row)).single()
        assertEquals(15*second,homeResumeTicks(replay))
        assertFalse(replay.obj("UserData").b("Played"))
        assertFalse(replay.obj("UserData").b("HideFromResume"))
        stop(90,done=true)
        assertTrue(state.resume(owner,listOf(replay)).isEmpty())
        assertTrue(state.apply(owner,replay).obj("UserData").b("Played"))
        assertEquals(0L,homeResumeTicks(state.apply(owner,replay.put("LocalPositionTicks",13*second))))
        stop(18)
        assertEquals(18*second,homeResumeTicks(state.apply(owner,row)))
    }

    @Test fun episodesRetainIndependentProgressAndAnchorToTheLatestOne(){
        fun episode(id:String)=movie(id).put("SeriesId","s").put("Type","Episode")
        val first=episode("e1")
        val next=episode("e2")
        stop(31,first)
        stop(19,next)
        val list=state.resume(owner,listOf(first,next))
        assertEquals(listOf("e2","e1"),list.map{it.s("Id")})
        assertEquals(listOf(19*second,31*second),list.map{homeResumeTicks(it)})
        assertEquals("e2",episodeAnchor(null,list,"s")?.s("Id"))
        assertEquals("e1",episodeAnchor(first,list,"s")?.s("Id"))
        assertTrue(state.resume(owner,emptyList(),firstPage=false).isEmpty())
        assertEquals("e1",episodeAnchor(null,listOf(first.put("LocalPositionTicks",second)),"s")?.s("Id"))
    }

    @Test fun removeLogoutAndDifferentAccountsCannotRestoreAnOldPosition(){
        stop(9)
        stop(0)
        assertEquals(9*second,homeResumeTicks(state.apply(owner,movie())))
        assertTrue(state.resume(92L,emptyList()).isEmpty())
        assertEquals(0L,homeResumeTicks(state.apply(92L,movie())))
        state.forget(owner,"m")
        assertTrue(state.resume(owner,emptyList()).isEmpty())
        assertEquals(0L,homeResumeTicks(state.apply(owner,movie())))
        stop(8)
        state.clear()
        assertNull(state.latest(owner))
    }

    @Test fun onlyRecentLocalCardsCanBeInsertedIntoResume(){
        for(i in 1..10)stop(i,movie("m$i").put("MediaSources","secret").put("Path","private"))
        val cards=state.resume(owner,emptyList())
        assertEquals(8,cards.size)
        assertFalse(cards.any{it.has("Path") || it.has("MediaSources")})
        assertNull(state.find(owner,"m1"))
        stop(11,movie("lp~external"))
        assertFalse(state.resume(owner,emptyList()).any{it.s("Id")=="lp~external"})
    }
}
