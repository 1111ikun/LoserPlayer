package dev.loser.player

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.*

private enum class BatchStage { Edit, Loading, Preview, Saving, Done }

@Composable internal fun WatchBatchDialog(
    r:Router, series:String, start:Json, throughSeries:Boolean, close:()->Unit, changed:(Set<String>,Json?)->Unit
){
    val scope=rememberCoroutineScope()
    val owner=remember{r.login}
    val season=start.n("ParentIndexNumber").coerceAtLeast(1).toString()
    var fromSeason by remember{mutableStateOf(season)}
    var fromEpisode by remember{mutableStateOf("1")}
    var toSeason by remember{mutableStateOf(season)}
    var toEpisode by remember{mutableStateOf(start.n("IndexNumber").coerceAtLeast(1).toString())}
    var through by remember{mutableStateOf(throughSeries)}
    var retryIn by remember{mutableIntStateOf(0)}
    var whole by remember{mutableStateOf(false)}
    var stage by remember{mutableStateOf(BatchStage.Edit)}
    var response by remember{mutableStateOf(Json())}
    var error by remember{mutableStateOf("")}
    var completed by remember{mutableIntStateOf(0)}
    var stopping by remember{mutableStateOf(false)}
    val busy=stage==BatchStage.Loading || stage==BatchStage.Saving
    val job=response.n("Job")
    val pending=response.n("Pending")
    suspend fun poll(kind:String)=Api.call("watch-batch","ID" to series,"LoginID" to owner,"Job" to job,"Kind" to kind)
    LaunchedEffect(stage){
        if(stage==BatchStage.Saving)while(isActive){
            delay(400)
            try{val v=poll("status");if(v.n("Job")==job){
                completed=v.n("Completed").toInt()
                retryIn=v.n("RetryIn").toInt()
            }}
            catch(e:CancellationException){throw e}
            catch(_:Exception){break}
        }
    }
    fun submit(){
        if(stage==BatchStage.Done){close();return}
        if(stage!=BatchStage.Edit && stage!=BatchStage.Preview)return
        val save=stage==BatchStage.Preview
        error="";completed=0;stopping=false;retryIn=0
        stage=if(save)BatchStage.Saving else BatchStage.Loading
        scope.launch{
            try{
                val v=Api.call("watch-batch","ID" to series,"LoginID" to owner,"Save" to save,"Job" to job,
                    "Kind" to if(through)"through" else if(whole)"series" else "range",
                    "Source" to if(through)start.s("Id") else "",
                    "FromSeason" to (fromSeason.toIntOrNull()?:0),"FromEpisode" to (fromEpisode.toIntOrNull()?:0),
                    "ToSeason" to (toSeason.toIntOrNull()?:0),"ToEpisode" to (toEpisode.toIntOrNull()?:0))
                if(Api.login!=owner || r.login!=owner){close();return@launch}
                response=v
                stage=if(v.n("Job")>0)BatchStage.Preview else BatchStage.Done
                if(save){
                    val ids=v.optJSONArray("IDs").strings().toSet()
                    ids.forEach(Api::forgetPosition)
                    Api.resumeRows=Api.resumeRows.filterNot{it.s("Id") in ids}
                    changed(ids,v.optJSONObject("Next"))
                    try{r.track("list")}catch(e:CancellationException){throw e}
                    catch(_:Exception){error="追剧列表刷新失败，请稍后刷新。"}
                }
            }catch(e:CancellationException){throw e}
            catch(e:Exception){through=false;stage=BatchStage.Edit;error=e.explain()}
        }
    }
    LaunchedEffect(Unit){if(through)submit()}
    RemoteAlertDialog(onDismissRequest={if(!busy)close()},title={
        Heading(when(stage){
            BatchStage.Done->"标记结果"
            BatchStage.Saving->"正在标记已看"
            else->if(through)"标记看到这里？" else "批量标记已看"
        })
    },text={
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()),verticalArrangement=Arrangement.spacedBy(12.dp)){
            when(stage){
                BatchStage.Edit->{
                    Row(horizontalArrangement=Arrangement.spacedBy(8.dp)){
                        Pill("指定范围",!whole){whole=false;error=""}
                        Pill("整部剧",whole){whole=true;error=""}
                    }
                    if(whole)Hint("标记这部剧目前已入库的所有季，包括特别篇。以后新入库的集数不受影响。")
                    else{
                        Row(horizontalArrangement=Arrangement.spacedBy(10.dp)){
                            Field("开始季",fromSeason,Modifier.weight(1f),numeric=true){fromSeason=it;error=""}
                            Field("开始集",fromEpisode,Modifier.weight(1f),numeric=true){fromEpisode=it;error=""}
                        }
                        Row(horizontalArrangement=Arrangement.spacedBy(10.dp)){
                            Field("结束季",toSeason,Modifier.weight(1f),numeric=true){toSeason=it;error=""}
                            Field("结束集",toEpisode,Modifier.weight(1f),numeric=true){toEpisode=it;error=""}
                        }
                        Hint("包含起止集，可跨季。只标记已入库的正片，跳过特别篇和缺集。")
                    }
                }
                BatchStage.Loading->{Hint("正在核对集数和观看状态…");LinearProgressIndicator()}
                BatchStage.Saving->{
                    Hint(response.s("Label"))
                    LinearProgressIndicator(progress={completed.toFloat()/pending.coerceAtLeast(1)},modifier=Modifier.fillMaxWidth())
                    Hint(if(stopping)"正在等待已发送的请求完成…" else "已完成 $completed / $pending 集")
                    if(!stopping && retryIn>0)Hint("服务器繁忙，$retryIn 秒后继续")
                }
                else->{Hint(response.s("Label"));Hint(response.s("Note"))}
            }
            if(error.isNotBlank())Notice(error)
        }
    },confirmButton={
        if(!busy)Pill(when(stage){
            BatchStage.Done->"完成"
            BatchStage.Preview->"确认标记 $pending 集"
            else->"预览范围"
        },true){submit()}
        else if(stage==BatchStage.Saving && !stopping)Pill("停止后续标记"){
            scope.launch{
                try{stopping=poll("stop").n("Job")==job}
                catch(e:CancellationException){throw e}
                catch(e:Exception){error=e.explain()}
            }
        }
    },dismissButton={
        if(!busy)Pill(if(stage==BatchStage.Edit)"取消" else "修改范围"){
            if(stage==BatchStage.Edit)close() else {through=false;stage=BatchStage.Edit;error=""}
        }
    })
}
