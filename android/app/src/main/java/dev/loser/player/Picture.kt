package dev.loser.player

// Changing the display shape never changes the stream, cache, decoder or subtitles.
internal enum class PictureRatio(val label:String,val value:Float,val mpv:String) {
    Original("原始比例",0f,"-1"),
    Wide("宽屏  16:9",16f/9,"16:9"),
    Classic("经典  4:3",4f/3,"4:3"),
    Cinema("影院  2.35:1",2.35f,"2.35"),
    Stretch("拉伸铺满屏幕",0f,"-1")
}

internal data class Picture(val ratio:PictureRatio=PictureRatio.Original,val crop:Boolean=false) {
    val stretch get()=ratio==PictureRatio.Stretch
    val zoom get()=crop && !stretch
    fun aspect(original:Float)=when {
        stretch->0f
        ratio.value>0f->ratio.value
        original.isFinite() && original>0f->original
        else->0f
    }
    fun select(choice:PictureRatio)=Picture(choice,crop && choice!=PictureRatio.Stretch)
    companion object {
        fun saved(value:String?,crop:Boolean):Picture {
            val r=PictureRatio.entries.firstOrNull{it.name==value}?:PictureRatio.Original
            return Picture(r,crop && r!=PictureRatio.Stretch)
        }
    }
}
