package dev.loser.player

import org.junit.Assert.assertEquals
import org.junit.Test

class DeviceCacheTest {
    @Test fun fireTvGenerations() {
        assertEquals(1,cacheTier(true,"AFTKM",1850,5200,false))
        assertEquals(2,cacheTier(true,"AFTKRT",1840,11800,false))
    }
    @Test fun genericDevicesUseTheTighterConstraint() {
        assertEquals(1,cacheTier(false,"phone",3800,5500,false))
        assertEquals(1,cacheTier(true,"box",3900,35000,true))
        assertEquals(1,cacheTier(false,"unknown",0,0,false))
        assertEquals(2,cacheTier(false,"tablet",1900,29000,false))
        assertEquals(3,cacheTier(true,"box",3000,31000,false))
        assertEquals(4,cacheTier(true,"box",3700,28500,false))
        assertEquals(4,cacheTier(false,"tablet",3100,55000,false))
    }
}
