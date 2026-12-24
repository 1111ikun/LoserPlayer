package dev.loser.player

import org.json.JSONArray
import org.junit.Assert.*
import org.junit.Test

class EditionTest {
    private fun version(id:String,w:Int,h:Int)=json("Id" to id,"Size" to 2048,
        "MediaStreams" to JSONArray().put(json("Type" to "Video","Width" to w,"Height" to h,
            "AverageFrameRate" to 23.976)).put(json("Type" to "Subtitle","Index" to 4,"DisplayTitle" to "中文")))

    @Test fun selectionFollowsTheNewEpisodeAndVersion(){
        val uhd=version("u",3840,1600)
        val hd=version("h",1920,802)
        val options=listOf(uhd,hd)
        assertEquals("4K",preferredEdition(options,"","u")?.qualityBadge())
        assertEquals("1080p",preferredEdition(options,"h","u")?.qualityBadge())
        assertEquals("1080p",preferredEdition(listOf(hd),"u","u")?.qualityBadge())
        assertNull(preferredEdition(emptyList(),"u","u"))
        assertEquals("",json().qualityBadge())
        assertTrue(hd.sourceSummary(1000000).contains("23.976 fps"))
        assertTrue(hd.trackLabel("Subtitle",4).contains("中文"))
        assertEquals("关闭字幕",hd.trackLabel("Subtitle",-1))
    }

    @Test fun sparsePlaybackResponsePreservesMatchingDimensionsAndTracks(){
        val selected=version("h",1920,802)
        assertSame(selected,selected.mergeVersion(version("u",3840,2160)))
        val response=json("Id" to "h","Size" to 0,"MediaStreams" to JSONArray()
            .put(json("Type" to "Video","Width" to 0,"Codec" to "H264"))
            .put(json("Type" to "Audio","Index" to 1)))
        val merged=selected.mergeVersion(response)
        assertEquals("1080p",merged.qualityBadge())
        assertEquals(1,merged.tracksOf("Subtitle").size)
        assertEquals(1,merged.tracksOf("Audio").size)
        assertTrue(selected.tracksOf("Audio").isEmpty())
        assertEquals(2048L,merged.n("Size"))
    }

    @Test fun sideCoversDoNotRepeatTheCurrentTitleOrUseEpisodeStills(){
        for(count in 1..5)for(i in 0 until count)for(compact in listOf(true,false)){
            val cards=(-2..2).filter{showNeighbor(count,it,compact)}.map{bannerIndex(i,it,count)}
            assertFalse(i in cards)
            assertEquals(cards.distinct().size,cards.size)
            assertEquals(minOf(count-1,if(compact)2 else 4),cards.size)
        }
        val side=HomeArtwork(json("Type" to "Episode","Id" to "ep","SeriesId" to "series")).thumbnail(13L)
        assertEquals("series",side?.id)
        assertEquals("Primary",side?.kind)
    }
}
