package dev.loser.player

// Shared tier numbers are passed to the native player and the Go cache once
// at startup. Usable RAM and data volume size can be below advertised specs.
internal fun cacheTier(tv:Boolean, model:String, ramMiB:Long, storageMiB:Long, lowRam:Boolean):Int {
    return when {
        model.equals("AFTKM",ignoreCase=true) -> 1
        model.equals("AFTKRT",ignoreCase=true) -> 2
        lowRam || ramMiB<=1536 || storageMiB<=8192 -> 1
        ramMiB<=2048 || storageMiB<=12288 -> 2
        tv && (ramMiB<3500 || storageMiB<=16384) -> 3
        else -> 4
    }
}

internal fun cacheLabel(mode:String)=when(mode){
    "memory" -> "仅内存"
    "manual" -> "手动"
    else -> "智能"
}
