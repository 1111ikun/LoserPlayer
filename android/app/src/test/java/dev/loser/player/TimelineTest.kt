package dev.loser.player

import org.json.JSONArray
import org.junit.Assert.*
import org.junit.Test

class TimelineTest {
    @Test fun directHomeResumeUsesValidLocalThenServerPosition(){
        val row=json("LocalPositionTicks" to 80L,"RunTimeTicks" to 100L,"UserData" to json("PlaybackPositionTicks" to 50L))
        assertEquals(80L,homeResumeTicks(row))
        row.put("LocalPositionTicks",100L)
        assertEquals(50L,homeResumeTicks(row))
        row.obj("UserData").put("Played",true)
        assertEquals(0L,homeResumeTicks(row))
    }

    @Test fun hidingResumeSuppressesLocalAndServerStartsWithoutMarkingWatched(){
        val row=json("LocalPositionTicks" to 80L,"RunTimeTicks" to 100L,"UserData" to json("PlaybackPositionTicks" to 50L,"IsFavorite" to true))
        val hidden=row.afterWatch(false)
        assertEquals(0L,homeResumeTicks(hidden))
        assertEquals(0L,resumeTicks(hidden))
        assertEquals(0L,hidden.progress())
        assertFalse(hidden.obj("UserData").b("Played"))
        assertTrue(hidden.obj("UserData").b("IsFavorite"))
        assertEquals(80L,homeResumeTicks(row))
        assertEquals(50L,resumeTicks(row))
        assertTrue(row.afterWatch(true).obj("UserData").b("Played"))
        // An old server snapshot and pending local stop can arrive together.
        hidden.put("LocalPositionTicks",80L)
        assertEquals(0L,localResumeTicks(hidden))
        assertEquals(0L,homeResumeTicks(hidden))
    }

    private val d=1500000L
    private val head=Chapter(117000,"","IntroStart")
    private val stop=Chapter(207000,"正片","IntroEnd")
    private val credits=Chapter(1330000,"","CreditsStart")
    private val scene=Chapter(1419000,"彩蛋")
    @Test fun namedAndMarkedChapters(){
        val t=timeline(listOf(credits,stop,head,scene),listOf(Chapter(0,"序幕"),Chapter(117020,"Chapter 2")),d,30000,90000)
        assertEquals(5,t.points.size)
        assertEquals(2,t.active(220000))
        assertEquals(Window(117000,207000,true),t.intro)
        assertFalse(t.hasNext(1300000,true,1))
        assertTrue(t.hasNext(1330000,true,1))
        assertFalse(t.hasNext(1330000,false,1))
        assertFalse(t.hasNext(1330000,true,-1))
        assertFalse(t.hasNext(1419000,true,1))
    }
    @Test fun unmarkedDoesNotSynthesizeRows(){
        val t=timeline(emptyList(),emptyList(),d,30000,0)
        assertTrue(t.points.isEmpty())
        assertEquals(Window(0,30000,false),t.intro)
        assertEquals(Window(1425000,d,false),t.credits)
        val u=timeline(listOf(Chapter(0,"片头前剧情"),Chapter(70000,"正片"),Chapter(1200000,"片尾彩蛋")),emptyList(),d,0,90000)
        assertNull(u.intro)
        assertEquals(Window(1410000,d,false),u.credits)
    }
    @Test fun independentFallback(){
        val i=timeline(listOf(stop,head),emptyList(),d,40000,70000)
        assertEquals(Window(1430000,d,false),i.credits)
        assertTrue(i.intro!!.explicit)
        val c=timeline(listOf(credits),emptyList(),d,40000,70000)
        assertEquals(Window(0,40000,false),c.intro)
        assertTrue(c.credits!!.explicit)
        val both=timeline(listOf(credits), listOf(Chapter(0,"Intro"),Chapter(18000,"OP"),Chapter(107000,"正文"),Chapter(1331000,"ED"),scene),d,40000,70000)
        assertEquals(Window(18000,107000,true),both.intro)
        assertEquals(Window(1330000,1419000,true),both.credits)
    }
    @Test fun versionAndTicks(){
        val item=json("Id" to "1","Chapters" to JSONArray().put(json("StartPositionTicks" to 125000000L,"Name" to "OP")))
        assertEquals(12500L,item.chapters().single().at)
        assertEquals(1,playbackChapters(item,json())!!.length())
        assertNull(playbackChapters(item,json("ItemId" to "2")))
        assertEquals(0,playbackChapters(item,json("Chapters" to JSONArray()))!!.length())
    }
    @Test fun chapterDisplayKeepsTitleAndMarker(){
        val rows=listOf(Chapter(10000,"00:00:10.000","IntroStart"),Chapter(30000,"Chapter 2","IntroEnd"),Chapter(1410000,"","CreditsStart"))
        val merged=timeline(rows,listOf(Chapter(10010,"OP"),Chapter(30020,"正片")),d,0,0)
        assertEquals("片头开始  ·  OP",merged.points[0].display(0))
        assertEquals("片头结束  ·  正片",merged.points[1].display(1))
        assertEquals("片尾开始",merged.points[2].display(2))
        assertEquals("章节 4",Chapter(0,"00:00.00").display(3))
        val item=json("Chapters" to JSONArray().put(json("StartPositionTicks" to 0,"Name" to "00:00","Title" to "序幕")))
        assertEquals("序幕",item.chapters().single().display(0))
        assertEquals("片尾  ·  ED",Chapter(100,"ED").display(1))
    }
    @Test fun pictureRatiosAndRestore(){
        val orig=Picture()
        assertEquals(1.7f,orig.aspect(1.7f),.0001f)
        assertEquals(16f/9,Picture.saved("Wide",true).aspect(1.3f),.00001f)
        assertTrue(Picture.saved("Wide",true).zoom)
        val full=Picture.saved("Stretch",true)
        assertTrue(full.stretch)
        assertFalse(full.zoom)
        assertEquals(0f,full.aspect(2.2f),.001f)
        assertEquals(orig,Picture.saved("unknown",false))
        assertEquals(4f/3,full.select(PictureRatio.Classic).aspect(1.8f),.0001f)
        assertEquals(2.35f,orig.select(PictureRatio.Cinema).aspect(1.3f),.0001f)
    }
    @Test fun lastEpisode(){
        val a=(0..4).map { json("Id" to "ep$it","ParentIndexNumber" to if(it==0)0 else 1,"IndexNumber" to it) }
        assertEquals(2,nextIndex(a,"ep1"));assertEquals(-1,nextIndex(a,"ep4"))
        assertEquals(-1,nextIndex(a,"ep0"));assertEquals(-1,nextIndex(a,"movie"))
    }
}
