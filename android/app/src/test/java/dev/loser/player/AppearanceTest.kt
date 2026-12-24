package dev.loser.player

import org.junit.Assert.*
import org.junit.Test
import org.json.JSONArray

class AppearanceTest {
    @Test fun backdropBlendsIntoCanvasBeforeLastPixel() {
        for(portrait in listOf(true,false)){
            val stops=backdropFade(portrait)
            assertTrue(stops.zipWithNext().all{(a,b)->a.first<b.first})
            assertTrue(stops.dropLast(1).last().first<1f)
            assertEquals(stops.last().second,stops.dropLast(1).last().second)
            assertEquals(androidx.compose.ui.graphics.Color(0xff0d0e11),stops.last().second)
        }
    }
    @Test fun episodeArtIsNeverBorrowedFromParentOrPreviousEpisode(){
        val ep=json("Type" to "Episode","Id" to "next","ParentBackdropItemId" to "series","ParentBackdropImageTags" to JSONArray().put("parent"),
            "ImageTags" to json("Primary" to "poster"),"PrimaryImageItemId" to "series")
        val prev=json("Id" to "prev","ImageTags" to json("Thumb" to "prev-thumb"))
        assertTrue(Api.episodeArt(ep,prev).isEmpty())
        ep.put("BackdropImageTags",JSONArray().put("next-wide"))
        assertEquals("next",Api.episodeArt(ep,prev).single().id)
        assertNull(Api.episodeArt(ep,prev).single().alternative)
    }
    @Test fun carouselKeepsSeriesAndMovieIdsSeparate(){
        val ep=json("Id" to "ep","Type" to "Episode","SeriesId" to "show","ProviderIds" to json("Tmdb" to "123"),
            "BackdropImageTags" to JSONArray().put("still"),"ImageTags" to json("Thumb" to "thumb"))
        val requests=Api.bannerArt(ep)
        assertTrue(requests.all{it.id=="show" && it.tag.isEmpty() && it.alternative==null})
        assertEquals("TMDBSeries",requests.first().kind)
        ep.remove("SeriesId")
        assertTrue(Api.bannerArt(ep).isEmpty())
        ep.put("Type","Movie")
        assertEquals("TMDBMovie",Api.bannerArt(ep).first().kind)
        assertEquals("123",Api.bannerArt(ep).first().tag)
    }
    @Test fun gridChangesSelectedEpisodeAndPreservesBackStack(){
        val r=Router()
        val series=Page("series",id="s",series="s")
        r.go(series)
        r.go(Page("season",id="season",series="s"))
        val selected=json("Id" to "e4","SeriesId" to "s")
        r.chooseEpisode(selected)
        assertSame(selected,r.page.chosen)
        r.back()
        assertSame(selected,r.page.chosen)
        assertEquals(series.nonce,r.page.nonce)
        r.chooseEpisode(json("Id" to "wrong","SeriesId" to "other"))
        assertSame(selected,r.page.chosen)
        r.chooseEpisode(null)
        assertNull(r.page.chosen)
    }
    @Test fun logosOnlyUseDeclaredArtwork() {
        val episode=json("Id" to "ep","Type" to "Episode","ParentLogoItemId" to "series")
        assertNull(Api.logoRequest(episode))
        episode.put("ParentLogoImageTag","seriesTag")
        assertEquals("series",Api.logoRequest(episode)?.id)
        episode.put("ImageTags",json("Logo" to "epTag"))
        val request=Api.logoRequest(episode)!!
        assertEquals("ep", request.id)
        assertEquals("Logo",request.kind)
        assertEquals("epTag",request.tag)
    }
    @Test fun chapterImageFollowsTheSourceAndSurvivesMarkerMerge(){
        val item=json("ChapterItemID" to "cut","Chapters" to JSONArray()
            .put(json("Name" to "skip"))
            .put(json("StartPositionTicks" to 10000000,"ImageTag" to "a"))
            .put(json("StartPositionTicks" to 20000000,"ImageTag" to "b","ChapterIndex" to 17)))
        val points=timeline(item.chapters(),listOf(Chapter(1000,"Story")),60000,0,0).points
        assertEquals("Story",points[0].title)
        assertEquals(1,chapterRequest(5,item,points[0])!!.offset)
        val second=chapterRequest(5,item,points[1])!!
        assertEquals(17,second.offset)
        assertEquals("cut",second.id)
        assertNull(chapterRequest(5,item,Chapter(1,"")))
    }
}
