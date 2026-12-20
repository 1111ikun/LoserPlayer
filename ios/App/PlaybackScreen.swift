import SwiftUI
import AVFoundation

private final class VideoCanvas:UIView {
    override class var layerClass:AnyClass {
        #if targetEnvironment(simulator)
        return CALayer.self
        #else
        return MTLCreateSystemDefaultDevice() == nil ? CALayer.self : CAMetalLayer.self
        #endif
    }
    var onReady:((CALayer)->Void)?
    override func layoutSubviews() {
        super.layoutSubviews()
        guard let screen = window?.screen, bounds.width>0, bounds.height>0 else { return }
        let surface=layer
        surface.contentsScale=screen.nativeScale
        if let metal=surface as? CAMetalLayer {
            metal.drawableSize=CGSize(width:bounds.width*screen.nativeScale,height:bounds.height*screen.nativeScale)
        } else { surface.contentsGravity = .resizeAspect }
        if let launch = onReady { onReady = nil; launch(surface) }
    }
    override func didMoveToWindow() { super.didMoveToWindow(); setNeedsLayout() }
}
private struct VideoSurface:UIViewRepresentable {
    let launch:(CALayer)->Void
    func makeUIView(context:Context) -> VideoCanvas {
        let view = VideoCanvas()
        view.backgroundColor = .black
        view.onReady = launch
        return view
    }
    func updateUIView(_ view:VideoCanvas,context:Context) {}
}

struct PlaybackScreen:View {
    let request:PlayRequest
    let login:Int64
    @State private var next:PlayRequest?
    @State private var count = 1
    @Environment(\.dismiss) var dismiss
    var body:some View {
        let current = next ?? request
        PhoneControls(request:current,login:login,number:count,retry:{ next = $0 }) { item in
            if let item {
                next = PlayRequest(item:item,source:item.rows("MediaSources").first ?? [:],start:item.position,audio:nil,subtitle:nil)
                count += 1
            } else { dismiss() }
        }.id(current.id)
    }
}

private struct PhoneControls:View {
    let request:PlayRequest
    let login:Int64
    let number:Int
    let retry:(PlayRequest) -> Void
    let complete:(Record?) -> Void
    @State private var pendingEpisode:Record?
    @State private var canRestart = true
    @StateObject private var player = PhonePlayer()
    @State private var show = true
    @State private var panel = ""
    @State private var drag:Double?
    @State private var switching = false
    @State private var reset = 0
    @Environment(\.scenePhase) var phase
    var body:some View {
        ZStack {
            Color.black.ignoresSafeArea()
            VideoSurface { layer in
                Task { await player.start(request,login:login,layer:layer) }
            }.ignoresSafeArea()
            Rectangle().fill(Color.black.opacity(show ? 0.24 : 0.001)).ignoresSafeArea().onTapGesture {
                show.toggle(); reset += 1
            }
            if !player.problem.isEmpty {
                VStack(spacing:18) {
                    Text((pendingEpisode ?? request.item).title).font(.headline)
                    Text(player.problem).multilineTextAlignment(.center)
                    Button("重试") {
                        if let target = pendingEpisode { advance(target) }
                        else { replay(player.ready ? Int64(player.time*1e7) : request.start) }
                    }.buttonStyle(.borderedProminent)
                    Button("返回") { exit() }.buttonStyle(.bordered)
                }.padding()
            } else {
                if show && !switching { controls }
                if player.waiting || switching {
                    VStack(spacing:10) {
                        ProgressView().tint(.white)
                        Text(switching ? "正在加载选中的剧集" : player.ready ? "正在缓冲，已保留播放位置" :
                            request.start>0 ? "准备从 "+clockTime(Double(request.start)/1e7)+" 继续播放" : "正在准备播放")
                        Button("返回") { exit() }
                    }.padding().background(.black.opacity(0.72),in:RoundedRectangle(cornerRadius:16))
                }
                VStack {
                    Spacer()
                    HStack {
                        Spacer()
                        if request.start>0 && player.ready && canRestart && !player.inCredits {
                            chip("从头播放") { replay(0) }
                        }
                        if player.introOrigin != nil { chip("撤销跳过片头") { player.undoIntro() } }
                        if player.canSkipIntro { chip("跳过片头") { player.skipIntro() } }
                        if player.inCredits {
                            if player.countdown>0 {
                                chip("取消跳过 · "+String(player.countdown)) { player.cancelCredits() }
                            } else {
                                let bonus = (player.timeline.credits?.upperBound ?? player.duration)<player.duration
                                chip(bonus ? "跳到彩蛋" : "跳过片尾") { player.skipCredits() }
                            }
                            if player.nextEpisode != nil { chip("下一集") { advance() } }
                        }
                    }.padding(.horizontal,20).padding(.bottom,show ? 128 : 24)
                }
            }
        }
        .overlay(alignment:.top) {
            if !player.notice.isEmpty {
                Text(player.notice).padding().background(.ultraThinMaterial,in:Capsule()).padding(.top,52)
                    .task(id:player.notice) {
                        do { try await Task.sleep(nanoseconds:3_500_000_000) } catch { return }
                        player.notice = ""
                    }
            }
        }
        .task(id:player.ready) {
            guard player.ready else { return }
            do { try await Task.sleep(nanoseconds:6_000_000_000) } catch { return }
            canRestart = false
        }
        .statusBarHidden(true)
        .task(id:reset) {
            do { try await Task.sleep(nanoseconds:4_000_000_000) } catch { return }
            if player.ready && !player.paused && drag == nil { show = false }
        }
        .onChange(of:player.ready) { _ in reset += 1 }
        .onChange(of:player.paused) { _ in reset += 1 }
        .onChange(of:phase) { if $0 == .background { player.pause(true) } }
        .onReceive(NotificationCenter.default.publisher(for:AVAudioSession.interruptionNotification)) { event in
            if (event.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt) == AVAudioSession.InterruptionType.began.rawValue {
                player.pause(true)
            }
        }
        .onChange(of:player.finished) { ended in
            if ended {
                let maxEpisodes = Int(player.media.int("EpisodeLimit"))
                if player.media.flag("AutoNext") && player.nextEpisode != nil && (maxEpisodes==0 || number<maxEpisodes) {
                    advance()
                } else { exit() }
            }
        }
        .onDisappear { player.close() }
        .sheet(isPresented:Binding(get:{ !panel.isEmpty },set:{ if !$0 { panel = ""; show = true; reset += 1 } })) {
            PlaybackList(player:player,title:panel,current:request.item.id) { item in
                panel = ""
                if item.id != request.item.id { advance(item) }
            }.presentationDetents([.medium,.large])
        }
    }
    private var controls:some View {
        VStack(spacing:6) {
            HStack {
                Button { exit() } label: { Image(systemName:"chevron.left").frame(width:36,height:44) }
                Text(request.item.title).font(.headline).lineLimit(1)
                Spacer()
                if !player.episodes.isEmpty { Button("选集") { panel = "选集" } }
                Button("章节") { panel = "章节" }
                Button { panel = "播放信息" } label: { Image(systemName:"info.circle").frame(width:34,height:44) }
            }
            Spacer()
            if player.ready && !player.waiting {
                HStack(spacing:38) {
                    Button { player.seek(player.time-player.media.number("Jump")); reset += 1 } label: {
                        Image(systemName:"gobackward").font(.title)
                    }
                    Button { player.toggle() } label: {
                        Image(systemName:player.paused ? "play.circle.fill" : "pause.circle.fill").font(.system(size:62))
                    }
                    Button { player.seek(player.time+player.media.number("Jump")); reset += 1 } label: {
                        Image(systemName:"goforward").font(.title)
                    }
                }.shadow(radius:6)
            }
            Spacer()
            if player.ready && player.duration>0 {
                HStack {
                    Text(clockTime(drag ?? player.time))
                    Spacer()
                    Text(clockTime(player.duration))
                }.font(.caption.monospacedDigit())
                scrubber
            }
            HStack {
                Button("音轨") { panel = "音轨" }
                Spacer()
                Button("字幕") { panel = "字幕" }
                Spacer()
                Menu {
                    ForEach([0.5,0.75,1,1.25,1.5,1.75,2,3],id:\.self) { value in
                        Button(String(format:"%g×",value)) { player.changeSpeed(value) }
                    }
                } label: { Text(String(format:"%g×",player.speed)) }
                Spacer()
                Button("线路") { panel = "线路" }
            }.frame(height:42)
        }.foregroundColor(.white).tint(.white).padding(.horizontal,20).padding(.vertical,6)
            .background(LinearGradient(colors:[.black.opacity(0.7),.clear,.clear,.black.opacity(0.8)],startPoint:.top,endPoint:.bottom).ignoresSafeArea())
    }
    private var scrubber:some View {
        let duration = max(1,player.duration)
        return GeometryReader { geo in
            let width = max(1,geo.size.width)
            let played = min(width,max(0,width * CGFloat((drag ?? player.time)/duration)))
            ZStack(alignment:.leading) {
                Capsule().fill(Color.white.opacity(0.23)).frame(height:4)
                Capsule().fill(Color.cyan.opacity(0.65)).frame(width:min(width,width*CGFloat(player.buffered/duration)),height:4)
                Capsule().fill(Color.lime).frame(width:played,height:4)
                ForEach(player.timeline.chapters) { point in
                    Rectangle().fill(Color.white).frame(width:1,height:8).offset(x:width * CGFloat(point.at/duration))
                }
                Circle().fill(Color.lime).frame(width:14,height:14).offset(x:played-7)
            }.frame(maxWidth:.infinity,minHeight:30,alignment:.leading).contentShape(Rectangle())
            .gesture(DragGesture(minimumDistance:0).onChanged { value in
                drag = max(0,min(1,Double(value.location.x/width)))*duration
            }.onEnded { _ in
                if let target = drag { player.seek(target) }
                drag = nil
                reset += 1
            })
        }.frame(height:30)
    }
    private func chip(_ text:String,action:@escaping ()->Void) -> some View {
        Button(text,action:action).buttonStyle(.borderedProminent).foregroundColor(.ink)
    }
    private func exit() { switching = false; player.close(); complete(nil) }
    private func replay(_ ticks:Int64) {
        player.close()
        retry(PlayRequest(item:request.item,source:request.source,start:ticks,
            audio:player.chosenAudio ?? request.audio,subtitle:player.chosenSubtitle ?? request.subtitle))
    }
    private func advance(_ choice:Record? = nil) {
        guard !switching, let target = choice ?? player.nextEpisode else { return }
        switching = true
        pendingEpisode = target
        player.problem = ""
        if player.ready && !player.paused && !player.finished { player.pause(true) }
        Task {
            do {
                let detail = try await Engine.call("detail",["ID":target.id],login:login)
                guard switching else { return }
                player.close()
                complete(detail)
            } catch {
                guard switching else { return }
                switching = false
                player.problem = error.localizedDescription
            }
        }
    }
}

private struct PlaybackList:View {
    @ObservedObject var player:PhonePlayer
    let title:String
    let current:String
    let choose:(Record)->Void
    @Environment(\.dismiss) var dismiss
    var body:some View {
        NavigationStack {
            ScrollViewReader { proxy in
            List {
                switch title {
                case "选集":
                    ForEach(player.episodes,id:\.id) { row in
                        Button {
                            dismiss()
                            choose(row)
                        } label: {
                            HStack {
                                Text(row.title)
                                if current==row.id { Image(systemName:"play.fill") }
                            }
                        }.id(row.id)
                    }
                case "章节":
                    if player.timeline.chapters.isEmpty { Text("暂无章节").foregroundColor(.secondary) }
                    ForEach(Array(player.timeline.chapters.enumerated()),id:\.offset) { i,point in
                        Button {
                            player.seek(point.at)
                            dismiss()
                        } label: {
                            HStack {
                                Text(point.name=="章节" ? "章节 \(i+1)" : point.name)
                                Spacer()
                                Text(clockTime(point.at)).monospacedDigit().foregroundColor(.secondary)
                            }
                        }
                    }
                case "音轨","字幕":
                    let audio = title=="音轨"
                    let tracks = player.media.rows("Tracks").filter { $0.text("Type").lowercased() == (audio ? "audio" : "subtitle") }
                    if !audio { Button("关闭字幕") { player.selectSubtitle(-1); dismiss() } }
                    ForEach(tracks.indices,id:\.self) { n in
                        let row = tracks[n]
                        let index = Int(row.int("Index"))
                        Button {
                            if audio { player.selectAudio(index) } else { player.selectSubtitle(index) }
                            dismiss()
                        } label: {
                            HStack {
                                Text(row.trackName)
                                if index == (audio ? player.chosenAudio : player.chosenSubtitle) { Image(systemName:"checkmark") }
                            }
                        }
                    }
                case "线路":
                    ForEach(player.lanes.indices,id:\.self) { n in
                        Button(player.lanes[n]) { player.changeLane(n); dismiss() }
                    }
                default:
                    LabeledContent("解码",value:player.hardware.isEmpty || player.hardware=="no" ? "软件解码" : player.hardware)
                    LabeledContent("线路",value:player.stats.text("Route"))
                    LabeledContent("下载速度",value:bytes(player.rate)+"/s")
                    LabeledContent("本次下载",value:bytes(player.stats.int("Received")))
                    LabeledContent("代理流量",value:bytes(player.stats.int("ProxyBytes")))
                    LabeledContent("缓存复用",value:bytes(player.stats.int("Reused")))
                    LabeledContent("分段策略",value:player.stats.text("ReadPolicy"))
                }
            }.onAppear {
                if title=="选集" { proxy.scrollTo(current,anchor:.center) }
            }
            }.navigationTitle(title).navigationBarTitleDisplayMode(.inline)
            .toolbar { Button("完成") { dismiss() } }
        }
    }
}
