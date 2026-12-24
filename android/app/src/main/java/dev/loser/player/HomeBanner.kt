package dev.loser.player

import androidx.compose.animation.Crossfade
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.animation.core.tween
import androidx.compose.foundation.*
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.*
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.*
import androidx.compose.ui.graphics.*
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.InputMode
import androidx.compose.ui.input.key.*
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.*
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.*
import kotlinx.coroutines.*

internal fun bannerIndex(index:Int,delta:Int,count:Int)=if(count<1)0 else ((index%count)+count+delta)%count

internal fun Json.metadata():String=listOfNotNull(
    optDouble("CommunityRating").takeIf{it>0}?.let{"★ %.1f".format(it)},
    n("ProductionYear").takeIf{it>0}?.toString(),
    optJSONArray("Genres").strings().take(2).joinToString(" / ").ifBlank{null},
    n("RunTimeTicks").takeIf{it>0 && s("Type")!="Series"}?.let{
        val mins=it/600000000
        when{mins>=60->"${mins/60} 小时 ${mins%60} 分"; mins>0->"$mins 分钟";else->duration(it/10000)}
    }
).joinToString("   ·   ")

@Composable internal fun TitleArt(item:Json,center:Boolean=false,large:Boolean=false,showLogo:Boolean=true){
    val request=remember(item,Api.login,showLogo){if(showLogo)Api.logoRequest(item) else null}
    val bitmap=remember(request){mutableStateOf(request?.let{Api.cached(it)})}
    if(request!=null && bitmap.value==null)LaunchedEffect(request){
        val logo=runCatching{Api.poster(request)}.getOrNull()
        ensureActive()
        bitmap.value=logo
    }
    val logo=bitmap.value
    val title=if(item.s("Type")=="Episode")item.s("SeriesName").ifBlank{item.s("Name")} else item.s("Name")
    if(logo!=null){
        val align=if(center)Alignment.BottomCenter else Alignment.BottomStart
        Image(logo.asImageBitmap(),null,Modifier.width(if(large)304.dp else 228.dp)
            .height(if(tv)54.dp else if(large)74.dp else 60.dp),contentScale=ContentScale.Fit,alignment=align)
        Spacer(Modifier.height(8.dp))
    }
    val size=when{logo!=null->if(large)20 else 17;large->35;else->27}
    Text(title,fontSize=size.sp,lineHeight=(size+6).sp,color=Color.White,fontWeight=FontWeight.Bold,
        maxLines=if(logo==null)2 else 1,overflow=TextOverflow.Ellipsis)
}

// A short fully opaque tail masks subpixel differences between the scaled
// artwork and the lazy list item on TV, including during focus scrolling.
internal fun backdropFade(portrait:Boolean) = listOf(
    0f to Color(0x99090a0c), .25f to Color(0x000d0e11),
    (if(portrait).43f else .52f) to Color(0x120d0e11),
    (if(portrait).60f else .69f) to Color(if(portrait)0x9b0d0e11 else 0x420d0e11),
    (if(portrait).70f else .81f) to Color(if(portrait)0xd90d0e11 else 0x9c0d0e11),
    .90f to Color(0xe60d0e11), .95f to Color(0xf90d0e11), .98f to Color(0xff0d0e11), 1f to Color(0xff0d0e11)
)

private val coverTones=listOf(Color(0xff33576a),Color(0xff455c46),Color(0xff5d4565),Color(0xff66513c))
internal fun coverTone(id:String)=coverTones[(id.hashCode() ushr 1)%coverTones.size]

@Composable internal fun Backdrop(item:Json,portrait:Boolean,modifier:Modifier,episode:Json?=null,
    preview:Json?=null,home:Boolean=false,onMissing:(Json)->Unit={},onShape:(String,Boolean)->Unit={_,_->}){
    val fade=remember(portrait){Brush.verticalGradient(*backdropFade(portrait).toTypedArray())}
    val canvas=Bg
    Box(modifier.background(canvas).clipToBounds().drawWithContent{
        drawContent()
        // On some TV GPUs the last scanline of a gradient samples the art.
        // Paint across the clip boundary, not just up to its last texel.
        drawRect(canvas,androidx.compose.ui.geometry.Offset(0f,size.height-2f),androidx.compose.ui.geometry.Size(size.width,4f))
    }){
        if(!home && episode==null) Poster(item,true,true,Modifier.matchParentSize())
        else {
            val sources=remember(home,item,episode,preview,Api.login){
                if(home)Api.bannerArt(item) else Api.episodeArt(requireNotNull(episode),preview)
            }
            key(sources,home){
                val missing by rememberUpdatedState(onMissing)
                val initial=remember{if(home)cachedBanner(sources) else null}
                val image by produceState(initial,sources){
                    if(home){
                        if(!loadBanner(sources){value=it} && value==null){
                            ensureActive()
                            missing(item)
                        }
                    }else value=Api.landscape(sources)
                }
                val picture=image
                if(home && picture!=null)LaunchedEffect(picture,item){
                    onShape(item.s("Id"),picture.height>=picture.width)
                }
                when{
                    picture==null && home->{
                        // A library with no artwork still gets a readable, intentional title card.
                        val tint=remember(item){coverTone(item.s("Id"))}
                        Box(Modifier.matchParentSize().background(Brush.radialGradient(
                            listOf(tint,Color(0xff181b25),canvas),radius=with(LocalDensity.current){480.dp.toPx()})))
                        Icon(painterResource(R.drawable.film_placeholder),null,Modifier.align(if(portrait)Alignment.TopCenter else Alignment.CenterEnd)
                            .padding(top=if(portrait)90.dp else 0.dp,end=if(portrait)0.dp else 110.dp)
                            .size(if(portrait)92.dp else 164.dp),tint=Color.White.copy(alpha=.10f))
                    }
                    picture!=null && picture.height>=picture.width && !portrait->{
                        val cover=picture.asImageBitmap()
                        Image(cover,null,Modifier.matchParentSize(),alpha=.22f,contentScale=ContentScale.Crop)
                        Image(cover,null,Modifier.align(Alignment.CenterEnd).padding(end=64.dp)
                            .fillMaxHeight(.84f).aspectRatio(picture.width.toFloat()/picture.height)
                            .clip(RoundedCornerShape(12.dp)),contentScale=ContentScale.Fit)
                    }
                    picture!=null->Image(picture.asImageBitmap(),null,Modifier.matchParentSize(),
                        alignment=if(picture.height>picture.width)Alignment.BottomCenter else Alignment.Center,
                        contentScale=ContentScale.Crop)
                }
            }
        }
        if(!portrait)Box(Modifier.matchParentSize().background(Brush.horizontalGradient(
            0f to Color(0xef07090b),.32f to Color(0xb3090a0d),.8f to Color.Transparent)))
        Box(Modifier.matchParentSize().background(fade))
    }
}

private val glass=Color(0x55000000)
@Composable internal fun OverlayIcon(icon:ImageVector,title:String,run:()->Unit){
    Box(Modifier.size(44.dp).clip(CircleShape).background(glass).clickable(onClick=run),contentAlignment=Alignment.Center){
        Icon(icon,title,tint=Color.White,modifier=Modifier.size(21.dp))
    }
}
@Composable internal fun HomeTools(r:Router){
    Row(Modifier.fillMaxWidth().padding(horizontal=Inset,vertical=10.dp),
        verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(8.dp)){
        Box(Modifier.weight(1f)){
            Row(Modifier.height(44.dp).clip(CircleShape).background(glass)
                .clickable{r.go(Page("accounts","服务器与账号"))}.padding(horizontal=10.dp),
                verticalAlignment=Alignment.CenterVertically,horizontalArrangement=Arrangement.spacedBy(6.dp)){
                Image(painterResource(R.drawable.launcher),"Loser Player",Modifier.size(24.dp))
                val host=remember(Api.server){android.net.Uri.parse(Api.server).host.orEmpty()}
                Text(host.ifBlank{"Loser Player"},Modifier.widthIn(max=142.dp),color=Color.White,fontWeight=FontWeight.Medium,
                    fontSize=13.sp,maxLines=1,overflow=TextOverflow.Ellipsis)
                Icon(Icons.Default.ArrowDropDown,null,tint=Color.White,modifier=Modifier.size(17.dp))
            }
        }
        OverlayIcon(Icons.Default.Search,"搜索"){r.go(Page("search","搜索"))}
        OverlayIcon(Icons.Default.Settings,"设置"){r.go(Page("more","我的"))}
    }
}

@Composable private fun SlideButton(label:String,icon:ImageVector,primary:Boolean,modifier:Modifier=Modifier,run:()->Unit){
    var focused by remember{mutableStateOf(false)}
    Row(modifier.heightIn(min=if(tv)42.dp else 46.dp).onFocusChanged{focused=it.isFocused}
        .clip(CircleShape).background(if(primary)Neon else Color(0x33ffffff))
        .then(if(focused)Modifier.border(3.dp,Color.White,CircleShape)else Modifier)
        .clickable(onClick=run).padding(horizontal=if(primary)20.dp else 15.dp,vertical=9.dp),
        horizontalArrangement=Arrangement.spacedBy(5.dp),verticalAlignment=Alignment.CenterVertically){
        val ink=if(primary)Carbon else Color.White
        Icon(icon,null,tint=ink,modifier=Modifier.size(if(primary)21.dp else 17.dp))
        Text(label,fontSize=14.sp,fontWeight=FontWeight.Bold,color=ink)
    }
}

@Composable internal fun HomeBanner(r:Router,latest:List<Json>,resumeError:Boolean=false,homeScroll:LazyListState?=null){
    val account=Api.login
    val recent=remember(latest,account,r.refresh){latest.map(::HomeArtwork)}
    var extra by remember(recent,account,r.refresh){mutableStateOf(emptyList<HomeArtwork>())}
    var failed by remember(recent,account,r.refresh){mutableStateOf(emptySet<String>())}
    val supplement=recent.count{it.rank<3 && it.id !in failed}<SlideCount
    LaunchedEffect(recent,supplement,account,r.refresh){
        if(!supplement || recent.isEmpty())return@LaunchedEffect
        val rows=try{Api.call("browse","Kind" to "home-art","LoginID" to account).list("Items")}
            catch(e:CancellationException){throw e}catch(_:Exception){emptyList()}
        ensureActive()
        if(account==Api.login)extra=rows.map(::HomeArtwork)
    }
    val items=remember(recent,extra,failed){carouselPicks(recent,extra,failed)}
    if(items.isEmpty())return
    fun missing(item:Json){
        if(account==Api.login && failed.size<SlideCount*2)failed=failed+HomeArtwork(item).id
    }
    val phone=!tv && currentPad==PadLayout.Compact
    val big=tv || currentPad==PadLayout.Split
    var selected by rememberSaveable(account){mutableStateOf("")}
    val current=items.indexOfFirst{it.s("Id")==selected}.coerceAtLeast(0)
    val slide=items[current]
    val portraitCovers=remember(account,latest){mutableStateMapOf<String,Boolean>()}
    var held by remember{mutableStateOf(false)}
    var manual by remember{mutableStateOf(false)}
    fun move(delta:Int){manual=true;selected=items[bannerIndex(current,delta,items.size)].s("Id")}
    val latestMove by rememberUpdatedState<(Int)->Unit>{move(it)}
    LaunchedEffect(items,current){
        if(items.size<2)return@LaunchedEffect
        delay(if(Api.tier<=2)650 else 260)
        val pos=bannerIndex(current,1,items.size)
        val next=items[pos]
        val requests=Api.bannerArt(next)
        if(!loadBanner(requests){} && cachedBanner(requests)==null){
            ensureActive()
            missing(next)
        }
    }
    LaunchedEffect(items,current,held,manual){
        if((!held || !manual) && items.size>1){delay(6500);selected=items[bannerIndex(current,1,items.size)].s("Id")}
    }
    val input=LocalInputModeManager.current
    val focus=r.heroFocus
    var entered by rememberSaveable{mutableStateOf(false)}
    if(tv)LaunchedEffect(Unit){
        if(!entered && r.returnToResume.isEmpty()){
            entered=true
            input.requestInputMode(InputMode.Keyboard)
            runCatching{focus.requestFocus()}
        }
    }
    // A small focused button alone only scrolls to the edge of the viewport,
    // behind the fixed TV navigation. Reveal the full feature on return.
    if(tv)LaunchedEffect(held,homeScroll){
        if(held && homeScroll!=null && homeScroll.canScrollBackward)homeScroll.animateScrollToItem(0)
    }
    val conf=LocalConfiguration.current
    val height=when{
        phone->(conf.screenWidthDp.dp*1.09f).coerceIn(370.dp,490.dp)
        tv->(conf.screenHeightDp.dp*.62f).coerceIn(339.dp,470.dp)
        big->(conf.screenHeightDp.dp*.54f).coerceIn(365.dp,485.dp)
        else->340.dp
    }
    val gestures=if(tv)Modifier.onFocusChanged{held=it.hasFocus}.onPreviewKeyEvent{event->
        if(event.key==Key.DirectionUp && event.type==KeyEventType.KeyDown){
            if(runCatching{r.tvHomeTab.requestFocus()}.getOrDefault(false))return@onPreviewKeyEvent true
        }
        if(event.key==Key.DirectionDown && event.type==KeyEventType.KeyDown && (Api.resumeRows.isNotEmpty() || resumeError)){
            if(runCatching{r.resumeFirst.requestFocus()}.getOrDefault(false))return@onPreviewKeyEvent true
        }
        val dir=when(event.key){Key.DirectionLeft->-1;Key.DirectionRight->1;else->0}
        if(dir==0 || items.size==1)false else{
            if(event.type==KeyEventType.KeyDown && event.nativeKeyEvent.repeatCount%4==0)move(dir)
            true
        }
    }.focusGroup() else Modifier.pointerInput(items.size){
        var dx=0f
        detectHorizontalDragGestures(onDragStart={dx=0f;held=true;manual=true},onDragCancel={held=false},
            onDragEnd={if(kotlin.math.abs(dx)>35.dp.toPx())latestMove(if(dx>0)-1 else 1);held=false}){_,d->dx+=d}
    }
    val context=LocalContext.current
    val scope=rememberCoroutineScope()
    var saving by remember{mutableStateOf(false)}
    val favs=remember(account,latest){mutableStateMapOf<String,Boolean>()}
    val id=slide.s("Id")
    val favorite=favs[id]?:slide.obj("UserData").b("IsFavorite")
    val canPlay=slide.s("Type") in listOf("Movie","Video","Episode") && slide.n("LocalPositionTicks")==0L
    val label=if(!canPlay)"查看详情" else if(resumeTicks(slide)>0)"继续播放" else "立即播放"
    fun play(){if(!canPlay)r.open(slide) else startPlayback(context,slide,ticks=resumeTicks(slide),quick=true)}
    Box(Modifier.fillMaxWidth().heightIn(min=height).then(gestures)){
        if(tv)Backdrop(slide,false,Modifier.matchParentSize(),home=true,onMissing=::missing)
        else Crossfade(slide,Modifier.matchParentSize(),animationSpec=tween(320),label="backdrop"){
            Backdrop(it,phone,Modifier.fillMaxSize(),home=true,onMissing=::missing,
                onShape={key,isPoster->portraitCovers[key]=isPoster})
        }
        if(!tv)HomeTools(r)
        Column(Modifier.align(if(phone)Alignment.BottomCenter else Alignment.BottomStart)
            .fillMaxWidth(if(phone)1f else if(big).54f else .74f)
            .padding(start=Inset,end=if(phone)Inset else 6.dp,top=66.dp,bottom=if(phone)49.dp else 47.dp),
            horizontalAlignment=if(phone)Alignment.CenterHorizontally else Alignment.Start){
            TitleArt(slide,phone,big,showLogo=!phone || portraitCovers[id]!=true)
            val meta=slide.metadata()
            if(meta.isNotBlank())Text(meta,Modifier.padding(top=5.dp),fontSize=if(phone)12.sp else 13.sp,
                color=Color(0xfff2f2f1),maxLines=1,overflow=TextOverflow.Ellipsis)
            if(big && slide.s("Overview").isNotBlank())Text(slide.s("Overview"),Modifier.padding(top=9.dp),
                maxLines=2,overflow=TextOverflow.Ellipsis,lineHeight=20.sp,fontSize=14.sp,color=Color(0xffe3e4e5))
            Spacer(Modifier.height(if(phone)16.dp else 18.dp))
            Row(horizontalArrangement=Arrangement.spacedBy(10.dp),verticalAlignment=Alignment.CenterVertically){
                if(tv){
                    // A single remote stop keeps Left/Right reserved for changing the
                    // feature. OK always opens the version and track selection screen.
                    SlideButton("查看详情",Icons.Default.PlayArrow,true,Modifier.focusRequester(focus)
                        .onPreviewKeyEvent{event->
                            if(canPlay && event.key==Key.MediaPlay){
                                if(event.type==KeyEventType.KeyUp)play()
                                true
                            }else false
                        }){r.open(slide)}
                    if(items.size>1)Text("‹   ${current+1} / ${items.size}   ›",color=Color.White,fontSize=13.sp)
                }else{
                    SlideButton(label,Icons.Default.PlayArrow,true){play()}
                    if(canPlay)SlideButton("详情",Icons.Default.Info,false){r.open(slide)}
                    OverlayIcon(if(favorite)Icons.Default.Favorite else Icons.Default.FavoriteBorder,if(favorite)"取消收藏" else "收藏"){
                        if(!saving){
                            saving=true
                            scope.launch{
                                try{
                                    Api.call("favorite","ID" to id,"Offset" to if(favorite)0 else 1)
                                    favs[id]=!favorite
                                }catch(e:CancellationException){throw e}
                                catch(e:Exception){android.widget.Toast.makeText(context,e.explain(),android.widget.Toast.LENGTH_SHORT).show()}
                                finally{saving=false}
                            }
                        }
                    }
                }
            }
        }
        if(items.size>1 && (phone || !big)){
            Row(Modifier.align(Alignment.BottomCenter).padding(bottom=8.dp).background(Color(0xbb0d0e11),CircleShape).padding(horizontal=6.dp),horizontalArrangement=Arrangement.spacedBy(3.dp)){
                items.indices.forEach{i->
                    Box(Modifier.size(if(i==current)27.dp else 15.dp,23.dp).clickable{move(i-current)},contentAlignment=Alignment.Center){
                        Box(Modifier.size(if(i==current)21.dp else 6.dp,5.dp).background(if(i==current)Neon else Color.White.copy(.54f),CircleShape))
                    }
                }
            }
        }else if(items.size>1){
            Row(Modifier.align(Alignment.BottomEnd).padding(end=Inset,bottom=44.dp),
                horizontalArrangement=Arrangement.spacedBy(6.dp),verticalAlignment=Alignment.CenterVertically){
                val width=(conf.screenWidthDp.dp*.068f).coerceIn(43.dp,98.dp)
                val edge=RoundedCornerShape(7.dp)
                items.forEachIndexed{i,it->
                    val selected=i==current
                    val pick=if(tv)Modifier.focusProperties{canFocus=false} else Modifier
                    Box(pick.width(if(selected)width*1.17f else width).aspectRatio(1.74f).clip(edge)
                        .border(if(selected)2.dp else 0.dp,if(selected)Color.White else Color.Transparent,edge).clickable{move(i-current)}){
                        Poster(it,true,modifier=Modifier.matchParentSize(),bannerThumb=true)
                        if(!selected)Box(Modifier.matchParentSize().background(Color(0x53000000)))
                    }
                }
            }
        }
    }
}
