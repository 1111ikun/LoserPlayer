-- Run from the player directory with: luajit tools/fixture/chapters.lua
-- Drive the real OSD, script messages and click handlers with a deterministic clock.
local noop=function() end
local msg,keys,events={}, {}, {}
local now,cur,dur,paused,drawn,embedded,x,y=10,0,1500,false,"",{},0,0
local commands,refresh,observe={},nil,nil
local observers={}
local speed,waiting,seeking,ahead=1,false,false,0
local viewport_w,viewport_h,display_hz=1000,600,120
local layers,animation={},nil
local function overlay()
    local layer={data="",update=function(s)s.visible=s.data end,remove=function(s)s.visible="" end}
    layers[#layers+1]=layer
    return layer
end
local cache_edge
local function draw()
    return setmetatable({text="",append=function(a,s) a.text=a.text..s end,
        round_rect_cw=function(a,l,t,r)
            if a.text:find("8E8173&",math.max(1,#a.text-50),true) then cache_edge=r end
        end,
        pos=function(a,x,y) a.text=a.text..("@%.3f,%.3f@"):format(x,y) end},{__index=function()return noop end})
end
local mp={
    create_osd_overlay=overlay, get_time=function() return now end,
    get_osd_size=function()return viewport_w,viewport_h end,get_mouse_pos=function()return x,y end,
    get_property_number=function(k,d) if k=="duration" then return dur elseif k=="time-pos" then return cur
        elseif k=="display-fps" then return display_hz
        elseif k=="speed" then return speed elseif k=="demuxer-cache-duration" then return ahead end return d end,
    get_property_bool=function(k,d)if k=="pause" then return paused elseif k=="paused-for-cache" then return waiting elseif k=="seeking" then return seeking end return d end,
    get_property_native=function(k,d) if k=="chapter-list" then return embedded end return d end,
    get_property=function(k,d)return d end, set_property_native=noop, set_property_number=noop,
    add_forced_key_binding=function(k,name,f)keys[k]=f end,remove_key_binding=noop,
    add_periodic_timer=function(sec,f,disabled)
        if sec<.04 then
            animation={active=not disabled,step=f,interval=sec,
                is_enabled=function(s)return s.active end,
                kill=function(s)s.active=false end,resume=function(s)s.active=true end}
            return animation
        elseif sec<1 then refresh=f end
    end,
    register_script_message=function(name,f)msg[name]=f end,register_event=function(k,f)events[k]=f end,
    observe_property=function(k,t,f) observers[k]=f;if k=="chapter-list" then observe=f end end,
    commandv=function(...) commands[#commands+1]={...} end,
}
package.loaded["mp"]=mp
package.loaded["mp.assdraw"]={ass_new=draw}
package.loaded["mp.utils"]={parse_json=function(t)return t end,format_json=function(t)return t end}
dofile("ui/controls.lua")
local function at(t)
    cur=t;now=now+.1;refresh()
    if animation.active then animation.step() end
    drawn=(layers[1].visible or "")..(layers[2].visible or "")
end
local function check(text,shown)
    assert((drawn:find(text,1,true)~=nil)==shown,("time=%g expected %s %s, got %s"):format(cur,text,tostring(shown),drawn:sub(-200)))
end
local function click(cx,cy)
    x,y=cx or 874,cy or 449
    keys.MBTN_LEFT({event="down"})
end
local function start(opts,series,n,intro)
    msg["lp-reset"]()
    commands,embedded,cur,paused={}, {},0,false
    opts.keys=""
    msg["lp-options"](opts)
    msg["lp-state"]({title="demo",series=series,intro=intro or 30})
    msg["lp-list"]({rows={"Episode 1","Episode 2"},current=n==0 and 2 or 1,next=n})
    events["playback-restart"]()
    now=now+4
end
local function ch(t,name,kind,stop)
    return {Name=name,MarkerType=kind or "Chapter",StartPositionTicks=t*1e7,EndPositionTicks=stop and stop*1e7}
end
local function seek(t)
    local c=commands[#commands]
    assert(c and c[1]=="seek" and c[2]==t and c[3]=="absolute+exact","expected seek to "..t)
end
local full={ch(0,"正片"),ch(117,"片头"),ch(207,"正片"),ch(1330,"片尾"),ch(1419,"正片")}
start({chapters=full},true,2)
at(0);check("跳过片头",false)
at(116);check("跳过片头",false)
at(117);check("跳过片头",true);click();seek(207)
now=now+7;at(1329);check("下一集",false)
at(1330);check("下一集",true);check("跳过片尾",true)
click();local c=commands[#commands];assert(c[2]=="lp-episode" and c[3]=="2")
at(1419);check("下一集",false);check("跳过片尾",false)
at(1470);check("下一集",false)
start({chapters=full},false,2);at(1341);check("下一集",false)
start({chapters=full},true,0);at(1341);check("下一集",false)
start({chapters={ch(0,"章节 1"),ch(300,"章节 2")}},true,2)
at(0);check("+30",true)
at(1424);check("下一集",false);at(1425);check("下一集",true)
start({chapters={ch(1490,"","CreditsStart"),ch(75,"","IntroEnd"),ch(20,"","IntroStart")}},true,2)
at(25);click();seek(75)
at(1450);check("下一集",false);at(1490);check("下一集",true)
start({auto_intro=true,auto_credits=true},true,2)
paused=true;at(0)
embedded={{time=0,title="Intro"},{time=18,title="OP"},{time=107,title="Episode"},{time=1329,title="ED"},{time=1430,title="After"}}
observe();paused=false
at(17);assert(#commands==0);at(18);seek(107)
at(1329);check("取消跳片尾",true);check("下一集",true)
at(1334);seek(1430)
start({chapters=full,resumed=true,auto_intro=true},true,2)
at(125);assert(#commands==0);check("跳过片头",false)
-- Partial timelines fall back independently, never overriding valid markers.
start({chapters={ch(10,"","IntroStart"),ch(75,"","IntroEnd")},credits_seconds=90},true,2,47)
at(0);check("+47",false);at(10);click();seek(75)
at(1409);check("下一集",false);at(1410);check("下一集",true);check("估计",true)
start({chapters={ch(1450,"","CreditsStart")},credits_seconds=90},true,2,47)
at(0);check("+47",true);click();local a=commands[#commands];assert(a[2]==47 and a[3]=="relative+exact")
at(1410);check("下一集",false);at(1450);check("下一集",true);check("估计",false)
start({chapters={ch(0,"片头前剧情"),ch(128,"正片"),ch(1390,"片尾彩蛋")}},true,2)
at(3);check("+30",true);at(1390);check("下一集",false);at(1425);check("下一集",true)
start({auto_intro=true,auto_credits=true,credits_seconds=75},true,2,42)
at(1);seek(42);at(43);check("撤销跳过片头",true);at(1425);check("取消跳片尾",true);at(1430);seek(dur)
start({credits_seconds=1700,auto_intro=true},true,2,0)
at(1);assert(#commands==0);check("跳过片头",false);at(1424);check("下一集",false);at(1425);check("下一集",true)
start({resumed=true,auto_intro=true},false,0,41);at(2);assert(#commands==0);check("跳过片头",false)
-- Exercise the same OSD buttons as a mouse. No estimates in the menu.
local function show_chapters(count)
    click(619,551);at(cur);check("章节  "..count,true)
end
start({},false,0)
at(0);show_chapters(0);check("章节 1",false);check("片头",false);check("片尾",false)
start({chapters={ch(1200,"结局"),ch(40,"","IntroStart"),ch(0,"章节 1"),ch(108,"","IntroEnd")}},true,2)
embedded={{time=0,title="序幕"},{time=40.02,title="Chapter 2"},{time=475,title="中场"}}
observe();at(270);show_chapters(5)
check("片头开始",true);check("片头结束",true);check("章节 1",false);check("序幕",true)
assert(drawn:find("序幕")<drawn:find("中场") and drawn:find("中场")<drawn:find("结局"))
click(700,378);seek(108)
start({chapters={ch(20,"00:00:20.000","IntroStart"),ch(30,"正片","IntroEnd"),ch(900,"Chapter 4","CreditsStart")}},true,2)
embedded={{time=20.01,title="OP"}}
observe();at(30);show_chapters(3)
check("片头开始 · OP",true);check("片头结束 · 正片",true);check("片尾开始",true);check("Chapter 4",false)
local many={}
for i=1,24 do many[i]=ch((i-1)*50,"段落 #"..i) end
start({chapters=many},true,2);at(750);show_chapters(24)
check("段落 #16",true);check("段落 #24",false);keys.WHEEL_DOWN();at(750);check("段落 #24",true)
click(690,112);seek(700)
start({},false,0);at(0);show_chapters(0);check("段落",false)
print("PASS: OSD chapter menu, empty/reset, wheel, sorted exact seeks, markers, embedded chapters, partial defaults, credits, next episode, movie, finale and resume")

-- Reversing the visible rows must send the original playlist index.
start({},true,2)
msg["lp-list"]({rows={"E1","E2","E3","E4"},current=1,next=2,reverse=false})
at(90);click(882,42);at(90);check("倒序",true)
assert(drawn:find("E1")<drawn:find("E4"))
click(750,296);at(90);check("正序",true)
assert(drawn:find("E4")<drawn:find("E1"))
click(710,341)
local chosen=commands[#commands]
assert(chosen[2]=="lp-episode" and chosen[3]=="4")
at(1480);click()
chosen=commands[#commands]
assert(chosen[2]=="lp-episode" and chosen[3]=="2")
print("PASS: reverse episode display, selection and chronological Next")

start({},true,2)
msg["lp-danmu-loading"]()
at(120);click(604,42);at(120);check("正在读取…",true);check("关闭弹幕",true)
msg["lp-danmu-data"]({Enabled=false,Custom=false})
at(120);check("开启弹幕",true);check("正在读取…",false);click(604,42)
at(120);click(604,42);at(120);check("开启弹幕",true)
click(684,378)
chosen=commands[#commands]
assert(chosen[2]=="lp-danmu" and chosen[3]=="1")
msg["lp-danmu-data"]({Enabled=true,Custom=false,Choices={{ID="cid:99999",Label="第 3 集"}},Note="请选择"})
at(120);check("第 3 集",true)
check("按当前片名搜索",true)
check("粘贴公开分集链接",true)
click(706,302)
chosen=commands[#commands]
assert(chosen[2]=="lp-danmu" and chosen[3]=="99999")
msg["lp-danmu-data"]({Enabled=true,Choices={{ID="cid:99999",Label="第 3 集"}},Note="请选择"})
at(120)
click(706,416)
chosen=commands[#commands]
assert(chosen[2]=="lp-danmu" and chosen[3]=="5")
local providers={{ID="bili",Name="哔哩哔哩",Enabled=true},{ID="off",Name="未启用",Enabled=false},{ID="iqiyi",Name="爱奇艺",Enabled=true}}
msg["lp-danmu-data"]({Enabled=true,Note="请选择",Sources=providers})
at(120);check("全部来源",true);check("仅用 哔哩哔哩",true);keys.WHEEL_DOWN();at(120);check("仅用 爱奇艺",true);check("仅用 未启用",false)
click(706,454)
chosen=commands[#commands]
assert(chosen[2]=="lp-danmu" and chosen[3]=="100002")
msg["lp-danmu-data"]({Enabled=true,Note="请选择",Sources=providers,Selected="iqiyi"})
at(120);click(706,416)
chosen=commands[#commands]
assert(chosen[2]=="lp-danmu" and chosen[3]=="100000")
msg["lp-danmu-data"]({Enabled=true,Origin="本服",Note="已加载 2 条弹幕",Lines={
    {At=120000,Mode=5,Text="同步测试{\\pos(0,0)}",Color=16711680},
    {At=130000,Mode=1,Text="滚动测试",Color=16777215}}})
at(119);check("本服 · 已加载 2 条弹幕",true);click(604,42);now=now+5;at(119);check("同步测试",false)
at(121);check("同步测试",true);check("{\\pos(0,0)}",false)
msg["lp-options"]({danmu_style={Area=25,Scale=77,Opacity=85,Density=3,Words="测试词，同步测试"}})
at(121);check("同步测试",false)
msg["lp-options"]({danmu_style={Area=50,Scale=100,Opacity=85,Density=6,Words=""}})
paused=true;at(121);check("同步测试",true)
paused=false;at(133);check("同步测试",false);check("滚动测试",true)
at(121);check("同步测试",true);check("滚动测试",false)
start({},true,0);at(121);check("同步测试",false)
click(604,42);at(121);check("导入本地弹幕",true)
click(684,416)
chosen=commands[#commands]
assert(chosen[2]=="lp-danmu" and chosen[3]=="4")
msg["lp-options"]({danmu_disabled=true})
at(121);check("开启总开关",true);check("导入本地弹幕",false)
print("PASS: danmaku menu, match selection, escaping, hidden controls, pause, seek and episode reset")

-- Decoder timestamps can be quantized to 24 fps. Motion should still make
-- one small step at every animation tick, even on a mid-line rate change.
start({},true,2)
msg["lp-danmu-data"]({Enabled=true,Lines={
    {At=0,Mode=1,Text="沿途"},
    {At=2750,Mode=5,Text="按媒体时间出现"}}})
at(0)
local function left()
    return assert(tonumber((layers[2].visible or ""):match("@([%d.%-]+),")),layers[2].visible)
end
local function second(rate)
    local t=cur
    speed=rate
    for i=1,60 do
        now=now+1/60;cur=t+math.floor(i*24/60)*speed/24
        assert(animation.active and animation.interval<=1/60)
        animation.step()
        local expected=1000-(t+i*rate/60)*125
        assert(math.abs(left()-expected)<=.001,"uneven pixel steps")
    end
end
second(1)
assert(not layers[2].visible:find("按媒体时间出现",1,true))
second(2)
assert(layers[2].visible:find("按媒体时间出现",1,true))
second(.5)
paused=true;at(cur);local frozen=left()
at(cur);assert(left()==frozen and not animation.active)
paused=false;waiting=true;at(cur)
assert(left()==frozen and not animation.active)
waiting=false;at(cur);assert(left()==frozen)
second(1.5)
events.seek()
assert(layers[2].visible=="" and not animation.active)
at(97);check("沿途",false)
at(0);assert(left()==1000)
msg["lp-standby"]()
assert(layers[2].visible=="" and not animation.active)
print("PASS: 24 fps video, 60 Hz danmaku, speed changes, media cues, pause, stall, seek and standby")

-- Inspect the real gray rectangle, with the same 38 px margins as the OSD.
start({},true,2)
dur=100
paused=true
local function edge(pos,expected)
    cache_edge=nil
    at(pos)
    assert(cache_edge and math.abs(cache_edge-(38+924*expected/100))<.01,
        ("position %d expected cache end %d got %s"):format(pos,expected,tostring(cache_edge)))
end
msg["lp-stats"]({BufferEndMs=65000})
ahead=10;edge(10,65)
ahead=52;edge(15,67)
seeking=true;ahead=0
msg["lp-stats"]({BufferEndMs=0})
edge(45,67)
seeking=false;edge(45,67)
msg["lp-stats"]({BufferEndMs=68000})
edge(46,68)
msg["lp-stats"]({BufferEndMs=18000})
edge(3,18)
start({},true,2);paused=true;edge(4,4)
print("PASS: cached bar across a drained decoder queue, settled seek, real gap and episode reset")

-- Native layout is handed off only at cue, pause or speed changes. The compositor
-- owns motion between samples, including while time-pos repeats.
paused=false;waiting=false;seeking=false;speed=1
start({},true,2)
msg["lp-options"]({native_danmu=true,danmu_style={Area=50,Scale=75,Opacity=85,Density=6,Words="",Monochrome=true}})
msg["lp-danmu-data"]({Enabled=true,Lines={{At=0,Mode=1,Text="原生测试",Color=65280}}})
at(0)
local function frame_messages()
    local last,count=nil,0
    for _,c in ipairs(commands) do
        if c[2]=="lp-danmu-frame" then last,count=c[3],count+1 end
    end
    return last,count
end
local first,total=frame_messages()
assert(first.running and first.width==1000 and first.seconds==8)
assert(first.size==19.5 and first.monochrome and first.rows[1].color==16777215)
assert(first.rows[1].text=="原生测试" and first.rows[1].x==1000)
for i=1,120 do
    now=now+1/120;cur=math.floor(i*24/120)/24
    animation.step()
end
local still,count=frame_messages()
assert(count==total and still==first)
cur=.75;animation.step();cur=1;animation.step()
assert(frame_messages()==first)
msg["lp-danmu-active"]()
keys.s();animation.step()
local clipped=frame_messages()
assert(clipped.clip>0 and clipped.rows[1].id==first.rows[1].id and layers[2].visible=="")
keys.s();animation.step()
assert(frame_messages().clip==0)
paused=true;observers.pause("pause",true)
local frozen=frame_messages()
assert(not frozen.running and math.abs(frozen.rows[1].x-875)<.01)
paused=false;observers.pause("pause",false)
local resume=frame_messages()
assert(resume.running and resume.rows[1].id==first.rows[1].id)
msg["lp-danmu-active"]()
local _,before_speed=frame_messages()
speed=2
observers.speed("speed",speed)
local fast,sent=frame_messages()
assert(sent==before_speed+1 and fast.seconds==4 and fast.rows[1].id==first.rows[1].id)
assert(fast.rows[1].x==resume.rows[1].x)
at(cur+.2)
assert(frame_messages()==fast)
speed=4
animation.step()
assert(frame_messages().seconds==2 and math.abs(frame_messages().rows[1].x-850)<.01)
speed=.25
animation.step()
assert(frame_messages().seconds==32 and math.abs(frame_messages().rows[1].x-850)<.01)
at(cur+.025)
speed=1
animation.step()
assert(math.abs(frame_messages().rows[1].x-846.875)<.01)
-- Seeking back into a cue must reconstruct the same location regardless
-- of the selected speed, including the slowest rate.
for _,rate in ipairs({.25, 2, 4}) do
    events.seek()
    assert(frame_messages()=="{}")
    speed=rate
    at(6)
    assert(math.abs(frame_messages().rows[1].x-250)<.01)
    assert(frame_messages().seconds==8/rate)
end
events.seek()
assert(frame_messages()=="{}")
at(60)
check("原生测试",false)
speed=1;at(0)
assert(frame_messages().rows[1].id~=first.rows[1].id)
msg["lp-danmu-style"]({Area=50,Scale=113,Opacity=85,Density=6,Words=""})
at(0)
assert(math.abs(frame_messages().size-29.38)<.001 and frame_messages().rows[1].color==65280)
msg["lp-danmu-fallback"]()
at(cur)
check("原生测试",true);check("\\fs29",true);check("\\1c&H00FF00",true)
msg["lp-danmu-data"]({Enabled=true,Lines={{At=0,Mode=1,FaceText="笑🙂啦",Text="笑[微笑]啦",Color=0x123456}}})
msg["lp-danmu-style"]({Area=50,Scale=50,Opacity=85,Density=6,Words="",Monochrome=true})
at(0)
check("笑{\\fnNoto Emoji}🙂{\\fn}啦",true)
check("\\fs13",true);check("\\1c&HFFFFFF",true);check("\\1c&H563412",false)
msg["lp-danmu-style"]({Area=50,Scale=100,Opacity=85,Density=6,Words="",ConvertFaces=false})
at(0);check("笑[微笑]啦",true);check("🙂",false)
msg["lp-danmu-style"]({Area=50,Scale=170,Opacity=85,Density=6,Words="[微笑]",ConvertFaces=true})
at(0);check("🙂",false)
click(604,42);at(0);check("170%",true)
click(931,188);at(0)
local scale_event=commands[#commands]
assert(scale_event[2]=="lp-danmu-scale" and scale_event[3]=="170")
click(791,188);at(0);check("165%",true)
msg["lp-standby"]()
print("PASS: native scene handoff, 120 repeated ticks, pause/resume, renderer fallback")

-- The duration follows the output size and monitor, never the source FPS.
-- Windows can report e.g. 59.94 Hz, and some backends return no rate.
for _,example in ipairs({
    {600,480,60,8},{720,480,60,10},{900,600,60,12},{1408,704,60,16},
    {1920,1080,59.94,16},{1920,1080,0,16},{1920,1080,90,16},
    {1920,1080,100,16},{1920,1080,120,12},{1920,1080,144,12},
    {1920,1080,165,10},{1920,1080,240,8},{2560,1440,144,16},{3840,2160,60,16}
}) do
    viewport_w,viewport_h,display_hz=example[1],example[2],example[3]
    start({native_danmu=true},true,2)
    msg["lp-danmu-data"]({Enabled=true,Lines={{At=0,Mode=1,Text="匀速"}}})
    at(0)
    local frame=frame_messages()
    assert(frame.width==viewport_w and frame.seconds==example[4])
    speed=2;observers.speed("speed",speed)
    assert(frame_messages().seconds==example[4]/2)
    speed=1
    msg["lp-standby"]()
end
-- Move between equal-sized screens during a pause, with both a pending
-- fixed line and a prewarmed scroller. Only their future velocity changes.
viewport_w,viewport_h,display_hz=1920,1080,100
start({native_danmu=true},true,2)
msg["lp-danmu-data"]({Enabled=true,Lines={
    {At=0,Mode=1,Text="当前"},{At=4400,Mode=1,Text="预热"},{At=4450,Mode=5,Text="固定"}}})
at(4)
local prior=frame_messages()
assert(prior.seconds==16 and prior.rows[1].x==1440 and #prior.rows==2)
paused=true;observers.pause("pause",true)
display_hz=240;observers["display-fps"]("display-fps",display_hz)
at(4);assert(frame_messages().seconds==16)
now=now+.7;at(4)
local nextFrame=frame_messages()
assert(nextFrame.seconds==8 and #nextFrame.rows==1)
assert(nextFrame.rows[1].id==prior.rows[1].id and nextFrame.rows[1].x==1440)
paused=false;observers.pause("pause",false)
assert(#frame_messages().rows==2 and math.abs(frame_messages().rows[2].x-2016)<.001)
for i=1,5 do at(4+i*.1) end
local resumed=frame_messages()
assert(#resumed.rows==3 and resumed.rows[3].text=="固定")
assert(math.abs(resumed.rows[1].x-1320)<.001)
display_hz=100;observers["display-fps"]("display-fps",display_hz)
for i=6,12 do at(4+i*.1) end
assert(frame_messages().seconds==16 and frame_messages().rows[1].id==prior.rows[1].id)
assert(frame_messages().rows[1].x<resumed.rows[1].x)
msg["lp-standby"]()
viewport_w,viewport_h,display_hz=1000,600,120
print("PASS: adaptive travel, live monitor changes, paused and moving rows, fixed and prewarmed cues")

-- The last row on the style menu changes travel time in media seconds.
start({},true,2)
msg["lp-options"]({native_danmu=true})
msg["lp-danmu-data"]({Enabled=true,Lines={{At=0,Mode=1,Text="滚动速度"}}})
at(0);click(604,42)
for _=1,12 do keys.WHEEL_DOWN() end
at(0);check("滚过一屏　自动 · 8 秒",true)
for _,seconds in ipairs({8,10,12,16,8}) do
    click(684,454);at(0)
    assert(frame_messages().seconds==seconds)
    speed=.25;observers.speed("speed",speed)
    assert(frame_messages().seconds==4*seconds)
    speed=2;observers.speed("speed",speed)
    assert(frame_messages().seconds==seconds/2)
    speed=1;observers.speed("speed",speed)
end
check("滚过一屏　自动 · 8 秒",true)
click(684,454);at(0);check("滚过一屏　8 秒",true)
msg["lp-standby"]()
print("PASS: selectable travel time, quarter speed and double speed")
viewport_w,viewport_h=1920,1080
start({native_danmu=true},true,2)
msg["lp-danmu-data"]({Enabled=true,Lines={{At=0,Mode=1,Text="手动速度"}}})
at(0)
assert(frame_messages().seconds==8)
msg["lp-standby"]()
viewport_w,viewport_h=1000,600

-- Only scrolling rows may enter the native scene early. Fixed rows reserve
-- their lane in timestamp order and must not appear until actually due.
for _,rate in ipairs({.25,1,2,4}) do
    speed=rate
    start({native_danmu=true},true,2)
    local due=400*rate
    msg["lp-danmu-data"]({Enabled=true,Lines={
        {At=due,Mode=1,Text="向左"},
        {At=due,Mode=5,Text="固定"},
        {At=600*rate,Mode=1,Text="下一条"}}})
    at(0)
    local ahead=frame_messages()
    assert(ahead.at==now and #ahead.rows==1)
    assert(math.abs(ahead.rows[1].x-1000-50*rate)<.01)
    local id=ahead.rows[1].id
    now=now+.2;cur=.2*rate;animation.step()
    local pending=frame_messages()
    assert(#pending.rows==2 and pending.rows[1].id==id)
    assert(pending.rows[2].text=="下一条" and pending.rows[2].x>1000)
    now=now+.21;cur=.41*rate;animation.step()
    local arrived=frame_messages()
    assert(#arrived.rows==3 and arrived.rows[1].id==id and arrived.rows[1].x<1000)
    assert(arrived.rows[2].text=="固定")
    msg["lp-danmu-fallback"]()
    animation.step()
    assert(layers[2].visible:find("向左",1,true))
    assert(layers[2].visible:find("固定",1,true))
    assert(not layers[2].visible:find("下一条",1,true))
    events.seek()
    assert(layers[2].visible=="")
end
print("PASS: half-second native lookahead, fixed timestamps and fallback visibility at all speeds")

speed=1
start({native_danmu=true,danmu_style={Area=75,Scale=100,Opacity=85,Density=10,Words=""}},true,2)
local many={}
for i=1,216 do
    many[i]={At=math.floor((i-1)*1000/18),Mode=1,Text="字"..i}
end
msg["lp-danmu-data"]({Enabled=true,Lines=many})
at(0)
local maxrows,early,seen=0,0,{}
for i=1,400 do
    now=now+.025;cur=math.floor(i*24/40)/24
    animation.step()
    local scene=frame_messages()
    maxrows=math.max(maxrows,#scene.rows)
    for _,row in ipairs(scene.rows) do
        if not seen[row.id] and row.x>1000 then early=early+1 end
        seen[row.id]=true
    end
end
assert(maxrows>64 and early>100)
events.seek()
assert(frame_messages()=="{}")
msg["lp-standby"]()
print("PASS: dense native scrolling, preloading beyond 64 concurrent comments and seek clear")
