package dev.loser.player

import android.app.Activity
import android.content.Intent
import android.os.Bundle

// Static shortcuts are launched with CLEAR_TASK. Keep that flag on an
// isolated, invisible trampoline, never on the user's playback task.
class RemoteShortcutActivity:Activity(){
    override fun onCreate(state:Bundle?){
        super.onCreate(state)
        startActivity(Intent(this,MainActivity::class.java).setAction(REMOTE_SHORTCUT)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_REORDER_TO_FRONT))
        finish()
    }
}
