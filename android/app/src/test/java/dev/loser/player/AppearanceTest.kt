package dev.loser.player

import org.junit.Assert.*
import org.junit.Test
import org.json.JSONArray

class AppearanceTest {
    @Test fun systemFollowsLiveConfigurationAndOverridesAreStable() {
        for (system in listOf(false,true)) {
            for (value in listOf(null,"","System","unrecognized")) {
                assertEquals(system,Appearance.from(value).isDark(system))
            }
            assertTrue(Appearance.from("Night").isDark(system))
            assertFalse(Appearance.from("Day").isDark(system))
        }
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
