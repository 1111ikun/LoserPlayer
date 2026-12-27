package dev.loser.player

import androidx.compose.foundation.gestures.ScrollableState
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.unit.Velocity
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Test

class EpisodeScrollTest {
    private val list=object:ScrollableState by ScrollableState({it}) {
        override var canScrollForward=true
        override var canScrollBackward=false
    }
    private val boundary=EpisodeScrollBoundary(list)

    @Test fun bothEndsKeepVerticalDragAndFlingInsideTheList()=runBlocking {
        for(dy in listOf(40f,-40f)){
            list.canScrollForward=dy>0
            list.canScrollBackward=dy<0
            val delta=Offset(5f,dy)
            val speed=Velocity(30f,dy*10)
            assertEquals(Offset.Zero,boundary.onPreScroll(delta,NestedScrollSource.UserInput))
            assertEquals(Velocity.Zero,boundary.onPreFling(speed))
            for(source in listOf(NestedScrollSource.UserInput,NestedScrollSource.SideEffect)){
                assertEquals(Offset(0f,dy),boundary.onPostScroll(Offset(0f,dy/2),delta,source))
            }
            assertEquals(Velocity(0f,speed.y),boundary.onPostFling(Velocity.Zero,speed))
        }
    }

    @Test fun shortSeasonLeavesPageGesturesAlone()=runBlocking {
        list.canScrollForward=false
        assertEquals(Offset.Zero,boundary.onPostScroll(Offset.Zero,Offset(0f,60f),NestedScrollSource.UserInput))
        assertEquals(Velocity.Zero,boundary.onPostFling(Velocity.Zero,Velocity(0f,-850f)))
    }
}
