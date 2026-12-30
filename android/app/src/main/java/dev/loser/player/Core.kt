package dev.loser.player

import android.app.ActivityManager
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import android.app.Application
import android.os.Build
import android.os.StatFs
import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.AtomicFile
import android.util.LruCache
import android.view.Surface
import java.io.File
import java.io.IOException
import java.nio.ByteBuffer
import java.security.KeyStore
import java.security.SecureRandom
import java.util.TimeZone
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec
import kotlinx.coroutines.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import org.json.JSONArray
import org.json.JSONObject
import org.json.JSONTokener

internal object Native {
    init { System.loadLibrary("lpbridge") }
    external fun setup(root:ByteArray,cache:ByteArray,zone:ByteArray,key:ByteArray,device:Int,tier:Int):Boolean
    external fun request(command:ByteArray, image:Boolean):ByteArray?
    external fun read(key:Long,off:Long,bytes:ByteBuffer,length:Int):Int
    external fun cancel(key:Long)
    external fun hasMpv():Boolean
    external fun create(surface:Surface,w:Int,h:Int,key:Long,size:Long,startMs:Long,software:Boolean,sdr:Boolean):Long
    external fun events(ptr:Long):Int
    external fun property(ptr:Long,key:String):ByteArray?
    external fun command(ptr:Long,parts:Array<ByteArray>)
    external fun release(ptr:Long)
}

internal typealias Json = JSONObject
internal fun json(vararg entries:Pair<String,Any?>) = JSONObject().apply {
    for ((key,value) in entries) if (value!=null && value!=JSONObject.NULL) put(key,value)
}
internal fun JSONObject.s(key:String):String = if(isNull(key)) "" else optString(key)
internal fun JSONObject.n(key:String)=optLong(key,0)
internal fun JSONObject.b(key:String)=optBoolean(key,false)
internal fun JSONObject.obj(key:String)=optJSONObject(key)?:JSONObject()
internal fun JSONObject.list(key:String)=optJSONArray(key).objects()
internal fun JSONArray?.objects():List<Json> = if(this==null) emptyList() else (0 until length()).mapNotNull {optJSONObject(it)}
internal fun JSONArray?.strings():List<String> = if(this==null) emptyList() else (0 until length()).map {optString(it)}
internal fun JSONObject.copy()=JSONObject(toString())
internal fun JSONObject.progress()=obj("UserData").let{if(it.b("HideFromResume"))0L else it.n("PlaybackPositionTicks")}
internal fun JSONObject.display():String {
    val title=s("Name")
    return if(s("Type")=="Episode") listOf(s("SeriesName"),episodeCode(),episodeTitle()).filter { it.isNotBlank() }.joinToString(" · ").ifEmpty{title} else title
}
internal fun playbackChapters(item:Json,src:Json):JSONArray? {
    src.optJSONArray("Chapters")?.let {return it}
    if (src.s("ItemId").isNotEmpty() && src.s("ItemId")!=item.s("Id"))return null
    return item.optJSONArray("Chapters")
}
internal fun duration(ms: Long): String {
    val s = ms.coerceAtLeast(0)/1000
    return if(s>=3600) "%d:%02d:%02d".format(s/3600,s/60%60,s%60) else "%02d:%02d".format(s/60,s%60)
}
internal fun bytes(n:Long) = when {
    n>=1073741824 -> "%.2f GiB".format(n/1073741824.0)
    n>=1048576 -> "%.1f MiB".format(n/1048576.0)
    n>=1024 -> "%.0f KiB".format(n/1024.0)
    else -> "$n B"
}
internal fun Throwable.explain()=message?.take(190)?.ifBlank{null}?:"操作失败，请稍后重试"
internal val appScope=CoroutineScope(SupervisorJob()+Dispatchers.IO)

class App:Application(){
    override fun onCreate(){
        super.onCreate()
        SavedRemote.start(this)
        Api.ready=appScope.async {
            val manager=getSystemService(ActivityManager::class.java)
            val info=ActivityManager.MemoryInfo().also{manager.getMemoryInfo(it)}
            val volume=runCatching{StatFs(cacheDir.path)}.getOrNull()
            val tier=cacheTier(tv,Build.MODEL,info.totalMem/1048576,(volume?.totalBytes ?: 0L)/1048576,manager.isLowRamDevice)
            Api.configureCache(tier,resources.displayMetrics.density)
            // Leave the system reserve intact on a first launch with little space.
            if ((volume?.availableBytes ?: 0L) >= (512L + 20) * 1048576) installSubtitleFont()
            val key=appKey()
            try {
                check(Native.setup(noBackupFilesDir.path.toByteArray(),cacheDir.path.toByteArray(),
                    TimeZone.getDefault().id.toByteArray(),key,when { tv -> 1; pad -> 2; else -> 0 },tier)){"无法初始化播放器"}
            } finally { key.fill(0) }
        }
    }
    private fun installSubtitleFont() {
        val dest=File(noBackupFilesDir,"fonts/wqy-zenhei.ttc")
        if(dest.isFile) return
        val out=AtomicFile(dest)
        try {
            dest.parentFile?.mkdirs()
            val stream=out.startWrite()
            try {
                assets.open(dest.name).use { it.copyTo(stream) }
                out.finishWrite(stream)
            } catch(e:IOException) {
                out.failWrite(stream)
            }
        } catch(e:IOException) {
            // Use the system font fallback and retry on the next launch.
        }
    }
    private fun appKey():ByteArray {
        val name="LoserPlayerStorage.v1"
        val file=AtomicFile(File(noBackupFilesDir,"data.wrap"))
        val store=KeyStore.getInstance("AndroidKeyStore").apply{load(null)}
        val master=(store.getKey(name,null) as? SecretKey)?:KeyGenerator.getInstance("AES","AndroidKeyStore").run {
            init(KeyGenParameterSpec.Builder(name,KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setKeySize(256).setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build())
            generateKey()
        }
        val cipher=Cipher.getInstance("AES/GCM/NoPadding")
        if(file.baseFile.exists()) {
            val old=file.readFully()
            require(old.size==60){"本机密钥文件不完整"}
            cipher.init(Cipher.DECRYPT_MODE,master,GCMParameterSpec(128,old,0,12))
            return cipher.doFinal(old,12,old.size-12)
        }
        val key=ByteArray(32).also(SecureRandom()::nextBytes)
        cipher.init(Cipher.ENCRYPT_MODE,master)
        val encrypted=cipher.doFinal(key)
        val dst=file.startWrite()
        try {dst.write(cipher.iv);dst.write(encrypted);file.finishWrite(dst)}
        catch(e:Exception){file.failWrite(dst);throw e}
        return key
    }
    override fun onTrimMemory(level:Int){
        super.onTrimMemory(level)
        if (level in 5..19 || level>=40 || (level==20 && Api.tier<=2)) {
            Api.clearImages()
            appScope.launch {runCatching {Api.call("trim-images")}}
        }
    }
}
internal object Api {
    lateinit var ready:Deferred<Unit>
    @Volatile var login=0L
    @Volatile var profile=""
    @Volatile var server=""
    private val cache = object:LruCache<String,Bitmap>(minOf(48*1024*1024,(Runtime.getRuntime().maxMemory()/6).toInt())){
        override fun sizeOf(key:String,value:Bitmap)=value.allocationByteCount
    }
    var restoreAttempted=false
    var resumeRows by mutableStateOf(emptyList<Json>())
    private data class DetailSnapshot(val item:Json,val fetched:Long)
    private val lastDetails=LruCache<String,DetailSnapshot>(8)

    // Start exactly one fresh, authorized play request at the point of the
    // user action. Activity startup and screen rotation can run in parallel.
    // Ownership moves to the Activity once, never through saved instance state.
    data class Launch(val ticket:Long,val account:Long,val id:String,val item:Deferred<Json>,val startedAt:Long,val result:Deferred<Json>)
    private var pending:Launch?=null
    private var nextTicket=0L
    fun metered(context:Context)=context.getSystemService(android.net.ConnectivityManager::class.java).isActiveNetworkMetered
    suspend fun authorize(context:Context,owner:Long,item:Json,src:String,ticks:Long,audio:Int?,sub:Int?,autoAdvance:Boolean=false):Json {
        val sources=item.list("MediaSources")
        val version=if(src.isNotBlank())sources.firstOrNull{it.s("Id")==src}?:error("原版本已不可用，请重新选择")
            else item.preferredSource()?:json()
        val constrained=metered(context)
        val limited=context.preferences.getBoolean("short",true) && constrained
        return call("play","DiskNext" to true,"MirrorID" to item.s("MirrorID"),"LoginID" to owner,"ID" to item.s("Id"),"Source" to version.s("Id"),
            "Position" to ticks,"Title" to item.display(),"Audio" to audio,"Subtitle" to sub,
            "Duration" to item.n("RunTimeTicks"),"Series" to item.s("SeriesId"),
            "Constrained" to constrained,"AutoAdvance" to autoAdvance,
            "Chapters" to playbackChapters(item,version),"Metered" to limited,"FastResume" to context.preferences.getBoolean("instantResume",true))
    }
    fun beginLaunch(context:Context,item:Json,src:String,ticks:Long,audio:Int?,sub:Int?,fetchDetail:Boolean=false):Long?{
        if(pending!=null || login==0L)return null
        val owner=login
        val ticket=++nextTicket
        val app=context.applicationContext
        val start=android.os.SystemClock.elapsedRealtime()
        val id=item.s("Id")
        // A direct resume can overlap an uncached detail lookup with Activity creation.
        val details=if(fetchDetail)appScope.async{detail(id,account=owner)} else CompletableDeferred(item)
        val result=appScope.async{
            val resolved=details.await()
            val position=if(fetchDetail && resolved.obj("UserData").b("HideFromResume"))0L else ticks
            val source=if(fetchDetail && position>0 && src.isEmpty())resolved.preferredSource(resume=true)?.s("Id").orEmpty() else src
            authorize(app,owner,resolved,source,position,audio,sub)
        }
        pending=Launch(ticket,owner,id,details,start,result)
        appScope.launch(Dispatchers.Main.immediate){
            delay(15000)
            discardLaunch(ticket)
        }
        return ticket
    }
    fun consumeLaunch(id:String,ticket:Long):Launch?{
        val job=pending?.takeIf{it.ticket==ticket && it.account==login && it.id==id}?:return null
        pending=null
        return job
    }
    fun discardLaunch(ticket:Long){
        val job=pending?.takeIf{it.ticket==ticket}?:return
        pending=null
        appScope.launch{
            runCatching{
                val handle=job.result.await().n("Key")
                if(handle!=0L)call("close","Key" to handle)
            }
        }
    }
    fun clearSession(){
        pending?.let{discardLaunch(it.ticket)}
        lastPosition=null
        syncWarning=""
        resumeRows=emptyList()
        lastDetails.evictAll()
        clearImages()
    }
    var tier=1
        private set
    private var slots=Semaphore(3)
    private var decodes=Semaphore(1)
    // Initialized before ready is completed, before the first artwork request.
    private var tvDensity=1f
    fun configureCache(value:Int,density:Float=1f) {
        tvDensity=density
        tier=value
        val decodedMiB=when(tier){1->8;2->12;3->16;else->24}
        cache.resize(minOf(decodedMiB*1048576,(Runtime.getRuntime().maxMemory()/6).toInt()))
        slots=Semaphore(when(tier){1->3;2->4;else->6})
        decodes=Semaphore(when{tier<=2->1;BuildConfig.TV->2;else->3})
    }
    // A focused row can become visible before its prefetch finishes. Serialize
    // duplicate TV lookups outside the network slots, with bounded locking.
    private val artworkLocks=if(BuildConfig.TV)Array(128){Mutex()} else null
    fun clearImages()=cache.evictAll()
    suspend fun raw(query:Json):Any=withContext(Dispatchers.IO){
        ready.await()
        if(!query.has("LoginID")) query.put("LoginID",login)
        val response=Native.request(query.toString().toByteArray(),false)?:error("播放器无响应")
        val value=JSONTokener(String(response)).nextValue()
        if(value is Json && value.has("error")) error(value.s("error"))
        value
    }
    suspend fun call(op:String,vararg fields:Pair<String,Any?>):Json {
        val reply=raw(json("Op" to op,*fields))
        return when(reply){
            is JSONObject ->reply
            is JSONArray -> json("Items" to reply)
            else ->json("Value" to reply)
        }
    }
    suspend fun browse(kind:String,id:String="",series:String="",query:String="",offset:Int=0,refresh:Boolean=false)=
        call("browse","Kind" to kind,"ID" to id,"Series" to series,"Text" to query,"Offset" to offset,"Refresh" to refresh)
    var syncWarning by mutableStateOf("")
    fun reportIssue(account:Long,id:String,problem:String){
        if(account!=login || id.isBlank() || problem.contains("context canceled"))return
        syncWarning=if(problem.contains("统计") || problem.contains("已存本机"))problem else "上次观看进度未同步，请检查网络。"
    }
    private data class Recent(val account:Long,val id:String,val ticks:Long,val time:Long,val completed:Boolean)
    @Volatile private var lastPosition:Recent?=null
    fun forgetPosition(id:String) {
        if(lastPosition?.id==id)lastPosition=null
        lastDetails.remove("$login/$id")
    }
    fun trackPosition(id:String,ticks:Long,source:String,completed:Boolean=false) {
        lastPosition=Recent(login,id,ticks,android.os.SystemClock.elapsedRealtime(),completed)
        val key="$login/$id"
        val snapshot=lastDetails.get(key)?:return
        if(source.isNotEmpty() && snapshot.item.s("ResumeSourceId")!=source && snapshot.item.list("MediaSources").size>1)
            lastDetails.put(key,snapshot.copy(item=snapshot.item.copy().put("ResumeSourceId",source)))
    }
    suspend fun detail(id:String,draft:Json?=null,account:Long=login):Json {
        val item=call("detail","LoginID" to account,"ID" to id,
            "Previous" to draft?.optJSONObject("Previous"),"Series" to draft?.s("Series"),
            "Audio" to draft?.opt("Audio"),"Subtitle" to draft?.opt("Subtitle"))
        if(account==login && item.list("MediaSources").isNotEmpty())lastDetails.put("$account/$id",DetailSnapshot(item,android.os.SystemClock.elapsedRealtime()))
        return withPosition(item)
    }
    // Refresh before the engine's ten-minute version snapshot expires.
    fun recentDetail(id:String)=lastDetails.get("$login/$id")?.takeIf{
        android.os.SystemClock.elapsedRealtime()-it.fetched<9*60_000L
    }?.item

    fun withPosition(value:Json):Json {
        if(value.n("LocalPositionTicks")>0L)return value
        val id=value.s("Id")
        // The server may still be processing Stopped when the detail page resumes.
        lastPosition?.takeIf{it.account==login && it.id==id && android.os.SystemClock.elapsedRealtime()-it.time<30000}?.let{
            if(value.progress()!=it.ticks || value.obj("UserData").b("HideFromResume") ||
                value.obj("UserData").b("Played")!=it.completed)return value.copy().also{copy->
                copy.put("UserData",copy.obj("UserData").put("PlaybackPositionTicks",it.ticks)
                    .put("HideFromResume",false).put("Played",it.completed))
            }
        }
        return value
    }
    data class ArtRequest(val loginId:Long,val id:String,val kind:String,val tag:String,val offset:Int,
        val alternative:Triple<String,String,String>?,val card:Boolean=false){
        val cacheKey="$loginId/$id/$tag/$kind/$offset/$card/$alternative"
    }
    fun logoRequest(item:Json):ArtRequest? {
        val own=item.obj("ImageTags").s("Logo")
        val tag=own.ifBlank{item.s("ParentLogoImageTag")}
        val id=if(own.isBlank())item.s("ParentLogoItemId") else item.s("Id")
        if(id.isBlank() || tag.isBlank())return null
        return ArtRequest(login,id,"Logo",tag,5,null)
    }
    fun bannerArt(item:Json)=HomeArtwork(item).requests(login)
    suspend fun landscape(requests:List<ArtRequest>):Bitmap? {
        for(request in requests){
            currentCoroutineContext().ensureActive()
            val image=try{poster(request)}catch(e:kotlinx.coroutines.CancellationException){throw e}catch(_:Exception){null}
            if(image!=null && image.width>image.height)return image
        }
        return null
    }
    fun episodeArt(episode:Json,preview:Json?=null):List<ArtRequest>{
        val id=episode.s("Id")
        if(id.isBlank())return emptyList()
        val entries=listOfNotNull(episode,preview?.takeIf{it.s("Id")==id})
        return buildList{
            for(kind in listOf("Backdrop","Thumb","Primary")){
                for(row in entries){
                    val owner=row.s("PrimaryImageItemId")
                    if(kind=="Primary" && owner.isNotBlank() && owner!=id)continue
                    val tag=when(kind){
                        "Backdrop"->row.optJSONArray("BackdropImageTags")?.optString(0).orEmpty()
                        "Primary"->row.obj("ImageTags").s(kind).ifBlank{row.s("PrimaryImageTag")}
                        else->row.obj("ImageTags").s(kind)
                    }
                    if(tag.isNotBlank() && tag!="null"){add(ArtRequest(login,id,kind,tag,2,null));break}
                }
            }
        }
    }
    fun imageRequest(item:Json,wide:Boolean,hero:Boolean):ArtRequest? {
        val loginId=login
        val back=item.optJSONArray("BackdropImageTags")?.optString(0).orEmpty().ifBlank{item.optJSONArray("ParentBackdropImageTags")?.optString(0).orEmpty()}
        val thumb=item.obj("ImageTags").s("Thumb")
        val primary=item.obj("ImageTags").s("Primary").ifBlank{item.s("PrimaryImageTag")}
        val own=item.s("Id")
        val primaryId=item.s("PrimaryImageItemId").ifBlank{own}
        val folder=item.s("Type") in listOf("CollectionFolder","Folder","UserView") || item.s("CollectionType").isNotEmpty()
        val (id,kind,tag) = when {
            folder && primary.isNotEmpty()->Triple(primaryId,"Primary",primary)
            wide && item.s("Type")=="Episode" && primary.isNotBlank() && !hero -> Triple(primaryId,"Primary",primary)
            wide && back.isNotEmpty() && (hero || item.s("Type")!="Episode") -> Triple(if(item.optJSONArray("BackdropImageTags")?.optString(0).isNullOrEmpty()) item.s("ParentBackdropItemId").ifBlank{item.s("Id")} else item.s("Id"),"Backdrop",back)
            wide && thumb.isNotEmpty() ->Triple(item.s("Id"),"Thumb",thumb)
            primary.isEmpty() && item.s("SeriesPrimaryImageTag").isNotEmpty() ->Triple(item.s("SeriesId"),"Primary",item.s("SeriesPrimaryImageTag"))
            wide && item.s("ParentThumbItemId").isNotBlank() ->Triple(item.s("ParentThumbItemId"),"Thumb",item.s("ParentThumbImageTag"))
            else ->Triple(primaryId,"Primary",primary)
        }
        if(id.isEmpty()) return null
        val offset=if(hero)2 else if(wide)1 else if(item.s("Type")=="Person")4 else 0
        val alt=if(!folder)when{
            hero || wide || item.s("Type") !in listOf("Movie","Series","Episode","Season")->null
            kind=="Primary" && item.s("SeriesId").isNotBlank() && id!=item.s("SeriesId")->
                Triple(item.s("SeriesId"),"Primary",item.s("SeriesPrimaryImageTag"))
            thumb.isNotBlank()->Triple(own,"Thumb",thumb)
            back.isNotBlank()->Triple(if(item.optJSONArray("BackdropImageTags")?.optString(0).isNullOrEmpty())item.s("ParentBackdropItemId").ifBlank{own} else own,"Backdrop",back)
            else->null
        } else when{
            kind!="Thumb" && thumb.isNotEmpty()->Triple(own,"Thumb",thumb)
            kind!="Backdrop" && back.isNotEmpty()->Triple(own,"Backdrop",back)
            kind!="Primary"->Triple(primaryId,"Primary",primary)
            else ->Triple(own,"Thumb",thumb)
        }
        return ArtRequest(loginId,id,kind,tag,offset,alt)
    }
    fun tvPosterRequest(item:Json,wide:Boolean)=imageRequest(item,wide,false)?.let{if(wide)it else it.copy(card=true)}
    fun cached(request:ArtRequest)=cache.get(request.cacheKey)
    suspend fun poster(item:Json,wide:Boolean,hero:Boolean=false):Bitmap? =
        imageRequest(item,wide,hero)?.let{poster(it)}
    suspend fun poster(request:ArtRequest):Bitmap? {
        val locks=artworkLocks ?:return loadPoster(request)
        cached(request)?.let{return it}
        return locks[request.cacheKey.hashCode() and (locks.size-1)].withLock{loadPoster(request)}
    }
    private suspend fun loadPoster(request:ArtRequest):Bitmap? {
        val (loginId,id,kind,tag,offset,alt)=request
        val k=request.cacheKey
        cache.get(k)?.let{return it}
        return slots.withPermit {withContext(Dispatchers.IO) {
            if(loginId!=login)return@withContext null
            cache.get(k)?.let{return@withContext it}
            val q=json("LoginID" to loginId,"ID" to id,"Kind" to kind,"Text" to tag,"Offset" to offset)
            val raw=Native.request(q.toString().toByteArray(),true)
                ?:alt?.let{Native.request(q.put("ID",it.first).put("Kind",it.second).put("Text",it.third).toString().toByteArray(),true)}
            if(raw==null)return@withContext null
            decodes.withPermit {
                cache.get(k)?.let{return@withContext it}
                currentCoroutineContext().ensureActive()
                val opts=BitmapFactory.Options().apply{inJustDecodeBounds=true}
                BitmapFactory.decodeByteArray(raw,0,raw.size,opts)
                val limit=when{offset==7->if(tier<=2)1920 else if(tier==3)2560 else 3840;offset==5->800;offset==2->if(tier>2)2048 else 1440;offset==1->if(tier<=2)760 else 1024;offset==4->384;else->if(tier<=2)768 else 1024}
                if(opts.outWidth<=0 || opts.outHeight<=0 || opts.outWidth.toLong()*opts.outHeight>48_000_000L)return@withContext null
                opts.inJustDecodeBounds=false
                opts.inSampleSize=1
                // Compare the sampled size after halving too. A height of 960
                // on a 640-wide portrait should not cost half its resolution.
                while(maxOf(opts.outWidth,opts.outHeight)/opts.inSampleSize>limit*1.25) opts.inSampleSize*=2
                if(offset==7){
                    val pixels=if(tier<=2)2_100_000L else if(tier==3)3_800_000L else 8_400_000L
                    while(opts.outWidth.toLong()*opts.outHeight/opts.inSampleSize/opts.inSampleSize>pixels)opts.inSampleSize*=2
                }
                BitmapFactory.decodeByteArray(raw,0,raw.size,opts)?.let{
                    if(request.card)tvThumbnail(it,tvDensity) else it
                }?.also{
                    if(login==loginId){
                        it.prepareToDraw()
                        cache.put(k,it)
                    }
                }
            }
        }}
    }
}
internal val Context.preferences get()=getSharedPreferences("player",Context.MODE_PRIVATE)
