package dev.loser.player

import org.junit.Test
import org.junit.Assert.*

class InteractionTest{
    @Test fun actorsUseCreditsAndKeepNamesSeparateFromSearch(){
        val cast=json("People" to org.json.JSONArray()
            .put(json("Id" to "1","Name" to "A","Role" to "主演"))
            .put(json("Id" to "1","Name" to "A"))
            .put(json("Id" to "2","Name" to "A"))
            .put(json("Name" to "  张三  ")).put(json("Name" to "张三")).put(json("Name" to " "))).castCards()
        assertEquals(3,cast.size)
        assertEquals("主演",cast[0].s("Role"))
        val page=cast[1].destination("show")!!
        assertEquals("person",page.kind)
        assertEquals("2",page.id)
        assertEquals("",page.series)
        assertEquals("",page.browseText("old search"))
        val byName=cast[2].destination("show")!!
        assertEquals("张三",byName.browseText(""))
        assertNull(json("Type" to "Person").destination(""))
        assertEquals("query",Page("search").browseText("query"))
    }
    @Test fun creditCardsOpenTheRightDetailWithAPreview(){
        for((type,target) in listOf("Movie" to "detail","Series" to "series")){
            val card=json("Id" to "item","Type" to type,"Name" to "A")
            val page=card.destination("")!!
            assertEquals(target,page.kind)
            assertSame(card,page.preview)
        }
        assertNull(json("Type" to "Movie","Name" to "Bad").destination(""))
    }

    @Test fun followEpisodeVersionByIdWithFallback(){
        val item=json("PreferredSourceId" to "new1080","MediaSources" to
            org.json.JSONArray().put(json("Id" to "new4k")).put(json("Id" to "new1080")))
        assertEquals("new1080",item.preferredSource()?.s("Id"))
        item.put("MediaSources",org.json.JSONArray().put(json("Id" to "only720")))
        assertEquals("only720",item.preferredSource()?.s("Id"))
        assertNull(json().preferredSource())
    }
    @Test fun mergedResumeStaysInTheRightShow(){
        val rows=listOf(episode(1),episode(2))
        val other=episode(1).put("Id","alternate")
        assertEquals(1,nextIndex(alignCurrentEpisode(rows,other),"alternate"))
        assertEquals("e1",rows[0].s("Id"))
        other.put("SeriesId","another")
        assertEquals(-1,nextIndex(alignCurrentEpisode(rows,other),"alternate"))
    }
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
    @Test fun gesturesClampToPlayableRange(){
        assertEquals(-1,tapDirection(96f,900))
        assertEquals(0,tapDirection(480f,900))
        assertEquals(1,tapDirection(840f,900))
        assertEquals(0L,swipeTarget(1000,40000,-90f,100))
        assertEquals(39999L,swipeTarget(38000,40000,90f,100))
        assertEquals(100000L,swipeTarget(10000,8000000,50f,100))
        assertEquals(0L,swipeTarget(0,0,10f,0))
    }
    private fun episode(n:Int,progress:Long=0L,played:Boolean=false)=json(
        "Id" to "e$n","SeriesId" to "series","ParentIndexNumber" to 2,"IndexNumber" to n,
        "RunTimeTicks" to 1000L,"UserData" to json("PlaybackPositionTicks" to progress,"Played" to played))
    @Test fun requestedEpisodeWinsAndSpecialsDoNotBecomeDefault(){
        val list=listOf(episode(2,100,true),episode(24,500))
        val seasons=(0..2).map{json("Id" to "s$it","IndexNumber" to it)}
        assertEquals("s1",episodeSeason(seasons,null))
        assertEquals("s2",episodeSeason(seasons,episodeAnchor(null,list,"series")))
        assertEquals("e24",episodeAnchor(null,list,"series")?.s("Id"))
        assertEquals("e7",episodeAnchor(episode(7),list,"series")?.s("Id"))
        assertEquals(500L,resumeTicks(list[1]))
        assertEquals(0L,resumeTicks(list[0]))
        assertEquals(0L,resumeTicks(episode(1,1000)))
        assertEquals(0L,resumeTicks(episode(1,-1)))
    }
    @Test fun slowResumeCannotOverrideAnExplicitSeason()=kotlinx.coroutines.runBlocking{
        val seasons=(1..2).map{json("Id" to "s$it","IndexNumber" to it)}
        var current=""
        assertNull(seriesStart("series",null,seasons,{current}){
            current="s1" // user selected season 1 while the response for season 2 was pending
            listOf(episode(7,500))
        })
        assertNull(seriesStart("series",null,seasons,{current}){error("already selected")})
        current=""
        val start=seriesStart("series",null,seasons,{current}){listOf(episode(7,500))}
        assertEquals("s2",start?.season)
        assertEquals("e7",start?.anchor?.s("Id"))
        val explicit=seriesStart("series",episode(2),seasons,{current}){error("explicit episode")}
        assertEquals("e2",explicit?.anchor?.s("Id"))
    }
    @Test fun sparseEpisodePageUsesId()=kotlinx.coroutines.runBlocking{
        val all=(15..64).map{episode(it)}
        val page=anchoredPage(episode(24)){start->EpisodePage(all.drop(start).take(20),all.size)}
        assertEquals(0,page.first)
        assertEquals("e24",page.second.items[9].s("Id"))
        assertEquals(40,anchoredPage(episode(60)){start->EpisodePage(all.drop(start).take(20),all.size)}.first)
    }
    @Test fun reportNetworkBeforeDecoder(){
        assertTrue(playbackProblem("面板接口返回 HTTP 503",true).contains("服务器"))
        assertTrue(playbackProblem("播放节点 HTTP 403",false).contains("权限"))
        assertTrue(playbackProblem("codec",true).contains("解码"))
    }
}
