package dev.loser.player

import org.junit.Assert.*
import org.junit.Test

class PlaybackTest {
    @Test fun firstBufferNeedsEnoughSamplesAndHeadroom(){
        assertEquals(650,startBufferMs(128*1024,1,8_000_000,1f))
        assertEquals(650,startBufferMs(512*1024,5,0,1f))
        assertEquals(650,startBufferMs(512*1024,400,8_000_000,1f))
        assertEquals(400,startBufferMs(512*1024,200,8_000_000,1f))
        assertEquals(250,startBufferMs(512*1024,100,8_000_000,1f))
        assertEquals(400,startBufferMs(512*1024,100,8_000_000,2f))
    }
    @Test fun dolbyBaseLayerRequiresCompatibility(){
        for(p in listOf(0,5,6,9,10))assertFalse(hevcBase(p,true))
        assertTrue(hevcBase(8,false))
        assertTrue(hevcBase(7,true))
        assertFalse(hevcBase(7,false))
    }
    @Test fun highResolutionPrefersSystemDecoder(){
        val heavy=json("Video" to json("Width" to 3840,"Codec" to "hevc"))
        assertTrue(preferSystem(heavy,null,false))
        assertTrue(preferSystem(json("DolbyVision" to true),null,false))
        assertFalse(preferSystem(heavy.copy().put("Software",true),null,false))
        assertFalse(preferSystem(heavy.copy().put("Tracks",org.json.JSONArray().put(json("Index" to 12,"Type" to "Subtitle","IsExternal" to true,"Codec" to "sup"))),12,false))
    }
    @Test fun progressCountsOnlyContiguousReadAhead(){
        assertEquals(35500L,bufferUntil(10000,100000,5.5,35500))
        assertEquals(35500L,bufferUntil(22000,100000,0.0,35500))
        assertEquals(35500L,bufferUntil(17000,100000,Double.NaN,35500))
        assertEquals(100000L,bufferUntil(95000,100000,7.0,40000))
        assertEquals(60000L,bufferUntil(60000,100000,0.0,35500))
        assertEquals(55000L,bufferUntil(50000,100000,5.0,0))
    }
    @Test fun windowsCoverOddSeasonInBothDirections(){
        for(count in listOf(1,20,21,40,203)){
            for(desc in listOf(true,false)){
                val seen=mutableListOf<Int>()
                while(seen.size<count){
                    val w=window(count,seen.size,desc)
                    assertTrue(w.limit in 1..20)
                    val page=(w.first until w.first+w.limit).toList()
                    seen+=if(desc)page.reversed() else page
                }
                assertEquals(if(desc)(count-1 downTo 0).toList() else (0 until count).toList(),seen)
                assertEquals(0,window(count,count,desc).limit)
            }
        }
    }
    @Test fun mergedSubtitleSourceKeepsAudioOrder(){
        assertEquals(1,containerOrder("0:1","0:2"))
        assertEquals(2,containerOrder("0:2","0:3"))
        assertEquals(3,containerOrder("","0:3"))
        assertEquals(2,containerOrder("2","3"))
    }
    @Test fun episodeTitleContainsShowOnlyOnce(){
        val ep=json("Type" to "Episode","SeriesName" to "云海之南","ParentIndexNumber" to 1,"IndexNumber" to 2,"Name" to "S01E02")
        assertEquals("云海之南 · S01E02",ep.display())
        assertEquals("云海之南 · S01E02 · 风起",ep.put("Name","风起").display())
    }
}

