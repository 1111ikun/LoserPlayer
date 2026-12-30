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
import androidx.compose.foundation.shape.CircleShape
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
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.ui.input.key.*
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.automirrored.filled.ArrowBack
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
internal val Inset=when {tv->40.dp;pad->26.dp;else->18.dp}
internal val Shape=RoundedCornerShape(13.dp)
@Composable internal fun Modifier.action(selected:Boolean=false,shape:Shape=Shape,
    color:Color=Panel,run:()->Unit):Modifier {
    val highlight=Selection
    val frame=Lime
    var focused by remember {mutableStateOf(false)}
    return this.onFocusChanged{focused=it.isFocused}.clip(shape).drawWithCache{
        val outline=shape.createOutline(size,layoutDirection,this)
        val line=Stroke((if(focused && tv)4.dp else 2.dp).toPx())
        val tint=Brush.linearGradient(listOf(frame.copy(if(focused).27f else .14f),highlight.copy(.54f)))
        val rim=Brush.linearGradient(listOf(frame.copy(if(focused).86f else .28f),frame.copy(if(focused).45f else .08f)))
        onDrawWithContent{
            drawOutline(outline,color)
            if(focused || selected)drawOutline(outline,tint)
            drawContent()
            if(focused || selected)drawOutline(outline,rim,style=line)
        }
    }.clickable(interactionSource=null,indication=if(tv)null else LocalIndication.current,onClick=run)
}
@Composable internal fun Pill(text:String,active:Boolean=false,modifier:Modifier=Modifier,click:()->Unit) {
    Box(modifier.heightIn(min=if(tv)42.dp else 44.dp).action(active,RoundedCornerShape(24.dp),run=click)
        .padding(horizontal=if(tv)14.dp else 15.dp,vertical=9.dp),contentAlignment=Alignment.Center){
        Text(text,color=if(active)Lime else TextInk,fontSize=14.sp,fontWeight=FontWeight.SemiBold,maxLines=1,overflow=TextOverflow.Ellipsis)
    }
}
@Composable internal fun Lead(text:String,modifier:Modifier=Modifier,wide:Boolean=false,click:()->Unit){
    if(tv) {
        // TV Material handles D-pad and accessibility activation. Also accept
        // unconsumed taps from an air mouse or a touch-enabled TV box.
        val onTap by rememberUpdatedState(click)
        val input=modifier.pointerInput(Unit){detectTapGestures{onTap()}}
        androidx.tv.material3.Button(onClick=click,modifier=input,colors=androidx.tv.material3.ButtonDefaults.colors(
            containerColor=Neon,contentColor=Carbon,focusedContainerColor=Color.White,focusedContentColor=Carbon)){
            Text(text,fontWeight=FontWeight.Bold,color=Carbon,fontSize=15.sp,modifier=if(wide)Modifier.fillMaxWidth() else Modifier,textAlign=androidx.compose.ui.text.style.TextAlign.Center)
        }
    } else {
        Button(modifier=modifier.heightIn(min=44.dp),shape=Shape,colors=ButtonDefaults.buttonColors(containerColor=Neon,contentColor=Carbon),onClick=click){Text(text,fontWeight=FontWeight.Bold)}
    }
}
@Composable internal fun Field(label:String,value:String,modifier:Modifier=Modifier.fillMaxWidth(),secret:Boolean=false,numeric:Boolean=false,trailing:(@Composable ()->Unit)?=null,submit:((String)->Unit)?=null,change:(String)->Unit){
    val kind=when{secret->KeyboardType.Password;numeric->KeyboardType.Decimal;else->KeyboardType.Text}
    val mask=if(secret)PasswordVisualTransformation() else VisualTransformation.None
    if(!tv){
        OutlinedTextField(value=value,onValueChange=change,label={Text(label,maxLines=1,overflow=TextOverflow.Ellipsis)},
            trailingIcon=trailing,colors=OutlinedTextFieldDefaults.colors(focusedBorderColor=Lime.copy(.52f),unfocusedBorderColor=Gray.copy(.18f),focusedContainerColor=Lime.copy(.04f),unfocusedContainerColor=Bg.copy(.46f)),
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
            color=if(value.isEmpty())Gray else TextInk,overflow=TextOverflow.Ellipsis)
    }
    if(editing){
        var draft by remember{mutableStateOf(TextFieldValue(value,androidx.compose.ui.text.TextRange(0,value.length)))}
        val editor=remember{FocusRequester()}
        fun finish(save:Boolean){
            if(save){change(draft.text);submit?.invoke(draft.text)}
            editing=false
            runCatching{origin.requestFocus()}
        }
        var keyboard by remember{mutableStateOf(false)}
        val remote=TVRemote.link
        if(!keyboard && remote!=null && TVRemote.tools.b("Supported")){
            TVPhoneEditor(remote,label,secret,numeric,{keyboard=true}){text->
                if(text!=null){change(text);submit?.invoke(text)}
                finish(false)
            }
            return
        }
        RemoteAlertDialog(initialFocus=false,onDismissRequest={finish(false)},title={Heading(label)},text={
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
        SettingSwitch(checked)
    }
}
@Composable internal fun Heading(text:String){Text(text,color=TextInk,fontSize=if(tv)19.sp else 20.sp,fontWeight=FontWeight.Bold,maxLines=2,overflow=TextOverflow.Ellipsis)}
@Composable internal fun Hint(text:String){ if(text.isNotEmpty()) Text(text,color=Gray,fontSize=14.sp,lineHeight=21.sp) }
@Composable internal fun Notice(text:String){if(text.isNotBlank()) Text(text,color=Warning,fontSize=14.sp)}
@Composable internal fun Brand(){
    Row(verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(10.dp)){
        Image(painterResource(R.drawable.launcher),null,Modifier.size(34.dp))
        Text("Loser Player",fontSize=21.sp,fontWeight=FontWeight.Bold)
    }
}
@Composable internal fun Strip(modifier:Modifier=Modifier,content:@Composable RowScope.()->Unit){
    Row(modifier.horizontalScroll(rememberScrollState()),Arrangement.spacedBy(9.dp),Alignment.CenterVertically,content)
}

internal data class Page(val kind:String,val name:String="",val id:String="",val series:String="",val nonce:Long=System.nanoTime(),val desc:Boolean=false,val anchor:Json?=null,val preview:Json?=null,val chosen:Json?=null){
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
    if(s("Type")=="Person")return if(name.isEmpty() && id.isEmpty())null else Page("person",name,id,preview=this)
    if(id.isEmpty())return null
    return when(s("Type")){
        "CollectionFolder","UserView","Folder"->Page("library",name,id)
        "Series"->Page("series",name,id,id,preview=this)
        "Season"->Page("season",name,id,s("SeriesId").ifBlank{currentSeries})
        else->Page("detail",display(),id,preview=this)
    }
}

internal class Router{
    var openAlerts by mutableStateOf(false)
    var following by mutableStateOf(json())
    var posterRefresh by mutableIntStateOf(0)
    var followStamp=0
    val resumeFirst=FocusRequester()
    val tvHomeTab=FocusRequester()
    val heroFocus=FocusRequester()
    var returnToResume=""
    var restoreShelf=""
    var restoreId=""
    var restoreIndex=0
    var restoreY=0
    var shelfPositions:Map<String,Int> = emptyMap()
    fun rememberCard(section:String,id:String,i:Int){
        if(tv && page.kind=="home"){restoreShelf=section;restoreId=id;restoreIndex=i;restoreY=shelfPositions[section]?:0}
    }
    var login by mutableLongStateOf(Api.login)
    var refresh by mutableIntStateOf(0)
    val history=mutableStateListOf<Page>()
    val page get()=history.lastOrNull()?:Page("home","首页",nonce=0)
    fun go(p:Page){history.add(p)}
    fun back(){if(history.isNotEmpty())history.removeAt(history.lastIndex)}
    fun open(it:Json){it.destination(page.series)?.let(::go)}
    // Preserve the selection on both the grid and its matching series.
    // Keep page nonces so returning from detail restores the scroll position.
    fun chooseEpisode(ep:Json?){
        val last=history.lastIndex
        val owner=page
        if(owner.kind!="season" && owner.kind!="series")return
        if(ep!=null && (ep.s("Id").isBlank() || (ep.s("SeriesId").isNotEmpty() && ep.s("SeriesId")!=owner.series)))return
        history[last]=owner.copy(chosen=ep)
        if(owner.kind=="season" && last>0){
            val parent=history[last-1]
            if(parent.kind=="series" && parent.id==owner.series)history[last-1]=parent.copy(chosen=ep)
        }
    }
    fun signed(view:Json,server:String){
        following=json()
        posterRefresh=0
        followStamp++
        Api.restoreAttempted=true
        if(Api.login!=view.n("LoginID")){
            if(TVRemote.link?.lan!=true)TVRemote.close()
            Api.clearSession()
        }
        Api.login=view.n("LoginID");Api.server=server;Api.profile=view.s("Active")
        login=Api.login
        history.clear()
        restoreShelf="";restoreId="";returnToResume=""
        refresh++
    }
}
class MainActivity:ComponentActivity(){
    private val router=Router()
    private val displayScale by lazy { TvDisplayState(applicationContext) }
    override fun dispatchKeyEvent(event:android.view.KeyEvent):Boolean{
        if(tv && event.keyCode==android.view.KeyEvent.KEYCODE_MENU &&
            event.action==android.view.KeyEvent.ACTION_DOWN && event.isLongPress){
            displayScale.save(100)
            android.widget.Toast.makeText(this,"页面缩放已恢复 100%",android.widget.Toast.LENGTH_SHORT).show()
            return true
        }
        return super.dispatchKeyEvent(event)
    }
    private var resumed=false
    private fun openRemote(){
        if(!tv && router.page.kind!="remote")router.go(Page("remote","电视遥控"))
        if(!tv && !SavedRemote.paused)SavedRemote.allow(true)
    }
    override fun onNewIntent(intent:android.content.Intent){
        super.onNewIntent(intent)
        if(intent.action==FollowAlerts.OPEN)router.openAlerts=true
        if(intent.action==REMOTE_SHORTCUT)openRemote()
    }
    internal fun remoteAction(msg:Json){
        when(msg.s("Action")){
            "play"->startPlayback(this,json("Id" to msg.s("Value")),ticks=msg.n("Position"),quick=true)
            "search"->router.go(Page("search","搜索",id=msg.s("Value")))
        }
    }
    override fun onPause(){SavedRemote.mainVisible=false;if(TVRemote.main===this)TVRemote.main=null;super.onPause()}
    override fun onResume(){super.onResume();SavedRemote.mainVisible=true;if(tv)TVRemote.main=this;if(resumed)router.refresh++;resumed=true}
    override fun onCreate(savedInstanceState:Bundle?){
        super.onCreate(savedInstanceState)
        if(intent.action==REMOTE_SHORTCUT)openRemote()
        if(savedInstanceState==null && intent.action==FollowAlerts.OPEN)router.openAlerts=true
        if(tv)window.setBackgroundDrawable(null)
        enableEdgeToEdge()
        androidx.core.view.WindowCompat.getInsetsController(window,window.decorView).run{
            isAppearanceLightStatusBars=false
            isAppearanceLightNavigationBars=false
            if(tv)hide(androidx.core.view.WindowInsetsCompat.Type.systemBars())
        }
        setContent { Theme {
            RememberedRemotes()
            RemoteFocusHost(this@MainActivity){
            if(tv)TVBrowserDisplay(displayScale){Browser(router)} else Browser(router)
        } } }
    }
}

@Composable private fun Browser(r:Router){
    ObserveFollowing(r)
    if(tv && r.login==0L)TVLoginApproval(r)
    val state=rememberSaveableStateHolder()
    val home=key(r.login){
        val scroll=rememberLazyListState()
        remember{HomeFeed(scroll)}
    }
    val p=r.page
    LaunchedEffect(r.login,r.refresh,p.nonce){
        if(r.login>0)try{
            r.track("list")
            if(p.kind=="following")r.track("refresh")
        }catch(e:CancellationException){throw e}
        catch(e:Exception){if(r.login>0)r.following=r.following.copy().put("Warning",e.explain())}
    }
    val context=LocalContext.current
    val scope=rememberCoroutineScope()
    LaunchedEffect(r.login,r.openAlerts){
        if(r.login>0 && r.openAlerts){
            r.openAlerts=false
            if(r.page.kind!="following")r.go(Page("following","追剧"))
        }
    }
    val data=r.following
    val enabled=data.b("System") && !data.b("Quiet") && data.list("Items").any{!it.b("Muted")}
    LaunchedEffect(r.login,enabled,data.has("Items"),r.refresh){
        if(r.login==0L || data.has("Items")){
            runCatching{FollowAlerts.schedule(context,Api.profile,enabled && FollowAlerts.allowed(context))}
        }
    }
    LaunchedEffect(r.login,data.obj("Alert").s("Token")){
        if(r.login!=0L && enabled)runCatching{FollowAlerts.deliver(context.applicationContext,r.login,Api.profile,data.obj("Alert"),false)}
    }
    BackHandler(r.history.isNotEmpty()){r.back()}
    LaunchedEffect(Api.syncWarning){
        if(Api.syncWarning.isNotBlank()){
            android.widget.Toast.makeText(context,Api.syncWarning,android.widget.Toast.LENGTH_LONG).show()
            Api.syncWarning=""
            r.refresh++
        }
    }
    val wide=currentPad!=PadLayout.Compact
    val nav=buildList {
        add(Triple("home","首页",Icons.Default.Home))
        add(Triple("views","媒体库",Icons.AutoMirrored.Filled.List))
        add(Triple("following","追剧",Icons.Default.Star))
        add(Triple("favorites","收藏",Icons.Default.FavoriteBorder))
        if(tv || wide)add(Triple("resume","续播",Icons.Default.PlayArrow))
        if(tv)add(Triple("search","搜索",Icons.Default.Search))
        add(Triple("more","我的",Icons.Default.Person))
    }
    val root=r.login>0 && (r.history.isEmpty() || (r.history.size==1 && nav.any{it.first==p.kind}))
    fun select(kind:String,title:String) {
        if(p.kind==kind){r.refresh++;return}
        r.history.clear()
        if(kind!="home")r.go(Page(kind,title))
    }
    Row(Modifier.fillMaxSize().background(Bg).safeDrawingPadding().imePadding()){
        if((root || p.kind=="series" || p.kind=="detail") && wide)PadRail(nav,p.kind,::select)
        Column(Modifier.weight(1f).fillMaxHeight()){
            if(r.login==0L && p.kind=="home"){
                state.SaveableStateProvider("login"){Login(r)};return@Column
            }
            if(r.history.isNotEmpty() && !root && p.kind!="detail" && p.kind!="series" && p.kind!="person"){
                Row(Modifier.fillMaxWidth().padding(horizontal=Inset,vertical=6.dp),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(12.dp)){
                    IconButton(onClick={r.back()}){Icon(Icons.AutoMirrored.Filled.ArrowBack,"返回")}
                    Box(Modifier.weight(1f)){Heading(p.heading)}
                }
            }
            @Composable fun navBar(overlay:Boolean=false){
                val bar=if(overlay)Modifier.background(Brush.verticalGradient(listOf(Color(0xc2090b0e),Color.Transparent)))
                    else Modifier.background(if(tv)Bg else MaterialTheme.colorScheme.surfaceContainer)
                val ink=if(overlay)Color.White else TextInk
                Row(Modifier.fillMaxWidth().then(bar).padding(horizontal=if(tv)Inset else 8.dp,vertical=if(tv)8.dp else 3.dp),
                    verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(4.dp)) {
                    if(tv){
                        CompositionLocalProvider(LocalContentColor provides ink){Brand()}
                        Spacer(Modifier.width(15.dp))
                    }
                    for((k,title,icon) in nav){
                        val active=p.kind==k
                        val click:()->Unit={select(k,title)}
                        if(tv){
                            if(k=="search")Spacer(Modifier.weight(1f))
                            var focused by remember{mutableStateOf(false)}
                            val tab=if(k=="home" && active)Modifier.focusRequester(r.tvHomeTab).onPreviewKeyEvent{
                                it.type==KeyEventType.KeyDown && it.key==Key.DirectionDown &&
                                    runCatching{r.heroFocus.requestFocus()}.getOrDefault(false)
                            }else Modifier
                            Column(tab.onFocusChanged{focused=it.isFocused}.clip(Shape)
                                .background(if(focused)ink else Color.Transparent)
                                .clickable(onClick=click).padding(horizontal=15.dp,vertical=8.dp),
                                horizontalAlignment=Alignment.CenterHorizontally){
                                val tone=if(focused)if(overlay)Carbon else Bg else ink.copy(if(active)1f else .8f)
                                Text(title,fontSize=15.sp,color=tone,fontWeight=if(active)FontWeight.Bold else FontWeight.Medium)
                                Spacer(Modifier.padding(top=5.dp).size(18.dp,2.dp).background(if(active)tone else Color.Transparent,CircleShape))
                            }
                        }else Column(Modifier.weight(1f).action(color=Color.Transparent,run=click).padding(vertical=6.dp),horizontalAlignment=Alignment.CenterHorizontally){
                            Icon(icon,null,tint=if(active)Lime else Gray,modifier=Modifier.size(23.dp))
                            Text(title,color=if(active)Lime else Gray,fontSize=12.sp,fontWeight=if(active)FontWeight.Bold else FontWeight.Normal)
                        }
                    }
                }
            }
            var immersive by remember(p.nonce){mutableStateOf(false)}
            if(root && tv && p.kind!="home" && p.kind!="more")navBar()
            if(root && !tv && p.kind!="more" && p.kind!="home" && p.kind!="views" && p.kind!="search" && p.kind!="following"){
                Row(Modifier.fillMaxWidth().padding(start=Inset,end=Inset,top=10.dp,bottom=8.dp),
                    verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.SpaceBetween){
                    Heading(p.name)
                    IconButton(onClick={r.go(Page("search","搜索"))}){Icon(Icons.Default.Search,"搜索")}
                }
            }
            val bounded=(tv || wide) && p.kind in listOf("settings","history","network","danmu-sources","backup","updates","tmdb","cache","gestures","captions","follow-options")
            Box(Modifier.weight(1f).align(Alignment.CenterHorizontally).widthIn(max=if(bounded)840.dp else androidx.compose.ui.unit.Dp.Infinity).fillMaxWidth()){
                state.SaveableStateProvider("${r.login}-${p.nonce}"){
                    when(p.kind){
                        "home" ->Home(r,home){immersive=it}
                        "following"->FollowingPage(r)
                        "detail","series" ->Detail(r,p)
                        "season"->SeasonGrid(r,p)
                        "updates"->Updates()
                        "settings"->Settings(if(r.login==0L)"all" else "settings")
                        "cache","gestures"->Settings(p.kind)
                        "captions"->CaptionPage()
                        "follow-options"->FollowPageOptions(r)
                        "tmdb"->Network(p.id,tmdbOnly=true)
                        "home-editor"->HomeEditor(r)
                        "history"->History()
                        "tv-login"->TVPairing(r,p.id,p.desc)
                        "remote"->if(tv)TVPairing(r)else PhoneRemote(r)
                        "backup"->Backup()
                        "network"->Network(p.id)
                        "danmu-sources"->Network(p.id,danmuOnly=true)
                        "accounts"->Login(r)
                        "more"->SettingsIndex(r){
                            val old=Api.login
                            val profile=Api.profile
                            r.signed(json(),"")
                            scope.launch{runCatching{Api.call("logout","LoginID" to old,"ID" to profile)}}
                        }
                        "views"->LibraryBrowser(r)
                        else ->Grid(r,p)
                    }
                }
                if(root && tv && p.kind=="home")navBar(immersive)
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
        RemoteAlertDialog(onDismissRequest={remove=null},title={Heading("移除保存的账号")},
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
    var add by rememberSaveable{mutableStateOf(false)}
    var visible by remember{mutableStateOf(false)}
    val split=currentPad==PadLayout.Split || tv
    val form=add || rows.isEmpty() || url.isNotEmpty() && error.isNotBlank()
    Box(Modifier.fillMaxSize().background(Brush.linearGradient(listOf(Color(0xff151d1b),Bg,Bg))),contentAlignment=Alignment.Center){
        Row(Modifier.widthIn(max=if(split)1010.dp else 510.dp).fillMaxWidth().padding(horizontal=if(tv)42.dp else 17.dp),
            verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(24.dp)){
            if(split)Column(Modifier.weight(.88f).clip(RoundedCornerShape(25.dp)).background(Tile)){
                Box(Modifier.fillMaxWidth().height(200.dp)){
                    Image(painterResource(R.drawable.orbit),null,Modifier.matchParentSize(),contentScale=ContentScale.Crop,alignment=Alignment.TopEnd)
                    Box(Modifier.matchParentSize().background(Brush.verticalGradient(listOf(Color.Transparent,Tile))))
                    Box(Modifier.align(Alignment.BottomStart).padding(horizontal=22.dp)){Brand()}
                }
                Column(Modifier.padding(22.dp),verticalArrangement=Arrangement.spacedBy(9.dp)){
                    Text("好戏，即刻开场。",fontWeight=FontWeight.Bold,fontSize=26.sp)
                    Hint(if(r.login>0)"切换服务器后，首页、追剧与播放记录将随账号切换。" else "连接你的媒体服务器，继续上次的观看。")
                }
            }
            Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(vertical=if(tv)10.dp else 22.dp),
                verticalArrangement=Arrangement.spacedBy(14.dp)){
                if(r.login==0L){
                    if(!split)Brand()
                    RemoteEntry{r.go(Page("remote","电视配对与遥控"))}
                }
                if(r.login>0){
                    val active=rows.firstOrNull{it.s("ID")==Api.profile}
                    val host=android.net.Uri.parse(Api.server).host.orEmpty()
                    val account=active?.s("User").orEmpty()
                    PreferenceBanner(R.drawable.pref_user,account.ifBlank{"当前账号"},
                        listOf("已连接",active?.s("Name").orEmpty().ifBlank{host},deviceName).filter{it.isNotBlank()}.joinToString("  ·  "))
                }
                Column(Modifier.fillMaxWidth().background(Tile,RoundedCornerShape(23.dp))
                    .border(1.dp,Color.White.copy(.065f),RoundedCornerShape(23.dp)).padding(if(tv)15.dp else 18.dp),
                    verticalArrangement=Arrangement.spacedBy(if(tv)8.dp else 12.dp)){
                Heading(if(!form)"切换服务器" else if(rows.isEmpty())"连接媒体服务器" else "添加服务器")
                if(!form){
                    Hint(if(r.login>0)"选择账号切换服务器，观看记录会随账号切换。" else "选择已保存的账号即可连接。")
                    rows.forEach{item->
                        val selected=r.login>0 && Api.profile==item.s("ID")
                        Row(Modifier.fillMaxWidth().action(selected,color=Bg.copy(.5f)){if(selected)r.back() else connect(item)}
                            .padding(start=12.dp,end=5.dp,top=11.dp,bottom=11.dp),verticalAlignment=Alignment.CenterVertically,
                            horizontalArrangement=Arrangement.spacedBy(10.dp)){
                            Icon(painterResource(R.drawable.pref_server),null,Modifier.size(23.dp),tint=if(selected)Lime else Gray)
                            Column(Modifier.weight(1f),verticalArrangement=Arrangement.spacedBy(4.dp)){
                                Text(item.s("Name").ifBlank{item.s("Server")},fontSize=16.sp,fontWeight=FontWeight.SemiBold,
                                    color=if(selected)Lime else TextInk,maxLines=1,overflow=TextOverflow.Ellipsis)
                                Text(item.s("User")+"  ·  "+android.net.Uri.parse(item.s("Server")).host.orEmpty(),
                                    color=Gray,fontSize=13.sp,maxLines=1,overflow=TextOverflow.Ellipsis)
                            }
                            if(selected)Text("当前",fontSize=12.sp,color=Lime)
                            if(!selected)IconButton(onClick={if(!busy)remove=item}){Icon(Icons.Default.Delete,"移除账号",tint=Gray,modifier=Modifier.size(18.dp))}
                        }
                    }
                    Notice(error)
                    Lead(if(busy)"连接中…" else "＋ 添加服务器",Modifier.fillMaxWidth(),wide=true){
                        if(!busy){url="";user="";pwd="";error="";add=true}
                    }
                }else{
                if(rows.isNotEmpty())Pill("‹  已保存的服务器"){if(!busy){add=false;error="";pwd="";visible=false}}
                Hint("填写完整地址，包括协议、端口和路径。")
                Field("服务器地址   https://",url){url=it}
                if(tv && r.login==0L)Pill("MG 扫码登录"){
                    if(url.isBlank())error="请先填写服务器地址" else r.go(Page("tv-login","扫码登录",url.trim(),desc=save))
                }
                Field("用户名",user){user=it}
                Field("密码",pwd,secret=!visible,trailing={
                    Text(if(visible)"隐藏" else "显示",Modifier.padding(end=8.dp)
                        .action(color=Tile){visible=!visible}.padding(8.dp),fontSize=13.sp,color=Gray)
                }){pwd=it}
                if(url.trim().startsWith("http://",true))Toggle("允许此服务器明文 HTTP，凭据可能被读取",allow){allow=it}
                Toggle("在本机保存登录",save){save=it}
                Notice(error)
                Lead(if(busy)"连接中…" else "登录",Modifier.fillMaxWidth(),wide=true){connect()}
                }
                }
                Strip{Pill("播放设置"){r.go(Page("settings","播放设置"))}
                    Pill("网络与代理"){if(url.isBlank())error="请先填写服务器地址" else r.go(Page("network","网络与代理",url.trim()))}}
                Pill("检查更新   ·   "+BuildConfig.VERSION_NAME){r.go(Page("updates","播放器更新"))}
            }
        }
    }
}

@Composable internal fun Poster(item:Json,wide:Boolean=false,hero:Boolean=false,modifier:Modifier=Modifier,fit:Boolean=false,bannerThumb:Boolean=false){
    val request=remember(item,wide,hero,bannerThumb,Api.login){
        if(bannerThumb)HomeArtwork(item).thumbnail(Api.login) else Api.imageRequest(item,wide,hero)
    }
    if(tv && !fit && !hero){
        TvPoster(request,item.s("Name"),modifier)
        return
    }
    // Lazy lists can reuse a whole card in one frame. Serve decoded images
    // synchronously so revisiting a row does not flash an empty placeholder.
    var bitmap by remember(request){mutableStateOf(request?.let{Api.cached(it)})}
    var unavailable by remember(request){mutableStateOf(request==null)}
    if(bitmap==null && request!=null)LaunchedEffect(request){
        val loaded=runCatching{Api.poster(request)}.getOrNull()
        ensureActive()
        bitmap=loaded
        unavailable=loaded==null
    }
    val picture=remember(bitmap){bitmap?.asImageBitmap()}
    if(picture!=null){
        Image(picture,item.s("Name"),modifier,contentScale=if(fit)ContentScale.Fit else ContentScale.Crop)
    }else if(unavailable && !hero && !fit && !bannerThumb && item.s("Type") in listOf("Movie","Episode","Series","Season")){
        val name=item.s("SeriesName").ifBlank{item.s("Name")}
        val ink=coverTone(item.s("Id"))
        Column(modifier.background(Brush.linearGradient(listOf(ink,Panel))).padding(horizontal=8.dp),
            verticalArrangement=Arrangement.Center,horizontalAlignment=Alignment.CenterHorizontally){
            Icon(painterResource(R.drawable.film_placeholder),null,Modifier.size(if(wide)24.dp else 34.dp),tint=Color.White.copy(alpha=.34f))
            Text(name,Modifier.padding(top=5.dp),maxLines=if(wide)1 else 3,overflow=TextOverflow.Ellipsis,
                textAlign=androidx.compose.ui.text.style.TextAlign.Center,fontSize=13.sp,lineHeight=18.sp,
                fontWeight=FontWeight.Bold,color=Color.White)
        }
    }else Box(modifier.background(Panel),contentAlignment=Alignment.Center){
        Icon(if(item.s("Type")=="Person")Icons.Default.Person else Icons.Default.PlayArrow,null,Modifier.size(30.dp),tint=Gray.copy(alpha=.45f))
    }
}
@Composable private fun CardItem(r:Router,row:Json,wide:Boolean=false,modifier:Modifier=Modifier,history:Boolean=false,section:String="",order:Int=0){
    val item=rememberPlayback(row)
    val context=LocalContext.current
    val resume=history && when(item.s("Type")){"Episode","Movie","Video"->true;else->false}
    val id=item.s("Id")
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
        if(section.isNotEmpty())r.rememberCard(section,id,order)
        if(resume){
            val record=Api.withPosition(item)
            startPlayback(context,record,ticks=homeResumeTicks(record),quick=true,direct=true)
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
                val length=item.n("RunTimeTicks")
                val at=homeResumeTicks(item)
                val time=if(length>at)"剩余 "+duration((length-at)/10000) else duration(at/10000)
                Box(Modifier.matchParentSize().clip(RoundedCornerShape(10.dp)).background(Brush.verticalGradient(
                    0f to Color.Transparent,.48f to Color.Transparent,1f to Color(0xe4000000))))
                Row(Modifier.align(Alignment.BottomStart).fillMaxWidth().padding(horizontal=9.dp,vertical=10.dp),
                    verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.SpaceBetween){
                    Icon(Icons.Default.PlayArrow,null,tint=Color.White,modifier=Modifier.size(18.dp).border(1.dp,Color.White,CircleShape))
                    Text(time,color=Color.White,fontSize=12.sp,maxLines=1)
                }
                if(!tv)Box(Modifier.align(Alignment.TopEnd).size(44.dp).semantics{contentDescription="详情及观看记录操作"}.clickable{actions?.value=true},contentAlignment=Alignment.Center){
                    Icon(Icons.Default.MoreVert,null,Modifier.background(Color.Black.copy(.55f),CircleShape).padding(3.dp).size(18.dp),tint=Color.White)
                }
            }
            val d=item.n("RunTimeTicks")
            val progress=homeResumeTicks(item)
            if(progress>0 && d>0)Box(Modifier.align(Alignment.BottomStart).padding(horizontal=7.dp,vertical=5.dp).height(3.dp).fillMaxWidth().background(Color.White.copy(.32f),CircleShape)){
                Box(Modifier.fillMaxWidth((progress.toFloat()/d).coerceIn(0f,1f)).fillMaxHeight().background(Neon,CircleShape))
            }
            if(!wide && item.obj("UserData").b("IsFavorite"))Icon(Icons.Default.Favorite,null,
                Modifier.align(Alignment.TopStart).padding(7.dp).background(Color.Black.copy(.5f),CircleShape).padding(5.dp).size(16.dp),tint=Color.White)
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
        Text(if(resume && episode)title+"  "+item.episodeCode() else title,Modifier.padding(top=7.dp),maxLines=1,fontWeight=FontWeight.SemiBold,fontSize=14.sp,overflow=TextOverflow.Ellipsis)
        if(!resume && (tv || hint.isNotBlank()))Text(hint,fontSize=12.sp,color=Gray,maxLines=1,overflow=TextOverflow.Ellipsis)
    }
}
@Composable internal fun Shelf(r:Router,title:String,items:List<Json>,wide:Boolean=false,section:String=""){
    if(items.isEmpty())return
    Column(verticalArrangement=Arrangement.spacedBy(8.dp)){
        Row(Modifier.padding(horizontal=Inset),verticalAlignment=Alignment.CenterVertically){
            Box(Modifier.weight(1f)){Heading(title)}
            if(wide){
                if(tv)Text("菜单键查看更多",fontSize=12.sp,color=Gray,modifier=Modifier.padding(end=14.dp))
                if(!tv)Text("全部续播  ›",Modifier.clickable{r.go(Page("resume","继续观看"))}.padding(vertical=5.dp),color=Gray,fontSize=13.sp)
            }
        }
        val available=LocalConfiguration.current.screenWidthDp.dp-(if(currentPad!=PadLayout.Compact)76.dp else 0.dp)-Inset*2
        val count=if(wide)when{available>=850.dp->5;available>=680.dp->4;available>=500.dp->3;else->2}
            else (available/(if(tv || pad)133.dp else 116.dp)).toInt().coerceIn(3,9)
        val width=if(tv && !wide)145.dp else (available+14.dp)/count-6.dp
        if(tv)TvRow(items,width,router=r,section=section,more=if(wide)({r.go(Page("resume","继续观看"))}) else null){item,m->
            CardItem(r,item,wide,if(wide && item===items.first())m.focusRequester(r.resumeFirst) else m,history=wide,section=section,order=items.indexOf(item))
        }
        else Box(Modifier.fillMaxWidth().padding(horizontal=Inset-4.dp).clip(androidx.compose.ui.graphics.RectangleShape)){
            LazyRow(horizontalArrangement=Arrangement.spacedBy(6.dp)){
                itemsIndexed(items,key={index,item->"$index-"+item.s("Id")},contentType={_,_->"card"}){_,it->CardItem(r,it,wide,Modifier.width(width),history=wide)}
            }
        }
    }
}
@Composable internal fun LibraryTile(r:Router,lib:Json,modifier:Modifier=Modifier){
    Box(modifier.fillMaxWidth().aspectRatio(16/9f).action{r.rememberCard("libraries",lib.s("Id"),0);r.go(Page("library",lib.s("Name"),lib.s("Id")))}){
        Poster(lib,true,modifier=Modifier.matchParentSize())
        Box(Modifier.matchParentSize().background(Brush.verticalGradient(listOf(Color.Transparent,Color.Black.copy(.84f)))))
        Text(lib.s("Name"),Modifier.align(Alignment.BottomStart).padding(horizontal=12.dp,vertical=8.dp),fontSize=15.sp,color=Color.White,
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
                    Api.forgetPosition(id)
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
    RemoteAlertDialog(initialFocus=false,onDismissRequest={if(!busy)close()},title={Heading(item.display())},text={
        val view=remember{FocusRequester()}
        if(tv)LaunchedEffect(view){
            withFrameNanos{}
            runCatching{view.requestFocus()}
        }
        Column(verticalArrangement=Arrangement.spacedBy(10.dp)){
            Pill("查看详情",modifier=Modifier.focusRequester(view)){if(!busy){if(tv)r.returnToResume=id;close();r.open(item)}}
            Pill("从继续观看移除"){update(false)}
            Pill("标记已看"){update(true)}
            Hint("移除后再播放会从头开始，观看历史仍会保留。")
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
// Keep the feed with the scroll state while a detail covers it. The first layout
// needs real rows, and their keys let Compose follow a shelf if a row is inserted.
private class HomeFeed(val scroll:LazyListState){
    val latest=mutableStateOf(emptyList<Json>())
    val sections=mutableStateOf(json())
    val shelves=mutableStateMapOf<String,List<Json>>()
}

@Composable private fun Home(r:Router,feed:HomeFeed,overlay:(Boolean)->Unit){
    var list by feed.latest
    var sections by feed.sections
    val homePrefs=sections.obj("Home")
    val libs=remember(sections){sections.list("Items")}
    val resume=Api.resumeRows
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
            val result=Api.browse("home-resume",refresh=true).list("Items")
            if(owner==Api.login){
                Api.resumeRows=Api.playback.resume(owner,result).take(8)
            }
        }catch(e:Exception){
            if(e is CancellationException)throw e
            if(owner==Api.login){
                if(e.explain().contains("登录") || e.explain().contains("401") || e.explain().contains("403")){
                    Api.resumeRows=emptyList()
                }
                resumeError=if(Api.resumeRows.isEmpty())"继续观看加载失败" else "继续观看更新失败，显示上次记录"
            }
        }
    }
    var error by remember {mutableStateOf("")}
    var loading by remember {mutableStateOf(true)}
    val shelves=feed.shelves
    val fetched=remember(r.refresh){mutableSetOf<String>()}
    LaunchedEffect(r.refresh){
        error=""
        launch{runCatching{
            val view=Api.call("home-sections")
            ensureActive()
            sections=view
            shelves.keys.retainAll(view.list("Items").take(14).map{it.s("Id")}.toSet())
        }}

        launch{if(list.isEmpty())runCatching{val last=Api.call("preview").list("Items");if(list.isEmpty())list=last}}
        runCatching{list=Api.browse("latest").list("Items")}.onFailure{error=it.explain()}
        loading=false
    }
    val visibleResume=if(homePrefs.b("NoResume"))emptyList() else resume
    val tracked=showsForHome(r.following.list("Items"),visibleResume)
    if(tv){
        TvHome(r,list,visibleResume,tracked,libs,loading,error,if(homePrefs.b("NoResume"))"" else resumeError,overlay,!homePrefs.b("NoBanner")){retry++}
        return
    }
    val banners=if(homePrefs.b("NoBanner"))emptyList() else list
    LazyColumn(Modifier.fillMaxSize(),state=feed.scroll,verticalArrangement=Arrangement.spacedBy(18.dp),contentPadding=PaddingValues(bottom=22.dp)){
        if(banners.isEmpty())item("tools"){HomeTools(r)}
        if(loading && list.isEmpty())item{Box(Modifier.padding(Inset)){CircularProgressIndicator()}}
        if(error.isNotEmpty())item{Column(Modifier.padding(horizontal=Inset)){Notice(error);Pill("重试"){r.refresh++}}}
        if(banners.isNotEmpty())item(key="hero"){HomeBanner(r,banners)}
        if(resumeError.isNotBlank())item("resumeError"){ResumeError(resumeError,{retry++})}
        if(visibleResume.isNotEmpty())item(key="resume"){Shelf(r,"继续观看",visibleResume,true)}
        if(tracked.isNotEmpty())item(key="following"){FollowingShelf(r,tracked)}
        if(list.isNotEmpty())item(key="latest"){Shelf(r,"最近添加",list)}
        if(libs.isNotEmpty())item(key="libraries"){
            LazyRow(contentPadding=PaddingValues(horizontal=Inset),horizontalArrangement=Arrangement.spacedBy(12.dp)){
                items(libs){lib->LibraryTile(r,lib,Modifier.width(if(tv || pad)212.dp else 164.dp))}
            }
        }
        items(libs.take(14),key={"lib-"+it.s("Id")},contentType={"shelf"}){lib->
            val id=lib.s("Id")
            val rows=shelves[id]
            LaunchedEffect(id,r.refresh){
                if(id in fetched)return@LaunchedEffect
                val page=runCatching{Api.browse("shelf",id).list("Items")}.getOrElse{shelves[id].orEmpty()}
                ensureActive()
                shelves[id]=page
                fetched.add(id)
            }
            if(rows!=null)Shelf(r,lib.s("Name")+" · 最近添加",rows)
            else {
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

@Composable private fun LibraryBrowser(r:Router){
    var libraries by remember{mutableStateOf<List<Json>?>(null)}
    var selected by rememberSaveable{mutableStateOf("")}
    var error by remember{mutableStateOf("")}
    LaunchedEffect(r.refresh){
        error=""
        try{libraries=Api.browse("views").list("Items")}
        catch(e:CancellationException){throw e}
        catch(e:Exception){error=e.explain()}
    }
    Column(Modifier.fillMaxSize()){
        if(!tv)Row(Modifier.fillMaxWidth().padding(start=Inset,end=Inset),verticalAlignment=Alignment.CenterVertically,
            horizontalArrangement=Arrangement.SpaceBetween){
            Heading("媒体库")
            IconButton(onClick={r.go(Page("search","搜索"))}){Icon(Icons.Default.Search,"搜索")}
        }
        val rows=libraries
        if(error.isNotEmpty())Row(Modifier.padding(Inset)){Notice(error);Pill("重试"){r.refresh++}}
        else if(rows==null)LinearProgressIndicator(Modifier.fillMaxWidth())
        else if(rows.isEmpty())Box(Modifier.padding(Inset)){Hint("暂无可用媒体库")}
        if(rows.isNullOrEmpty())return@Column
        val active=rows.firstOrNull{it.s("Id")==selected}?:rows.first()
        LazyRow(contentPadding=PaddingValues(horizontal=Inset,vertical=8.dp),horizontalArrangement=Arrangement.spacedBy(12.dp)){
            items(rows){lib->
                val on=active===lib
                val shape=RoundedCornerShape(12.dp)
                Box(Modifier.size(if(tv || pad)207.dp else 118.dp,if(tv || pad)85.dp else 79.dp)
                    .then(if(on)Modifier.border(2.dp,Lime,shape)else Modifier)
                    .action(shape=shape){selected=lib.s("Id")}){
                    Poster(lib,true,modifier=Modifier.matchParentSize())
                    Box(Modifier.matchParentSize().background(Brush.horizontalGradient(listOf(Color(0xe0090b0c),Color(0x44090b0c)))))
                    Text(lib.s("Name"),Modifier.align(Alignment.CenterStart).padding(horizontal=14.dp),maxLines=2,overflow=TextOverflow.Ellipsis,
                        color=if(on)Neon else Color.White,fontSize=16.sp,fontWeight=FontWeight.Bold)
                }
            }
        }
        Row(Modifier.padding(start=Inset,top=10.dp,end=Inset),verticalAlignment=Alignment.CenterVertically){
            Heading(active.s("Name"))
        }
        key(active.s("Id")){Grid(r,Page("library",active.s("Name"),active.s("Id")))}
    }
}

@Composable private fun Grid(r:Router,p:Page){
    val batch=if(p.kind=="resume")20 else 24
    var query by rememberSaveable{mutableStateOf(if(p.kind=="search")p.id else "")}
    var term by rememberSaveable{mutableStateOf(query)}
    var offset by rememberSaveable{mutableIntStateOf(0)}
    val search=p.kind=="search"
    val scope=rememberCoroutineScope()
    var recent by remember{mutableStateOf(emptyList<String>())}
    var filter by remember{mutableStateOf("")}
    var filterReady by remember{mutableStateOf(p.kind!="library")}
    var showFilter by remember{mutableStateOf(false)}
    var allScope by rememberSaveable {mutableStateOf(false)}
    var allTerm by rememberSaveable{mutableStateOf("")}
    var multiple by remember {mutableStateOf(false)}
    var pick by remember{mutableStateOf<Json?>(null)}
    LaunchedEffect(search,r.login){if(search)multiple=runCatching{Api.call("profiles").list("Profiles").any{it.s("ID")!=Api.profile}}.getOrDefault(false)}
    LaunchedEffect(p.kind,p.id){
        if(search || !filterReady){
            val options=runCatching{Api.call("display","ID" to p.id)}.getOrNull()
            recent=options?.optJSONArray("Recent").strings()
            filter=options?.s("Filter").orEmpty()
            filterReady=true
        }
    }
    fun rememberTerm(value:String,remove:Boolean=false){
        scope.launch{runCatching{
            recent=Api.call("display","Kind" to if(remove)"remove" else "remember","Text" to value).optJSONArray("Recent").strings()
        }}
    }
    pick?.let{SourcePicker(it){pick=null}}
    // A new query or offset must never reuse the old page's clickable cards.
    var data by remember(term,offset,filter){mutableStateOf(emptyList<Json>())}
    var end by remember(term,offset,filter){mutableStateOf(false)}
    var busy by remember(term,offset,filter){mutableStateOf(!search || term.isNotBlank())}
    var error by remember(term,offset,filter){mutableStateOf("")}
    LaunchedEffect(term,offset,r.refresh,filter,filterReady,allTerm){
        if(allTerm.isNotEmpty())return@LaunchedEffect
        if(!filterReady)return@LaunchedEffect
        if(search && term.isBlank())return@LaunchedEffect
        busy=true;error=""
        try{
            val res=Api.browse(p.kind,p.id,p.series,if(p.kind=="library")filter else p.browseText(term),offset,refresh=p.kind=="resume")
            val rows=res.list("Items")
            val total=res.n("TotalRecordCount")
            data=if(p.kind=="resume")Api.playback.resume(r.login,rows,firstPage=offset==0)else rows
            end=rows.isEmpty() || (total>0 && offset+rows.size>=total) || (total==0L && rows.size<batch) || p.kind=="views"
        }catch(e:CancellationException){throw e}
        catch(e:Exception){error=e.explain()}
        busy=false
    }
    Column(Modifier.fillMaxSize().padding(horizontal=Inset-4.dp)){
        if(p.kind=="person")Row(Modifier.fillMaxWidth().padding(horizontal=4.dp,vertical=12.dp)
            .background(Brush.horizontalGradient(listOf(Selection,Panel)),Shape).padding(13.dp),
            horizontalArrangement=Arrangement.spacedBy(14.dp),verticalAlignment=Alignment.CenterVertically){
            Pill("返回"){r.back()}
            p.preview?.let { Poster(it,modifier=Modifier.size(if(tv || pad)88.dp else 66.dp).clip(CircleShape)) }
            Column(Modifier.weight(1f),verticalArrangement=Arrangement.spacedBy(5.dp)){
                Heading(p.name)
                Hint("参演作品")
            }
        }
        if(search)Row(verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(9.dp)){
            if(multiple)Pill(if(allScope)"全部来源" else "当前服",allScope){allScope=!allScope;offset=0;term=query.trim();allTerm=if(allScope)term else "";error=""}
            fun find(text:String){
                offset=0;term=text.trim();allTerm=if(allScope)term else ""
                if(term.isNotEmpty())rememberTerm(term)
                r.refresh++
            }
            Field("搜索片名",query,Modifier.weight(1f),submit=::find){query=it}
            Lead("搜索"){find(query)}
        }
        if(search && allTerm.isNotBlank()){
            key(allTerm,r.refresh){AcrossServers(r,allTerm)}
            return@Column
        }
        if(search && recent.isNotEmpty() && term.isEmpty())Strip{
            Pill("清空历史"){rememberTerm("",true)}
            recent.forEach{label->Pill(label){query=label;term=label;allTerm=if(allScope)label else "";offset=0};Pill("×"){rememberTerm(label,true)}}
        }
        if(p.kind=="library" && filterReady){
            Strip{
                Pill("排序与筛选",filter.isNotBlank()){showFilter=true}
                Hint(filterLabels(filter).joinToString(" · "))
            }
            if(showFilter)LibraryFilter(filter,{showFilter=false}){raw->
                scope.launch{
                    try{
                        Api.call("display","Kind" to "set-filter","ID" to p.id,"Text" to raw)
                        offset=0;filter=raw;showFilter=false
                    }catch(e:Exception){showFilter=false;error=e.explain()}
                }
            }
        }
        Notice(error)
        if(busy)LinearProgressIndicator(Modifier.fillMaxWidth().padding(vertical=10.dp))
        if(error.isNotEmpty())Pill("重试"){r.refresh++}
        if(!busy && error.isBlank() && data.isEmpty() && (!search || term.isNotBlank())){
            Hint(if(p.kind=="person")"当前媒体库暂无该演职人员的作品" else "暂无内容")
        }
        val wide=p.kind in listOf("views","season","resume")
        key(offset,term,filter){
            LazyVerticalGrid(if(!wide && !tv && currentPad==PadLayout.Compact && LocalConfiguration.current.screenWidthDp<500)GridCells.Fixed(3) else GridCells.Adaptive(if(wide)if(tv || pad)198.dp else 150.dp else if(tv || pad)125.dp else 105.dp),
                contentPadding=PaddingValues(vertical=12.dp),verticalArrangement=Arrangement.spacedBy(12.dp),horizontalArrangement=Arrangement.spacedBy(5.dp)){
                itemsIndexed(data,key={index,item->"$index-"+item.s("Id")},contentType={_,_->"entry"}){_,it->
                    if(p.kind=="views")LibraryTile(r,it,Modifier.padding(4.dp))
                    else if(search && it.s("Type")=="Movie")Column{
                        CardItem(r,it,wide)
                        Text("选版本  ›",Modifier.action{pick=it}.padding(11.dp,6.dp),fontSize=13.sp,color=Lime)
                    }else CardItem(r,it,wide,history=p.kind=="resume")
                }
                if(!busy && (offset>0 || (!end && data.isNotEmpty())))item(span={GridItemSpan(maxLineSpan)}){
                    Strip{if(offset>0)Pill("上一页"){offset=maxOf(0,offset-batch)}
                        Text("第 ${offset/batch+1} 页")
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
    var anchor by remember(p.id){mutableStateOf(p.chosen?:savedAnchor?.let{Json(it)})}
    var seasonId by rememberSaveable{mutableStateOf("")}
    var selectedId by rememberSaveable{mutableStateOf("")}
    var favorite by remember{mutableStateOf(false)}
    var sending by remember{mutableStateOf(false)}
    var full by remember{mutableStateOf(false)}
    val context=LocalContext.current
    val scope=rememberCoroutineScope()
    // The player can advance without navigating the series screen. Only
    // follow stops made while this detail was open, never an older selection.
    val last=Api.playback.latest(r.login)
    var seen by rememberSaveable(p.nonce){mutableLongStateOf(last?.at?:-1L)}
    LaunchedEffect(last){
        if(last==null || last.at<=seen)return@LaunchedEffect
        seen=last.at
        if(!isSeries || last.ticks<=0 || last.item.s("SeriesId")!=p.id || last.id.startsWith("lp~"))return@LaunchedEffect
        if(last.id==(p.chosen?.s("Id")?:selectedId))return@LaunchedEffect
        r.chooseEpisode(last.item)
        selectedId=last.id
        anchor=last.item
        savedAnchor=last.item.toString()
        seasonId=last.item.s("SeasonId").ifBlank{episodeSeason(seasons,last.item)}
    }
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
                Api.playback.resume(r.login,Api.browse("resume",refresh=true).list("Items"))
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
    if(full)RemoteAlertDialog(initialFocus=false,onDismissRequest={full=false},title={Heading(p.name)},text={
        Text((d?:p.preview)?.s("Overview").orEmpty(),Modifier.heightIn(max=360.dp).verticalScroll(rememberScrollState()).onPreviewKeyEvent{
            if(tv && it.key in listOf(Key.DirectionCenter,Key.Enter,Key.NumPadEnter)){
                if(it.type==KeyEventType.KeyUp)full=false
                true
            }else false
        }.focusable(),lineHeight=23.sp)
    },confirmButton={
        val close=remember{FocusRequester()}
        LaunchedEffect(Unit){if(tv){withFrameNanos{};runCatching{close.requestFocus()}}}
        Pill("关闭",modifier=Modifier.focusRequester(close)){full=false}
    })
    // Show the tapped card immediately. Only resolved details can enable
    // playback and favorite actions or supply a version and track list.
    val item=d?.let{rememberPlayback(it)}?:p.preview
    if(item==null || (d==null && err.isNotBlank())){Column(Modifier.padding(Inset)){if(err.isNotBlank()){Notice(err);Pill("重试"){r.refresh++}}else CircularProgressIndicator()};return}
    val feed=if(isSeries && seasonsReady)rememberFeed(p.id,seasonId,anchor=anchor) else null
    val season=seasons.firstOrNull{it.s("Id")==seasonId}
    val selected=if(isSeries) p.chosen?.s("Id")?:selectedId.ifBlank {
        val rows=feed?.rows.orEmpty()
        (rows.firstOrNull{homeResumeTicks(it)>0}
            ?:rows.firstOrNull{!it.obj("UserData").b("Played")}?:rows.firstOrNull())?.s("Id").orEmpty()
    } else p.id
    val draft=remember(p.id,Api.login){json()}
    val selectedEpisode by produceState<Json?>(null,selected,r.refresh){
        value=value?.takeIf{it.s("Id")==selected}
        if(isSeries && selected.isNotBlank()){
            try{value=Api.detail(selected,draft)}
            catch(e:CancellationException){throw e}
            catch(e:Exception){err=e.explain()}
        }
    }
    val raw=if(d==null)null else if(isSeries)selectedEpisode?.takeIf{it.s("Id")==selected}?.let{rememberPlayback(it)} else item
    val updated=remember(p.id,Api.login,r.refresh){mutableStateMapOf<String,Boolean>()}
    val playable=remember(raw,updated[selected]){updated[selected]?.let{raw?.afterWatch(it)}?:raw}
    val seriesKey=if(isSeries)p.id else item.s("SeriesId")
    var reveal by remember(selected){mutableStateOf(false)}
    val protect=r.followed(seriesKey)!=null && !r.following.b("ShowSpoilers")
    val masked=protect && !reveal && playable?.obj("UserData")?.b("Played")!=true
    val versions=rememberEditions(playable,selected)
    SideEffect{
        if(isSeries && playable!=null && versions.current!=null){
            draft.put("Series",p.id).put("Previous",versions.current).put("Audio",versions.audio).put("Subtitle",versions.subtitle)
        }
    }
    var picker by remember(selected){mutableStateOf(false)}
    if(picker&&playable!=null)SourcePicker(playable,versions.current?.s("Id").orEmpty()){picker=false}
    var batchStart by remember(seriesKey,r.login){mutableStateOf<Json?>(null)}
    var through by remember(seriesKey,r.login){mutableStateOf(false)}
    batchStart?.let{start->
        WatchBatchDialog(r,seriesKey,start,through,{batchStart=null}){ids,nextEpisode->
            ids.forEach{updated[it]=true}
            feed?.rows=feed.rows.map{row->if(row.s("Id") in ids)row.afterWatch(true) else row}
            if(isSeries && nextEpisode!=null){
                r.chooseEpisode(null)
                anchor=nextEpisode
                savedAnchor=nextEpisode.toString()
                selectedId=nextEpisode.s("Id")
                seasonId=episodeSeason(seasons,nextEpisode)
            }
            r.refresh++
        }
    }
    var pendingWatch by remember{mutableStateOf("")}
    var watchNote by remember(selected,r.refresh){mutableStateOf("")}
    fun watch(mark:Boolean,undo:Boolean=false){
        val target=playable?.s("Id")?:return
        if(pendingWatch.isNotBlank())return
        val owner=Api.login
        pendingWatch=target
        watchNote=""
        scope.launch{
            try{
                Api.call(if(undo)"mark-unplayed" else if(mark)"mark-played" else "hide-resume","ID" to target,"LoginID" to owner)
                if(Api.login==owner){
                    // A change to the row used for automatic selection must not
                    // switch the detail action to a different episode.
                    if(isSeries && selected==target && selectedId.isBlank())selectedId=target
                    updated[target]=mark
                    Api.resumeRows=Api.resumeRows.filterNot{it.s("Id")==target}
                    Api.forgetPosition(target)
                    feed?.rows=feed.rows.map{row->if(row.s("Id")==target)row.afterWatch(mark) else row}
                    watchNote=if(undo)"已标记为未看" else if(mark)"已标记为看过" else "已移出继续观看"
                    if(undo)r.refresh++
                    if(seriesKey.isNotEmpty())r.track("list")
                }
            }catch(e:CancellationException){throw e}
            catch(e:Exception){watchNote="更新失败，"+e.explain()}
            finally{pendingWatch=""}
        }
    }
    val editions=versions.sources
    val coverage by produceState(emptyList<Json>(),playable,selected,r.refresh){
        value=emptyList()
        if(playable!=null && editions.isNotEmpty()){
            delay(220)
            value=runCatching{Api.call("coverage","ID" to selected,"Text" to (playable.optJSONArray("MediaSources")?.toString()?:"[]")).list("Items")}.getOrDefault(emptyList())
        }
    }
    val clarity=versions.current?.qualityBadge().orEmpty()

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
            Icon(if(favorite)Icons.Default.Favorite else Icons.Default.FavoriteBorder,if(favorite)"取消收藏" else "收藏",tint=if(favorite)Neon else Color.White)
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
    @Composable fun Actions(){
        Column(Modifier.fillMaxWidth().padding(horizontal=Inset),verticalArrangement=Arrangement.spacedBy(12.dp)){
            if(playable!=null){
                if(isSeries)Hint(listOf(playable.episodeCode(),if(masked)"防剧透" else playable.episodeTitle()).filter{it.isNotEmpty()}.joinToString(" · "))
                val all:(()->Unit)?=if(!isSeries && item.s("Type")=="Episode" && item.s("SeriesId").isNotBlank())({
                    r.go(Page("series",item.s("SeriesName"),item.s("SeriesId"),item.s("SeriesId"),anchor=item))
                }) else null
                PlayOptions(playable,versions,all,watch={
                    TrackButton(r,seriesKey)
                    Pill("选版本"){picker=true}
                    if(pendingWatch==selected)Hint("更新中…")
                    else{
                        if(playable.obj("UserData").b("Played"))Pill("✓ 已看 · 标为未看"){watch(false,true)}
                        else Pill("标记已看"){watch(true)}
                        if(!playable.obj("UserData").b("HideFromResume") && (Api.resumeRows.any{it.s("Id")==selected} ||
                            homeResumeTicks(playable)>0))Pill("移除继续播放"){watch(false)}
                    }
                }){if(tv || layout!=PadLayout.Compact)FavoriteButton()}
                if(seriesKey.isNotBlank() && !seriesKey.startsWith("lp~"))Strip{
                    if(r.followed(seriesKey)!=null)SpoilerSwitch(r)
                    if(masked)Pill("仅看本集"){reveal=true}
                    if(playable.n("IndexNumber")>0 && playable.n("ParentIndexNumber")>0)
                        Pill("看到这里"){if(pendingWatch.isBlank()){through=true;batchStart=playable}}
                    Pill("批量已看"){if(pendingWatch.isBlank()){through=false;batchStart=playable}}
                }
                if(!tv && TVRemote.link!=null && !playable.s("Id").startsWith("lp~"))Strip{
                    Pill("电视播放"){TVRemote.send("play",playable.s("Id"),homeResumeTicks(playable),playable.s("SeriesName").ifBlank{playable.s("Name")});r.go(Page("remote","电视遥控"))}
                }
                Hint(watchNote)
            }else {
                TrackButton(r,seriesKey)
                if(err.isEmpty() && (d==null || !seasonsReady || feed?.finished==false || selected.isNotBlank()))LinearProgressIndicator(Modifier.fillMaxWidth())
                if(tv || layout!=PadLayout.Compact)FavoriteButton()
            }
            if(err.isNotEmpty())Pill("重试"){r.refresh++}
            Notice(err)
            if((!masked || isSeries) && item.s("Overview").isNotBlank())Text(item.s("Overview"),Modifier.fillMaxWidth().action(color=Color.Transparent){full=true}.padding(vertical=5.dp,horizontal=3.dp),
                fontSize=15.sp,lineHeight=23.sp,color=Gray,maxLines=3,overflow=TextOverflow.Ellipsis)
        }
    }
    @Composable fun DetailArt(){
        val portrait=!tv && !split && layout==PadLayout.Compact
        Box(Modifier.fillMaxWidth().heightIn(min=when{portrait->270.dp;split->330.dp;tv->282.dp;else->235.dp})){
            val row=if(isSeries)feed?.rows?.firstOrNull{it.s("Id")==selected} else p.preview
            val photo=when{
                isSeries && (p.chosen!=null || selectedId.isNotBlank())->selectedEpisode?.takeIf{it.s("Id")==selected}
                    ?:row?:anchor?.takeIf{it.s("Id")==selected}?:json("Id" to selected)
                !isSeries && (item.s("Type")=="Episode" || p.preview?.s("Type")=="Episode")->item
                else->null
            }
            if(!masked)Backdrop(item,portrait || split,Modifier.matchParentSize(),photo,row)
            else if(isSeries)Backdrop(item,portrait || split,Modifier.matchParentSize(),null,null)
            Box(Modifier.padding(start=Inset,top=12.dp)){
                if(tv)Pill("返回"){r.back()} else OverlayIcon(Icons.AutoMirrored.Filled.ArrowBack,"返回"){r.back()}
            }
            Column(Modifier.align(Alignment.BottomStart).fillMaxWidth(if(tv).65f else 1f)
                .padding(start=Inset,end=Inset,top=70.dp,bottom=34.dp)){
                Row(verticalAlignment=Alignment.Bottom){
                    Box(Modifier.weight(1f)){Column{TitleArt(item,large=tv || split)}}
                    if(!tv && !split && layout==PadLayout.Compact)CompositionLocalProvider(LocalContentColor provides Color.White){FavoriteButton()}
                }
                Row(Modifier.padding(top=6.dp),verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(10.dp)){
                    Text(item.metadata(),Modifier.weight(1f,fill=false),fontSize=13.sp,color=Color.White,maxLines=2,overflow=TextOverflow.Ellipsis)
                    if(clarity.isNotEmpty())Text(clarity,Modifier.border(1.dp,Color.White.copy(.46f),RoundedCornerShape(5.dp))
                        .padding(horizontal=7.dp,vertical=2.dp),color=Color.White,fontSize=12.sp,fontWeight=FontWeight.Medium)
                }
            }
        }
    }
    val sticky by remember(listState){derivedStateOf{listState.firstVisibleItemIndex>1}}
    Box(Modifier.fillMaxSize()){
    Row(Modifier.fillMaxSize()){
        if(split)Column(Modifier.weight(1.35f).fillMaxHeight().verticalScroll(rememberScrollState()).padding(bottom=24.dp),
            verticalArrangement=Arrangement.spacedBy(12.dp)){
            DetailArt()
            Actions()
        }
        LazyColumn(Modifier.weight(1f).fillMaxHeight(),state=listState,contentPadding=PaddingValues(top=if(split)20.dp else 0.dp,bottom=if(!tv && !split)96.dp else 28.dp),verticalArrangement=Arrangement.spacedBy(15.dp)){
            if(!split){
                item(key="header"){DetailArt()}
                item(key="options"){Actions()}
            }
            if(isSeries && seasons.isNotEmpty())item(key="seasons"){
                val seasonScroll=rememberLazyListState()
                LaunchedEffect(seasonId){seasonScroll.scrollToItem(seasons.indexOfFirst{it.s("Id")==seasonId}.coerceAtLeast(0))}
                LazyRow(state=seasonScroll,contentPadding=PaddingValues(horizontal=Inset),horizontalArrangement=Arrangement.spacedBy(8.dp)){
                    items(seasons){s->Pill(s.s("Name"),s.s("Id")==seasonId){
                        if(seasonId!=s.s("Id")){
                            r.chooseEpisode(null)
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
                CompositionLocalProvider(ProtectEpisodes provides protect,RevealedEpisode provides (if(reveal)selected else "")){
                EpisodeShelf(r,feed,selected,season?.s("Name")?:p.name){ep->
                    if(selected==ep.s("Id"))r.open(ep)
                    else {r.chooseEpisode(ep);selectedId=ep.s("Id");savedAnchor=ep.toString();err=""}
                }
                }
            }
            if(cast.isNotEmpty())item(key="cast"){Shelf(r,"演职人员",cast)}
            if(similar.isNotEmpty())item(key="similar"){Shelf(r,"更多类似",similar)}
            if(playable!=null && editions.isNotEmpty()){
                item(key="edition-heading"){Box(Modifier.padding(horizontal=Inset)){Heading("视频信息")}}
                itemsIndexed(editions,key={i,_->"version-$selected-$i"}){i,source->
                    EditionCard(source,i,playable.n("RunTimeTicks"),versions,coverage.find{it.s("ID")==source.s("Id")})
                }
            }
        }
    }

    if(sticky && !tv && !split && playable!=null && versions.current!=null){
        val src=versions.current
        Row(Modifier.align(Alignment.BottomCenter).fillMaxWidth().background(Panel).padding(horizontal=Inset,vertical=9.dp),
            verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(12.dp)){
            Text(listOf(playable.episodeCode(),clarity.ifBlank{src.s("Name")}).filter{it.isNotBlank()}.joinToString(" · ").ifBlank{"版本与字幕"}+"  ↑",
                Modifier.weight(1f).clickable{scope.launch{listState.animateScrollToItem(1)}}.padding(vertical=12.dp),maxLines=1,overflow=TextOverflow.Ellipsis)
            val at=homeResumeTicks(playable)
            Lead(playLabel(at)){
                startPlayback(context,playable,src.s("Id"),at,versions.audio,versions.subtitle)
            }
        }
    }
    }
}
