import SwiftUI
import AVFoundation
import Network

// All calls into a player run on this queue. The layer outlives the native
// handle, including asynchronous teardown when leaving the playback screen.
final class Decoder {
    private let queue = DispatchQueue(label:"player.decoder",qos:.userInitiated)
    private var handle:UnsafeMutableRawPointer?
    private let layer:CALayer
    private let metal:Bool
    private var refresh:DispatchSourceTimer?
    private var imageQueued=false
    init(layer:CALayer) {
        self.layer=layer
        self.metal=layer is CAMetalLayer
    }
    // All render API calls share the decoder queue. Do not accumulate frame
    // buffers if UI delivery slows, and leave GPU-backed devices on gpu-next.
    private func drawFrame(){
        guard let handle, !imageQueued else { return }
        let w=lp_player_number(handle,"dwidth"), h=lp_player_number(handle,"dheight")
        guard w.isFinite,h.isFinite,w>0,h>0 else { return }
        let scale=min(1,960/max(w,h))
        let width=max(16,(Int(w*scale)+15)/16*16)
        let height=max(1,Int(Double(width)*min(h/w,10)))
        let count=width*height*4
        let rgb=UnsafeMutableRawPointer.allocate(byteCount:count,alignment:64)
        guard lp_player_frame(handle,Int32(width),Int32(height),rgb) != 0 else {
            rgb.deallocate()
            return
        }
        let data=Data(bytesNoCopy:rgb,count:count,deallocator:.custom{ptr,_ in ptr.deallocate()})
        guard let provider=CGDataProvider(data:data as CFData),
              let image=CGImage(width:width,height:height,bitsPerComponent:8,bitsPerPixel:32,bytesPerRow:width*4,
                 space:CGColorSpaceCreateDeviceRGB(),bitmapInfo:CGBitmapInfo(rawValue:CGImageAlphaInfo.noneSkipLast.rawValue),
                 provider:provider,decode:nil,shouldInterpolate:true,intent:.defaultIntent) else { return }
        imageQueued=true
        DispatchQueue.main.async { [self] in
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            layer.contents=image
            CATransaction.commit()
            queue.async { [self] in imageQueued=false }
        }
    }
    func start(_ media:Record,_ ticks:Int64) async -> Bool {
        await withCheckedContinuation { continuation in
            queue.async { [self] in
                handle = lp_player_create(metal ? Unmanaged.passUnretained(layer).toOpaque() : nil,
                    media.int("Key"),media.int("Size"),Double(ticks)/1e7,media.flag("Software") ? 1 : 0,media.flag("SDR") ? 1 : 0,
                    Bundle.main.url(forResource:"SubtitleFonts",withExtension:nil)?.path ?? "")
                if handle != nil && !metal {
                    let timer=DispatchSource.makeTimerSource(queue:queue)
                    timer.setEventHandler { [weak self] in self?.drawFrame() }
                    timer.schedule(deadline:.now(),repeating:.milliseconds(32))
                    timer.resume()
                    refresh=timer
                }
                continuation.resume(returning:handle != nil)
            }
        }
    }
    func command(_ cmd:String,_ param:String,_ option:String? = nil) {
        queue.async { [self] in
            guard let handle else { return }
            if let option { lp_player_command(handle,cmd,param,option) }
            else { lp_player_command(handle,cmd,param,nil) }
        }
    }
    func stop() {
        queue.async { [self] in
            refresh?.cancel()
            refresh=nil
            lp_player_destroy(handle)
            handle = nil
            let retained = layer
            DispatchQueue.main.async { _ = retained }
        }
    }
    struct Status {
        var events:Int32 = 0
        var time = 0.0, duration = 0.0, queued = 0.0
        var paused = false, buffering = false
        var chapters:[Chapter] = []
        var hardware = ""
    }
    func snapshot() async -> Status {
        await withCheckedContinuation { continuation in
            queue.async { [self] in
                var s = Status()
                guard let handle else { continuation.resume(returning:s); return }
                func text(_ name:String) -> String {
                    guard let raw = lp_player_string(handle,name) else { return "" }
                    defer { lp_release(raw) }
                    return String(cString:raw)
                }
                s.events = lp_player_events(handle)
                s.time = lp_player_number(handle,"time-pos")
                s.duration = lp_player_number(handle,"duration")
                s.queued = max(0,lp_player_number(handle,"demuxer-cache-duration"))
                s.paused = text("pause")=="yes"
                s.buffering = text("paused-for-cache")=="yes"
                if s.events & 3 != 0 {
                    s.hardware = text("hwdec-current")
                    let count = max(0,min(2048,lp_player_number(handle,"chapter-list/count")))
                    for i in 0..<Int(count) {
                        let at = lp_player_number(handle,"chapter-list/\(i)/time")
                        s.chapters.append(Chapter(at:at,title:text("chapter-list/\(i)/title")))
                    }
                }
                continuation.resume(returning:s)
            }
        }
    }
}

@MainActor final class PhonePlayer:ObservableObject {
    @Published var media:Record = [:]
    @Published var stats:Record = [:]
    @Published var timeline = Timeline()
    @Published var time = 0.0
    @Published var duration = 0.0
    @Published var buffered = 0.0
    @Published var ready = false
    @Published var paused = false
    @Published var waiting = true
    @Published var problem = ""
    @Published var hardware = ""
    @Published var finished = false
    @Published var nextEpisode:Record?
    @Published var episodes:[Record] = []
    @Published var notice = ""
    @Published var introOrigin:Double?
    @Published var countdown = 0
    private var introDeadline = 0.0
    private var creditsElapsed = 0.0
    private var subtitleRevision = 0
    private var owner:Int64 = 0
    @Published var chosenAudio:Int?
    @Published var chosenSubtitle:Int?
    @Published var speed = 1.0
    @Published var rate:Int64 = 0
    private var decoder:Decoder?
    private var session:Int64 = 0
    private var stopped = false, started = false
    private var watched = 0.0, lastTime = 0.0, lastReport = 0.0, lastStats = 0.0
    private var pickedAudio = false, pickedSubtitle = false, skipped = false, creditsSkipped = false
    private var loadedSubs = [Int:Int]()
    private let reports = DispatchQueue(label:"player.progress")
    private let network = NWPathMonitor()
    private var original:PlayRequest?
    private var fileChapters:[Chapter] = []
    private var statsPending = false
    private var monitor:Task<Void,Never>?
    var canSkipIntro:Bool {
        original?.start == 0 && !skipped && timeline.intro?.contains(time)==true
    }
    var inCredits:Bool { timeline.credits?.contains(time)==true }
    func start(_ request:PlayRequest,login:Int64,layer:CALayer) async {
        guard original == nil && !stopped else { return }
        original = request
        owner = login
        let item = request.item
        let source = request.source
        network.start(queue:DispatchQueue.global(qos:.utility))
        var args:Record = ["ID":item.id,"Source":source.id,"Series":item.text("SeriesId"),"Title":item.title,
                           "Position":request.start,"Duration":item.int("RunTimeTicks"),
                           "Chapters":source["Chapters"] as? [Record] ?? item.rows("Chapters")]
        if let audio = request.audio { args["Audio"] = audio }
        if let subtitle = request.subtitle { args["Subtitle"] = subtitle }
        do {
            let audio = AVAudioSession.sharedInstance()
            try audio.setCategory(.playback,mode:.moviePlayback)
            try audio.setActive(true)
            args["Metered"] = network.currentPath.isExpensive || network.currentPath.isConstrained
            let data = try await Engine.call("play",args,login:login)
            let key = data.int("Key")
            guard !stopped, !Task.isCancelled else {
                _ = try? await Engine.call("close",["Key":key])
                return
            }
            session = key
            media = data
            duration = data.number("Duration")/1e7
            time = Double(request.start)/1e7
            chosenAudio = data["ChosenAudio"] as? Int
            chosenSubtitle = data["ChosenSubtitle"] as? Int
            speed = data.number("Speed") > 0 ? data.number("Speed") : 1
            pickedAudio = request.audio != nil
            pickedSubtitle = request.subtitle != nil
            let player = Decoder(layer:layer)
            decoder = player
            let ok = await player.start(data,request.start)
            if stopped { return }
            guard ok else { throw PlayerError("无法启动视频解码器") }
            UIApplication.shared.isIdleTimerDisabled = true
            lastStats = ProcessInfo.processInfo.systemUptime - 1
            monitor = Task { [weak self] in
                while !Task.isCancelled {
                    let s = await player.snapshot()
                    guard let self, !self.stopped else { break }
                    self.tick(s)
                    try? await Task.sleep(nanoseconds:300_000_000)
                }
            }
            if !item.text("SeriesId").isEmpty {
                let episodes = try? await Engine.call("playlist",["Series":item.text("SeriesId")],login:login).rows()
                guard !stopped else { return }
                if let episodes, let index = episodes.firstIndex(where:{ $0.id==item.id }) {
                    self.episodes = episodes
                    let current = episodes[index]
                    let season = current.int("ParentIndexNumber")
                    nextEpisode = episodes.dropFirst(index+1).first {
                        let other = $0.int("ParentIndexNumber")
                        return (season>0 && other>season) || (other==season && $0.int("IndexNumber")>current.int("IndexNumber"))
                    }
                }
            }
        } catch { problem = error.localizedDescription; close() }
    }
    private func tick(_ s:Decoder.Status) {
        if s.events & 8 != 0 { problem = "无法播放该版本，请检查线路或切换片源"; close(); return }
        if s.events & 1 != 0 {
            changeSpeed(speed)
            if let audio = chosenAudio { selectAudio(audio,user:false) }
            if let sub = chosenSubtitle { selectSubtitle(sub,user:false) }
        }
        if s.duration.isFinite && s.duration>0 { duration = s.duration }
        if s.events & 3 != 0 {
            hardware = s.hardware
            if !s.chapters.isEmpty { fileChapters = s.chapters }
            let server = media.rows("Chapters").map { Chapter(at:$0.number("StartPositionTicks")/1e7,
                end:$0.number("EndPositionTicks")/1e7,title:$0.text("Name"),marker:$0.text("MarkerType")) }
            timeline = Timeline(server:server,file:fileChapters,duration:duration,head:media.number("Intro"),tail:media.number("Credits"))
        }
        if s.events & 2 != 0 { ready = true }
        paused = s.paused
        waiting = !ready || s.buffering
        if ready && s.time.isFinite && s.time>=0 { time = s.time }
        if s.events & 4 != 0 {
            time = duration
            close(completed:true)
            finished = true
            return
        }
        let now = ProcessInfo.processInfo.systemUptime
        if ready && !started { started = true; report("Start") }
        let elapsed = lastTime>0 ? min(0.6,max(0,now-lastTime)) : 0
        if ready && !paused && !waiting { watched += elapsed }
        if introOrigin != nil && now > introDeadline { introOrigin = nil }
        if !inCredits { creditsElapsed = 0; countdown = 0 }
        lastTime = now
        if ready && now-lastReport>=12 { report("TimeUpdate") }
        if ready && !paused && !waiting {
            if canSkipIntro && media.flag("AutoIntro") { skipIntro() }
            if inCredits && media.flag("AutoCredits") && !creditsSkipped {
                creditsElapsed += elapsed
                countdown = max(0,Int(ceil(5-creditsElapsed)))
                if countdown==0 { skipCredits() }
            }
        }
        if !statsPending && now-lastStats>=1 {
            let delta = max(1,now-lastStats)
            lastStats = now
            statsPending = true
            let key = session
            let request:Record = ["Key":key,"Duration":ticks(duration),"Position":ticks(time),
                "Ready":ready,"Paused":paused,"Seeking":waiting,"Buffered":s.queued]
            Task {
                defer { statsPending = false }
                guard let info = try? await Engine.call("stats",request), session==key else { return }
                rate = max(0,Int64(Double(info.int("Received")-stats.int("Received"))/delta))
                stats = info
                let disk = duration*info.number("DiskAhead")/max(1,media.number("Size"))
                buffered = min(duration,time+s.queued+disk)
            }
        }
    }
    func selectAudio(_ index:Int,user:Bool = true) {
        guard let ordinal = (media["AudioTracks"] as? [Int])?.firstIndex(of:index) else { return }
        decoder?.command("set","aid",String(ordinal+1))
        chosenAudio = index
        if user { pickedAudio = true }
    }
    func selectSubtitle(_ index:Int,user:Bool = true) {
        subtitleRevision += 1
        let revision = subtitleRevision
        if index<0 {
            decoder?.command("set","sid","no")
        } else if let ordinal = (media["SubTracks"] as? [Int])?.firstIndex(of:index) {
            decoder?.command("set","sid",String(ordinal+1))
        } else if let ordinal = loadedSubs[index] {
            decoder?.command("set","sid",String(ordinal))
        } else {
            let key = session
            Task {
                let path = try? await Engine.call("subtitle",["Key":key,"Offset":index]).text("Value")
                guard session==key, subtitleRevision==revision, !stopped else { return }
                guard let path, !path.isEmpty else {
                    if !user { chosenSubtitle = nil }
                    notice = "外挂字幕加载失败，请重新选择字幕"
                    return
                }
                loadedSubs[index] = ((media["SubTracks"] as? [Int])?.count ?? 0)+loadedSubs.count+1
                decoder?.command("sub-add",path,"select")
                chosenSubtitle = index
                if user { pickedSubtitle = true }
            }
            return
        }
        chosenSubtitle = index
        if user { pickedSubtitle = true }
    }
    var lanes:[String] { media["Lanes"] as? [String] ?? [] }
    func changeLane(_ index:Int) {
        let key = session
        Task {
            do { try await Engine.call("switch-lane",["Key":key,"Offset":index]) }
            catch { if key==session { notice = "切换线路失败，保留原线路。"+error.localizedDescription } }
        }
    }
    func changeSpeed(_ value:Double) { speed = value; decoder?.command("set","speed",String(value)) }
    func toggle() { pause(!paused) }
    func pause(_ value:Bool) {
        paused = value
        decoder?.command("set","pause",value ? "yes" : "no")
        if ready { report(value ? "Pause" : "Unpause") }
    }
    func seek(_ target:Double) {
        time = min(max(0,target),duration)
        decoder?.command("seek",String(time),"absolute+exact")
    }
    func skipIntro() {
        if let point = timeline.intro?.upperBound {
            introOrigin = time
            introDeadline = ProcessInfo.processInfo.systemUptime+6
            skipped = true
            seek(point)
        }
    }
    func undoIntro() { if let origin = introOrigin { introOrigin = nil; seek(origin) } }
    func cancelCredits() { creditsSkipped = true; countdown = 0 }
    func skipCredits() { if let point = timeline.credits?.upperBound { cancelCredits(); seek(point) } }
    private func ticks(_ seconds:Double) -> Int64 { Int64(min(1e9,max(0,seconds))*1e7) }
    private func report(_ event:String,completed:Bool = false) {
        let key = session
        guard key != 0 else { return }
        lastReport = ProcessInfo.processInfo.systemUptime
        var data:Record = ["Key":key,"Position":ticks(time),"Duration":ticks(duration),"WatchedMs":Int64(watched*1000),
            "Paused":paused,"Event":event,"Completed":completed,"PickedAudio":pickedAudio,"PickedSubtitle":pickedSubtitle]
        if let audio = chosenAudio { data["Audio"] = audio }
        if let subtitle = chosenSubtitle { data["Subtitle"] = subtitle }
        let args = data
        let send = started || completed
        let login = owner
        reports.async {
            if send {
                do { _ = try Engine.sync("report",args) }
                catch {
                    if event=="Stopped" {
                        DispatchQueue.main.async {
                            NotificationCenter.default.post(name:.progressReportFailed,object:login)
                        }
                    }
                }
            }
            if event=="Stopped" { _ = try? Engine.sync("close",["Key":key]) }
        }
    }
    func close(completed:Bool = false) {
        if stopped { return }
        stopped = true
        monitor?.cancel()
        monitor = nil
        network.cancel()
        if session != 0 { lp_cancel(session) }
        decoder?.stop()
        decoder = nil
        report("Stopped",completed:completed)
        session = 0
        UIApplication.shared.isIdleTimerDisabled = false
        try? AVAudioSession.sharedInstance().setActive(false,options:.notifyOthersOnDeactivation)
    }
}
