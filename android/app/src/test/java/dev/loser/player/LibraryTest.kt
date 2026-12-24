package dev.loser.player

import org.junit.Assert.*
import org.junit.Test

class LibraryTest {
    @Test fun rateFiltersRequireSourceRateAndUseServerIdentity(){
        val unknown=json("ID" to "a","Source" to "same","Quality" to "4K","Size" to 520000,"Rate" to 0)
        val small=json("ID" to "lp~b~a","Source" to "same","Mandarin" to true,"Rate" to 9_000_000)
        val large=json("ID" to "x","Source" to "2","Quality" to "4K","Chinese" to true,"Rate" to 29_000_000)
        val boundary=json("ID" to "y","Rate" to 20_000_000)
        val all=listOf(unknown,small,large,boundary)
        assertNotEquals(unknown.variantKey(),small.variantKey())
        assertEquals(listOf(large,boundary,small),compareRows(all,0,1))
        assertEquals(listOf(large),compareRows(all,1,0))
        assertEquals(listOf(small),compareRows(all,2,0))
        assertEquals(listOf(large),compareRows(all,3,0))
        assertEquals(listOf(small,boundary),compareRows(all,4,2))
        assertTrue(compareRows(listOf(unknown),0,1).isEmpty())
    }
    @Test fun followTabsKeepReadAndWatchedSeparate(){
        val item=json("Read" to true,"New" to 1,"Watched" to 3)
        assertTrue(matchesFollow(item,1))
        assertTrue(matchesFollow(item,2))
        assertFalse(matchesFollow(item,3))
        item.put("Caught",true).put("New",0)
        assertFalse(matchesFollow(item,1))
        assertFalse(matchesFollow(item,2))
        assertTrue(matchesFollow(item,3))
        item.put("Ended",true)
        assertTrue(matchesFollow(item,4))
        assertFalse(matchesFollow(item,3))
    }
}
