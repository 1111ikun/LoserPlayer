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
import androidx.compose.ui.focus.*
import androidx.compose.ui.graphics.*
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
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
    val focus = LocalFocusManager.current
    val input = if (tv) modifier.onPreviewKeyEvent { event ->
        val direction = when (event.key) {
            Key.DirectionDown -> FocusDirection.Down
            Key.DirectionUp -> FocusDirection.Up
            else -> null
        }
        if (direction != null && event.type == KeyEventType.KeyDown) focus.moveFocus(direction) else false
    } else modifier
    OutlinedTextField(value=value,onValueChange=change,label={ Text(label,maxLines=1,overflow=TextOverflow.Ellipsis) },
        shape=Shape,singleLine=true,modifier=input,visualTransformation=if(secret)PasswordVisualTransformation() else VisualTransformation.None,
        keyboardOptions=KeyboardOptions(keyboardType=when{secret->KeyboardType.Password;numeric->KeyboardType.Decimal;else->KeyboardType.Text}))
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

internal data class Page(val kind:String,val name:String="",val id:String="",val series:String="",val nonce:Long=System.nanoTime(),val desc:Boolean=false)
internal class Router{
    var login by mutableLongStateOf(Api.login)
    var refresh by mutableIntStateOf(0)
    val history=mutableStateListOf<Page>()
    val page get()=history.lastOrNull()?:Page("home","首页",nonce=0)
    fun go(p:Page){history.add(p)}
    fun back(){if(history.isNotEmpty())history.removeAt(history.lastIndex)}
    fun open(it:Json){
        val id=it.s("Id")
        if(id.isEmpty())return
        go(when(it.s("Type")){
            "CollectionFolder","UserView","Folder"->Page("library",it.s("Name"),id)
            "Series"->Page("series",it.s("Name"),id,id)
            "Season"->Page("season",it.s("Name"),id,it.s("SeriesId").ifBlank{page.series})
            "Person"->Page("person",it.s("Name"),id)
            else->Page("detail",it.display(),id)
        })
    }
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
    val scope=rememberCoroutineScope()
    BackHandler(r.history.isNotEmpty()){r.back()}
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
                    Box(Modifier.weight(1f)){Heading(p.name)}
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
        Icon(Icons.Default.PlayArrow,null,Modifier.size(30.dp),tint=Gray.copy(alpha=.45f))
    }
}
@Composable private fun CardItem(r:Router,item:Json,wide:Boolean=false,modifier:Modifier=Modifier){
    var focus by remember{mutableStateOf(false)}
    if(focus && tv && item.s("Type") in listOf("Movie","Episode"))LaunchedEffect(item){
        delay(420);runCatching{Api.call("warm-detail","ID" to item.s("Id"))}
    }
    Column(modifier.onFocusChanged{focus=it.hasFocus}.action(color=Color.Transparent){r.open(item)}.padding(4.dp)){
        Box {
            Poster(item,wide,modifier=Modifier.fillMaxWidth().aspectRatio(if(wide)1.78f else .68f).clip(RoundedCornerShape(11.dp)))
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
        Text(if(episode)label.ifBlank{item.episodeTitle().ifBlank{"电视剧"}} else item.s("Name"),Modifier.padding(top=7.dp),maxLines=1,fontWeight=FontWeight.Medium,fontSize=14.sp,overflow=TextOverflow.Ellipsis)
        val hint=remember(item){when(item.s("Type")){
            "Episode"->listOf(item.episodeCode(),item.episodeTitle()).filter{it.isNotBlank()}.joinToString("  ·  ")
            "Person"->item.s("Role")
            else->listOfNotNull(item.n("ProductionYear").takeIf{it>0}?.toString(),item.optDouble("CommunityRating",0.0).takeIf{it>0}?.let{"★ %.1f".format(it)}).joinToString("   ")
        }}
        if(hint.isNotBlank())Text(hint,fontSize=12.sp,color=Gray,maxLines=1,overflow=TextOverflow.Ellipsis)
    }
}
@Composable private fun Shelf(r:Router,title:String,items:List<Json>,wide:Boolean=false){
    if(items.isEmpty())return
    Column(verticalArrangement=Arrangement.spacedBy(8.dp)){
        Box(Modifier.padding(horizontal=Inset)){Heading(title)}
        LazyRow(contentPadding=PaddingValues(horizontal=Inset-4.dp),horizontalArrangement=Arrangement.spacedBy(6.dp)){
            itemsIndexed(items,key={index,item->"$index-"+item.s("Id")},contentType={_,_->"card"}){_,it->CardItem(r,it,wide,Modifier.width(if(wide)if(tv || pad)222.dp else 187.dp else if(tv || pad)145.dp else 120.dp))}
        }
    }
}
@Composable private fun LibraryTile(r:Router,lib:Json,modifier:Modifier=Modifier){
    Box(modifier.fillMaxWidth().aspectRatio(16/9f).action{r.go(Page("library",lib.s("Name"),lib.s("Id")))}){
        Poster(lib,true,modifier=Modifier.matchParentSize())
        Box(Modifier.matchParentSize().background(Brush.verticalGradient(listOf(Color.Transparent,Color.Transparent,Bg.copy(alpha=.93f)))))
        Text(lib.s("Name"),Modifier.align(Alignment.BottomStart).padding(horizontal=12.dp,vertical=8.dp),fontSize=15.sp,
            fontWeight=FontWeight.SemiBold,maxLines=1,overflow=TextOverflow.Ellipsis)
    }
}
@Composable private fun Home(r:Router){
    var list by remember {mutableStateOf(emptyList<Json>())}
    var resume by remember {mutableStateOf(emptyList<Json>())}
    var libs by remember {mutableStateOf(emptyList<Json>())}
    var error by remember {mutableStateOf("")}
    var loading by remember {mutableStateOf(true)}
    val shelves=remember(r.refresh){mutableStateMapOf<String,List<Json>>()}
    LaunchedEffect(r.refresh){
        error=""
        launch{runCatching{libs=Api.browse("views").list("Items")}}
        launch{runCatching{resume=Api.browse("home-resume").list("Items")}}
        launch{if(list.isEmpty())runCatching{val last=Api.call("preview").list("Items");if(list.isEmpty())list=last}}
        runCatching{list=Api.browse("latest").list("Items")}.onFailure{error=it.explain()}
        loading=false
    }
    // Warm only the next visible TV row once the foreground art has had
    // priority. Do not spawn all the per-library requests on the first frame.
    if(tv)LaunchedEffect(list,libs){
        delay(350)
        val next=list.take(6).map{it to false}+libs.take(4).map{it to true}
        for((item,wide) in next){
            ensureActive()
            runCatching{Api.poster(item,wide)}
        }
    }
    val banners=remember(list){list.take(6)}
    val rail=currentPad!=PadLayout.Compact
    LazyColumn(Modifier.fillMaxSize(),verticalArrangement=Arrangement.spacedBy(18.dp),contentPadding=PaddingValues(bottom=22.dp)){
        if(!tv && !rail)item{Box(Modifier.padding(start=Inset,top=10.dp)){Brand()}}
        if(loading && list.isEmpty())item{Box(Modifier.padding(Inset)){CircularProgressIndicator()}}
        if(error.isNotEmpty())item{Column(Modifier.padding(horizontal=Inset)){Notice(error);Pill("重试"){r.refresh++}}}
        if(banners.isNotEmpty())item(key="hero"){HomeBanner(r,banners)}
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
    var data by remember {mutableStateOf(emptyList<Json>())}
    var end by remember {mutableStateOf(false)}
    var busy by remember {mutableStateOf(false)}
    var error by remember {mutableStateOf("")}
    val search=p.kind=="search"
    LaunchedEffect(term,offset,r.refresh){
        if(search && term.isBlank())return@LaunchedEffect
        busy=true;error=""
        runCatching{
            val res=Api.browse(p.kind,p.id,p.series,term,offset)
            val rows=res.list("Items")
            data=rows
            val total=res.n("TotalRecordCount")
            end=rows.isEmpty() || (total>0 && offset+rows.size>=total) || (total==0L && rows.size<24) || p.kind=="views"
        }.onFailure{error=it.explain()}
        busy=false
    }
    Column(Modifier.fillMaxSize().padding(horizontal=Inset-4.dp)){
        if(search)Row(verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(9.dp)){
            Field("搜索电影或电视剧",query,Modifier.weight(1f)){query=it}
            Lead("搜索"){offset=0;term=query.trim();r.refresh++}
        }
        Notice(error)
        if(busy)LinearProgressIndicator(Modifier.fillMaxWidth().padding(vertical=10.dp))
        if(!busy && data.isEmpty() && (!search || term.isNotBlank())) Hint("暂无内容")
        val wide=p.kind in listOf("views","season")
        key(offset,term){
            LazyVerticalGrid(GridCells.Adaptive(if(wide)if(tv || pad)198.dp else 150.dp else if(tv || pad)125.dp else 105.dp),
                contentPadding=PaddingValues(vertical=12.dp),verticalArrangement=Arrangement.spacedBy(12.dp),horizontalArrangement=Arrangement.spacedBy(5.dp)){
                itemsIndexed(data,key={index,item->"$index-"+item.s("Id")},contentType={_,_->"entry"}){_,it->
                    if(p.kind=="views")LibraryTile(r,it,Modifier.padding(4.dp))
                    else CardItem(r,it,wide)
                }
                if(offset>0 || (!end && data.isNotEmpty()))item(span={GridItemSpan(maxLineSpan)}){
                    Strip{if(offset>0)Pill("上一页"){offset=maxOf(0,offset-24)}
                        Text("第 ${offset/24+1} 页")
                        if(!end)Pill("下一页"){offset+=data.size}}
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
    val isSeries=p.kind=="series"
    var seasonsReady by remember{mutableStateOf(!isSeries)}
    var seasonId by rememberSaveable{mutableStateOf("")}
    var selectedId by rememberSaveable{mutableStateOf("")}
    var favorite by remember{mutableStateOf(false)}
    var sending by remember{mutableStateOf(false)}
    var full by remember{mutableStateOf(false)}
    val context=LocalContext.current
    val scope=rememberCoroutineScope()
    LaunchedEffect(p.id,r.refresh){
        err=""
        launch{runCatching{similar=Api.browse("similar",p.id).list("Items")}}
        if(isSeries) launch{
            runCatching{seasons=Api.browse("detail-seasons",p.id).list("Items")}.onFailure{err=it.explain()}
            if(seasons.none{it.s("Id")==seasonId})seasonId=(seasons.firstOrNull{it.n("IndexNumber")>0}?:seasons.firstOrNull())?.s("Id").orEmpty()
            seasonsReady=true
        }
        runCatching{val item=Api.detail(p.id);d=item;favorite=item.obj("UserData").b("IsFavorite")}.onFailure{err=it.explain()}
    }
    if(full)AlertDialog(onDismissRequest={full=false},title={Heading(p.name)},text={
        Text(d?.s("Overview").orEmpty(),Modifier.heightIn(max=360.dp).verticalScroll(rememberScrollState()).focusable(),lineHeight=23.sp)
    },confirmButton={Pill("关闭"){full=false}})
    val item=remember(d,r.refresh){d?.let{Api.withPosition(it)}}
    if(item==null){Column(Modifier.padding(Inset)){if(err.isNotBlank()){Notice(err);Pill("重试"){r.refresh++}}else CircularProgressIndicator()};return}
    val feed=if(isSeries && seasonsReady)rememberFeed(p.id,seasonId) else null
    val season=seasons.firstOrNull{it.s("Id")==seasonId}
    val selected=if(isSeries) selectedId.ifBlank {feed?.rows?.firstOrNull()?.s("Id").orEmpty()} else p.id
    val selectedEpisode by produceState<Json?>(null,selected,r.refresh){
        value=value?.takeIf{it.s("Id")==selected}?.let{Api.withPosition(it)}
        if(isSeries && selected.isNotBlank()){
            runCatching{Api.detail(selected)}.onSuccess{value=it}.onFailure{err=it.explain()}
        }
    }
    val playable=if(isSeries)selectedEpisode?.takeIf{it.s("Id")==selected} else item
    val cast=remember(item){item.list("People").map{it.copy().put("Type","Person")}}
    @Composable fun FavoriteButton(){
        Pill(if(favorite)"已收藏" else "收藏",favorite){
            if(!sending){
                favorite=!favorite;sending=true
                val saved=favorite
                scope.launch{runCatching{Api.call("favorite","ID" to p.id,"Offset" to if(saved)1 else 0)}.onFailure{favorite=!saved;err=it.explain()};sending=false}
            }
        }
    }
    val layout=currentPad
    val split=layout==PadLayout.Split
    Row(Modifier.fillMaxSize()){
        if(split)PadDetailSidebar(item){full=true}
        LazyColumn(Modifier.weight(1f).fillMaxHeight(),contentPadding=PaddingValues(top=if(split)6.dp else 0.dp,bottom=28.dp),verticalArrangement=Arrangement.spacedBy(15.dp)){
            if(!split)item {
                if(tv || layout==PadLayout.Rail)TelevisionHeader(item) else Box(Modifier.fillMaxWidth().aspectRatio(16/9f)){
                    Poster(item,true,true,Modifier.matchParentSize())
                    Box(Modifier.matchParentSize().background(Brush.verticalGradient(listOf(Color.Transparent,Bg))))
                    Column(Modifier.align(Alignment.BottomStart).padding(horizontal=Inset)){
                        Text(item.display(),fontWeight=FontWeight.Bold,fontSize=if(tv)26.sp else 23.sp,maxLines=2,overflow=TextOverflow.Ellipsis)
                        Hint(listOfNotNull(item.n("ProductionYear").takeIf{it>0}?.toString(),item.n("RunTimeTicks").takeIf{it>0}?.let{duration(it/10000)},item.optJSONArray("Genres").strings().take(3).joinToString(" / ")).filter{it.isNotBlank()}.joinToString("   ·   "))
                    }
                }
            }
            if(isSeries && seasons.isNotEmpty())item{
                LazyRow(contentPadding=PaddingValues(horizontal=Inset),horizontalArrangement=Arrangement.spacedBy(8.dp)){
                    items(seasons){s->Pill(s.s("Name"),s.s("Id")==seasonId){
                        if(seasonId!=s.s("Id")){selectedId="";seasonId=s.s("Id");err=""}
                    }}
                }
            }
            if(feed!=null)item{
                EpisodeShelf(r,feed,selected,season?.s("Name")?:p.name){ep->
                    if(selected==ep.s("Id"))r.open(ep)
                    else {selectedId=ep.s("Id");err=""}
                }
            }
            item{
                Column(Modifier.fillMaxWidth().padding(horizontal=Inset),verticalArrangement=Arrangement.spacedBy(12.dp)){
                    if(playable!=null){
                        if(isSeries)Hint(listOf(playable.episodeCode(),playable.episodeTitle()).filter{it.isNotEmpty()}.joinToString(" · "))
                        PlayOptions(playable){
                            FavoriteButton()
                            if(!isSeries && item.s("Type")=="Episode" && item.s("SeriesId").isNotBlank())Pill("全部剧集"){
                                r.go(Page("series",item.s("SeriesName"),item.s("SeriesId"),item.s("SeriesId")))
                            }
                        }
                    }else {
                        if(err.isEmpty() && (!seasonsReady || feed?.finished==false || selected.isNotBlank()))LinearProgressIndicator(Modifier.fillMaxWidth())
                        FavoriteButton()
                    }
                    if(err.isNotEmpty())Pill("重试"){r.refresh++}
                    Notice(err)
                    if(!split && item.s("Overview").isNotBlank())Text(item.s("Overview"),Modifier.fillMaxWidth().action(color=Color.Transparent){full=true}.padding(vertical=5.dp,horizontal=3.dp),
                        fontSize=15.sp,lineHeight=23.sp,color=Gray,maxLines=3,overflow=TextOverflow.Ellipsis)
                }
            }
            if(cast.isNotEmpty())item{Shelf(r,"演职人员",cast)}
            if(similar.isNotEmpty())item{Shelf(r,"更多类似",similar)}
        }
    }
}
