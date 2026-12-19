package dev.loser.player

import org.junit.Test
import org.junit.Assert.*

class InteractionTest{
    @Test fun wrapDpadAndRefresh(){
        assertEquals(5,bannerIndex(0,-1,6))
        assertEquals(0,bannerIndex(5,1,6))
        assertEquals(0,bannerIndex(2,1,1))
        assertEquals(0,bannerIndex(3,-1,0))
        assertEquals(1,bannerIndex(4,-1,2))
    }
    @Test fun swipeDirectionAndLimits(){
        assertEquals(.75f,slideLevel(.5f,-180f,1000),.001f)
        assertEquals(.25f,slideLevel(.5f,180f,1000),.001f)
        assertEquals(0f,slideLevel(.2f,700f,600),.001f)
        assertEquals(1f,slideLevel(.2f,-700f,600),.001f)
    }
}
