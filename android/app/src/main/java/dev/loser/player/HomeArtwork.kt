package dev.loser.player

import android.graphics.Bitmap
import kotlinx.coroutines.*

private fun String.artValue()=trim().takeUnless{it=="null"}.orEmpty()
private fun Json.artTag(key:String)=optJSONArray(key)?.optString(0)?.artValue().orEmpty()

// The item remains the playback target. Only its artwork belongs to the series.
internal class HomeArtwork(val item:Json) {
    private val child=item.s("Type") in listOf("Episode","Season")
    private val series=child || item.s("Type")=="Series"
    private val own=item.s("Id").artValue()
    private fun parent(key:String)=item.s(key).artValue().takeUnless{it==own}.orEmpty()
    private val parentBack=parent("ParentBackdropItemId")
    private val parentThumb=parent("ParentThumbItemId")
    private val primaryOwner=parent("PrimaryImageItemId")
    private val seriesId=parent("SeriesId")
    val id=if(!child)own else seriesId.ifBlank{parentBack}.ifBlank{parentThumb}.ifBlank{primaryOwner}.ifBlank{parent("ParentLogoItemId")}
    private val tags=item.obj("ImageTags")
    private val back=if(child)item.artTag("ParentBackdropImageTags") else item.artTag("BackdropImageTags")
    private val thumb=if(child)item.s("ParentThumbImageTag").artValue() else tags.s("Thumb").artValue()
    private val primary=when{
        child && item.s("SeriesPrimaryImageTag").artValue().isNotEmpty()->item.s("SeriesPrimaryImageTag").artValue()
        !child || primaryOwner==id && id.isNotBlank()->tags.s("Primary").artValue().ifBlank{item.s("PrimaryImageTag").artValue()}
        else->""
    }
    val rank=when{
        id.isEmpty()->4
        back.isNotEmpty() && Api.logoRequest(item)!=null->0
        back.isNotEmpty() || thumb.isNotEmpty()->1
        primary.isNotEmpty()->2
        else->3
    }
    // The side covers always belong to the same film or series as the central card.
    fun thumbnail(login:Long):Api.ArtRequest? {
        val choices=requests(login)
        val poster=choices.lastOrNull{it.kind=="Primary"} ?:return null
        val back=choices.firstOrNull{it.kind=="Backdrop" || it.kind=="Thumb"} ?:return poster.copy(offset=0)
        return poster.copy(offset=0,alternative=Triple(back.id,back.kind,back.tag))
    }
    fun requests(login:Long):List<Api.ArtRequest> {
        if(id.isBlank())return emptyList()
        fun image(owner:String,kind:String,tag:String,offset:Int=2)=Api.ArtRequest(login,owner,kind,tag,offset,null)
        val provider=if(child)"" else item.obj("ProviderIds").s("Tmdb")
        val wideOwner=if(child)parentBack.ifEmpty{id} else id
        val thumbOwner=if(child)parentThumb.ifEmpty{id} else id
        val posterOwner=if(child)id else primaryOwner.ifEmpty{id}
        return buildList{
            if(!child || seriesId.isNotEmpty())add(image(id,if(series)"TMDBSeries" else "TMDBMovie",provider,7))
            if(thumb.isNotEmpty() && back.isEmpty())add(image(thumbOwner,"Thumb",thumb))
            add(image(wideOwner,"Backdrop",back,7))
            add(image(wideOwner,"Backdrop",back))
            if(wideOwner!=id)add(image(id,"Backdrop","",7))
            if(thumb.isEmpty() || back.isNotEmpty())add(image(thumbOwner,"Thumb",thumb))
            add(image(posterOwner,"Primary",primary))
        }
    }
}

// Grouped Latest on MG includes virtual Series rows with placeholder UserData.
// Keep the heart separate from the playback and artwork identifiers.
internal fun Json.bannerSeries()=s("Type") in listOf("Series","Season","Episode")
internal fun Json.heartTarget()=if(s("Type") in listOf("Episode","Season"))s("SeriesId") else s("Id")
internal fun Json.initialHeart():Boolean?=when{
    !isNull("BannerFavorite")->b("BannerFavorite")
    bannerSeries()->null
    else->obj("UserData").b("IsFavorite")
}

internal const val SlideCount=5

// Never reorder the recently added shelf, or let episodes of one series
// occupy several slots. If a server omits every tag, still try the image URLs.
internal fun carouselPicks(recent:List<HomeArtwork>,extra:List<HomeArtwork>,failed:Set<String>):List<Json> {
    val ranked=(recent.sortedBy{it.rank}+extra.sortedBy{it.rank})
        .filter{it.id.isNotBlank() && it.item.s("Id").isNotBlank()}
    val advertised=ranked.filter{it.rank<3}
    // A broken server must not make us probe the whole library.
    val candidates=(advertised+ranked).distinctBy{it.id}.take(2*SlideCount).filterNot{it.id in failed}
    val known=candidates.filter{it.rank<3}
    val picks=known.ifEmpty{candidates}.take(SlideCount).map{candidate->
        recent.firstOrNull{it.id==candidate.id && it.item.s("Type")=="Episode"}?.item ?:candidate.item
    }
    return picks.ifEmpty{recent.take(1).map{it.item}}
}

internal fun cachedBanner(requests:List<Api.ArtRequest>):Bitmap? {
    for(row in requests){
        val bitmap=Api.cached(row) ?: continue
        if(row.kind=="Primary" || bitmap.width>bitmap.height)return bitmap
    }
    val poster=requests.lastOrNull{it.kind=="Primary"} ?:return null
    return Api.cached(poster.copy(offset=0))
}

// All publishers run in the calling scope on the UI dispatcher. A late
// preview may never overwrite a higher priority result for the same title.
internal suspend fun loadBanner(requests:List<Api.ArtRequest>,display:(Bitmap)->Unit):Boolean=coroutineScope {
    val poster=requests.lastOrNull{it.kind=="Primary"} ?:return@coroutineScope false
    val provider=requests.filter{it.kind.startsWith("TMDB")}
    val wide=requests.filter{it.kind=="Backdrop" || it.kind=="Thumb"}
    val declaredWide=wide.any{it.tag.isNotBlank()}
    var best=0
    fun publish(bitmap:Bitmap,rank:Int){
        ensureActive()
        if(rank>best){best=rank;display(bitmap)}
    }
    val cover=launch{
        if(declaredWide)delay(350)
        val image=try{Api.poster(poster)}catch(e:CancellationException){throw e}catch(_:Exception){null}
        if(image!=null)publish(image,1)
    }
    val local=launch{
        if(provider.isNotEmpty())delay(90)
        for(row in wide){
            // A valid poster plus one untagged backdrop probe is enough.
            if(!declaredWide && row!=wide.first()){
                if(row==wide.getOrNull(1))withTimeoutOrNull(350){cover.join()}
                if(best>0)break
            }
            val frame=Api.landscape(listOf(row)) ?: continue
            publish(frame,2)
            cover.cancel()
            break
        }
    }
    Api.landscape(provider)?.let{publish(it,3);cover.cancel();local.cancel()}
    joinAll(cover,local)
    best>0
}
