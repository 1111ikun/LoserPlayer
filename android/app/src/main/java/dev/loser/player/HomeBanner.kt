package dev.loser.player

import androidx.compose.animation.Crossfade
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.text.style.TextAlign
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

@Composable private fun titleLogo(item:Json,showLogo:Boolean):android.graphics.Bitmap?{
    val request=remember(item,Api.login,showLogo){if(showLogo)Api.logoRequest(item) else null}
    val bitmap=remember(request){mutableStateOf(request?.let{Api.cached(it)})}
    if(request!=null && bitmap.value==null)LaunchedEffect(request){
        val logo=runCatching{Api.poster(request)}.getOrNull()
        ensureActive()
        bitmap.value=logo
    }
    return bitmap.value
}

@Composable internal fun TitleArt(item:Json,center:Boolean=false,large:Boolean=false,showLogo:Boolean=true){
    val logo=titleLogo(item,showLogo)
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
        if(!home)drawRect(canvas,androidx.compose.ui.geometry.Offset(0f,size.height-2f),androidx.compose.ui.geometry.Size(size.width,4f))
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
                    home && picture!=null && picture.height>=picture.width->{
                        val cover=picture.asImageBitmap()
                        Image(cover,null,Modifier.matchParentSize(),alpha=.16f,contentScale=ContentScale.Crop)
                        Image(cover,null,Modifier.matchParentSize(),contentScale=ContentScale.Fit)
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
        if(home){
            Box(Modifier.matchParentSize().background(Brush.verticalGradient(
                .34f to Color.Transparent,1f to Color(0x9806080a))))
            return@Box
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
    var direction by remember{mutableIntStateOf(1)}
    val motion=remember{androidx.compose.animation.core.Animatable(0f)}
    var previous by remember{mutableStateOf(slide.s("Id"))}
    LaunchedEffect(slide.s("Id")){
        if(previous!=slide.s("Id")){
            previous=slide.s("Id")
            motion.snapTo(direction.toFloat())
            motion.animateTo(0f,tween(if(tv)420 else 480,easing=androidx.compose.animation.core.FastOutSlowInEasing))
        }
    }
    fun Modifier.glide(center:Boolean)=graphicsLayer{
        translationX=size.width*motion.value*(if(center).066f else .126f)
        scaleX=1f-kotlin.math.abs(motion.value)*.024f
        scaleY=scaleX
    }
    fun move(delta:Int){direction=if(delta<0)-1 else 1;selected=items[bannerIndex(current,delta,items.size)].s("Id")}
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
    LaunchedEffect(items,current,held){
        if(!held && items.size>1){delay(6500);direction=1;selected=items[bannerIndex(current,1,items.size)].s("Id")}
    }
    val input=LocalInputModeManager.current
    val focus=r.heroFocus
    var entered by rememberSaveable{mutableStateOf(false)}
    if(tv)LaunchedEffect(Unit){
        if(r.restoreShelf.isEmpty() && r.returnToResume.isEmpty() && (!entered || homeScroll?.firstVisibleItemIndex==0)){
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
        detectHorizontalDragGestures(onDragStart={dx=0f;held=true},onDragCancel={held=false},
            onDragEnd={if(kotlin.math.abs(dx)>35.dp.toPx())latestMove(if(dx>0)-1 else 1);held=false}){_,d->dx+=d}
    }
    val context=LocalContext.current
    val scope=rememberCoroutineScope()
    var saving by remember{mutableStateOf(false)}
    val favs=remember(account){mutableStateMapOf<String,Boolean>()}
    val edits=remember(account){mutableStateMapOf<String,Int>()}
    var retry by remember(account){mutableIntStateOf(0)}
    val id=slide.s("Id")
    val series=slide.bannerSeries()
    val target=slide.heartTarget()
    val favorite=favs[target] ?: slide.initialHeart()
    val ids=items.filter{it.bannerSeries()}.map{it.heartTarget()}.filter{it.isNotBlank()}.distinct().sorted()
    var checking by remember(account,ids,retry){mutableStateOf(true)}
    LaunchedEffect(account,ids,r.refresh,retry){
        if(tv || ids.isEmpty())return@LaunchedEffect
        val before=edits.toMap()
        checking=true
        try{
            val data=Api.call("browse","Kind" to "banner-series","ID" to ids.joinToString(","),"LoginID" to account,"Refresh" to (retry>0))
            ensureActive()
            if(Api.login==account)data.list("Items").forEach{row->
                val key=row.s("Id")
                if(key in ids && before[key]==edits[key])favs[key]=row.obj("UserData").b("IsFavorite")
            }
        }catch(e:CancellationException){throw e}catch(_:Exception){/* Keep the last confirmed heart. */}
        finally{checking=false}
    }
    val canPlay=slide.s("Type") in listOf("Movie","Video","Episode")
    val playItem=if(canPlay)rememberPlayback(slide) else slide
    val label=if(!canPlay)"查看详情" else if(homeResumeTicks(playItem)>0)"继续播放" else "立即播放"
    fun play(){if(!canPlay)r.open(slide) else startPlayback(context,playItem,ticks=homeResumeTicks(playItem),quick=true,direct=true)}
    val tint=remember(id){coverTone(id)}
    val stage=Brush.verticalGradient(listOf(Color(0xff16181d),tint.copy(alpha=.52f),Bg))
    val shape=RoundedCornerShape(if(phone)16.dp else 18.dp)
    val title=if(slide.s("Type")=="Episode")slide.s("SeriesName").ifBlank{slide.s("Name")} else slide.s("Name")
    Box(Modifier.fillMaxWidth().background(stage).then(gestures)){
        Column(Modifier.fillMaxWidth().padding(top=if(tv)68.dp else 72.dp,bottom=10.dp),
            horizontalAlignment=Alignment.CenterHorizontally){
            BoxWithConstraints(Modifier.fillMaxWidth().clipToBounds(),contentAlignment=Alignment.Center){
                val wide=if(phone)maxWidth*.80f else minOf(maxWidth*.48f,
                    (conf.screenHeightDp.dp*.35f).coerceIn(182.dp,380.dp)*2.04f)
                val high=wide/(if(phone)1.60f else 1.91f)
                val wing=(maxWidth-wide)/2
                for(distance in listOf(-2,2,-1,1)){
                    val near=kotlin.math.abs(distance)==1
                    if(!showNeighbor(items.size,distance,phone))continue
                    val preview=items[bannerIndex(current,distance,items.size)]
                    val h=high*(if(near).87f else .72f)
                    val w=if(phone)h*.69f else minOf(wing*(if(near).54f else .42f),h*.83f)
                    val gap=when{phone->10.dp; near->minOf(18.dp,wing*.06f);else->wing*.50f}
                    val x=(wide/2+w/2+gap)*(if(distance<0)-1 else 1)
                    key(preview.s("Id")){
                        val tap=if(tv)Modifier.focusProperties{canFocus=false} else Modifier
                        val edge=RoundedCornerShape(13.dp)
                        Box(tap.offset(x=x).size(w,h).glide(false).clip(edge).border(1.dp,Color.White.copy(.16f),edge)
                            .clickable{move(distance)}){
                            Poster(preview,modifier=Modifier.matchParentSize(),bannerThumb=true)
                            Box(Modifier.matchParentSize().background(if(near)Color(0x4207090b) else Color(0x9007090b)))
                        }
                    }
                }
                val inputCard=if(!tv)Modifier.clickable{r.open(slide)} else Modifier
                    .focusRequester(focus).onPreviewKeyEvent{event->
                        if(canPlay && event.key==Key.MediaPlay){
                            if(event.type==KeyEventType.KeyUp)play()
                            true
                        }else false
                    }.clickable{r.open(slide)}
                Box(Modifier.size(wide,high).glide(true).clip(shape).then(inputCard)
                    .border(if(tv && held)3.dp else 1.dp,if(tv && held)Color.White else Color.White.copy(.27f),shape)){
                    if(tv)Backdrop(slide,false,Modifier.matchParentSize(),home=true,onMissing=::missing)
                    else Crossfade(slide,Modifier.matchParentSize(),animationSpec=tween(350),label="feature"){
                        Backdrop(it,phone,Modifier.fillMaxSize(),home=true,onMissing=::missing,
                            onShape={key,isPoster->portraitCovers[key]=isPoster})
                    }
                    val logo=titleLogo(slide,portraitCovers[id]!=true)
                    if(logo!=null)Image(logo.asImageBitmap(),null,Modifier.align(Alignment.BottomStart)
                        .padding(15.dp).size(wide*.42f,high*.25f),contentScale=ContentScale.Fit,alignment=Alignment.BottomStart)
                    Box(Modifier.align(Alignment.BottomEnd).padding(12.dp)){
                        if(tv)Box(Modifier.size(37.dp).background(Neon,CircleShape),contentAlignment=Alignment.Center){
                            Icon(Icons.Default.PlayArrow,"查看详情",tint=Carbon,modifier=Modifier.size(23.dp))
                        }else SlideButton(label,Icons.Default.PlayArrow,true){play()}
                    }
                    if(!tv && target.isNotBlank())Box(Modifier.align(Alignment.TopEnd).padding(9.dp)){
                        if(favorite==null){
                            if(checking)Box(Modifier.size(44.dp).background(glass,CircleShape),contentAlignment=Alignment.Center){
                                CircularProgressIndicator(Modifier.size(16.dp),color=Color.White,strokeWidth=2.dp)
                            }else OverlayIcon(Icons.Default.Refresh,"重新读取收藏"){retry++}
                        }else OverlayIcon(if(favorite)Icons.Default.Favorite else Icons.Default.FavoriteBorder,
                            (if(favorite)"取消收藏" else "收藏")+(if(series)"整部剧" else "")){
                            if(!saving){
                                saving=true
                                scope.launch{
                                    try{
                                        Api.call("favorite","LoginID" to account,"ID" to target,"Offset" to if(favorite)0 else 1)
                                        if(Api.login==account){
                                            edits[target]=(edits[target]?:0)+1
                                            favs[target]=!favorite
                                        }
                                    }catch(e:CancellationException){throw e}
                                    catch(e:Exception){android.widget.Toast.makeText(context,e.explain(),android.widget.Toast.LENGTH_SHORT).show()}
                                    finally{saving=false}
                                }
                            }
                        }
                    }
                }
            }
            Text(title,Modifier.fillMaxWidth().padding(start=Inset,end=Inset,top=10.dp).then(
                if(tv)Modifier else Modifier.clickable{r.open(slide)}),textAlign=TextAlign.Center,
                fontSize=if(big)21.sp else 19.sp,lineHeight=26.sp,fontWeight=FontWeight.Bold,
                maxLines=1,overflow=TextOverflow.Ellipsis,color=Color.White)
            val meta=slide.metadata()
            if(meta.isNotBlank())Text(meta,Modifier.padding(start=Inset,end=Inset,top=3.dp),fontSize=if(phone)12.sp else 13.sp,
                color=Color(0xffe1e1e4),maxLines=1,overflow=TextOverflow.Ellipsis)
            if(items.size>1)Row(horizontalArrangement=Arrangement.spacedBy(4.dp),verticalAlignment=Alignment.CenterVertically){
                items.indices.forEach{i->
                    val tap=if(tv)Modifier else Modifier.clickable{move(i-current)}
                    Box(Modifier.size(if(i==current)28.dp else 14.dp,if(tv)19.dp else 27.dp).then(tap),contentAlignment=Alignment.Center){
                        Box(Modifier.fillMaxWidth().height(4.dp).background(if(i==current)Neon else Color.White.copy(.36f),CircleShape))
                    }
                }
            }
        }
        if(!tv)HomeTools(r)
    }
}

// Even counts get one far card on just one side. Never repeat a title.
internal fun showNeighbor(count:Int,distance:Int,phone:Boolean):Boolean {
    val depth=kotlin.math.abs(distance)
    return depth in 1..(if(phone)1 else 2) && count>=depth*2+(if(distance<0)1 else 0)
}
