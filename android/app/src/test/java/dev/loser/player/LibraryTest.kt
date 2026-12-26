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
    @Test fun pickerUsesTheDetailVersionOnlyForTheSameItem(){
        val hd=json("ID" to "a","Source" to "hd","Rate" to 8_000_000,"Original" to true)
        val uhd=json("ID" to "a","Source" to "4k","Rate" to 29_000_000,"Original" to true)
        val peer=json("ID" to "lp~b~a","Source" to "4k","Rate" to 30_000_000)
        val all=listOf(peer,hd,uhd)
        assertSame(uhd,pickerSelection(all,emptyList(),"","a","4k"))
        assertSame(uhd,pickerSelection(compareRows(all,0,2),emptyList(),uhd.variantKey(),"a","hd"))
        assertSame(peer,pickerSelection(all,emptyList(),peer.variantKey(),"a","4k"))
        assertSame(hd,pickerSelection(listOf(peer,hd),emptyList(),"","a","4k"))
        // Missing rates stay manual, even if selected on the detail screen.
        val unknown=uhd.copy().put("Rate",0)
        assertSame(hd,pickerSelection(listOf(hd),listOf(unknown),"","a","4k"))
        assertNull(pickerSelection(emptyList(),listOf(unknown),"","a","4k"))
        assertSame(unknown,pickerSelection(emptyList(),listOf(unknown),unknown.variantKey(),"a","4k"))
    }
    @Test fun homeFillsGapsAfterDeduplicatingTheVisibleResumePreview(){
        fun card(n:Int)=json("Show" to json("Id" to "s$n"),"Total" to 4,
            "Next" to json("Id" to "e$n","UserData" to json("PlaybackPositionTicks" to 120_000_000)))
        val shows=(1..19).map(::card)
        val resume=(1..9).map{json("Id" to "e$it","SeriesId" to "s$it")}
        assertEquals(shows.subList(8,18),showsForHome(shows,resume.take(8)))
        assertEquals(shows.subList(9,19),showsForHome(shows,resume))
        assertEquals(shows.take(10),showsForHome(shows,emptyList()))
        val ninth=listOf(shows[8])
        assertTrue(showsForHome(ninth,resume.drop(1)).isEmpty())
        assertTrue(showsForHome(ninth,listOf(json("Id" to "e9"))).isEmpty())
        assertTrue(showsForHome(ninth,listOf(json("SeriesId" to "s9","Id" to "other"))).isEmpty())
        shows[8].obj("Next").obj("UserData").put("HideFromResume",true)
        shows[9].put("Caught",true)
        shows[10].obj("Next").obj("UserData").put("PlaybackPositionTicks",0)
        assertEquals(shows.drop(10),showsForHome(shows,resume.take(8)))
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
