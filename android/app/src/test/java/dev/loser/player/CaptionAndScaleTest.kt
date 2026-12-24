package dev.loser.player

import org.junit.Assert.*
import org.junit.Test

class CaptionAndScaleTest {
    @Test fun scaleKeepsTheTvUsable(){
        assertEquals(120,tvScale(120,1280,720))
        assertEquals(100,tvScale(120,800,450))
        assertEquals(105,tvScale(120,840,540))
        assertEquals(85,tvScale(85,720,405))
        for(v in listOf(0,-5,82,99,128,200,Int.MAX_VALUE))assertEquals(100,tvScale(v,1080,720))
    }

    @Test fun originalStyleAndCustomColor(){
        assertEquals("no",CaptionStyle().override)
        assertEquals("scale",CaptionStyle(scale=120).override)
        assertEquals("force",CaptionStyle(ink=2).override)
        assertEquals("#FFE066",CaptionStyle(ink=2).foreground)
        assertEquals("#80000000",CaptionStyle(shade=2).background)
        assertEquals("#00000000",CaptionStyle(shade=1).background)
        for(i in 0..4)assertTrue(CaptionStyle(ink=i,shade=i).foreground.length==7)
    }
}
