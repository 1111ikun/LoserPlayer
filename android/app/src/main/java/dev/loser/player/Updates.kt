package dev.loser.player

import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.focus.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.core.content.FileProvider
import java.io.File
import kotlinx.coroutines.*

class UpdateFiles : FileProvider()

internal data class TransferRoute(val id:String="",val name:String="本地直连")

@Composable internal fun TransferPicker(
    player:Boolean, error:String, dismiss:()->Unit, choose:(TransferRoute)->Unit
){
    var options by remember { mutableStateOf(listOf(TransferRoute(),TransferRoute("cf","CF 优选"))) }
    var filter by remember { mutableStateOf("") }
    LaunchedEffect(player){
        val kind=if(player)"release-routes" else "routes"
        runCatching { Api.call("update","Kind" to kind).list("Routes") }.onSuccess { rows ->
            options=rows.map { TransferRoute(it.s("ID"),it.s("Name")) }
        }
    }
    RemoteDialog(onDismissRequest=dismiss){
        Column(Modifier.widthIn(max=530.dp).heightIn(max=if(tv)460.dp else 590.dp)
            .background(Bg, Shape).padding(18.dp),verticalArrangement=Arrangement.spacedBy(10.dp)){
            Heading(if(error.isBlank())"选择本次更新线路" else "更换线路重试")
            Notice(error)
            Hint(if(player)"加速域名和 CF 优选（gh-proxy.com）仅用于公开更新文件。安装前验证签名和 SHA-256。"
                 else "CF 优选只连接订阅域名。HTTP 链接经节点转发时可能暴露订阅信息。")
            if(options.size>8)Field(if(player)"搜索线路、加速域名或节点" else "搜索节点",filter){filter=it}
            val visible=remember(options,filter){options.filter{it.name.contains(filter.trim(),ignoreCase=true)}}
            LazyColumn(Modifier.weight(1f,fill=false),verticalArrangement=Arrangement.spacedBy(7.dp)){
                items(visible,key={it.id}){row->
                    Row(Modifier.fillMaxWidth().action{choose(row)}.padding(13.dp),verticalAlignment=Alignment.CenterVertically){
                        Text(row.name,Modifier.weight(1f),fontSize=15.sp)
                        Text(if(error.isBlank())"选择" else "重试",color=Lime,fontSize=14.sp)
                    }
                }
            }
            if(!player && options.size==2)Hint("添加订阅节点后，可在此选择节点。")
            Pill("取消",click=dismiss)
        }
    }
}

// Both the signed release and the Android package identity are checked.
// Hand off only the cache subdirectory dedicated to APK files.
@Suppress("DEPRECATION")
private suspend fun installer(ctx:Context, path:String):Intent=withContext(Dispatchers.IO){
    val file=File(path).canonicalFile
    require(file.parentFile==File(ctx.cacheDir,"updates").canonicalFile && file.isFile && file.extension=="apk"){"更新文件不可用"}
    val pm=ctx.packageManager
    val local=pm.getPackageInfo(ctx.packageName,PackageManager.GET_SIGNATURES)
    val next=pm.getPackageArchiveInfo(file.path,PackageManager.GET_SIGNATURES)?:error("安装包无效")
    require(next.packageName==ctx.packageName && next.versionCode>local.versionCode){"安装包与本机版本不匹配"}
    val signers=local.signatures
    require(!signers.isNullOrEmpty() && next.signatures?.toSet()==signers.toSet()){"安装签名与当前应用不同"}
    val uri=FileProvider.getUriForFile(ctx,ctx.packageName+".updates",file)
    Intent(Intent.ACTION_VIEW).setDataAndType(uri,"application/vnd.android.package-archive")
        .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
}

@Composable internal fun Updates(primary:FocusRequester?=null){
    val ctx=LocalContext.current
    val scope=rememberCoroutineScope()
    var route by remember { mutableStateOf(TransferRoute()) }
    var info by remember { mutableStateOf(json()) }
    var task by remember { mutableLongStateOf(0) }
    var busy by remember { mutableStateOf("") }
    var note by remember { mutableStateOf("") }
    var error by remember { mutableStateOf("") }
    var retry by remember { mutableStateOf("") }
    var select by remember { mutableStateOf(false) }
    var progress by remember { mutableLongStateOf(0) }
    var stopping by remember { mutableStateOf(false) }
    fun stop(){
        val key=task
        stopping=true
        appScope.launch { runCatching{Api.call("update","Kind" to "cancel","Key" to key)} }
    }
    fun run(kind:String,via:TransferRoute=route){
        if(busy.isNotBlank())return
        task=System.nanoTime()
        busy=kind
        stopping=false
        progress=0
        error=""
        if(kind=="check")info=json()
        note=when(kind){
            "download"->"正在下载并校验安装包…"
            "install"->"正在验证安装签名…"
            else->"正在检查更新…"
        }
        scope.launch{
            try{
                val result=Api.call("update","Kind" to kind,"Key" to task,"Via" to via.id,"ID" to info.s("SHA256"))
                if(stopping){note="已取消更新";return@launch}
                if(kind=="install"){
                    val intent=installer(ctx,result.s("Path"))
                    if(Build.VERSION.SDK_INT>=26 && !ctx.packageManager.canRequestPackageInstalls()){
                        note="请允许本应用安装更新，返回后再点击安装。"
                        ctx.startActivity(Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,Uri.parse("package:"+ctx.packageName)))
                    }else{
                        ctx.startActivity(intent)
                        note="请在系统安装界面确认更新。"
                    }
                }else{
                    info=result
                    note=when {
                        kind=="download"->"更新已下载，可以安装。"
                        info.b("Available")->"发现新版本 "+info.s("Version")
                        else->"已是最新版本"
                    }
                }
            }catch(e:CancellationException){throw e}
            catch(e:Exception){
                note=""
                if(stopping)note="已取消更新"
                else if(kind=="install")error=e.explain()
                else {
                    error=via.name+"失败 · "+e.explain()
                    retry=kind
                    select=true
                }
            }finally{busy=""}
        }
    }
    LaunchedEffect(Unit){run("check")}
    DisposableEffect(Unit){onDispose{if(busy!="")stop()}}
    LaunchedEffect(task,busy){
        while(busy=="download"){
            delay(300)
            runCatching{Api.call("update","Kind" to "progress","Key" to task)}.onSuccess{progress=it.n("Bytes")}
        }
    }
    if(select)TransferPicker(true,if(retry.isEmpty())"" else error,{select=false;retry=""}){picked->
        route=picked
        select=false
        if(retry.isNotBlank())run(retry,picked)
        else if(!info.b("Available"))run("check",picked)
        retry=""
    }
    if(tv){
        val action=primary?:remember{FocusRequester()}
        val reading=remember{FocusRequester()}
        LaunchedEffect(busy){
            if(busy=="download")reading.requestFocus()
        }
        val size=info.n("Size").coerceAtLeast(1)
        val fraction=(progress.toFloat()/size).coerceIn(0f,1f)
        Column(Modifier.fillMaxSize().padding(horizontal=Inset,vertical=8.dp),verticalArrangement=Arrangement.spacedBy(10.dp)){
            Column(Modifier.fillMaxWidth().background(Panel,Shape).padding(14.dp,10.dp),verticalArrangement=Arrangement.spacedBy(8.dp)){
                Row(Modifier.fillMaxWidth(),verticalAlignment=Alignment.CenterVertically){
                    Text(note.ifBlank{"更新失败"},Modifier.weight(1f),color=if(error.isBlank())Lime else Warning,
                        fontWeight=FontWeight.Bold,fontSize=16.sp)
                    if(busy=="download")Text(bytes(progress)+" / "+bytes(size)+"   "+(fraction*100).toInt()+"%",color=TextInk,fontSize=14.sp)
                }
                if(busy=="download")LinearProgressIndicator(progress={fraction},modifier=Modifier.fillMaxWidth(),color=Lime)
                else if(busy!="")LinearProgressIndicator(Modifier.fillMaxWidth(),color=Lime)
                Strip{
                    // Keep one focus target as check / download / install changes state.
                    val next=when{
                        busy=="install"->"正在验证…"
                        stopping && busy!=""->"正在取消…"
                        busy!=""->"取消"
                        !info.b("Available")->"检查更新"
                        info.s("Path").isBlank()->"下载更新   ·   "+bytes(size)
                        else->"安装更新"
                    }
                    Lead(next,Modifier.focusRequester(action).focusProperties{down=reading}){
                        when{
                            busy=="install" || stopping && busy!=""->Unit
                            busy!=""->stop()
                            !info.b("Available")->run("check")
                            info.s("Path").isBlank()->run("download")
                            else->run("install")
                        }
                    }
                    if(busy=="")Pill("线路 · "+route.name){select=true}
                    else Text(route.name,color=Gray,fontSize=14.sp)
                }
            }
            val notes=if(info.b("Available"))info.s("Notes") else ""
            val detail=listOf(error,notes).filter{it.isNotBlank()}.joinToString("\n\n")
            TvReadingPane(detail.ifBlank{"当前版本 "+BuildConfig.VERSION_NAME+"\n下载较慢时，可切换线路。线路选择仅对本次更新生效。"},
                Modifier.fillMaxWidth().weight(1f).focusRequester(reading).focusProperties{up=action})
        }
        return
    }
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(Inset),verticalArrangement=Arrangement.spacedBy(14.dp)){
        PreferenceBanner(R.drawable.launcher,"Loser Player",deviceName+"  ·  当前版本 "+BuildConfig.VERSION_NAME)
        Heading("应用更新")
        Column(Modifier.fillMaxWidth().background(Panel,Shape).padding(18.dp),verticalArrangement=Arrangement.spacedBy(10.dp)){
            if(note.isNotBlank())Text(note,color=Lime,fontWeight=FontWeight.Bold,fontSize=18.sp)
            Notice(error)
            if(busy=="download"){
                val size=info.n("Size").coerceAtLeast(1)
                LinearProgressIndicator(progress={ (progress.toFloat()/size).coerceIn(0f,1f) },modifier=Modifier.fillMaxWidth())
                Hint(bytes(progress)+" / "+bytes(size))
            }else if(busy!="")LinearProgressIndicator(Modifier.fillMaxWidth())
            if(info.b("Available"))Hint(info.s("Notes"))
        }
        if(busy!=""){
            if(busy!="install")Pill(if(stopping)"正在取消…" else "取消"){stop()}
        }else{
            if(info.b("Available")){
                if(info.s("Path").isBlank()) Lead("下载更新   ·   "+bytes(info.n("Size"))){run("download")}
                else Lead("安装更新"){run("install")}
            }
            else Lead("检查更新"){run("check")}
        }
        Column(Modifier.fillMaxWidth().background(Tile,Shape).padding(16.dp),verticalArrangement=Arrangement.spacedBy(10.dp)){
            Text("下载线路",fontSize=16.sp,fontWeight=FontWeight.SemiBold)
            Hint("直连较慢时可换用加速域名、CF 优选或节点。仅对本次更新生效。")
            if(busy=="")Pill(route.name+"   ›",true){select=true}
            else Text(route.name,color=Lime)
        }
    }
}
