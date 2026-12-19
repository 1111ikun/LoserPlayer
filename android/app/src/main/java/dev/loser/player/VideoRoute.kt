@file:androidx.annotation.OptIn(androidx.media3.common.util.UnstableApi::class)
package dev.loser.player

import android.content.Context
import android.net.Uri
import android.os.Handler
import android.view.Display
import androidx.media3.common.*
import androidx.media3.exoplayer.*
import androidx.media3.exoplayer.audio.AudioRendererEventListener
import androidx.media3.exoplayer.audio.AudioSink
import androidx.media3.exoplayer.mediacodec.MediaCodecSelector
import androidx.media3.extractor.*

// A server's generic "DolbyVision" tag doesn't establish base layer compatibility.
// Always use the profile parsed from the actual MP4/MKV track for this decision.
internal fun hevcBase(profile:Int, limitedPq:Boolean):Boolean =
    profile==8 || profile==4 || (profile==7 && limitedPq)

internal fun preferSystem(media:Json,sub:Int?,hasMarkers:Boolean):Boolean {
    if(media.b("Software") || media.b("SDR"))return false
    val v=media.obj("Video")
    val selected=media.list("Tracks").find{it.s("Type").equals("Subtitle",true) && it.optInt("Index")==sub}
    val codec=selected?.s("Codec")?.lowercase().orEmpty()
    if(codec=="sup" || codec=="vobsub" || (selected?.b("IsExternal")==true && codec.contains("pgs")))return false
    if(media.b("DolbyVision") || (v.n("BitDepth")>=10 && v.s("Codec").equals("hevc",true)) || v.n("Width")>=3000 || v.n("Height")>1440 || media.n("Bitrate")>=15_000_000)return true
    if(codec in listOf("ass","ssa"))return false
    return hasMarkers && media.s("Container").equals("mp4",true)
}

internal class VideoRoute(display:Display?,private val forceBase:Boolean,private val blocked:String) {
    @Suppress("DEPRECATION")
    private val dvScreen=runCatching{
        val types=if(android.os.Build.VERSION.SDK_INT>=34)display?.mode?.supportedHdrTypes else display?.hdrCapabilities?.supportedHdrTypes
        types?.contains(Display.HdrCapabilities.HDR_TYPE_DOLBY_VISION)==true
    }.getOrDefault(false)
    @Volatile var profile=0
        private set
    @Volatile var base=false
        private set
    @Volatile var canRetry=false
        private set
    @Volatile var description=""
        private set
    val selector=MediaCodecSelector{mime,secure,tunneled->
        val codecs=MediaCodecSelector.DEFAULT.getDecoderInfos(mime,secure,tunneled)
        if(MimeTypes.isVideo(mime))codecs.filterNot{it.name==blocked}.sortedByDescending{it.hardwareAccelerated} else codecs
    }
    private fun hardware(format:Format)=runCatching {
        selector.getDecoderInfos(format.sampleMimeType!!,false,false).any{
            it.hardwareAccelerated && it.isFormatSupported(format)
        }
    }.getOrDefault(false)

    private fun choose(input:Format):Format {
        if(input.sampleMimeType!=MimeTypes.VIDEO_DOLBY_VISION || input.drmInitData!=null)return input
        val p=input.codecs?.split('.')?.getOrNull(1)?.toIntOrNull()?:return input
        profile=p
        val c=input.colorInfo
        val compatible=hevcBase(p,c?.colorRange==C.COLOR_RANGE_LIMITED && c.colorTransfer==C.COLOR_TRANSFER_ST2084 && c.colorSpace==C.COLOR_SPACE_BT2020)
        // Preserve HEVC initialization data, color primaries, transfer and per-frame metadata.
        // No remux, transcoding, or additional HTTP probe.
        val hevc=input.buildUpon().setSampleMimeType(MimeTypes.VIDEO_H265).setCodecs(null).build()
        val available=compatible && hardware(hevc)
        base=available && (forceBase || !dvScreen || !hardware(input))
        canRetry=available && !base
        description="Dolby Vision P$p · "+when{
            base->"HEVC 基础层"
            dvScreen->"请求原生杜比视界"
            else->"屏幕未声明杜比视界"
        }
        return if(base)hevc else input
    }
    // Wrapped outputs see the real stream information before track selection.
    private fun wrap(delegate:Extractor):Extractor=object:ForwardingExtractor(delegate){
        override fun init(output:ExtractorOutput) {
            super.init(object:ForwardingExtractorOutput(output){
                override fun track(id:Int,type:Int):TrackOutput {
                    val original=super.track(id,type)
                    if(type!=C.TRACK_TYPE_VIDEO)return original
                    return object:ForwardingTrackOutput(original){
                        override fun format(format:Format)=super.format(choose(format))
                    }
                }
            })
        }
    }
    val extractors=object:ExtractorsFactory {
        private val delegate=DefaultExtractorsFactory()
        override fun createExtractors()=delegate.createExtractors().map(::wrap).toTypedArray()
        override fun createExtractors(uri:Uri,responseHeaders:Map<String,List<String>>)=
            delegate.createExtractors(uri,responseHeaders).map(::wrap).toTypedArray()
    }
}

// Enabling the FFmpeg audio extension must never select its experimental CPU video renderer.
internal class SystemRenderers(ctx:Context,video:VideoRoute):DefaultRenderersFactory(ctx){
    init { setEnableDecoderFallback(true);setMediaCodecSelector(video.selector) }
    override fun buildAudioRenderers(context:Context,extensionRendererMode:Int,mediaCodecSelector:MediaCodecSelector,
        enableDecoderFallback:Boolean,audioSink:AudioSink,eventHandler:Handler,eventListener:AudioRendererEventListener,out:ArrayList<Renderer>){
        super.buildAudioRenderers(context,EXTENSION_RENDERER_MODE_ON,mediaCodecSelector,enableDecoderFallback,audioSink,eventHandler,eventListener,out)
    }
}

