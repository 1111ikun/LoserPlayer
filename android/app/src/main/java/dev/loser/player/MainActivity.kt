package dev.loser.player

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.*
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.foundation.lazy.grid.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.*
import androidx.compose.ui.*
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.focus.*
import androidx.compose.ui.graphics.*
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.ui.input.key.*
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.*
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.first

internal val tv=BuildConfig.TV
internal val pad=BuildConfig.FLAVOR=="pad"
internal val deviceName=when { tv->"Android TV"; pad->"Android 平板"; else->"Android 手机" }
internal val Lime=Color(0xffc6f46a)
internal val Bg=Color(0xff0b1017)
internal val Panel=Color(0xff19242f)
internal val Gray=Color(0xffb4c0ca)
internal val Inset=if(tv)32.dp else 18.dp
internal val Shape=RoundedCornerShape(14.dp)
@Composable internal fun Theme(body:@Composable ()->Unit){
    val palette=darkColorScheme(primary=Lime,onPrimary=Bg,surface=Bg,onSurface=Color.White,
        background=Bg,onBackground=Color.White,surfaceVariant=Panel,onSurfaceVariant=Gray)
    MaterialTheme(colorScheme=palette){
        CompositionLocalProvider(LocalContentColor provides Color.White,content=body)
    }
}
@Composable internal fun Modifier.action(selected:Boolean=false,shape:Shape=Shape,
    color:Color=Panel,run:()->Unit):Modifier {
    var focused by remember {mutableStateOf(false)}
    if(tv)return this.onFocusChanged{focused=it.isFocused}.clip(shape).drawWithCache{
        val outline=shape.createOutline(size,layoutDirection,this)
        val line=Stroke(4.dp.toPx())
        onDrawWithContent{
            drawOutline(outline,if(focused)Color(0xff344b3d) else if(selected)Color(0xff294534) else color)
            drawContent()
            if(focused)drawOutline(outline,Lime,style=line)
        }
    }.clickable(interactionSource=null,indication=null,onClick=run)
    return this.onFocusChanged{focused=it.isFocused}.clip(shape)
        .background(if(focused)Color(0xff344b3d) else if(selected) Color(0xff294534) else color)
        .then(if(focused)Modifier.border(2.dp,Lime,shape)else Modifier).clickable(onClick=run)
}
@Composable internal fun Pill(text:String,active:Boolean=false,modifier:Modifier=Modifier,click:()->Unit) {
    Box(modifier.heightIn(min=if(tv)42.dp else 44.dp).action(active,RoundedCornerShape(24.dp),run=click)
        .padding(horizontal=if(tv)14.dp else 15.dp,vertical=9.dp),contentAlignment=Alignment.Center){
        Text(text,color=if(active)Lime else Color.White,fontSize=14.sp,fontWeight=FontWeight.SemiBold,maxLines=1,overflow=TextOverflow.Ellipsis)
    }
}
@Composable internal fun Lead(text:String,modifier:Modifier=Modifier,click:()->Unit){
    if(tv) {
        // TV Material handles D-pad and accessibility activation. Also accept
        // unconsumed taps from an air mouse or a touch-enabled TV box.
        val onTap by rememberUpdatedState(click)
        val input=modifier.pointerInput(Unit){detectTapGestures{onTap()}}
        androidx.tv.material3.Button(onClick=click,modifier=input,colors=androidx.tv.material3.ButtonDefaults.colors(
            containerColor=Lime,contentColor=Bg,focusedContainerColor=Color.White,focusedContentColor=Bg)){
            Text(text,fontWeight=FontWeight.Bold,color=Bg,fontSize=15.sp)
        }
    } else {
        Button(modifier=modifier.heightIn(min=47.dp),onClick=click){Text(text,fontWeight=FontWeight.Bold)}
    }
}
@Composable internal fun Field(label:String,value:String,modifier:Modifier=Modifier.fillMaxWidth(),secret:Boolean=false,numeric:Boolean=false,change:(String)->Unit){
    val kind=when{secret->KeyboardType.Password;numeric->KeyboardType.Decimal;else->KeyboardType.Text}
    val mask=if(secret)PasswordVisualTransformation() else VisualTransformation.None
    if(!tv){
        OutlinedTextField(value=value,onValueChange=change,label={Text(label,maxLines=1,overflow=TextOverflow.Ellipsis)},
            shape=Shape,singleLine=true,modifier=modifier,visualTransformation=mask,keyboardOptions=KeyboardOptions(keyboardType=kind))
        return
    }
    // A D-pad focus target is not an editor. Only a deliberate click creates
    // an input connection, even with an IME that ignores showKeyboardOnFocus.
    var editing by remember{mutableStateOf(false)}
    val origin=remember{FocusRequester()}
    Column(modifier.focusRequester(origin).action{editing=true}.padding(horizontal=15.dp,vertical=9.dp)){
        Text(label,fontSize=13.sp,color=Gray,maxLines=1,overflow=TextOverflow.Ellipsis)
        Text(when{value.isEmpty()->"按确认键输入";secret->"••••••";else->value},maxLines=1,
            color=if(value.isEmpty())Gray else Color.White,overflow=TextOverflow.Ellipsis)
    }
    if(editing){
        var draft by remember{mutableStateOf(TextFieldValue(value,androidx.compose.ui.text.TextRange(0,value.length)))}
        val editor=remember{FocusRequester()}
        fun finish(save:Boolean){
            if(save)change(draft.text)
            editing=false
            runCatching{origin.requestFocus()}
        }
        AlertDialog(onDismissRequest={finish(false)},title={Heading(label)},text={
            val ime=LocalSoftwareKeyboardController.current
            LaunchedEffect(Unit){
                editor.requestFocus()
                withFrameNanos{}
                ime?.show()
            }
            OutlinedTextField(draft,{draft=it},Modifier.fillMaxWidth().focusRequester(editor),
                singleLine=true,visualTransformation=mask,
                keyboardOptions=KeyboardOptions(keyboardType=kind,imeAction=ImeAction.Done),
                keyboardActions=KeyboardActions(onDone={finish(true)}))
        },confirmButton={Lead("确定"){finish(true)}},dismissButton={Pill("取消"){finish(false)}})
    }
}
@Composable internal fun Toggle(name:String,checked:Boolean,onChange:(Boolean)->Unit){
    Row(Modifier.fillMaxWidth().action(color=Color.Transparent){onChange(!checked)}.padding(horizontal=10.dp,vertical=6.dp),verticalAlignment=Alignment.CenterVertically){
        Text(name,Modifier.weight(1f),fontSize=15.sp)
        Switch(checked=checked,onCheckedChange=null)
    }
}
@Composable internal fun Heading(text:String){Text(text,color=Color.White,fontSize=if(tv)19.sp else 20.sp,fontWeight=FontWeight.Bold,maxLines=2,overflow=TextOverflow.Ellipsis)}
@Composable internal fun Hint(text:String){ if(text.isNotEmpty()) Text(text,color=Gray,fontSize=14.sp,lineHeight=21.sp) }
@Composable internal fun Notice(text:String){if(text.isNotBlank()) Text(text,color=Color(0xffffcf91),fontSize=14.sp)}
@Composable internal fun Brand(){
    Row(verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(10.dp)){
        Image(painterResource(R.drawable.launcher),null,Modifier.size(34.dp))
        Text("Loser Player",fontSize=21.sp,fontWeight=FontWeight.Bold)
        if(tv||pad) Text(if(tv)"TV" else "Pad",color=Lime,fontSize=14.sp,fontWeight=FontWeight.Bold)
    }
}
@Composable internal fun Strip(modifier:Modifier=Modifier,content:@Composable RowScope.()->Unit){
    Row(modifier.horizontalScroll(rememberScrollState()),Arrangement.spacedBy(9.dp),Alignment.CenterVertically,content)
}

internal data class Page(val kind:String,val name:String="",val id:String="",val series:String="",val nonce:Long=System.nanoTime(),val desc:Boolean=false,val anchor:Json?=null,val preview:Json?=null){
    val heading get()=if(kind=="person")"$name · 参演作品" else name
    fun browseText(term:String)=when(kind){
        "search"->term
        "person"->if(id.isBlank())name else ""
        else->""
    }
}

internal fun Json.castCards():List<Json> = list("People").asSequence()
    .filter{it.s("Name").isNotBlank()}
    .distinctBy{it.s("Id").trim().let{id->if(id.isEmpty())"name:"+it.s("Name").trim() else "id:$id"}}
    .map{json("Type" to "Person","Id" to it.s("Id").trim(),"Name" to it.s("Name").trim(),
        "Role" to it.s("Role"),"PrimaryImageTag" to it.s("PrimaryImageTag"))}
    .toList()

internal fun Json.destination(currentSeries:String):Page? {
    val id=s("Id").trim()
    val name=s("Name").trim()
    if(s("Type")=="Person")return if(name.isEmpty() && id.isEmpty())null else Page("person",name,id)
    if(id.isEmpty())return null
    return when(s("Type")){
        "CollectionFolder","UserView","Folder"->Page("library",name,id)
        "Series"->Page("series",name,id,id,preview=this)
        "Season"->Page("season",name,id,s("SeriesId").ifBlank{currentSeries})
        else->Page("detail",display(),id,preview=this)
    }
}

internal class Router{
    val resumeFirst=FocusRequester()
    var returnToResume=""
    var login by mutableLongStateOf(Api.login)
    var refresh by mutableIntStateOf(0)
    val history=mutableStateListOf<Page>()
    val page get()=history.lastOrNull()?:Page("home","首页",nonce=0)
    fun go(p:Page){history.add(p)}
    fun back(){if(history.isNotEmpty())history.removeAt(history.lastIndex)}
    fun open(it:Json){it.destination(page.series)?.let(::go)}
    fun signed(view:Json,server:String){
        Api.restoreAttempted=true
        if(Api.login!=view.n("LoginID"))Api.clearSession()
        Api.login=view.n("LoginID");Api.server=server;Api.profile=view.s("Active")
        login=Api.login
        history.clear()
        refresh++
    }
}
class MainActivity:ComponentActivity(){
    private val router=Router()
    private var resumed=false
    override fun onResume(){super.onResume();if(resumed)router.refresh++;resumed=true}
    override fun onCreate(savedInstanceState:Bundle?){
        super.onCreate(savedInstanceState)
        if(tv)window.setBackgroundDrawable(null)
        enableEdgeToEdge()
        androidx.core.view.WindowCompat.getInsetsController(window,window.decorView).run{
            isAppearanceLightStatusBars=false
            isAppearanceLightNavigationBars=false
            if(tv)hide(androidx.core.view.WindowInsetsCompat.Type.systemBars())
        }
        setContent { Theme { Browser(router) } }
    }
}

@Composable private fun Browser(r:Router){
    val state=rememberSaveableStateHolder()
    val p=r.page
    val context=LocalContext.current
    val scope=rememberCoroutineScope()
    BackHandler(r.history.isNotEmpty()){r.back()}
    LaunchedEffect(Api.syncWarning){
        if(Api.syncWarning.isNotBlank()){
            android.widget.Toast.makeText(context,Api.syncWarning,android.widget.Toast.LENGTH_LONG).show()
            Api.syncWarning=""
            r.refresh++
        }
    }
    val wide=currentPad!=PadLayout.Compact
    val nav=listOf(Triple("home","首页",Icons.Default.Home),Triple("views","媒体库",Icons.AutoMirrored.Filled.List),
        Triple("search","搜索",Icons.Default.Search),Triple("favorites","收藏",Icons.Default.Favorite),
        Triple("more","我的",Icons.Default.Person))
    val root=r.login>0 && (r.history.isEmpty() || (r.history.size==1 && nav.any{it.first==p.kind}))
    fun select(kind:String,title:String) {
        if(p.kind==kind){r.refresh++;return}
        r.history.clear()
        if(kind!="home")r.go(Page(kind,title))
    }
    Row(Modifier.fillMaxSize().background(Bg).safeDrawingPadding().imePadding().padding(vertical=if(tv)12.dp else 0.dp)){
        if(root && wide)PadRail(nav,p.kind,::select)
        Column(Modifier.weight(1f).fillMaxHeight()){
            if(r.login==0L && p.kind=="home"){
                state.SaveableStateProvider("login"){Login(r)};return@Column
            }
            if(r.history.isNotEmpty() && (!tv || p.kind !in listOf("views","search","favorites","more"))){
                Row(Modifier.fillMaxWidth().padding(horizontal=Inset,vertical=6.dp),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(12.dp)){
                    Pill("返回"){r.back()}
                    Box(Modifier.weight(1f)){Heading(p.heading)}
                }
            }
            @Composable fun navBar(){
                Row(Modifier.fillMaxWidth().background(if(tv)Bg else Color(0xff121c25)).padding(horizontal=if(tv)Inset else 6.dp,vertical=7.dp),
                    verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(5.dp)) {
                    if(tv){ Brand();Spacer(Modifier.weight(1f)) }
                    for((k,title,icon) in nav){
                        val click:()->Unit={select(k,title)}
                        val active=p.kind==k
                        if(tv)Pill(title,active,click=click)
                        else Column(Modifier.weight(1f).action(active,color=Color.Transparent,run=click).padding(vertical=5.dp),horizontalAlignment=Alignment.CenterHorizontally){
                            Icon(icon,title,tint=if(active)Lime else Gray,modifier=Modifier.size(23.dp))
                            Text(title,color=if(active)Lime else Gray,fontSize=12.sp)
                        }
                    }
                }
            }
            if(root && tv) navBar()
            val bounded=wide && p.kind in listOf("more","settings","history","network","backup","updates")
            Box(Modifier.weight(1f).align(Alignment.CenterHorizontally).widthIn(max=if(bounded)840.dp else androidx.compose.ui.unit.Dp.Infinity).fillMaxWidth()){
                state.SaveableStateProvider("${r.login}-${p.nonce}"){
                    when(p.kind){
                        "home" ->Home(r)
                        "detail","series" ->Detail(r,p)
                        "season"->SeasonGrid(r,p)
                        "updates"->Updates()
                        "settings"->Settings()
                        "history"->History()
                        "backup"->Backup()
                        "network"->Network(p.id)
                        "accounts"->Login(r)
                        "more"->SettingsIndex(r){
                            val old=Api.login
                            val profile=Api.profile
                            r.signed(json(),"")
                            scope.launch{runCatching{Api.call("logout","LoginID" to old,"ID" to profile)}}
                        }
                        else ->Grid(r,p)
                    }
                }
            }
            if(root && !tv && !wide)navBar()
        }
    }
}

@Composable private fun Login(r:Router){
    var url by rememberSaveable {mutableStateOf("")}
    var user by rememberSaveable {mutableStateOf("")}
    var pwd by remember {mutableStateOf("")}
    var remove by remember { mutableStateOf<Json?>(null) }
    var save by remember {mutableStateOf(true)}
    var allow by remember(url) {mutableStateOf(false)}
    var rows by remember {mutableStateOf(emptyList<Json>())}
    var error by remember{mutableStateOf("")}
    var busy by remember{mutableStateOf(false)}
    val scope=rememberCoroutineScope()
    var restoring by remember{mutableStateOf(!Api.restoreAttempted && r.login==0L && r.history.isEmpty())}
    LaunchedEffect(r.refresh){
        try {
            val saved=Api.call("profiles")
            rows=saved.list("Profiles")
            if(restoring){
                val active=rows.firstOrNull{it.s("ID")==saved.s("Active") && it.s("ID").isNotBlank()}
                if(active!=null){
                    url=active.s("Server")
                    user=active.s("User")
                    val account=Api.call("switch","ID" to active.s("ID"))
                    r.signed(account,url)
                }
            }
        }catch(e:kotlinx.coroutines.CancellationException){throw e}
        catch(e:Exception){error=e.explain()}
        if(restoring)Api.restoreAttempted=true
        restoring=false
    }
    if(restoring){
        Column(Modifier.fillMaxSize(),horizontalAlignment=Alignment.CenterHorizontally,verticalArrangement=Arrangement.Center){
            Brand()
            Spacer(Modifier.height(24.dp))
            LinearProgressIndicator(Modifier.width(170.dp),color=Lime)
            Spacer(Modifier.height(14.dp))
            Hint("正在恢复上次连接…")
        }
        return
    }
    remove?.let{record->
        AlertDialog(onDismissRequest={remove=null},title={Heading("移除保存的账号")},
            text={Text(record.s("Name")+"  ·  "+record.s("User")+"\n将从本机移除登录记录。")},
            confirmButton={Pill("确认移除"){
                remove=null
                scope.launch{runCatching{rows=Api.call("forget","ID" to record.s("ID")).list("Profiles")}.onFailure{error=it.explain()}}
            }},dismissButton={Pill("取消"){remove=null}})
    }
    fun connect(profile:Json?=null){
        if(busy)return
        if(profile!=null){url=profile.s("Server");user=profile.s("User");pwd=""}
        val server=profile?.s("Server")?:url.trim()
        if(profile==null && server.startsWith("http://",true) && !allow){error="请确认允许这台服务器使用明文 HTTP";return}
        if(profile==null && (server.isBlank()||user.isBlank())){error="请填写服务器地址和用户名";return}
        busy=true;error=""
        scope.launch{
            runCatching{
                val result=if(profile==null)Api.call("login","Server" to server,"User" to user.trim(),"Password" to pwd,"Save" to save)
                    else Api.call("switch","ID" to profile.s("ID"))
                pwd=""
                if(result.s("Notice").isNotEmpty())android.util.Log.w("LoserPlayer","Account was not persisted")
                r.signed(result,server)
            }.onFailure{error=it.explain()}
            busy=false
        }
    }
    Box(Modifier.fillMaxSize().background(Brush.radialGradient(listOf(Color(0xff162d2b),Bg),radius=1200f)),contentAlignment=Alignment.Center){
        val split=currentPad==PadLayout.Split
        Row(Modifier.widthIn(max=if(pad && !split)510.dp else 990.dp).fillMaxWidth().padding(horizontal=if(tv)42.dp else 18.dp),verticalAlignment=Alignment.CenterVertically){
            if(split)Box(Modifier.weight(1f)){PadWelcome()}
            if(tv)Column(Modifier.weight(0.83f),verticalArrangement=Arrangement.spacedBy(16.dp)){
                Brand()
                Text("好戏，即刻开场。",fontWeight=FontWeight.Bold,fontSize=29.sp)
            }
            Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(vertical=if(tv)10.dp else 22.dp),
                verticalArrangement=Arrangement.spacedBy(if(tv)6.dp else 12.dp)){
                if(!tv && !split){Brand();Spacer(Modifier.height(16.dp))}
                Heading(if(rows.isEmpty())"连接媒体服务器" else "选择服务器")
                rows.forEach{item->
                    Row(horizontalArrangement=Arrangement.spacedBy(8.dp)){
                        Pill(item.s("Name")+"  ·  "+item.s("User"),true,Modifier.weight(1f)){connect(item)}
                        Pill("移除"){remove=item}
                    }
                }
                Field("服务器地址   https://",url){url=it}
                Field("用户名",user){user=it}
                Field("密码",pwd,secret=true){pwd=it}
                if(url.trim().startsWith("http://",true))Toggle("允许此服务器明文 HTTP，凭据可能被读取",allow){allow=it}
                Toggle("在本机保存登录",save){save=it}
                Notice(error)
                Lead(if(busy)"连接中…" else "登录",Modifier.fillMaxWidth()){connect()}
                Strip{Pill("播放设置"){r.go(Page("settings","播放设置"))}
                    Pill("网络与代理"){if(url.isBlank())error="请先填写服务器地址" else r.go(Page("network","网络与代理",url.trim()))}}
                Pill("检查更新   ·   "+BuildConfig.VERSION_NAME){r.go(Page("updates","播放器更新"))}
            }
        }
    }
}

@Composable internal fun Poster(item:Json,wide:Boolean=false,hero:Boolean=false,modifier:Modifier=Modifier,fit:Boolean=false){
    val request=remember(item,wide,hero,Api.login){Api.imageRequest(item,wide,hero)}
    if(tv && !fit && !hero){
        TvPoster(request,item.s("Name"),modifier)
        return
    }
    // Lazy lists can reuse a whole card in one frame. Serve decoded images
    // synchronously so revisiting a row does not flash an empty placeholder.
    var bitmap by remember(request){mutableStateOf(request?.let{Api.cached(it)})}
    if(bitmap==null && request!=null)LaunchedEffect(request){
        val loaded=runCatching{Api.poster(request)}.getOrNull()
        ensureActive()
        bitmap=loaded
    }
    val picture=remember(bitmap){bitmap?.asImageBitmap()}
    if(picture!=null){
        Image(picture,item.s("Name"),modifier,contentScale=if(fit)ContentScale.Fit else ContentScale.Crop)
    }else Box(modifier.background(Panel),contentAlignment=Alignment.Center){
        Icon(if(item.s("Type")=="Person")Icons.Default.Person else Icons.Default.PlayArrow,null,Modifier.size(30.dp),tint=Gray.copy(alpha=.45f))
    }
}
@Composable private fun CardItem(r:Router,item:Json,wide:Boolean=false,modifier:Modifier=Modifier,history:Boolean=false){
    val context=LocalContext.current
    val resume=history && when(item.s("Type")){"Episode","Movie","Video"->true;else->false}
    val id=item.s("Id")
    val pending=item.n("LocalPositionTicks")
    val choose=if(resume && pending>0L)remember(id,pending){mutableStateOf(false)} else null
    if(choose?.value==true){
        fun start(at:Long){
            choose.value=false
            startPlayback(context,item,ticks=at,quick=true)
        }
        AlertDialog(onDismissRequest={choose.value=false},title={Heading("选择播放位置")},text={
            Column(verticalArrangement=Arrangement.spacedBy(10.dp)){
                Hint("上次进度未同步，服务器记录可能来自其他设备。")
                Pill("本机  "+duration(pending/10000)){start(pending)}
                Pill("服务器  "+duration(resumeTicks(item)/10000)){start(resumeTicks(item))}
            }
        },confirmButton={Pill("取消"){choose.value=false}})
    }
    val actions=if(resume)remember(id){mutableStateOf(false)} else null
    if(actions?.value==true)ResumeActions(r,item){actions.value=false}
    val restore=if(tv && resume)remember(id){FocusRequester()} else null
    if(restore!=null)LaunchedEffect(id){
        if(r.returnToResume==id){
            withFrameNanos{}
            if(runCatching{restore.requestFocus()}.getOrDefault(false))r.returnToResume=""
        }
    }
    val click:()->Unit={
        if(resume){
            val record=Api.withPosition(item)
            if((Api.recentDetail(id)?.list("MediaSources")?.size?:0)>1)r.open(record)
            else if(choose!=null)choose.value=true
            else startPlayback(context,record,ticks=resumeTicks(record),quick=true)
        }
        else r.open(item)
    }
    val base=if(restore!=null)modifier.focusRequester(restore).onPreviewKeyEvent{
        if(it.key==Key.Menu){
            if(it.type==KeyEventType.KeyDown && it.nativeKeyEvent.repeatCount==0)actions?.value=true
            true
        }else false
    }else modifier
    val cell=if(tv)base.tvCard(item,click) else base.action(color=Color.Transparent,run=click)
    Column(cell.padding(4.dp)){
        Box {
            val poster=Modifier.fillMaxWidth().aspectRatio(if(wide)1.78f else .68f)
            if(tv)TvPoster(remember(item,wide){Api.tvPosterRequest(item,wide)},item.s("Name"),poster,11.dp)
            else Poster(item,wide,modifier=poster.clip(RoundedCornerShape(11.dp)))
            if(resume){
                Text(if(pending>0)"选择进度" else "▶  "+duration(item.progress()/10000),Modifier.align(Alignment.BottomStart).padding(6.dp)
                    .background(Bg.copy(alpha=.85f),Shape).padding(horizontal=8.dp,vertical=4.dp),color=Lime,fontSize=12.sp)
                if(!tv)Box(Modifier.align(Alignment.TopEnd).size(44.dp).semantics{contentDescription="详情及观看记录操作"}.clickable{actions?.value=true},contentAlignment=Alignment.Center){
                    Text("更多",Modifier.background(Bg.copy(alpha=.85f),Shape).padding(6.dp),fontSize=12.sp)
                }
            }
            val d=item.n("RunTimeTicks")
            if(item.progress()>0 && d>0)Box(Modifier.align(Alignment.BottomStart).fillMaxWidth((item.progress().toFloat()/d).coerceIn(0f,1f)).height(3.dp).background(Lime))
            if(item.obj("UserData").b("Played"))Text("已看",Modifier.align(Alignment.TopEnd).background(Bg.copy(alpha=.75f),Shape).padding(5.dp),fontSize=11.sp,color=Lime)
        }
        val episode=item.s("Type")=="Episode"
        val seriesTitle=item.s("SeriesName")
        val label=if(episode && seriesTitle.isEmpty() && item.s("SeriesId").isNotBlank()){
            produceState("",item.s("SeriesId")){
                value=runCatching{Api.detail(item.s("SeriesId")).s("Name")}.getOrDefault("")
            }.value
        }else seriesTitle
        val title=if(episode)label.ifBlank{item.episodeTitle().ifBlank{"电视剧"}} else item.s("Name")
        val hint=remember(item){when(item.s("Type")){
            "Episode"->listOf(item.episodeCode(),item.episodeTitle()).filter{it.isNotBlank()}.joinToString("  ·  ")
            "Person"->item.s("Role")
            else->listOfNotNull(item.n("ProductionYear").takeIf{it>0}?.toString(),item.optDouble("CommunityRating",0.0).takeIf{it>0}?.let{"★ %.1f".format(it)}).joinToString("   ")
        }}
        Text(title,Modifier.padding(top=7.dp),maxLines=1,fontWeight=FontWeight.Medium,fontSize=14.sp,overflow=TextOverflow.Ellipsis)
        if(tv || hint.isNotBlank())Text(hint,fontSize=12.sp,color=Gray,maxLines=1,overflow=TextOverflow.Ellipsis)
    }
}
@Composable internal fun Shelf(r:Router,title:String,items:List<Json>,wide:Boolean=false){
    if(items.isEmpty())return
    Column(verticalArrangement=Arrangement.spacedBy(8.dp)){
        Row(Modifier.padding(horizontal=Inset),verticalAlignment=Alignment.CenterVertically){
            Box(Modifier.weight(1f)){Heading(title)}
            if(wide){
                if(tv)Text("菜单键查看更多",fontSize=12.sp,color=Gray,modifier=Modifier.padding(end=14.dp))
                if(!tv)Pill("查看全部"){r.go(Page("resume","继续观看"))}
            }
        }
        val width=if(wide)if(tv || pad)222.dp else 187.dp else if(tv || pad)145.dp else 120.dp
        if(tv)TvRow(items,width,more=if(wide)({r.go(Page("resume","继续观看"))}) else null){item,m->
            CardItem(r,item,wide,if(wide && item===items.first())m.focusRequester(r.resumeFirst) else m,history=wide)
        }
        else LazyRow(contentPadding=PaddingValues(horizontal=Inset-4.dp),horizontalArrangement=Arrangement.spacedBy(6.dp)){
            itemsIndexed(items,key={index,item->"$index-"+item.s("Id")},contentType={_,_->"card"}){_,it->CardItem(r,it,wide,Modifier.width(width),history=wide)}
        }
    }
}
@Composable internal fun LibraryTile(r:Router,lib:Json,modifier:Modifier=Modifier){
    Box(modifier.fillMaxWidth().aspectRatio(16/9f).action{r.go(Page("library",lib.s("Name"),lib.s("Id")))}){
        Poster(lib,true,modifier=Modifier.matchParentSize())
        Box(Modifier.matchParentSize().background(Brush.verticalGradient(listOf(Color.Transparent,Color.Transparent,Bg.copy(alpha=.93f)))))
        Text(lib.s("Name"),Modifier.align(Alignment.BottomStart).padding(horizontal=12.dp,vertical=8.dp),fontSize=15.sp,
            fontWeight=FontWeight.SemiBold,maxLines=1,overflow=TextOverflow.Ellipsis)
    }
}
@Composable private fun ResumeActions(r:Router,item:Json,close:()->Unit){
    val scope=rememberCoroutineScope()
    var busy by remember{mutableStateOf(false)}
    var problem by remember{mutableStateOf("")}
    val id=item.s("Id")
    val owner=Api.login
    fun update(mark:Boolean){
        if(busy)return
        busy=true
        scope.launch{
            try{
                Api.call(if(mark)"mark-played" else "hide-resume","LoginID" to owner,"ID" to id)
                if(Api.login==owner){
                    Api.resumeRows=Api.resumeRows.filterNot{it.s("Id")==id}
                    if(mark)Api.forgetPosition(id)
                    r.refresh++
                    close()
                }
            }catch(e:Exception){
                if(e is CancellationException)throw e
                problem="更新失败，请检查服务器是否支持此操作。"+e.explain()
                busy=false
            }
        }
    }
    AlertDialog(onDismissRequest={if(!busy)close()},title={Heading(item.display())},text={
        Column(verticalArrangement=Arrangement.spacedBy(10.dp)){
            Pill("查看详情"){if(!busy){if(tv)r.returnToResume=id;close();r.open(item)}}
            Pill("从继续观看移除"){update(false)}
            Pill("标记已看"){update(true)}
            Hint("移除仅隐藏这条续播记录，标记已看会更新观看状态。")
            if(busy)LinearProgressIndicator()
            Notice(problem)
        }
    },confirmButton={Pill("关闭"){if(!busy)close()}})
}
@Composable internal fun ResumeError(label:String,retry:()->Unit,button:Modifier=Modifier){
    Row(Modifier.padding(horizontal=Inset),horizontalArrangement=Arrangement.spacedBy(8.dp),verticalAlignment=Alignment.CenterVertically){
        Box(Modifier.weight(1f)){Notice(label)}
        Pill("重试",modifier=button,click=retry)
    }
}
@Composable private fun Home(r:Router){
    var list by remember {mutableStateOf(emptyList<Json>())}
    var resume by remember {mutableStateOf(Api.resumeRows)}
    val primary=resume.firstOrNull()?.s("Id")
    LaunchedEffect(primary){
        if(!primary.isNullOrEmpty() && Api.recentDetail(primary)==null){
            delay(350)
            // A lightweight metadata request joins a click racing this warmup.
            // No playback session, streaming link or media data is requested.
            runCatching{Api.call("warm-detail","ID" to primary)}
        }
    }
    var resumeError by remember{mutableStateOf("")}
    var retry by remember{mutableIntStateOf(0)}
    LaunchedEffect(r.refresh,retry){
        val owner=Api.login
        resumeError=""
        try{
            val result=Api.browse("home-resume",refresh=true).list("Items").filterNot{it.obj("UserData").b("Played")}.map(Api::withPosition)
            if(owner==Api.login){
                Api.resumeRows=result
                resume=result
            }
        }catch(e:Exception){
            if(e is CancellationException)throw e
            if(owner==Api.login){
                resume=Api.resumeRows
                if(e.explain().contains("登录") || e.explain().contains("401") || e.explain().contains("403")){
                    Api.resumeRows=emptyList()
                    resume=emptyList()
                }
                resumeError=if(resume.isEmpty())"继续观看加载失败" else "继续观看更新失败，显示上次记录"
            }
        }
    }
    var libs by remember {mutableStateOf(emptyList<Json>())}
    var error by remember {mutableStateOf("")}
    var loading by remember {mutableStateOf(true)}
    val shelves=remember(r.refresh){mutableStateMapOf<String,List<Json>>()}
    LaunchedEffect(r.refresh){
        error=""
        launch{runCatching{libs=Api.browse("views").list("Items")}}

        launch{if(list.isEmpty())runCatching{val last=Api.call("preview").list("Items");if(list.isEmpty())list=last}}
        runCatching{list=Api.browse("latest").list("Items")}.onFailure{error=it.explain()}
        loading=false
    }
    if(tv){
        TvHome(r,list,resume,libs,loading,error,resumeError){retry++}
        return
    }
    val banners=remember(list){list.take(6)}
    val rail=currentPad!=PadLayout.Compact
    LazyColumn(Modifier.fillMaxSize(),verticalArrangement=Arrangement.spacedBy(18.dp),contentPadding=PaddingValues(bottom=22.dp)){
        if(!tv && !rail)item{Box(Modifier.padding(start=Inset,top=10.dp)){Brand()}}
        if(loading && list.isEmpty())item{Box(Modifier.padding(Inset)){CircularProgressIndicator()}}
        if(error.isNotEmpty())item{Column(Modifier.padding(horizontal=Inset)){Notice(error);Pill("重试"){r.refresh++}}}
        if(banners.isNotEmpty())item(key="hero"){HomeBanner(r,banners)}
        if(resumeError.isNotBlank())item("resumeError"){ResumeError(resumeError,{retry++})}
        if(resume.isNotEmpty())item(key="resume"){Shelf(r,"继续观看",resume,true)}
        if(list.isNotEmpty())item(key="latest"){Shelf(r,"最近添加",list)}
        if(libs.isNotEmpty())item(key="libraries"){
            LazyRow(contentPadding=PaddingValues(horizontal=Inset),horizontalArrangement=Arrangement.spacedBy(12.dp)){
                items(libs){lib->LibraryTile(r,lib,Modifier.width(if(tv || pad)212.dp else 164.dp))}
            }
        }
        items(libs.take(14),key={"lib-"+it.s("Id")},contentType={"shelf"}){lib->
            val id=lib.s("Id")
            val rows=shelves[id]
            if(rows!=null)Shelf(r,lib.s("Name")+" · 最近添加",rows)
            else {
                LaunchedEffect(id,r.refresh){
                    val page=runCatching{Api.browse("shelf",id).list("Items")}.getOrDefault(emptyList())
                    ensureActive()
                    shelves[id]=page
                }
                // A collapsed row would eagerly lay out and request every library.
                Column(Modifier.fillMaxWidth().height(if(tv)290.dp else 260.dp).padding(horizontal=Inset)){
                    Heading(lib.s("Name")+" · 最近添加")
                    Spacer(Modifier.height(10.dp))
                    Row(horizontalArrangement=Arrangement.spacedBy(14.dp)){
                        repeat(if(tv)6 else 3){
                            Box(Modifier.width(if(tv)137.dp else 112.dp).aspectRatio(.68f).background(Panel,Shape))
                        }
                    }
                }
            }
        }
        if(!loading && list.isEmpty() && libs.isEmpty() && resume.isEmpty() && error.isBlank())item{Box(Modifier.padding(Inset)){Hint("暂无可用媒体")}}
    }
}

@Composable private fun Grid(r:Router,p:Page){
    var query by rememberSaveable{mutableStateOf("")}
    var term by rememberSaveable{mutableStateOf("")}
    var offset by rememberSaveable{mutableIntStateOf(0)}
    val search=p.kind=="search"
    // A new query or offset must never reuse the old page's clickable cards.
    var data by remember(term,offset){mutableStateOf(emptyList<Json>())}
    var end by remember(term,offset){mutableStateOf(false)}
    var busy by remember(term,offset){mutableStateOf(!search || term.isNotBlank())}
    var error by remember(term,offset){mutableStateOf("")}
    LaunchedEffect(term,offset,r.refresh){
        if(search && term.isBlank())return@LaunchedEffect
        busy=true;error=""
        try{
            val res=Api.browse(p.kind,p.id,p.series,p.browseText(term),offset,refresh=p.kind=="resume")
            val rows=res.list("Items")
            val total=res.n("TotalRecordCount")
            data=rows
            end=rows.isEmpty() || (total>0 && offset+rows.size>=total) || (total==0L && rows.size<24) || p.kind=="views"
        }catch(e:CancellationException){throw e}
        catch(e:Exception){error=e.explain()}
        busy=false
    }
    Column(Modifier.fillMaxSize().padding(horizontal=Inset-4.dp)){
        if(search)Row(verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(9.dp)){
            Field("搜索电影或电视剧",query,Modifier.weight(1f)){query=it}
            Lead("搜索"){offset=0;term=query.trim();r.refresh++}
        }
        Notice(error)
        if(busy)LinearProgressIndicator(Modifier.fillMaxWidth().padding(vertical=10.dp))
        if(error.isNotEmpty())Pill("重试"){r.refresh++}
        if(!busy && error.isBlank() && data.isEmpty() && (!search || term.isNotBlank())){
            Hint(if(p.kind=="person")"当前媒体库暂无该演职人员的作品" else "暂无内容")
        }
        val wide=p.kind in listOf("views","season","resume")
        key(offset,term){
            LazyVerticalGrid(GridCells.Adaptive(if(wide)if(tv || pad)198.dp else 150.dp else if(tv || pad)125.dp else 105.dp),
                contentPadding=PaddingValues(vertical=12.dp),verticalArrangement=Arrangement.spacedBy(12.dp),horizontalArrangement=Arrangement.spacedBy(5.dp)){
                itemsIndexed(data,key={index,item->"$index-"+item.s("Id")},contentType={_,_->"entry"}){_,it->
                    if(p.kind=="views")LibraryTile(r,it,Modifier.padding(4.dp))
                    else CardItem(r,it,wide,history=p.kind=="resume")
                }
                if(!busy && (offset>0 || (!end && data.isNotEmpty())))item(span={GridItemSpan(maxLineSpan)}){
                    Strip{if(offset>0)Pill("上一页"){offset=maxOf(0,offset-24)}
                        Text("第 ${offset/24+1} 页")
                        if(!end && data.isNotEmpty())Pill("下一页"){offset+=data.size}}
                }
            }
        }
    }
}
@Composable private fun Detail(r:Router,p:Page){
    var d by remember{mutableStateOf<Json?>(null)}
    var err by remember{mutableStateOf("")}
    var seasons by remember{mutableStateOf(emptyList<Json>())}
    var similar by remember{mutableStateOf(emptyList<Json>())}
    var similarReady by remember{mutableStateOf(false)}
    val isSeries=p.kind=="series"
    var seasonsReady by remember{mutableStateOf(!isSeries)}
    var savedAnchor by rememberSaveable(p.id){mutableStateOf(p.anchor?.toString())}
    var anchor by remember(p.id){mutableStateOf(savedAnchor?.let{Json(it)})}
    var seasonId by rememberSaveable{mutableStateOf("")}
    var selectedId by rememberSaveable{mutableStateOf("")}
    var favorite by remember{mutableStateOf(false)}
    var sending by remember{mutableStateOf(false)}
    var full by remember{mutableStateOf(false)}
    val context=LocalContext.current
    val scope=rememberCoroutineScope()
    LaunchedEffect(p.id,r.refresh){
        err=""
        launch{
            val related=runCatching{Api.browse("similar",p.id).list("Items")}.getOrNull()
            ensureActive()
            if(related!=null)similar=related.filterNot{it.s("Id")==p.id}
            similarReady=true
        }
        if(isSeries)launch{
            // Start the independent requests together on first entry. Returning
            // to a selected season or opening a specific episode needs no resume fetch.
            suspend fun resumeRows():List<Json> = try{
                Api.browse("resume",refresh=true).list("Items")
            }catch(e:CancellationException){throw e}
            catch(_:Exception){Api.resumeRows}
            val resume=if(p.anchor==null && seasonId.isEmpty())async{resumeRows()} else null
            try{seasons=Api.browse("detail-seasons",p.id).list("Items")}
            catch(e:CancellationException){throw e}
            catch(e:Exception){err=e.explain()}
            val start=seriesStart(p.id,p.anchor,seasons,{seasonId}){resume?.await()?:resumeRows()}
            if(start!=null){
                anchor=start.anchor
                savedAnchor=anchor?.toString()
                seasonId=start.season
                selectedId=anchor?.s("Id").orEmpty()
            }
            seasonsReady=true
        }
        try{
            val item=Api.detail(p.id)
            d=item
            favorite=item.obj("UserData").b("IsFavorite")
        }catch(e:CancellationException){throw e}
        catch(e:Exception){err=e.explain()}
    }
    if(full)AlertDialog(onDismissRequest={full=false},title={Heading(p.name)},text={
        Text((d?:p.preview)?.s("Overview").orEmpty(),Modifier.heightIn(max=360.dp).verticalScroll(rememberScrollState()).focusable(),lineHeight=23.sp)
    },confirmButton={Pill("关闭"){full=false}})
    // Show the tapped card immediately. Only resolved details can enable
    // playback and favorite actions or supply a version and track list.
    val item=remember(d,r.refresh){d?.let{Api.withPosition(it)}?:p.preview}
    if(item==null || (d==null && err.isNotBlank())){Column(Modifier.padding(Inset)){if(err.isNotBlank()){Notice(err);Pill("重试"){r.refresh++}}else CircularProgressIndicator()};return}
    val feed=if(isSeries && seasonsReady)rememberFeed(p.id,seasonId,anchor=anchor) else null
    val season=seasons.firstOrNull{it.s("Id")==seasonId}
    val selected=if(isSeries) selectedId.ifBlank {
        val rows=feed?.rows.orEmpty()
        (rows.firstOrNull{it.progress()>0 && !it.obj("UserData").b("Played")}
            ?:rows.firstOrNull{!it.obj("UserData").b("Played")}?:rows.firstOrNull())?.s("Id").orEmpty()
    } else p.id
    val selectedEpisode by produceState<Json?>(null,selected,r.refresh){
        value=value?.takeIf{it.s("Id")==selected}?.let{Api.withPosition(it)}
        if(isSeries && selected.isNotBlank()){
            try{value=Api.detail(selected)}
            catch(e:CancellationException){throw e}
            catch(e:Exception){err=e.explain()}
        }
    }
    val playable=if(d==null)null else if(isSeries)selectedEpisode?.takeIf{it.s("Id")==selected} else item
    val cast=remember(item){item.castCards()}
    @Composable fun FavoriteButton(){
        if(d==null)return
        val toggle:()->Unit={
            if(!sending){
                favorite=!favorite;sending=true
                val saved=favorite
                scope.launch{runCatching{Api.call("favorite","ID" to p.id,"Offset" to if(saved)1 else 0)}.onFailure{favorite=!saved;err=it.explain()};sending=false}
            }
        }
        if(currentPad==PadLayout.Compact && !tv)IconButton(onClick=toggle,enabled=!sending){
            Icon(if(favorite)Icons.Default.Favorite else Icons.Default.FavoriteBorder,if(favorite)"取消收藏" else "收藏",tint=if(favorite)Lime else Color.White)
        }else Pill(if(favorite)"已收藏" else "收藏",favorite,click=toggle)
    }
    val layout=currentPad
    val split=layout==PadLayout.Split
    val listState=rememberLazyListState()
    // The lightweight preview is shorter than the final detail. Keep the saved
    // position before its first layout can clamp the scroll back to the top.
    val savedIndex=remember{listState.firstVisibleItemIndex}
    val savedOffset=remember{listState.firstVisibleItemScrollOffset}
    var restoring by remember{mutableStateOf(savedIndex>0 || savedOffset>0)}
    if(restoring){
        LaunchedEffect(listState){
            snapshotFlow{listState.isScrollInProgress}.first{it}
            restoring=false
        }
        val ready=d!=null && (!isSeries || (seasonsReady && (playable!=null || (feed?.finished==true && selected.isBlank()))))
        if(ready)LaunchedEffect(similarReady,playable!=null){
            if(!listState.isScrollInProgress)listState.scrollToItem(savedIndex,savedOffset)
            if(similarReady)restoring=false
        }
    }
    Row(Modifier.fillMaxSize()){
        if(split)PadDetailSidebar(item){full=true}
        LazyColumn(Modifier.weight(1f).fillMaxHeight(),state=listState,contentPadding=PaddingValues(top=if(split)6.dp else 0.dp,bottom=28.dp),verticalArrangement=Arrangement.spacedBy(15.dp)){
            if(!split)item(key="header") {
                if(tv || layout==PadLayout.Rail)TelevisionHeader(item) else Box(Modifier.fillMaxWidth().aspectRatio(16/9f)){
                    Poster(item,true,true,Modifier.matchParentSize())
                    Box(Modifier.matchParentSize().background(Brush.verticalGradient(listOf(Color.Transparent,Bg))))
                    Column(Modifier.align(Alignment.BottomStart).padding(horizontal=Inset)){
                        Row(verticalAlignment=Alignment.CenterVertically){
                            Text(item.display(),Modifier.weight(1f),fontWeight=FontWeight.Bold,fontSize=23.sp,maxLines=2,overflow=TextOverflow.Ellipsis)
                            FavoriteButton()
                        }
                        Hint(listOfNotNull(item.n("ProductionYear").takeIf{it>0}?.toString(),item.n("RunTimeTicks").takeIf{it>0}?.let{duration(it/10000)},item.optJSONArray("Genres").strings().take(3).joinToString(" / ")).filter{it.isNotBlank()}.joinToString("   ·   "))
                    }
                }
            }
            if(isSeries && seasons.isNotEmpty())item(key="seasons"){
                val seasonScroll=rememberLazyListState()
                LaunchedEffect(seasonId){seasonScroll.scrollToItem(seasons.indexOfFirst{it.s("Id")==seasonId}.coerceAtLeast(0))}
                LazyRow(state=seasonScroll,contentPadding=PaddingValues(horizontal=Inset),horizontalArrangement=Arrangement.spacedBy(8.dp)){
                    items(seasons){s->Pill(s.s("Name"),s.s("Id")==seasonId){
                        if(seasonId!=s.s("Id")){
                            selectedId=""
                            anchor=null
                            savedAnchor=null
                            seasonId=s.s("Id")
                            seasonsReady=true
                            err=""
                        }
                    }}
                }
            }
            if(feed!=null)item(key="episodes"){
                EpisodeShelf(r,feed,selected,season?.s("Name")?:p.name){ep->
                    if(selected==ep.s("Id"))r.open(ep)
                    else {selectedId=ep.s("Id");savedAnchor=ep.toString();err=""}
                }
            }
            item{
                Column(Modifier.fillMaxWidth().padding(horizontal=Inset),verticalArrangement=Arrangement.spacedBy(12.dp)){
                    if(playable!=null){
                        if(isSeries)Hint(listOf(playable.episodeCode(),playable.episodeTitle()).filter{it.isNotEmpty()}.joinToString(" · "))
                        val all:(()->Unit)?=if(!isSeries && item.s("Type")=="Episode" && item.s("SeriesId").isNotBlank())({
                            r.go(Page("series",item.s("SeriesName"),item.s("SeriesId"),item.s("SeriesId"),anchor=item))
                        }) else null
                        PlayOptions(playable,all){if(tv || layout!=PadLayout.Compact)FavoriteButton()}
                    }else {
                        if(err.isEmpty() && (d==null || !seasonsReady || feed?.finished==false || selected.isNotBlank()))LinearProgressIndicator(Modifier.fillMaxWidth())
                        if(tv || layout!=PadLayout.Compact)FavoriteButton()
                    }
                    if(err.isNotEmpty())Pill("重试"){r.refresh++}
                    Notice(err)
                    if(!split && item.s("Overview").isNotBlank())Text(item.s("Overview"),Modifier.fillMaxWidth().action(color=Color.Transparent){full=true}.padding(vertical=5.dp,horizontal=3.dp),
                        fontSize=15.sp,lineHeight=23.sp,color=Gray,maxLines=3,overflow=TextOverflow.Ellipsis)
                }
            }
            if(cast.isNotEmpty())item(key="cast"){Shelf(r,"演职人员",cast)}
            if(similar.isNotEmpty())item(key="similar"){Shelf(r,"更多类似",similar)}
        }
    }
}
