-- Loser Player: draw over the native video surface. Only track indices and
-- private preview files and display metadata cross the boundary, never credentials.
local mp = require "mp"
local utils = require "mp.utils"
local assdraw = require "mp.assdraw"
local osd = mp.create_osd_overlay("ass-events")
-- Native window dragging cancels the button release on the seek/volume bars.
mp.set_property_native("window-dragging",false)
local prop, num = mp.get_property, mp.get_property_number
local floor, min, max = math.floor, math.min, math.max
local a, W, H, mx, my, scale, x0, x1, sy
local hits, drag, menu, offset = {}, nil, nil, 0
local data, stats = {}, {}
local starting,standby=true,false
local playlist,skipped={rows={}},false
local episode_reverse=false
local function episode_index(i)
    if episode_reverse and i>0 then return #playlist.rows+1-i end
    return i
end
local last_move, tip, expires, seek_target = mp.get_time(), "", 0, nil
local drawn, pending_click, hovered, sub_pos = false, nil, nil, 100
local white, dim, green, bg = "FAFAFC", "B6B6BE", "C1F86A", "101114"

local function clamp(n,l,h) return max(l,min(h,n)) end
local function clock(n)
    n = max(0,floor(n))
    local mm,ss = floor(n/60)%60,n%60
    if n >= 3600 then return ("%d:%02d:%02d"):format(floor(n/3600),mm,ss) end
    return ("%02d:%02d"):format(mm,ss)
end
local function clean(s,n)
    local out, len = {},0
    for c in tostring(s or ""):gsub("[%c{}\\]"," "):gmatch("[%z\1-\127\194-\244][\128-\191]*") do
        len=len+(#c>1 and 1 or .55)
        if len>n then return table.concat(out).."…" end
        out[#out+1]=c
    end
    return table.concat(out)
end
local function ink(c,alpha)
    return ("{\\1c&H%s%s%s&\\1a&H%02X&\\bord0\\shad0}"):format(c:sub(5,6),c:sub(3,4),c:sub(1,2),alpha or 0)
end
local function label(x,y,str,sz,col,align)
    a:new_event(); a:an(align or 4); a:pos(x,y)
    a:append(ink(col or white).."{\\fs"..sz.."\\fsp0}"..str)
end
local function box(x,y,w,h,c,r,alpha)
    if w<=0 or h<=0 then return end
    a:new_event(); a:an(7); a:pos(0,0); a:append(ink(c,alpha)); a:draw_start()
    a:round_rect_cw(x,y,x+w,y+h,min(r or 0,h/2,w/2)); a:draw_stop()
end
-- Taper the control scrims into the video. All hit regions stay unchanged.
local function scrim(top,depth)
    local bands=20
    for i=0,bands-1 do
        local y=floor(depth*i/bands)
        local end_y=floor(depth*(i+1)/bands)
        local fade=i/(bands-1)
        box(0,top and y or H-end_y,W,end_y-y,"08090C",0,
            floor(34+221*fade*fade))
    end
end
-- Vector glyphs use the OSD coordinate space so all DPI settings share
-- the same hit areas. No symbol font is needed on the playback window.
local function shape(x,y,c,points)
    a:new_event();a:an(7);a:pos(0,0);a:append(ink(c));a:draw_start()
    a:move_to(x+points[1],y+points[2])
    for i=3,#points,2 do a:line_to(x+points[i],y+points[i+1]) end
    a:draw_stop()
end
local function glyph(name,x,y,c)
    local function rect(dx,dy,w,h,r) box(x+dx,y+dy,w,h,c,r or 0) end
    if name=="back" then
        shape(x,y,c,{-11,0,-2,-9,0,-7,-6,-1,11,-1,11,1,-6,1,0,7,-2,9})
    elseif name=="play" or name=="next" then
        shape(x,y,c,{-7,-10,8,0,-7,10})
        if name=="next" then rect(8,-9,3,18,1) end
    elseif name=="pause" then
        rect(-7,-10,5,20,1);rect(2,-10,5,20,1)
    elseif name=="pin" then
        shape(x,y,c,{-7,-9,7,-9,7,-7,5,-7,5,0,9,4,9,5,1,5,0,12,-1,5,-9,5,-9,4,-5,0,-5,-7,-7,-7})
    elseif name=="pip" or name=="sub" then
        rect(-11,-8,22,2,1);rect(-11,-8,2,16,1);rect(9,-8,2,16,1);rect(-11,6,22,2,1)
        if name=="pip" then rect(-2,-2,9,6,1)
        else rect(-7,0,6,2);rect(1,0,6,2);rect(-5,3,10,1) end
    elseif name=="full" or name=="restore" then
        for _,i in ipairs({-1,1}) do for _,j in ipairs({-1,1}) do
            local d=name=="full" and 9 or 4
            rect(i*d-1,j*6-4,2,8);rect(i*6-4,j*d-1,8,2)
        end end
    elseif name=="audio" then
        for i,h in ipairs({6,14,22,12,7}) do rect((i-3)*4-1,-h/2,2,h,1) end
    elseif name=="chapters" then
        for i=-1,1 do rect(-10,i*6-1,3,2,1);rect(-4,i*6-1,15,2,1) end
    elseif name=="settings" then
        for i=0,7 do
            local angle=i*math.pi/4
            rect(9*math.cos(angle)-2,9*math.sin(angle)-2,4,4,1)
        end
        rect(-9,-9,18,18,9);box(x-5,y-5,10,10,bg,5)
    elseif name=="mute" or name=="volume" then
        shape(x,y,c,{-11,-4,-6,-4,0,-10,0,10,-6,4,-11,4})
        if name=="mute" then
            shape(x,y,c,{3,-3,4,-5,8,-1,11,-5,13,-3,10,0,13,3,11,5,8,1,4,5,3,3,6,0})
        else
            shape(x,y,c,{3,-5,5,-6,8,-1,8,1,5,6,3,5,6,1,6,-1})
            shape(x,y,c,{7,-8,9,-9,13,-2,13,2,9,9,7,8,11,2,11,-2})
        end
    end
end
local function hit(x,y,w,h,fn,info)
    local active=mx>=x and mx<x+w and my>=y and my<y+h
    if active then hits[#hits+1]=fn; hovered=info end
    return active
end
local function button(cx,cy,w,str,fn,on,info)
    local over=hit(cx-w/2,cy-18,w,36,fn,info)
    if on or over then box(cx-w/2,cy-18,w,36,on and "303B23" or "35373D",16) end
    label(cx,cy,str,18,(on or over) and green or white,5)
end
local function iconbutton(x,y,name,fn,tip,active,text)
    local w=text and 82 or 44
    local over=hit(x-w/2,y-21,w,42,fn,tip)
    local c=(active or over) and green or white
    if over then box(x-w/2,y-20,w,40,"313438",12,50) end
    glyph(name,x-(text and 22 or 0),y,c)
    if text then label(x+9,y,text,17,c,5) end
end
local function toggle(which)
    if menu==which then menu=nil else menu=which end
    offset=(menu=="选集") and max(0,episode_index(playlist.current or 1)-3) or 0
    last_move=mp.get_time()
end
local function message(s)
    tip,expires=clean(s,40),mp.get_time()+2
end
local function step() return tonumber(data.jump) or 10 end
-- A seek drains the decoder queue before the next stats sample. Keep the
-- absolute end, never add an old disk duration to the new playhead.
local buffer_end,queue_end=0,0
local function buffered()
    local pos=num("time-pos",0)
    if not mp.get_property_bool("seeking",false) then
        -- The live queue can move ahead of the last engine sample. Keep
        -- that newer endpoint until the next settled sample replaces it.
        local ahead=num("demuxer-cache-duration",0)
        if ahead>0 then queue_end=max(queue_end,pos+ahead) end
    end
    return max(0,max(buffer_end,queue_end)-pos)
end
local function jump(delta)
    mp.commandv("seek",delta,"relative+exact")
    message((delta<0 and "后退 " or "前进 ")..math.abs(delta).." 秒")
end
local function vol(delta)
    local v=clamp(num("volume",100)+delta,0,100)
    mp.set_property_native("mute",false)
    mp.set_property_number("volume",v)
    message("音量 "..floor(v).."%")
end
local function speed(v)
    mp.set_property_number("speed",clamp(v,.25,4))
    message(("%g 倍速"):format(num("speed",1)))
end
local function fullscreen() mp.commandv("cycle","fullscreen") end
local function pause() mp.commandv("cycle","pause") end
local function choose(t,i)
    mp.commandv("script-message","lp-track",t,tostring(i))
    menu=nil
end
local function track_rows(add,sub)
    local t=sub and "sub" or "audio"
    local selected=sub and prop("sid","no") or prop("aid","no")
    local external_id=sub and data.sub or nil
    local lang={chi="中文",zho="中文",zh="中文",chs="简体中文",cht="繁体中文",jpn="日语",eng="英语",en="英语",ja="日语",kor="韩语",fra="法语",yue="粤语"}
    if sub then add("关闭字幕",selected=="no",function() choose(t,-1) end) end
    local n,found=0,false
    for _,v in ipairs(data.tracks or {}) do
        if (v.Type or ""):lower()==(sub and "subtitle" or "audio") then
            local i=v.Index
            local title=v.DisplayTitle or ""
            if title=="" then title=v.Title or "" end
            if title=="" then title=lang[(v.Language or ""):lower()] or v.Language or "" end
            if title=="" then title="轨道 "..i end
            local codec=(v.Codec or ""):upper()
            if codec:find("PGS",1,true) or codec=="SUP" then codec="PGS 图形" end
            if codec~="" and not title:upper():find(codec,1,true) then title=title.." · "..codec end
            if not v.IsExternal then n=n+1 end
            local active=(v.IsExternal and external_id==i) or (not v.IsExternal and selected==tostring(n))
            if sub then title=(v.IsExternal and "外挂   " or "内封   ")..title end
            if v.IsExternal then found=true end
            add(clean(title,16),active,function() choose(t,i) end)
        end
    end
    -- Some original Emby libraries have never probed the file. Native tracks
    -- still have usable local ids, but no server index to report.
    for _,v in ipairs(mp.get_property_native("track-list",{})) do
        if v.type==t and not v.external and v.id>n then
            local id=v.id
            local name=v.title or lang[v.lang] or v.lang or v.codec or ("轨道 "..id)
            add((sub and "内封   " or "")..clean(name,14),v.selected,function()
                mp.set_property_number(t=="sub" and "sid" or "aid",id)
                menu=nil
            end)
            n=n+1
        end
    end
    if n==0 and not found then add(sub and "此版本没有可选字幕" or "此版本没有音轨",false) end
end
local function select_episode(i)
    if i>0 and i~=playlist.current then
        menu=nil
        mp.commandv("script-message","lp-episode",tostring(i))
    end
end
-- Marker resolution and preview generation are local to this item.
local opts,pip,markers,undo,timeline={},nil,nil,nil,nil
local caption={Scale=100,Ink=0,Background=0}
local inks={"#FFFFFF","#FFFFFF","#FFE066","#83E9FF","#AAFFBB"}
local shades={"#00000000","#00000000","#80000000","#BF000000","#FF000000"}
local inkNames={"原色","白色","明黄","浅青","浅绿"}
local shadeNames={"默认","透明","半透黑","深黑","纯黑"}
local function apply_caption(save)
    local c=caption
    local box=c.Background>=2
    local custom=c.Ink>0 or c.Background>0
    local function set(k,v) pcall(mp.set_property,k,tostring(v)) end
    set("sub-ass-override",custom and "force" or (c.Scale~=100 and "scale" or "no"))
    set("sub-scale",c.Scale/100)
    set("sub-color",inks[c.Ink+1])
    set("sub-back-color",shades[c.Background+1])
    set("sub-border-style",box and "background-box" or "outline-and-shadow")
    set("sub-shadow-offset",box and 4 or 0)
    if save then
        mp.commandv("script-message","lp-caption",("%d"):format(c.Scale),("%d"):format(c.Ink),("%d"):format(c.Background))
    end
end
local credits_at,credits_done=nil,false
local thumbs,thumb_step,overlay,request_at={},30,nil,0
local chapter_id,busy_id,hovered_id,hovered_at,capture_id=0,nil,nil,0,0
local function hide_preview()
    if overlay then mp.commandv("overlay-remove",19);overlay=nil end
end
local function reset_extra()
    hide_preview()
    opts,markers,undo,credits_at,credits_done,timeline={},nil,nil,nil,false,nil
    thumbs,chapter_id,busy_id,hovered_id,request_at={},0,nil,nil,0
    capture_id=capture_id+1
end
local function small_window()
    menu=nil
    if pip then
        mp.set_property_native("window-dragging",false)
        mp.set_property_native("border",pip.border)
        mp.set_property_native("ontop",pip.top)
        mp.set_property_number("window-scale",pip.zoom)
        mp.set_property_native("fullscreen",pip.full)
        pip=nil
    else
        pip={border=mp.get_property_bool("border",true),top=mp.get_property_bool("ontop",false),
             full=mp.get_property_bool("fullscreen",false),zoom=num("current-window-scale",num("window-scale",1))}
        mp.set_property_native("fullscreen",false)
        mp.set_property_native("ontop",true)
        mp.set_property_native("border",false)
        mp.set_property_native("window-dragging",true)
        mp.set_property_number("window-scale",min(460/max(num("dwidth",640),1),300/max(num("dheight",360),1)))
    end
    last_move=mp.get_time()
end
local openings={["opening"]=true,["opening credits"]=true,["片头"]=true,["片頭"]=true,
    ["片头曲"]=true,["片頭曲"]=true,["オープニング"]=true}
local endings={["ending"]=true,["ending credits"]=true,["end credits"]=true,credits=true,outro=true,
    ["片尾"]=true,["片尾曲"]=true,["エンディング"]=true}
-- Never infer a skip from numbered chapters or a fixed time grid. Keep the
-- chapter indexes used by preview images unchanged when sorting for playback.
local function read_markers(list,dur)
    local rows={}
    for _,v in ipairs(list or {}) do
        local at=v.time or (v.StartPositionTicks and v.StartPositionTicks/1e7)
        if at and at>=0 and at<dur then
            local name=(v.Name or v.title or ""):lower():gsub("^%s+",""):gsub("%s+$","")
            local kind=(v.MarkerType or ""):lower():gsub("[%s_%-]","")
            rows[#rows+1]={at=at,stop=(v.EndPositionTicks or 0)/1e7,name=name,kind=kind}
        end
    end
    table.sort(rows,function(x,y) return x.at<y.at end)
    local op,intro,ending,first,last,credits,finish
    -- An Intro followed by a separate OP is often the cold open. Prefer OP.
    local boundary=dur
    for i=#rows,1,-1 do
        local r,after=rows[i],rows[i+1]
        if after and after.at>r.at then boundary=after.at end
        r.stop=r.stop>r.at and min(r.stop,boundary) or boundary
        local name,kind=r.name,r.kind
        local token=name:gsub("[%s%p]+%d+$","")
        if kind=="introstart" then first=r
        elseif kind=="introend" then last=r.at
        elseif kind=="creditsstart" or kind=="outrostart" then credits=r
        elseif kind=="creditsend" or kind=="outroend" then finish=r.at
        elseif name=="片头结束" or name=="片頭結束" or name=="intro end" then last=r.at
        elseif name=="片尾结束" or name=="片尾結束" or name=="credits end" then finish=r.at
        elseif r.at<dur*.4 and r.stop-r.at<=360 and r.stop<dur*.55 then
            if openings[token] or token:match("^op%d*$") then op=r
            elseif token=="intro" then intro=r end
        elseif r.at>dur*.6 and (endings[token] or token:match("^ed%d*$")) then
            ending=r
        end
    end
    local m={}
    local start=first or op or intro
    local from=start and start.at or 0
    local to=last or (start and start.stop)
    if to and from<to and to<dur*.55 and (last or to-from<=360) then m.first,m.last=from,to end
    credits=credits or ending
    if credits and credits.at>dur*.5 and credits.at<(finish or credits.stop) then
        m.credits,m.finish=credits.at,finish or credits.stop
    end
    return m
end
local function resolve_markers(dur)
    local m=read_markers(opts.chapters,dur)
    local embedded=read_markers(mp.get_property_native("chapter-list",{}),dur)
    if not m.last then m.first,m.last=embedded.first,embedded.last end
    if not m.credits then m.credits,m.finish=embedded.credits,embedded.finish
    elseif embedded.credits and math.abs(m.credits-embedded.credits)<=2 then
        -- A server may mark only the start. Respect a later scene in the file.
        m.finish=min(m.finish,embedded.finish)
    end
    -- Resolve both ends independently. Estimated windows never appear in
    -- the chapter list. Ignore a configured tail longer than the whole file.
    if not m.credits then
        local seconds=opts.credits_seconds or 0
        m.credits=(seconds>0 and seconds<dur) and dur-seconds or dur*.95
        m.finish=dur
        m.estimated_credits=true
    end
    m.duration=dur
    return m
end
local function next_available(cur,dur)
    local n=playlist.next or 0
    if not data.series or not playlist.ready or n<=0 or n==playlist.current or
       not playlist.rows[n] or dur<=0 or cur>=dur then return false end
    if markers and markers.credits then
        return cur>=markers.credits and cur<markers.finish
    end
    return cur>=dur*.95
end
mp.observe_property("chapter-list","native",function() markers,timeline=nil,nil end)
-- Only real seek points belong to the chapter menu. Merge Emby and native
-- chapter names without changing the indexes used for server preview images.
local marker_labels={introstart="片头开始",introend="片头结束",creditsstart="片尾开始",
    creditsend="片尾结束",outrostart="片尾开始",outroend="片尾结束"}
local function chapter_list(dur)
    if timeline and timeline.duration==dur then return timeline end
    local rows={}
    local function collect(list,server)
        for _,v in ipairs(list or {}) do
            local at=v.time or (v.StartPositionTicks and v.StartPositionTicks/1e7)
            if at and at>=0 and (dur<=0 or at<dur) then
                local name=(v.Name or v.title or ""):gsub("^%s+",""):gsub("%s+$","")
                local kind=(v.MarkerType or ""):lower():gsub("[%s_%-]","")
                local marker=marker_labels[kind]
                if name:lower()==kind or name:lower():match("^chapter[%s.#_%-]*%d+$")
                    or name:match("^章节%s*%d+$") or name:match("^%d+:[%d:]+[.,]?%d*$")
                    or name:match("^%d+$") then name="" end
                local rank=(marker and 8 or 0)+(server and 1 or 0)+(name~="" and 4 or 0)
                rows[#rows+1]={at=at,name=name,marker=marker,rank=rank}
            end
        end
    end
    collect(opts.chapters,true)
    collect(mp.get_property_native("chapter-list",{}),false)
    table.sort(rows,function(a,b)
        if a.at~=b.at then return a.at<b.at end
        return a.rank>b.rank
    end)
    timeline={duration=dur}
    for _,row in ipairs(rows) do
        local prev=timeline[#timeline]
        if not prev or row.at-prev.at>.05 then
            timeline[#timeline+1]=row
        elseif row.rank>prev.rank then
            if row.name=="" then row.name=prev.name end
            timeline[#timeline]=row
        elseif prev.name=="" then
            prev.name=row.name
        end
    end
    for _,row in ipairs(timeline) do
        local label=row.marker
        local key=row.name:lower()
        if not label then
            if key=="op" or key=="opening" or key=="intro" then label="片头"
            elseif key=="ed" or key=="ending" or key=="outro" or key=="credits" then label="片尾" end
        end
        if label then
            if key=="introdb" or label:sub(1,#row.name)==row.name then row.name=label
            else row.name=label.." · "..row.name end
        end
    end
    return timeline
end
local function active_chapter(list,cur)
    local lo,hi=0,#list
    while lo<hi do
        local i=floor((lo+hi+1)/2)
        if list[i].at<=cur then lo=i else hi=i-1 end
    end
    return lo
end
local function open_chapters()
    toggle("章节")
    if menu then
        local i=active_chapter(chapter_list(num("duration",0)),num("time-pos",0))
        offset=max(0,i-3)
    end
end


local function smart_action(now,cur,dur,paused)
    if starting or dur<=0 or not opts.keys then return end
    if not markers or math.abs(markers.duration-dur)>.5 then markers=resolve_markers(dur) end
    local m=markers
    if undo then
        if now<undo.until_at and (not m.credits or cur<m.credits) then return "撤销跳过片头",function()
            mp.commandv("seek",undo.pos,"absolute+exact");undo=nil
        end end
        undo=nil
    end
    if not opts.resumed and not skipped then
        if m.last then
            if cur>=m.first and cur<m.last and not mp.get_property_bool("seeking") then
                local function skip()
                    skipped=true;undo={pos=cur,until_at=mp.get_time()+6}
                    mp.commandv("seek",m.last,"absolute+exact")
                end
                if opts.auto_intro and not paused then skip()
                else return "跳过片头",skip end
            elseif cur>=m.last then skipped=true end
        elseif (data.intro or 0)>0 and data.intro<m.credits and cur<min(data.intro,15) then
            if opts.auto_intro and not paused and not mp.get_property_bool("seeking") then
                skipped=true;undo={pos=cur,until_at=mp.get_time()+6}
                mp.commandv("seek",data.intro,"absolute+exact")
            elseif cur+data.intro<dur then
                return "跳过片头  +"..data.intro.." 秒",function() skipped=true;jump(data.intro) end
            end
        end
    end
    if not credits_done and m.credits and cur>=m.credits and cur<m.finish then
        local function finish()
            credits_done=true
            mp.commandv("seek",m.finish,"absolute+exact")
        end
        if opts.auto_credits then
            credits_at=credits_at or cur
            local left=math.ceil(5-(cur-credits_at))
            if left<=0 and not paused and not mp.get_property_bool("seeking") then finish();return end
            return ("取消跳片尾  %d 秒"):format(max(0,left)),function() credits_done=true end
        end
        return m.estimated_credits and "跳过片尾 · 估计" or "跳过片尾",finish
    else credits_at=nil end
end

-- Only sample an already decoded frame. Never start a second video request.
local function remember_frame()
    if starting or not opts.preview or opts.preview=="" or mp.get_property_bool("seeking") then return end
    local dur,pos=num("duration",0),num("time-pos",0)
    if dur<=0 or pos<=0 or num("width",0)*num("height",0)>8847360 then return end
    thumb_step=max(5,math.ceil(dur/120))
    local slot=floor(pos/thumb_step)
    if thumbs[slot]~=nil then return end
    for _,v in ipairs(opts.chapters or {}) do
        if v.ImageTag and v.ImageTag~="" then return end
    end
    local gen=capture_id
    thumbs[slot]=false
    mp.command_native_async({name="screenshot-raw",flags="video"},function(ok,r)
        if gen~=capture_id or not ok or type(r)~="table" or type(r.data)~="string"
            or not r.w or r.w<=0 or not r.h or r.h<=0 or not r.stride or r.stride<=0 then return end
        if r.format~="bgr0" and r.format~="bgra" and r.format~="rgba" and r.format~="rgb0" then return end
        local rows={}
        local rgb=r.format:sub(1,3)=="rgb"
        local step=max(r.w/192,r.h/108)
        for y=0,107 do
            local row={}
            local yy=floor((y-53.5)*step+r.h*.5)
            for x=0,191 do
                local xx=floor((x-95.5)*step+r.w*.5)
                local j=yy*r.stride+xx*4+1
                if yy<0 or yy>=r.h or xx<0 or xx>=r.w or j+2>#r.data then row[x+1]="\0\0\0\255"
                elseif rgb then
                    local red,g,b=r.data:byte(j,j+2);row[x+1]=string.char(b,g,red,255)
                else row[x+1]=r.data:sub(j,j+2).."\255" end
            end
            rows[y+1]=table.concat(row)
        end
        thumbs[slot]=table.concat(rows)
    end)
end
local function show_preview(cx,pos,now)
    local slot=floor(pos/thumb_step)
    local path,id,frame=opts.preview,"f"..slot,thumbs[slot]
    local ch,nearest=nil,-1
    for i,v in ipairs(opts.chapters or {}) do
        local at=(v.StartPositionTicks or 0)/1e7
        if v.ImageTag and v.ImageTag~="" and at<=pos and at>nearest then ch,nearest=i,at end
    end
    if ch~=hovered_id then hovered_at=now;hovered_id=ch end
    if ch and ch==chapter_id then
        path,id=opts.chapter_preview,"c"..ch
    elseif ch and not busy_id and now-hovered_at>.18 and now-request_at>.45 then
        busy_id,request_at=ch,now
        mp.commandv("script-message","lp-preview",tostring(ch))
    elseif not frame then hide_preview();return end
    if not path or path=="" or (not frame and ch~=chapter_id) then hide_preview();return end
    local x=clamp(floor(cx*scale)-96,10,floor(W*scale)-202)
    local y=floor((sy-72)*scale)-108
    if y<5 then hide_preview();return end
    if overlay and overlay.id==id and overlay.x==x and overlay.y==y then return end
    if frame and (not overlay or overlay.id~=id) then
        local f=io.open(path,"wb");if not f then hide_preview();return end
        f:write(frame);f:close()
    end
    mp.commandv("overlay-add",19,x,y,path,0,"bgra",192,108,768)
    overlay={id=id,x=x,y=y}
end
mp.register_script_message("lp-preview-ready",function(s)
    chapter_id=tonumber(s) or 0;busy_id=nil
    if chapter_id==0 then request_at=mp.get_time()+8 end
end)
mp.add_periodic_timer(2,remember_frame)

-- All lane reservations and cue lifetimes are in media milliseconds. Scale
-- only the next elapsed interval, so changing speed never moves a cue twice.
local dm={size=26,percent=100,area=50,lanes=6,opacity=85}
local function comment_scale(n,save)
    dm.percent=clamp(floor(n+.5),50,170)
    dm.size=26*dm.percent/100
    dm.plan=nil
    if save then mp.commandv("script-message","lp-danmu-scale",tostring(dm.percent)) end
end
local function comment_style(style)
    if type(style)~="table" or not style.Area then return end
    opts.danmu_style=style
    dm.area,dm.lanes,dm.opacity=style.Area,style.Density,style.Opacity
    dm.white=style.Monochrome==true
    dm.faces=style.ConvertFaces~=false
    comment_scale(style.Scale or 100,false)
end
mp.register_script_message("lp-danmu-style",function(s) comment_style(utils.parse_json(s)) end)
local comments=mp.create_osd_overlay("ass-events")
osd.z=1 -- keep the controls and menus above the independent comment layer
local animation
local function hide_native()
    if dm.visible then
        mp.commandv("script-message","lp-danmu-frame","{}")
        dm.visible=false
    end
end
mp.register_script_message("lp-danmu-active",function()
    dm.composed=true
end)
mp.register_script_message("lp-danmu-fallback",function()
    dm.native,dm.visible,dm.composed=false,false,false
end)
local function clear_comments()
    hide_native()
    if animation then animation:kill() end
    if comments.data~="" then comments:remove();comments.data="" end
    dm.plan=nil
end
local function dm_reset()
    clear_comments()
    dm.sources,dm.selected,dm.composed={}, "",false
    dm.enabled,dm.busy,dm.custom,dm.origin=false,false,false,""
    dm.offset,dm.note,dm.choices,dm.lines=0,"",{},{}
end
dm_reset()
local function dm_load(i)
    if dm.busy and i~=0 then return end
    dm.busy,dm.choices=true,{}
    if i~=4 then dm.enabled=i~=0 end
    if i==0 then dm.lines={};clear_comments() end
    offset=0
    mp.commandv("script-message","lp-danmu",tostring(i))
end
mp.register_script_message("lp-danmu-loading",function()
    dm.enabled,dm.busy=true,true
end)
mp.register_script_message("lp-danmu-data",function(s)
    local v=utils.parse_json(s) or {}
    dm.busy,dm.note,dm.choices=false,v.Note or "",v.Choices or {}
    dm.sources,dm.selected={},v.Selected or ""
    for _,s in ipairs(v.Sources or {}) do
        if s.Enabled then table.insert(dm.sources,s) end
    end
    if v.Enabled~=nil then dm.enabled=v.Enabled end
    if v.Custom~=nil and (dm.enabled or v.Custom) then dm.custom=v.Custom end
    if v.Lines or not dm.enabled then dm.lines,dm.plan,dm.origin=v.Lines or {},nil,v.Origin or "" end
    if menu=="弹幕" then offset=0
    elseif #dm.choices>0 then message("打开弹幕菜单选择对应的影片或集数") end
end)
-- Use the output hosting the window, including a move between monitors
-- of equal size. Ignore momentary mode changes while the switch settles.
local function display_rate()
    local hz=num("display-fps",0)
    if hz and hz>=20 and hz<=1000 then return hz end
end
mp.observe_property("display-fps","number",function()
    if dm.plan then dm.plan.readRateAt=mp.get_time()*1000+600 end
end)
-- Same presets as Android. Target 1.2 output pixels per refresh at 1x.
local function travel_seconds(hz)
    if dm.manualTravel then return dm.manualTravel end
    local seconds=floor(W*scale+.5)/(1.2*hz)
    if seconds<9 then return 8 end
    if seconds<11 then return 10 end
    if seconds<14 then return 12 end
    return 16
end
local function reset_lanes(pos,now)
    local hz=display_rate()
    local p={lanes=max(1,min(dm.lanes,floor(H*dm.area/100/(dm.size*1.35)))),
        w=W,h=H,scale=scale,offset=dm.offset,blocked={},active={},free={},clear={},
        clock=pos,now=now,pos=pos,advanced=now,hz=hz,travel=travel_seconds(hz or 60)*1000}
    for word in ((opts.danmu_style or {}).Words or ""):gsub("，",","):gmatch("[^,%s]+") do
        p.blocked[#p.blocked+1]=word
    end
    -- Reconstruct only the recent lanes after a seek. Text is capped at
    -- 70 characters; older rows cannot still be visible.
    local earliest=pos-p.travel*(1+78*dm.size/W)
    local lo,hi=1,#dm.lines+1
    while lo<hi do
        local mid=floor((lo+hi)/2)
        if dm.lines[mid].At<earliest then lo=mid+1 else hi=mid end
    end
    p.next=lo
    dm.plan=p
    return p
end
-- libass does not always select an emoji fallback font. Switch only for
-- emoji runs after escaping input, once per admitted cue. Keep ZWJ and
-- variation selectors in the same run, and never alter the native text.
local function comment_glyphs(text)
    if not text:find("[\226\239\240]") then return text end
    local face=false
    local formatted=text:gsub("[\1-\127\194-\244][\128-\191]*",function(c)
        local a,b,d=c:byte(1,3)
        local emoji=a==240 and b==159 and d<=171 -- U+1F000..U+1FAFF
            or a==226 and b>=152 and b<=158
            or face and (c=="\226\128\141" or c=="\239\184\143")
        if emoji==face then return c end
        face=emoji
        return (face and "{\\fnNoto Emoji}" or "{\\fn}")..c
    end)
    return face and formatted.."{\\fn}" or formatted
end
local function admit(p,line,born)
    local shown=dm.faces and line.FaceText or line.Text
    for _,word in ipairs(p.blocked) do
        if line.Text:find(word,1,true) or (shown~=line.Text and shown:find(word,1,true)) then return end
    end
    local scroll=line.Mode==1
    for k=1,p.lanes do
        local i=line.Mode==4 and p.lanes-k+1 or k
        local available=(scroll and p.free or p.clear)[i]
        if not available or born>=available then
            local text=clean(shown,70)
            local width=0
            for c in text:gmatch("[^\128-\191]") do
                width=width+(c:byte()<128 and .75 or 1.1)*dm.size
            end
            local finish=born+(scroll and p.travel*(1+width/W) or 4000)
            p.clear[i]=finish
            p.free[i]=scroll and finish-p.travel+260 or finish
            if finish>p.clock then
                local alpha=floor(255*(100-dm.opacity)/100)
                local color=dm.white and 16777215 or line.Color or 16777215
                local style=ink(("%06X"):format(color),alpha)
                dm.serial=(dm.serial or 0)+1
                local size=floor(dm.size*scale+.5)
                p.active[#p.active+1]={id=dm.serial,lane=i,born=born,finish=finish,
                    y=floor((8+(i-1)*dm.size*1.35)*scale+.5),scroll=scroll,
                    raw=shown,color=color,
                    text=style..("{\\fs%d\\bord%.1f\\3c&H000000&\\3a&H%02X&\\q2}"):format(size,max(1,size*.055),alpha)..comment_glyphs(text)}
            end
            return
        end
    end
end
-- Change velocity about the current media time. Visible sprites keep their
-- IDs, screen positions and lanes. Re-queue only the offscreen lookahead
-- so upcoming arrivals (including fixed rows) keep their original times.
local function retime(p,travel)
    local ratio=travel/p.travel
    p.travel,p.free,p.clear=travel,{},{}
    local count=0
    for _,row in ipairs(p.active) do
        if row.born<=p.clock and row.finish>p.clock then
            if row.scroll then
                row.born=p.clock+(row.born-p.clock)*ratio
                row.finish=p.clock+(row.finish-p.clock)*ratio
            end
            p.clear[row.lane]=row.finish
            p.free[row.lane]=row.scroll and row.finish-travel+260 or row.finish
            count=count+1
            p.active[count]=row
        end
    end
    for i=#p.active,count+1,-1 do p.active[i]=nil end
    while p.next>1 and dm.lines[p.next-1].At>p.clock do p.next=p.next-1 end
end
local function panel_width()
    return menu=="版本" and min(620,W-64) or (menu=="章节" or menu=="选集" or menu=="信息" or menu=="线路" or menu=="弹幕") and 420 or 338
end
local function draw_comments()
    if starting or standby or pip or not dm.enabled or #dm.lines==0 or not W then
        clear_comments()
        return
    end
    -- mpv can briefly have no time-pos when seeking. Never reconstruct
    -- a scene at zero, or rewind already visible rows to a late decoder PTS.
    local pts=mp.get_property_number("time-pos")
    if not pts and not dm.plan then return end
    local pos=pts and pts*1000-dm.offset or dm.plan.pos
    local now=mp.get_time()*1000
    local speed=clamp(num("speed",1),.25,4)
    local running=not mp.get_property_bool("pause",false) and not mp.get_property_bool("paused-for-cache",false)
        and not mp.get_property_bool("seeking",false)
    local p=dm.plan
    if not p or p.w~=W or p.h~=H or p.scale~=scale or p.offset~=dm.offset
        or pos>p.pos+max(1000,(now-p.now)*max(speed,p.speed or speed)+750) or pos<p.pos-1600 then
        p=reset_lanes(pos,now)
    end
    if pos~=p.pos or not running or not p.running then p.advanced=now end
    -- Do not keep floating across a stalled decoder that hasn't reported
    -- paused-for-cache. Low frame rates can repeat a timestamp for many ticks.
    if running and p.moving_now and now-p.advanced<max(300,100/speed) then
        local delta=max(0,now-p.now)*speed
        local drift=pos-(p.clock+delta)
        if math.abs(drift)>120 then delta=delta+clamp(drift*.01,-delta*.02,delta*.02) end
        p.clock=p.clock+delta
    end
    local moving_now=running and now-p.advanced<max(300,100/speed)
    local clip=menu and (W-panel_width()-24)*scale or 0
    local changed=p.moving_now~=moving_now or p.speed~=speed or p.clip~=clip
    if p.readRateAt and now>=p.readRateAt then
        p.hz,p.readRateAt=display_rate(),nil
    end
    local travel=travel_seconds(p.hz or 60)*1000
    if p.travel~=travel then
        retime(p,travel)
        changed=true
    end
    p.clip=clip
    p.moving_now=moving_now
    p.running,p.pos,p.now,p.speed=running,pos,now,speed
    -- Schedule scrolling text just beyond the right edge. This gives
    -- DirectWrite half a second of wall time at every playback rate.
    -- Reserve lanes in media order, including any intervening fixed rows.
    local through=p.clock+(dm.native and moving_now and 500*speed or 0)
    while p.next<=#dm.lines and dm.lines[p.next].At<=through do
        local line=dm.lines[p.next]
        admit(p,line,line.At)
        p.next=p.next+1
    end
    local keep,moving,pending=0,false,0
    for _,row in ipairs(p.active) do
        if row.finish>p.clock then
            keep=keep+1
            p.active[keep]=row
            moving=moving or row.scroll
            if not row.scroll and row.born>p.clock then pending=pending+1 end
        end
    end
    changed=changed or p.serial~=dm.serial or keep~=#p.active or pending~=p.pending
    p.serial,p.pending=dm.serial,pending
    for i=#p.active,keep+1,-1 do p.active[i]=nil end
    local width,height=floor(W*scale+.5),floor(H*scale+.5)
    local function left(row)
        return row.scroll and width*(1-(p.clock-row.born)/p.travel) or width/2
    end
    -- Submit on cue, speed or playback state changes. DirectComposition
    -- interpolates each retained glyph surface on the monitor's own clock.
    -- Clip the panel instead of tearing down the compositor, changing
    -- fonts and restarting every active animation when a menu opens.
    local native=dm.native and keep>pending
    -- Native motion needs no per-frame commands. On the ASS path
    -- pace redraws to the display instead of assuming a 60 Hz monitor.
    animation.timeout=native and 1/40 or 1/max(60,min(144,p.hz or 60))
    if not native then hide_native() end
    if keep==pending or native then
        if comments.data~="" then comments:remove();comments.data="" end
        if native and (changed or not dm.visible) then
            local rows={}
            for _,row in ipairs(p.active) do
                if row.scroll or row.born<=p.clock then
                    rows[#rows+1]={id=row.id,text=row.raw,color=row.color,x=left(row),
                        y=row.y,scroll=row.scroll}
                end
            end
            local data=utils.format_json({at=now/1000,width=width,clip=clip,size=dm.size*scale,
                opacity=dm.opacity/100,monochrome=dm.white,seconds=p.travel/1000/speed,running=moving_now,rows=rows})
            if data then
                mp.commandv("script-message","lp-danmu-frame",data)
                dm.visible=true
            else
                hide_native()
                dm.native=false
            end
        end
    else
        -- A renderer fallback can inherit rows already queued offscreen.
        local layer=assdraw.ass_new()
        for _,row in ipairs(p.active) do
            if row.born<=p.clock then
                layer:new_event(); layer:an(row.scroll and 7 or 8)
                layer:pos(left(row),row.y)
                layer:append(row.text)
            end
        end
        if comments.data~=layer.text or comments.res_x~=width or comments.res_y~=height then
            comments.res_x,comments.res_y,comments.data=width,height,layer.text
            comments:update()
        end
    end
    if moving and running then
        if not animation:is_enabled() then animation:resume() end
    else animation:kill() end
end
-- The heavier control bar stays at 20 Hz. Only moving comments request
-- animation ticks, leaving paused, empty and fixed-only scenes idle.
animation=mp.add_periodic_timer(1/60,draw_comments,true)
mp.register_event("seek",clear_comments)
-- A suspended timer cannot see a resume until the next UI poll. Process
-- these transitions on mpv's notification, also for keyboard controls.
local function transport_changed(name)
    if standby or starting then return end
    draw_comments()
    if name~="paused-for-cache" then mp.commandv("script-message","lp-transport") end
end
mp.observe_property("pause","bool",transport_changed)
mp.observe_property("paused-for-cache","bool",transport_changed)
mp.observe_property("speed","number",transport_changed)
local function dm_menu(add)
    if opts.danmu_disabled then add("请先到设置 → 弹幕开启总开关");return end
    add(dm.enabled and "关闭弹幕" or "开启弹幕",dm.enabled,function() dm_load(dm.enabled and 0 or 1) end)
    if dm.busy then add("正在读取…");return end
    add("导入本地弹幕  ·  XML / JSON",false,function() dm_load(4) end)
    if dm.note~="" then
        local source=(dm.origin~="" and #dm.lines>0) and dm.origin.." · " or ""
        add(clean(source..dm.note,20))
    end
    if not dm.enabled then
        add(dm.custom and "开启后向自定义来源发送片名和季集号" or "优先本服，缺失时匹配已启用的来源")
        return
    end
    add("文字大小",false,nil,true)
    add("重新匹配",false,function() dm_load(1) end)
    add("粘贴公开分集链接到公共弹幕库",false,function() dm_load(99999) end)
    add("按当前片名搜索",false,function() dm_load(2) end)
    add("仅尝试本服弹幕",false,function() dm_load(3) end)
    if #dm.sources>0 then
        add("全部来源 · 并发匹配",dm.selected=="",function() dm_load(100000) end)
        for i,s in ipairs(dm.sources) do
            add("仅用 "..clean(s.Name,16),s.ID==dm.selected,function() dm_load(100000+i) end)
        end
    end
    for i,row in ipairs(dm.choices) do
        add(clean(row.Label,20),false,function() dm_load(i+4) end)
    end
    add(("时间偏移　%+.1f 秒　·　重置"):format(dm.offset/1000),false,function() dm.offset=0 end)
    add("提前 0.5 秒",false,function() dm.offset=max(-120000,dm.offset-500) end)
    add("延后 0.5 秒",false,function() dm.offset=min(120000,dm.offset+500) end)
    local function cycle(key,title,values,unit)
        add(title.."　"..dm[key]..unit.."　›",false,function()
            for i,v in ipairs(values) do
                if dm[key]==v then
                    dm[key]=values[i%#values+1]
                    dm.plan=nil
                    break
                end
            end
        end)
    end
    cycle("area","显示区域",{25,50,75},"%")
    cycle("lanes","密度",{3,6,10}," 行")
    cycle("opacity","不透明度",{55,70,85,100},"%")
    local seconds=travel_seconds(dm.plan and dm.plan.hz or display_rate() or 60)
    local mode=dm.manualTravel and "" or "自动 · "
    add("滚过一屏　"..mode..seconds.." 秒　›",false,function()
        dm.manualTravel=({[0]=8,[8]=10,[10]=12,[12]=16})[dm.manualTravel or 0]
    end)
end

local function panel()
    if not menu then return end
    local rows={}
    local function add(name,on,cb,zoom) rows[#rows+1]={name=name,on=on,cb=cb,zoom=zoom} end
    local title=menu
    local chapter_count
    if menu=="章节" then
        local list=chapter_list(num("duration",0))
        chapter_count=#list
        title="章节  "..chapter_count
        local active=active_chapter(list,num("time-pos",0))
        local page=min(chapter_count,max(2,floor((H-198)/38)))
        offset=clamp(offset,0,chapter_count-page)
        for i=offset+1,offset+page do
            local row=list[i]
            local name=row.name~="" and row.name or "章节 "..i
            rows[i]={time=clock(row.at),name=clean(name,14),on=i==active,cb=function()
                menu=nil
                mp.commandv("seek",row.at,"absolute+exact")
            end}
        end
    elseif menu=="弹幕" then
        dm_menu(add)
    elseif menu=="字幕" or menu=="音轨" then
        if menu=="字幕" then
            add("字幕颜色　"..inkNames[caption.Ink+1].."　›",false,function()
                caption.Ink=(caption.Ink+1)%#inks; apply_caption(true)
            end)
            add("字幕背景　"..shadeNames[caption.Background+1].."　›",false,function()
                caption.Background=(caption.Background+1)%#shades; apply_caption(true)
            end)
            add("重置字幕样式",false,function()
                caption={Scale=100,Ink=0,Background=0};apply_caption(true)
            end)
        end
        track_rows(add,menu=="字幕")
    elseif menu=="倍速" then
        for _,v in ipairs({.5,.75,1,1.25,1.5,1.75,2,2.5,3}) do
            add(v==1 and "1.0 倍   ·   正常速度" or ("%g 倍"):format(v),
                math.abs(num("speed",1)-v)<.001,function() speed(v); menu=nil end)
        end
    elseif menu=="版本" then
        for i,v in ipairs(opts.versions or {}) do
            add(clean(v.label,45),v.id==opts.active,function()
                menu=nil
                if v.id~=opts.active then
                    message("正在切换版本，保留播放位置")
                    mp.commandv("script-message","lp-edition",tostring(i))
                end
            end)
        end
    elseif menu=="线路" then
        local lanes=opts.lanes or {}
        local page=min(#lanes,max(2,floor((H-198)/38)))
        offset=clamp(offset,0,#lanes-page)
        for i=offset+1,offset+page do
            rows[i]={name=clean(lanes[i],18),on=(stats.Selected or 0)==i-1,cb=function()
                menu=nil
                mp.commandv("script-message","lp-route",tostring(i))
            end}
        end
    elseif menu=="画面" then
        add("播放信息与流量",false,function() toggle("信息") end)
        add("后退 "..step().." 秒",false,function() jump(-step());menu=nil end)
        add("前进 "..step().." 秒",false,function() jump(step());menu=nil end)
        add("画中画",pip~=nil,small_window)
        local ratio=num("video-aspect-override",-1)
        for _,kv in ipairs({{"原始比例",-1},{"宽屏   16 : 9",16/9},{"经典   4 : 3",4/3},{"影院   2.35 : 1",2.35}}) do
            add(kv[1],math.abs(ratio-kv[2])<.001,function() mp.set_property_number("video-aspect-override",kv[2]) end)
        end
        add("裁切黑边并铺满",num("panscan",0)>0,function() mp.set_property_number("panscan",1-num("panscan",0)) end)
        add("窗口置顶",mp.get_property_bool("ontop"),function() mp.commandv("cycle","ontop") end)
    elseif menu=="选集" then
        if not playlist.ready then add("正在加载剧集…")
        elseif #playlist.rows==0 then add("暂时没有可用剧集")
        else
            -- Render only the visible slice, even for long-running series.
            local n=#playlist.rows
            local page=min(n,max(2,floor((H-198)/38)))
            offset=clamp(offset,0,n-page)
            for i=offset+1,offset+page do
                local original=episode_index(i)
                rows[i]={name=clean(playlist.rows[original],18),on=original==playlist.current,cb=function() select_episode(original) end}
            end
        end
    elseif menu=="信息" then
        local function mb(k)
            local bytes=stats[k] or 0
            if bytes<1024 then return floor(bytes).." B" end
            if bytes<1048576 then return ("%.1f KiB"):format(bytes/1024) end
            if bytes<1073741824 then return ("%.1f MiB"):format(bytes/1048576) end
            return ("%.2f GiB"):format(bytes/1073741824)
        end
        add("播放线路    "..clean(stats.Route or "连接中",16),false,function() toggle("线路") end)
        if (stats.Selected or 0)>0 then add("本次指定    "..clean((opts.lanes or {})[stats.Selected+1],15)) end
        add("诊断    "..(stats.Diagnostic or "启动中").."  ·  掉帧 "..(stats.Dropped or 0))
        if dm.enabled and #dm.lines>0 then
            local mode=dm.composed and "系统合成" or dm.native and "等待首条弹幕" or "播放器绘制"
            add("弹幕绘制    "..mode)
            local hz=dm.plan and dm.plan.hz or display_rate()
            add(("弹幕窗口    %d × %d · %s"):format(floor(W*scale+.5),floor(H*scale+.5),
                hz and ("%.2f Hz"):format(hz) or "按 60 Hz 估算"))
        end
        if (stats.Remaining or 0)>0 then add("定时停止    "..clock(stats.Remaining)) end
        if opts.last_episode then add("本集播完后停止连播") end
        if stats.Preloaded then add("已从下一集预缓存起播") end
        if stats.NextState then
            local quality=stats.NextQuality and (stats.NextQuality.."p  ") or ""
            local amount=stats.NextBytes and ("  "..mb("NextBytes")) or ""
            add("下一集    "..quality..stats.NextState..amount)
        end
        add("线路流量    "..mb("RouteBytes"))
        add("当前下载    "..mb("Rate").."/s")
        add("本次接收    "..mb("Received"))
        add("上次缓存回读    "..mb("Reused"))
        if stats.CacheNotice and stats.CacheNotice~="" then add("磁盘不可用，当前使用内存缓冲") end
        add("原画直放    "..num("width",0).." × "..num("height",0))
        add("片源与解码    "..(stats.Video or prop("hwdec-current","…")))
        add("画面帧率    "..("%.2f fps"):format(num("estimated-vf-fps",num("container-fps",0))))
        add("播放缓冲    "..("%.1f 秒"):format(buffered()))
        if stats.Plan then add((stats.Plan.Limited and "磁盘限额    " or "预读目标    ")..stats.Plan.Basis.."  ·  "..("%.1f MiB"):format(stats.Plan.Bytes/1048576)) end
        add("读取策略    "..clean(stats.ReadPolicy or "等待节点",24))
        add("视频请求    "..((stats.Requests or 0)-(stats.Redirects or 0)).." 次")
        add("有效流量    "..mb("Unique"))
        add("重复流量    "..("%.2f MiB"):format(((stats.Received or 0)-(stats.Unique or 0))/1048576))
        add("缓存回读    "..mb("Cached"))
        add("播放授权    "..(stats.InfoMs or 0).." 毫秒")
        add("缓存检查    "..(stats.CacheMs or 0).." 毫秒")
        if stats.ReadyMs then add("起播总耗时    "..stats.ReadyMs.." 毫秒") end
        add("视频首字节    "..(stats.FirstMs or 0).." 毫秒")
        add("入口跳转    "..(stats.EntryMs or 0).." 毫秒")
        add("等待连接    "..(stats.ConnectMs or 0).." 毫秒")
        if (stats.IndexMs or 0)>0 then add("尾段响应    "..stats.IndexMs.." 毫秒") end
        if (stats.IndexReadMs or 0)>0 then add("索引读完    "..stats.IndexReadMs.." 毫秒") end
    end
    local foot=menu=="字幕" and 94 or menu=="音轨" and 54 or 10
    local total=chapter_count or menu=="线路" and #(opts.lanes or {}) or (menu=="选集" and #playlist.rows>0) and #playlist.rows or #rows
    local count=min(total,max(2,floor((H-188-foot)/38)))
    offset=clamp(offset,0,total-count)
    local pw=panel_width()
    local ph=58+count*38+foot
    local x,y=W-pw-24,sy-24-ph
    box(x,y,pw,ph,bg,16,10)
    hit(x,y,pw,ph,function()end)
    label(x+20,y+28,title,22)
    if menu=="选集" and #playlist.rows>1 then
        button(x+pw-226,y+28,64,episode_reverse and "正序" or "倒序",function()
            episode_reverse=not episode_reverse
            offset=0
        end)
    end
    if total>count then
        button(x+pw-158,y+28,46,"上页",function() offset=offset-count end)
        button(x+pw-105,y+28,46,"下页",function() offset=offset+count end)
    end
    button(x+pw-40,y+28,52,"收起",function() menu=nil end,false)
    for i=1,count do
        local r,top=rows[i+offset],y+54+(i-1)*38
        local over=r.cb and hit(x+10,top,pw-20,36,r.cb)
        if r.on or over then box(x+10,top,pw-20,36,r.on and "1F4034" or "2C3541",7) end
        if r.time then label(x+22,top+18,r.time,17,r.on and green or dim) end
        label(x+(r.time and 114 or 22),top+18,r.name,18,r.on and green or white)
        if r.zoom then
            button(x+pw-185,top+18,42,"-",function() comment_scale(dm.percent-5,true) end)
            button(x+pw-115,top+18,82,dm.percent.."%",function() comment_scale(100,true) end,false,"恢复 100%")
            button(x+pw-45,top+18,42,"+",function() comment_scale(dm.percent+5,true) end)
        end
        if r.on then box(x+pw-32,top+14,8,8,green,4) end
    end
    if foot>10 then
        local function step(row,desc,key,delta,low,high)
            local v=num(key,0)
            local cy=y+count*38+82+(row-1)*40
            local function set(n)
                if key=="sub-scale" then
                    caption.Scale=floor(clamp(n,low,high)*100+.5)
                    apply_caption(true)
                else mp.set_property_number(key,clamp(n,low,high)) end
            end
            label(x+22,cy,desc,17,dim)
            button(x+166,cy,34,"-",function() set(v-delta) end)
            button(x+224,cy,74,key=="sub-scale" and ("%d%%"):format(floor(v*100+.5)) or ("%+.1fs"):format(v),
              function() set(key=="sub-scale" and 1 or 0) end,false,"点击复位")
            button(x+284,cy,34,"+",function() set(v+delta) end)
        end
        box(x+18,y+count*38+58,pw-36,1,"384450")
        if menu=="字幕" then
            step(1,"字幕同步","sub-delay",.1,-60,60)
            step(2,"字幕大小","sub-scale",.1,.6,2)
        else step(1,"音频同步","audio-delay",.1,-10,10) end
    end
end

local function ratio()
    return clamp((mx-x0)/(x1-x0),0,1)
end
local stalled,wait_choice=nil,false
local function update()
    if standby then return end
    local w,h=mp.get_osd_size()
    if w<1 or h<1 then return end
    scale=min(w/1000,h/480,max(1,h/800))
    W,H=w/scale,h/scale
    local x,y=mp.get_mouse_pos()
    local now=mp.get_time()
    if mx~=x/scale or my~=y/scale then last_move=now end
    mx,my=x/scale,y/scale
    local paused=mp.get_property_bool("pause",false)
    if not starting and not paused and not mp.get_property_bool("seeking",false) and mp.get_property_bool("paused-for-cache",false) then
        stalled=stalled or now
    else stalled=nil;wait_choice=false end
    local offer=stalled and now-stalled>5.5 and not wait_choice and not menu and not pip
    local visible=offer or starting or paused or drag or menu or now-last_move<2.6
    local cur,dur=num("time-pos",0),num("duration",0)
    local action,invoke=smart_action(now,cur,dur,paused)
    local next_ready=next_available(cur,dur)
    local show_action=not starting and not menu and not drag and not pip and (next_ready or action)
    if not visible or starting or menu or pip then hide_preview() end
    local new_pos=visible and floor(100-11100/H) or 100
    if new_pos~=sub_pos then
        mp.set_property_number("sub-pos",new_pos)
        sub_pos=new_pos
    end
    hits,hovered={},nil
    a=assdraw.ass_new()
    if not animation:is_enabled() then draw_comments() end
    if not visible and not show_action and now>=expires then
        if drawn then osd:remove(); drawn=false end
        return
    end
    if starting then
        box(0,0,W,H,bg)
        local cx,cy=W/2,H/2
        label(cx,cy-50,"Loser Player",32,white,5)
        label(cx,cy+2,data.title and "正在读取视频信息…" or "正在连接播放节点…",20,dim,5)
        box(cx-105,cy+45,210,4,"30414C",2)
        box(cx-27+78*math.sin(now*3.5),cy+45,54,4,green,2)
    elseif visible and pip then
        box(15,H-100,W-30,85,bg,12,45)
        local function mini(x,str,fn)
            hit(x-106,H-96,212,78,fn)
            label(x,H-57,str,36,white,5)
        end
        mini(150,paused and "继续" or "暂停",pause)
        label(W/2,H-57,clock(cur),32,white,5)
        mini(W-150,"退出小窗",small_window)
    elseif visible then
        local dur=num("duration",0)
        local pos=num("time-pos",0)
        local buffer=buffered()
        x0,x1,sy=38,W-38,H-88
        local cy=H-49
        if drag=="seek" then seek_target=ratio()*dur end
        local progress=clamp((seek_target or pos)/max(.001,dur),0,1)
        local cached=clamp((pos+buffer)/max(.001,dur),0,1)
        scrim(true,132)
        iconbutton(46,42,"back",function() mp.commandv("stop") end,"结束播放并返回")
        local title=clean(data.title or "原画播放",floor((W-635)/24))
        label(78,42,title,22)
        local width,height=num("width",0),num("height",0)
        if height>0 then
            local n=0
            for char in title:gmatch("[%z\1-\127\194-\244][\128-\191]*") do n=n+(#char>1 and 1 or .58) end
            local badge=(width>=7000 or height>=4000) and "8K" or (width>=3500 or height>=2000) and "4K" or
                (width>=2400 or height>=1350) and "1440p" or (width>=1800 or height>=1000) and "1080p" or
                (width>=1200 or height>=700) and "720p" or height>0 and height.."p" or ""
            local curve=prop("video-params/gamma","")
            if curve=="pq" or curve=="hlg" then badge=badge.." HDR" end
            local bx=93+n*20
            local bw=20+#badge*8
            if bx+bw<W-448 then
                box(bx,30,bw,24,"B0B4BD",5,72);box(bx+1,31,bw-2,22,bg,4,25)
                label(bx+bw/2,42,badge,14,white,5)
            end
        end
        button(W-396,42,80,dm.busy and "匹配中" or #dm.choices>0 and "选弹幕" or "弹幕",function() toggle("弹幕") end,menu=="弹幕" or dm.enabled,"弹幕与同步")
        if #(opts.versions or {})>1 then
            button(W-286,42,72,"版本",function() toggle("版本") end,menu=="版本","切换播放版本")
        else
        glyph("audio",W-328,42,green)
        label(W-308,42,("%.1f MB/s"):format((stats.Rate or 0)/1000000),16)
        end
        button(W-186,42,65,"线路",function() toggle("线路") end,menu=="线路","播放线路")
        if data.series then button(W-118,42,62,"选集",function() toggle("选集") end,menu=="选集") end
        local pinned=mp.get_property_bool("ontop")
        iconbutton(W-51,42,"pin",function() mp.commandv("cycle","ontop") end,pinned and "取消置顶" or "窗口置顶",pinned)
        if #(opts.versions or {})<=1 then hit(W-349,22,128,40,function() toggle("信息") end,"播放信息与流量") end
        scrim(false,176)
        hit(18,H-112,W-36,98,function() end)
        local over=hit(x0-3,sy-14,x1-x0+6,27,"seek")
        local knob=x0+(x1-x0)*progress
        local thick=(over or drag=="seek") and 7 or 4
        box(x0,sy-thick/2,x1-x0,thick,"3B464F",4)
        box(x0,sy-thick/2,(x1-x0)*cached,thick,"73818E",4)
        box(x0,sy-thick/2,knob-x0,thick,green,4)
        local chapters=chapter_list(dur)
        if dur>0 and #chapters<=150 then
            for _,chapter in ipairs(chapters) do
                local px=x0+(x1-x0)*chapter.at/dur
                if px>x0+1 and px<x1-1 then box(px-1,sy-thick/2,2,thick,"090a0c") end
            end
        end
        if over or drag=="seek" then box(knob-11,sy-11,22,22,green,11,186) end
        box(knob-6,sy-6,12,12,green,6)
        if over or drag=="seek" then
            local pad=max(126,108/scale)
            local cx=clamp(mx,pad,W-pad)
            local at=dur*ratio()
            if not menu then show_preview(cx,at,now) end
            local active=chapters[active_chapter(chapters,at)]
            local name=active and clean(active.name,10) or ""
            local pw=max(name~="" and 244 or 118,202/scale)
            local ph=overlay and 116/scale or 0
            box(cx-pw/2,sy-72-ph,pw,49+ph,bg,10,14)
            label(cx,sy-46,(name~="" and name.."   " or "")..clock(at),16,white,5)
        else hide_preview() end
        iconbutton(48,cy,paused and "play" or "pause",pause,paused and "继续播放" or "暂停")
        local next=playlist.next or 0
        if data.series and next>0 and next~=playlist.current then
            iconbutton(96,cy,"next",function() select_episode(next) end,"播放下一集")
        else
            button(100,cy,54,"+"..step(),function() jump(step()) end,false,"前进 "..step().." 秒")
        end
        local muted=mp.get_property_bool("mute",false)
        iconbutton(151,cy,muted and "mute" or "volume",function() mp.commandv("cycle","mute") end,muted and "取消静音" or "静音")
        local vl,vr=179,clamp(W-860,250,288)
        label(vr+33,cy,clock(seek_target or pos).."  /  "..clock(dur),18)
        hit(vl-4,cy-15,vr-vl+8,30,"volume",("音量 %d%%"):format(floor(num("volume",100))))
        if drag=="volume" then
            mp.set_property_native("mute",false)
            mp.set_property_number("volume",floor(clamp((mx-vl)/(vr-vl),0,1)*100+.5))
        end
        local level=clamp(num("volume",100),0,100)
        box(vl,cy-2,vr-vl,4,"73747A",2)
        box(vl,cy-2,(vr-vl)*level/100,4,muted and dim or white,2)
        box(vl+(vr-vl)*level/100-5,cy-5,10,10,white,5)
        button(W-470,cy,77,("%g×"):format(num("speed",1)),function() toggle("倍速") end,menu=="倍速","播放速度")
        iconbutton(W-381,cy,"chapters",open_chapters,"章节列表",menu=="章节","章节")
        iconbutton(W-285,cy,"audio",function() toggle("音轨") end,"音轨与同步",menu=="音轨","音轨")
        iconbutton(W-190,cy,"sub",function() toggle("字幕") end,"字幕与样式",menu=="字幕","字幕")
        iconbutton(W-121,cy,"settings",function() toggle("画面") end,"画面设置",menu=="画面")
        iconbutton(W-76,cy,"pip",small_window,"画中画")
        local full=mp.get_property_bool("fullscreen")
        iconbutton(W-31,cy,full and "restore" or "full",fullscreen,full and "退出全屏" or "全屏")
        if offer then
            local cx,cy=W/2,H/2
            box(cx-218,cy-61,436,122,bg,16,12)
            label(cx,cy-28,"缓冲较久  ·  已保留进度 "..clock(cur),19,white,5)
            if #(opts.versions or {})>1 then button(cx-130,cy+21,110,"换版本",function() toggle("版本") end) end
            button(cx,cy+21,110,"切换线路",function() toggle("线路") end)
            button(cx+130,cy+21,110,"继续等待",function() wait_choice=true end)
        end
        panel()
        if hovered and not drag and not menu then
            local ax=clamp(mx,105,W-105)
            local ty=my<77 and 91 or sy-48
            box(ax-88,ty-17,176,34,bg,8)
            label(ax,ty,hovered,16,white,5)
        end
    end
    if show_action then
        local cx,cy=W-126,H-151
        if next_ready then
            box(cx-96,cy-21,192,42,bg,12,16)
            button(cx,cy,184,"播放下一集",function() select_episode(playlist.next) end,true)
            cx=cx-208
        end
        if action then
            box(cx-96,cy-21,192,42,bg,12,16)
            button(cx,cy,184,action,invoke,true)
        end
    end
    if now<expires then
        local n=min(W-60,max(180,#tip*8+40))
        box((W-n)/2,82,n,43,bg,10,12)
        label(W/2,104,tip,19,white,5)
    end
    osd.res_x,osd.res_y,osd.data=floor(W),floor(H),a.text
    osd:update()
    drawn=true
end

local last_button=0
local function click(e)
    last_move=mp.get_time()
    update()
    local action=hits[#hits]
    if e.event=="down" then
        if action or menu then last_button=last_move end
        if action=="seek" or action=="volume" then
            menu=nil
            drag=action
            update()
        elseif action then action()
        elseif menu then menu=nil
        else pending_click=mp.add_timeout(.22,function() pending_click=nil; pause() end) end
    elseif e.event=="up" then
        if not e.canceled and drag=="seek" and seek_target then mp.commandv("seek",seek_target,"absolute+exact") end
        drag,seek_target=nil,nil
    end
    update()
end
local function key(k,fn,repeated)
    mp.add_forced_key_binding(k,"lp-"..k,fn,{repeatable=repeated or false})
end
mp.add_forced_key_binding("MBTN_LEFT","lp-click",click,{complex=true})
key("MBTN_LEFT_DBL",function()
    if pending_click then pending_click:kill();pending_click=nil end
    if #hits==0 and mp.get_time()-last_button>.35 then fullscreen() end
end)
key("MBTN_RIGHT",function() toggle("字幕") end)
local function wheel(n)
    if menu then offset=offset-n else vol(n*4) end
end
key("WHEEL_UP",function() wheel(1) end)
key("WHEEL_DOWN",function() wheel(-1) end)
local function set_keys(value)
    local keys={}
    for code in (value or ""):gmatch("[^,]+") do
        code=code:gsub("%s+","")
        keys[#keys+1]=#code==1 and code:lower() or code:upper()
    end
    if #keys~=6 then keys={"SPACE","LEFT","RIGHT","f","o","e"} end
    local commands={pause,function() jump(-step()) end,function() jump(step()) end,fullscreen,small_window,
        function() if (playlist.next or 0)>0 then select_episode(playlist.next) else message("暂无下一集") end end}
    for i,k in ipairs(keys) do
        mp.remove_key_binding("lp-custom-"..i)
        mp.add_forced_key_binding(k,"lp-custom-"..i,commands[i],{repeatable=i==2 or i==3})
    end
end
set_keys("")
key("n",function() toggle("线路") end)
mp.register_script_message("lp-options",function(s)
    opts=utils.parse_json(s) or {}; markers,timeline=nil,nil
    if type(opts.caption)=="table" then caption=opts.caption;apply_caption(false) end
    dm.native=opts.native_danmu==true
    comment_style(opts.danmu_style)
    set_keys(opts.keys)
end)
key("m",function() mp.commandv("cycle","mute");last_move=mp.get_time() end)
key("s",function() toggle("字幕") end)
key("a",function() toggle("音轨") end)
key("i",function() toggle("信息") end)
key("q",function() mp.commandv("stop") end)
key("CLOSE_WIN",function() mp.commandv("stop") end)
key("ESC",function()
    if pip then small_window() elseif menu then menu=nil elseif drag then drag,seek_target=nil,nil else mp.set_property_native("fullscreen",false) end
end)

key("UP",function() vol(5) end,true)
key("DOWN",function() vol(-5) end,true)
key("[",function() speed(num("speed",1)-.25) end,true)
key("]",function() speed(num("speed",1)+.25) end,true)
mp.register_script_message("lp-standby",function()
    dm_reset()
    if pip then small_window() end
    standby=true
    reset_extra()
    starting,menu,drag=true,nil,nil
    data,stats,playlist={},{},{rows={}}
    osd:remove()
end)
mp.register_script_message("lp-reset",function()
    dm_reset()
    standby=false
    reset_extra()
    data,stats,playlist={},{},{rows={}}
    starting,skipped,menu,drag,offset=true,false,nil,nil,0
    seek_target,expires,buffer_end,queue_end=nil,0,0,0
    if pending_click then pending_click:kill();pending_click=nil end
    last_move=mp.get_time()
end)
mp.register_script_message("lp-list",function(s)
    playlist=utils.parse_json(s) or {}
    playlist.rows=playlist.rows or {}
    playlist.ready=true
    if type(playlist.reverse)=="boolean" then episode_reverse=playlist.reverse end
    if menu=="选集" then offset=max(0,episode_index(playlist.current or 1)-3) end
end)
mp.register_script_message("lp-state",function(s)
    data=utils.parse_json(s) or {}
end)
mp.register_script_message("lp-stats",function(s)
    stats=utils.parse_json(s) or {}
    if stats.BufferEndMs and not mp.get_property_bool("seeking",false) then
        buffer_end,queue_end=stats.BufferEndMs/1000,0
    end
end)
mp.register_script_message("lp-notice",message)
mp.commandv("script-message","lp-ready")
mp.register_event("playback-restart",function() starting=false;last_move=mp.get_time() end)
-- A very short local start can finish while the script thread is launching.
if mp.get_property_number("time-pos") then starting=false end
mp.add_periodic_timer(1/20,update)
