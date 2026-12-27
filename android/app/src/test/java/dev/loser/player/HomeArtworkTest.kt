package dev.loser.player

import org.json.JSONArray
import org.junit.Assert.*
import org.junit.Test

class HomeArtworkTest {
    @Test fun groupedShowsAndEpisodesUseTheSameHeartWithoutTrustingPlaceholderData(){
        val group="msgo-series-1"
        for (item in listOf(json("Type" to "Series","Id" to group),
            json("Type" to "Episode","Id" to "e2","SeriesId" to group),
            json("Type" to "Season","Id" to "s1","SeriesId" to group))){
            item.put("UserData",json("IsFavorite" to false))
            assertEquals(group,item.heartTarget())
            assertTrue(item.bannerSeries())
            assertNull(item.initialHeart())
            item.put("BannerFavorite",true)
            assertEquals(true,item.initialHeart())
            assertFalse(item.obj("UserData").b("IsFavorite"))
        }
        assertEquals(false,movie("movie").initialHeart())
        assertEquals("",json("Type" to "Episode","Id" to "ep").heartTarget())
    }

    private fun movie(id:String,poster:String="",wide:String="")=json("Id" to id,"Type" to "Movie",
        "ImageTags" to json("Primary" to poster),"BackdropImageTags" to JSONArray().put(wide))

    @Test fun skipsMissingRecentArtWithoutReorderingLatest(){
        val rows=List(5){movie("blank$it")}+List(6){movie("wide$it",wide="valid")}
        val recent=rows.map(::HomeArtwork)
        val result=carouselPicks(recent,emptyList(),emptySet())
        assertEquals(List(5){"wide$it"},result.map{it.s("Id")})
        assertEquals("blank0",rows.first().s("Id"))
        assertEquals("wide5",carouselPicks(recent,emptyList(),setOf("wide0")).last().s("Id"))
    }

    @Test fun posterAloneIsUsableWithoutExternalCredentials(){
        val title=movie("m",poster="poster")
        val art=HomeArtwork(title)
        assertSame(title,carouselPicks(listOf(art),emptyList(),emptySet()).single())
        assertEquals("Primary",art.requests(42).last().kind)
        assertEquals("poster",art.requests(42).last().tag)
        assertTrue(art.requests(42).all{it.loginId==42L && it.id=="m"})
        assertTrue(Api.bannerArt(movie("untagged")).any{it.kind=="Primary" && it.tag.isBlank()})
    }

    @Test fun inheritedImagesRemainUsableWhenSeriesIdIsAbsent(){
        val ep=json("Id" to "ep","Type" to "Episode","ImageTags" to json("Primary" to "still"),
            "ParentBackdropItemId" to "parent","ParentBackdropImageTags" to JSONArray().put("bg"),
            "ParentThumbItemId" to "other","ParentThumbImageTag" to "small","ProviderIds" to json("Tmdb" to 77))
        val requests=Api.bannerArt(ep)
        assertTrue(requests.any{it.id=="parent" && it.kind=="Backdrop" && it.tag=="bg"})
        assertTrue(requests.any{it.id=="other" && it.kind=="Thumb" && it.tag=="small"})
        assertTrue(requests.none{it.id=="ep"||it.kind.startsWith("TMDB")||it.tag=="still"})
        ep.put("SeriesId","show").put("SeriesPrimaryImageTag","art")
        assertEquals("show",Api.bannerArt(ep).last().id)
        assertEquals("art",Api.bannerArt(ep).last().tag)
    }

    @Test fun supplementalCandidatesAreDistinctAndCannotDisplaceAnEpisode(){
        val episode=json("Id" to "ep","Type" to "Episode","SeriesId" to "show","SeriesPrimaryImageTag" to "series")
        val series=movie("show",wide="bg").put("Type","Series")
        val pool=listOf(series,movie("m",wide="w"),movie("m",wide="w2")).map(::HomeArtwork)
        val items=carouselPicks(listOf(HomeArtwork(episode)),pool,emptySet())
        assertEquals(listOf("ep","m"),items.map{it.s("Id")})
        assertSame(episode,items.first())
    }

    @Test fun untaggedAndEmptyLibrariesDoNotLoopOrBorrowAnEpisodeStill(){
        val noArt=listOf(HomeArtwork(movie("untagged")))
        assertEquals("untagged",carouselPicks(noArt,emptyList(),emptySet()).single().s("Id"))
        assertEquals(1,carouselPicks(noArt,emptyList(),setOf("untagged")).size)
        assertTrue(carouselPicks(emptyList(),emptyList(),emptySet()).isEmpty())
        val orphan=json("Id" to "ep","Type" to "Episode","PrimaryImageItemId" to "ep","ImageTags" to json("Primary" to "still"))
        assertTrue(Api.bannerArt(orphan).isEmpty())
    }
}
