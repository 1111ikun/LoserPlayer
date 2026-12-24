package dev.loser.player

import android.Manifest
import android.app.*
import android.app.job.*
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.PersistableBundle
import android.provider.Settings
import android.widget.Toast
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.*
import androidx.compose.ui.platform.LocalContext
import androidx.core.app.NotificationCompat
import kotlinx.coroutines.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

internal object FollowAlerts{
    const val OPEN="dev.loser.player.FOLLOW"
    private const val CHANNEL="new_episodes"
    private const val ID=21350
    private val delivery=Mutex()

    fun allowed(ctx:Context):Boolean{
        val service=ctx.getSystemService(NotificationManager::class.java)
        if(!service.areNotificationsEnabled())return false
        return Build.VERSION.SDK_INT<26 || service.getNotificationChannel(CHANNEL)?.importance!=NotificationManager.IMPORTANCE_NONE
    }

    fun schedule(ctx:Context,profile:String,enabled:Boolean):Boolean{
        val jobs=ctx.getSystemService(JobScheduler::class.java)
        val old=jobs.getPendingJob(ID)
        if(!enabled || profile.isBlank()){
            if(old!=null)jobs.cancel(ID)
            if(!enabled)ctx.getSystemService(NotificationManager::class.java).cancel(ID)
            return false
        }
        if(old?.extras?.getString("profile")==profile)return true
        val task=JobInfo.Builder(ID,ComponentName(ctx,FollowJob::class.java))
            .setExtras(PersistableBundle().apply{putString("profile",profile)})
            .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
            .setPeriodic(2*60*60*1000L)
            .setPersisted(true).build()
        return jobs.schedule(task)==JobScheduler.RESULT_SUCCESS
    }

    suspend fun deliver(ctx:Context,owner:Long,profile:String,alert:Json,job:Boolean)=delivery.withLock{
        val token=alert.s("Token")
        if(token.isEmpty() || !allowed(ctx))return@withLock
        if(job){
            if(ctx.getSystemService(JobScheduler::class.java).getPendingJob(ID)?.extras?.getString("profile")!=profile)return@withLock
            if(Api.login!=0L && profile!=Api.profile)return@withLock
        }else if(owner!=Api.login)return@withLock
        val receipt="follow.receipt.$profile"
        if(ctx.preferences.getString(receipt,null)!=token){
            val nm=ctx.getSystemService(NotificationManager::class.java)
            if(Build.VERSION.SDK_INT>=26)nm.createNotificationChannel(
                NotificationChannel(CHANNEL,"追剧新集提醒",NotificationManager.IMPORTANCE_DEFAULT))
            val open=PendingIntent.getActivity(ctx,ID,Intent(ctx,MainActivity::class.java)
                .setAction(OPEN).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_REORDER_TO_FRONT),
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
            val note=NotificationCompat.Builder(ctx,CHANNEL).setSmallIcon(android.R.drawable.ic_popup_reminder)
                .setContentTitle("Loser Player · 追剧更新").setContentText(alert.s("Text"))
                .setVisibility(NotificationCompat.VISIBILITY_PRIVATE).setAutoCancel(true).setContentIntent(open).build()
            currentCoroutineContext().ensureActive()
            nm.notify(ID,note)
            ctx.preferences.edit().putString(receipt,token).apply()
        }
        if(job)Api.call("follow-check","Profile" to profile,"Text" to token)
        else Api.call("follow","Kind" to "ack","Text" to token,"LoginID" to owner)
    }
}

class FollowJob:JobService(){
    private var work:Job?=null
    override fun onStartJob(params:JobParameters):Boolean{
        val profile=params.extras.getString("profile")?:return false
        if(!FollowAlerts.allowed(this))return false
        work=appScope.launch{
            try{
                val result=Api.call("follow-check","Profile" to profile)
                ensureActive()
                FollowAlerts.deliver(applicationContext,0,profile,result,true)
            }catch(e:CancellationException){throw e}
            catch(_:Exception){ /* Keep the normal period on offline or expired logins. */ }
            finally{if(isActive)jobFinished(params,false)}
        }
        return true
    }
    override fun onStopJob(params:JobParameters):Boolean{work?.cancel();return false}
}

@Composable internal fun FollowSystemOption(r:Router){
    val ctx=LocalContext.current
    val owner=r.login
    val enabled=r.following.b("System")
    val scope=rememberCoroutineScope()
    var busy by remember{mutableStateOf(false)}
    fun change(value:Boolean){
        if(owner!=r.login || busy)return
        busy=true
        scope.launch{
            try{r.track("system",confirmed=value)}
            catch(e:CancellationException){throw e}
            catch(e:Exception){Toast.makeText(ctx,e.explain(),Toast.LENGTH_SHORT).show()}
            finally{busy=false}
        }
    }
    fun settings(){
        val panel=Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS,Uri.parse("package:"+ctx.packageName))
        runCatching{ctx.startActivity(panel)}.onFailure{Toast.makeText(ctx,"请在系统设置允许通知",Toast.LENGTH_LONG).show()}
    }
    val permission=rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()){ok->
        if(ok && FollowAlerts.allowed(ctx))change(true)
        else Toast.makeText(ctx,"未开启提醒，请在系统设置允许通知",Toast.LENGTH_LONG).show()
    }
    Pill(if(enabled)"关闭系统通知" else "开启系统通知"){
        when{
            enabled->change(false)
            FollowAlerts.allowed(ctx)->change(true)
            Build.VERSION.SDK_INT>=33 && ctx.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)!=PackageManager.PERMISSION_GRANTED &&
                !ctx.preferences.getBoolean("follow.requested",false)->{
                ctx.preferences.edit().putBoolean("follow.requested",true).apply()
                permission.launch(Manifest.permission.POST_NOTIFICATIONS)
            }
            else->settings()
        }
    }
    if(enabled && !FollowAlerts.allowed(ctx))Pill("允许系统通知"){settings()}
    Hint(when{
        r.following.b("Quiet")->"提醒已静音，后台检查暂停。"
        Api.profile.isEmpty()->"当前账号未保存，仅在追剧页检查新集。"
        else->"开启后约每 2 小时检查当前账号的新集，系统省电策略可能推迟通知。"
    })
}
