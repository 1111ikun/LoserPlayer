import SwiftUI

struct PlayRequest: Identifiable {
    let id = UUID()
    let item:Record
    let source:Record
    let start:Int64
    let audio:Int?
    let subtitle:Int?
}

struct DetailPage:View {
    let id:String
    var initialSeason = ""
    var initialEpisode:Record?
    @State private var anchor:Record?
    @State private var seasonsReady = false
    @EnvironmentObject var account:Account
    @State private var detail:Record = [:]
    @State private var editions = EditionSelection()
    @State private var similar:[Record] = []
    @State private var seasons:[Record] = []
    @State private var season = ""
    @State private var favorite = false
    @State private var sending = false
    @State private var problem = ""
    @State private var expanded = false
    @State private var request:PlayRequest?
    @State private var retry = 0
    var body:some View {
        ScrollView {
            LazyVStack(alignment:.leading,spacing:18) {
                if !problem.isEmpty {
                    Text(problem).foregroundColor(.orange).padding(.horizontal)
                    Button("重试") { retry += 1 }.padding(.horizontal)
                } else if detail.isEmpty { ProgressView().frame(maxWidth:.infinity) }
                if !detail.isEmpty {
                    let cover = detail.text("Type") == "Series" ? (anchor ?? detail) : detail
                    Artwork(item:cover,mode:2).id(cover.id).aspectRatio(16/9,contentMode:.fit)
                        .overlay(LinearGradient(colors:[.clear,.ink],startPoint:.center,endPoint:.bottom))
                    VStack(alignment:.leading,spacing:14) {
                        HStack {
                            Text(detail.title).font(.title.bold())
                            EditionBadge(source:editions.current(detail))
                            Spacer()
                            Button { Task { await toggleFavorite() } } label: {
                                Image(systemName:favorite ? "heart.fill" : "heart").font(.title2)
                                    .accessibilityLabel(favorite ? "取消收藏" : "收藏")
                            }.disabled(sending)
                        }
                        let year = detail.int("ProductionYear")
                        let genres = (detail["Genres"] as? [String] ?? []).prefix(3)
                        Text(([year > 0 ? String(year) : ""] + genres).filter { !$0.isEmpty }.joined(separator:"  ·  "))
                            .font(.footnote).foregroundColor(.secondary)
                        if detail.text("Type")=="Series" {
                            ScrollView(.horizontal,showsIndicators:false) {
                                HStack {
                                    ForEach(seasons.indices,id:\.self) { i in
                                        let row = seasons[i]
                                        Button(row.title) {
                                            if season != row.id { anchor = nil; season = row.id }
                                        }
                                            .buttonStyle(.bordered).tint(season==row.id ? .lime : .gray)
                                    }
                                }
                            }
                            if seasonsReady { Episodes(series:id,season:season,anchor:$anchor).id(season) }
                        } else {
                            SourcePanel(item:detail,index:$editions.index,audio:$editions.audio,subtitle:$editions.subtitle,enriched:$editions.enriched) { request = $0 }.id(detail.id)
                            if detail.text("Type")=="Episode" && !detail.text("SeriesId").isEmpty {
                                NavigationLink("全部剧集") {
                                    DetailPage(id:detail.text("SeriesId"),initialSeason:detail.text("SeasonId"),initialEpisode:detail)
                                }
                            }
                        }
                        if !detail.text("Overview").isEmpty {
                            Button { expanded.toggle() } label: {
                                Text(detail.text("Overview")).lineLimit(expanded ? nil : 3).multilineTextAlignment(.leading)
                                    .font(.subheadline).foregroundColor(.secondary)
                            }
                        }
                    }.padding(.horizontal,17)
                    Shelf(title:"演职人员",records:detail.rows("People").map { person in
                        var p = person
                        p["Type"] = "Person"
                        return p
                    })
                    Shelf(title:"更多类似",records:similar)
                    EditionList(item:detail,selection:$editions)
                }
            }
        }
        .background(Color.ink).navigationBarTitleDisplayMode(.inline)
        .task(id:retry) { await load() }
        .fullScreenCover(item:$request,onDismiss:{ account.revision += 1; retry += 1 }) {
            PlaybackScreen(request:$0,login:account.login)
        }
    }
    private func load() async {
        problem = ""
        do {
            let result = try await Engine.call("detail",["ID":id],login:account.login)
            if Task.isCancelled { return }
            editions.load(result,previous:detail)
            detail = result
            favorite = result.object("UserData").flag("IsFavorite")
            if result.text("Type")=="Series" {
                seasons = try await Engine.call("browse",["Kind":"detail-seasons","ID":id],login:account.login).rows()
                if season.isEmpty {
                    anchor = initialEpisode
                    if anchor==nil && initialSeason.isEmpty {
                        let resume = try? await Engine.call("browse",["Kind":"resume","Refresh":true],login:account.login)
                        anchor = resume?.rows().first { $0.text("SeriesId")==id && $0.position>0 }
                    }
                    let intended = initialSeason.isEmpty ? (anchor?.text("SeasonId") ?? "") : initialSeason
                    let number = anchor?.int("ParentIndexNumber")
                    let byID = seasons.first { $0.id == intended }
                    let byNumber = seasons.first { $0.int("IndexNumber")==number }
                    let regular = seasons.first { $0.int("IndexNumber")>0 }
                    season = (byID ?? byNumber ?? regular ?? seasons.first)?.id ?? ""
                }
                seasonsReady = true
            }
            let recommendations = try? await Engine.call("browse",["Kind":"similar","ID":id],login:account.login)
            similar = recommendations?.rows() ?? []
        } catch { problem = error.localizedDescription }
    }
    private func toggleFavorite() async {
        sending = true
        favorite.toggle()
        defer { sending = false }
        do {
            try await Engine.call("favorite",["ID":id,"Offset":favorite ? 1 : 0],login:account.login)
            account.revision += 1
        } catch { favorite.toggle(); problem = error.localizedDescription }
    }
}

struct Episodes:View {
    let series:String
    let season:String
    @Binding var anchor:Record?
    @EnvironmentObject var account:Account
    @State private var items:[Record] = []
    @State private var busy = false
    @State private var done = false
    @State private var problem = ""
    var body:some View {
        VStack(alignment:.leading) {
            ScrollViewReader { proxy in
            ScrollView(.horizontal,showsIndicators:false) {
                LazyHStack(alignment:.top) {
                    ForEach(items.indices,id:\.self) { i in
                        MediaCard(item:items[i],wide:true).frame(width:172)
                            .overlay(RoundedRectangle(cornerRadius:13).stroke(items[i].id==anchor?.id ? Color.lime : .clear,lineWidth:2))
                            .simultaneousGesture(TapGesture().onEnded { anchor = items[i] })
                            .id(items[i].id)
                            .onAppear { if i>=items.count-3 && !done { Task { await load() } } }
                    }
                    if busy { ProgressView() }
                    else if !done { Button("更多剧集") { Task { await load() } } }
                }
            }.frame(height:156)
            .task {
                await load()
                if let anchor {
                    for _ in 0..<19 {
                        if items.contains(where:{ $0.id==anchor.id }) || done || !problem.isEmpty || Task.isCancelled { break }
                        await load()
                    }
                    await Task.yield()
                    if !Task.isCancelled { proxy.scrollTo(anchor.id,anchor:.center) }
                }
            }
            }
            if !problem.isEmpty { Text(problem).foregroundColor(.orange) }
            if done && items.isEmpty { Text("暂无剧集").foregroundColor(.secondary) }
        }
    }
    private func load() async {
        guard !busy && !done else { return }
        busy = true
        defer { busy = false }
        problem = ""
        do {
            let data = try await Engine.call("browse",["Kind":"episode-page","Series":series,"ID":season,"Offset":items.count],login:account.login)
            let more = data.rows()
            let known = Set(items.map(\.id))
            let new = more.filter { !known.contains($0.id) }
            items += new
            done = new.isEmpty || (data.int("TotalRecordCount") > 0 && Int64(items.count) >= data.int("TotalRecordCount"))
        } catch { problem = error.localizedDescription }
    }
}

struct SourcePanel:View {
    let item:Record
    @Binding var index:Int
    @Binding var audio:Int
    @Binding var subtitle:Int
    @Binding var enriched:Record
    let start:(PlayRequest)->Void
    @EnvironmentObject var account:Account
    var sources:[Record] { item.rows("MediaSources") }
    var current:Record { sources.indices.contains(index) ? sources[index] : [:] }
    var source:Record { !enriched.isEmpty && enriched.id == current.id ? enriched : current }
    var body:some View {
        VStack(alignment:.leading,spacing:12) {
            let local = item.int("LocalPositionTicks")
            if local > 0 {
                Button("本机未同步  "+clockTime(Double(local)/1e7)) { play(local) }
                    .buttonStyle(.bordered)
            }
            HStack {
                Button(item.position>0 ? (local > 0 ? "服务器  " : "续播  ")+clockTime(Double(item.position)/1e7) : "立即播放") {
                    play(item.position)
                }.buttonStyle(.borderedProminent).foregroundColor(.ink)
                if item.position>0 { Button("从头播放") { play(0) }.buttonStyle(.bordered) }
            }
            if !sources.isEmpty {
                VStack(alignment:.leading) {
                    HStack {
                        Text("版本")
                        Spacer()
                        Picker("版本",selection:$index) {
                            ForEach(sources.indices,id:\.self) { i in
                                Text(sources[i].text("Name").isEmpty ? "原画 \(i+1)" : sources[i].text("Name")).tag(i)
                            }
                        }.labelsHidden()
                    }
                    tracks("音轨","Audio",$audio)
                    tracks("字幕","Subtitle",$subtitle)
                }.padding(14).background(Color.panel,in:RoundedRectangle(cornerRadius:16))
            }
        }.onChange(of:index) { _ in audio = -2; subtitle = -2; enriched = [:] }
        .task(id:current.id) {
            let sid = current.id
            if !sid.isEmpty && (EditionSelection.quality(current).isEmpty || current.rows("MediaStreams").allSatisfy({ $0.text("Type")=="Video" })),
               let data = try? await Engine.call("source-info",["ID":item.id,"Source":sid],login:account.login),
               !Task.isCancelled, data.id == sid, current.id == sid {
                var copy = current
                for key in ["Size","Bitrate","RunTimeTicks"] where data.int(key)>0 { copy[key] = data[key] }
                if !data.text("Container").isEmpty { copy["Container"] = data["Container"] }
                if !data.rows("Chapters").isEmpty { copy["Chapters"] = data["Chapters"] }
                var streams = data.rows("MediaStreams")
                for old in current.rows("MediaStreams") {
                    if let i = streams.firstIndex(where:{ $0.text("Type") == old.text("Type") &&
                        ($0.text("Type") == "Video" || $0.int("Index") == old.int("Index")) }) {
                        for key in ["Width","Height","BitDepth"] where streams[i].int(key)==0 && old.int(key)>0 {
                            streams[i][key] = old[key]
                        }
                    } else { streams.append(old) }
                }
                copy["MediaStreams"] = streams
                enriched = copy
            }
        }
    }
    private func tracks(_ label:String,_ type:String,_ choice:Binding<Int>) -> some View {
        let list = source.rows("MediaStreams").filter { $0.text("Type").lowercased() == type.lowercased() }
        return HStack {
            Text(label)
            Spacer()
            Picker(label,selection:choice) {
                Text("自动").tag(-2)
                if type=="Subtitle" { Text("关闭").tag(-1) }
                ForEach(list.indices,id:\.self) { i in Text(list[i].trackName).tag(Int(list[i].int("Index"))) }
            }.labelsHidden()
        }
    }
    private func play(_ ticks:Int64) {
        start(PlayRequest(item:item,source:source,start:ticks,audio:audio == -2 ? nil : audio,subtitle:subtitle == -2 ? nil : subtitle))
    }
}
