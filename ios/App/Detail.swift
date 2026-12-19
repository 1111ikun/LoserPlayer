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
    @EnvironmentObject var account:Account
    @State private var detail:Record = [:]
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
                    Artwork(item:detail,mode:2).aspectRatio(16/9,contentMode:.fit)
                        .overlay(LinearGradient(colors:[.clear,.ink],startPoint:.center,endPoint:.bottom))
                    VStack(alignment:.leading,spacing:14) {
                        HStack {
                            Text(detail.title).font(.title.bold())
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
                                        Button(row.title) { season = row.id }
                                            .buttonStyle(.bordered).tint(season==row.id ? .lime : .gray)
                                    }
                                }
                            }
                            Episodes(series:id,season:season).id(season)
                        } else {
                            SourcePanel(item:detail) { request = $0 }.id(detail.id)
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
            detail = result
            favorite = result.object("UserData").flag("IsFavorite")
            if result.text("Type")=="Series" {
                seasons = try await Engine.call("browse",["Kind":"detail-seasons","ID":id],login:account.login).rows()
                if season.isEmpty { season = initialSeason.isEmpty ? seasons.first?.id ?? "" : initialSeason }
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
    @EnvironmentObject var account:Account
    @State private var items:[Record] = []
    @State private var busy = false
    @State private var done = false
    @State private var problem = ""
    var body:some View {
        VStack(alignment:.leading) {
            ScrollView(.horizontal,showsIndicators:false) {
                LazyHStack(alignment:.top) {
                    ForEach(items.indices,id:\.self) { i in
                        MediaCard(item:items[i],wide:true).frame(width:172)
                            .onAppear { if i>=items.count-3 && !done { Task { await load() } } }
                    }
                    if busy { ProgressView() }
                    else if !done { Button("更多剧集") { Task { await load() } } }
                }
            }.frame(height:156)
            if !problem.isEmpty { Text(problem).foregroundColor(.orange) }
            if done && items.isEmpty { Text("暂无剧集").foregroundColor(.secondary) }
        }.task { await load() }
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
    let start:(PlayRequest)->Void
    @State private var index = 0
    @State private var audio = -2
    @State private var subtitle = -2
    @State private var enriched: Record = [:]
    @EnvironmentObject var account:Account
    var sources:[Record] { item.rows("MediaSources") }
    var current:Record { sources.indices.contains(index) ? sources[index] : [:] }
    var source:Record { !enriched.isEmpty && enriched.id == current.id ? enriched : current }
    var body:some View {
        VStack(alignment:.leading,spacing:12) {
            HStack {
                Button(item.position>0 ? "续播  "+clockTime(Double(item.position)/1e7) : "立即播放") {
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
                    let spec = [source.text("Container").uppercased(),
                                source.int("Size") > 0 ? bytes(source.int("Size")) : "",
                                source.int("Bitrate") > 0 ? String(format:"%.2f Mbps",source.number("Bitrate")/1e6) : ""]
                    Text(spec.filter { !$0.isEmpty }.joined(separator:"   ·   ")).font(.caption).foregroundColor(.secondary)
                    tracks("音轨","Audio",$audio)
                    tracks("字幕","Subtitle",$subtitle)
                }.padding(14).background(Color.panel,in:RoundedRectangle(cornerRadius:16))
            }
        }.onChange(of:index) { _ in audio = -2; subtitle = -2; enriched = [:] }
        .task(id:current.id) {
            let sid = current.id
            if !sid.isEmpty && current.rows("MediaStreams").allSatisfy({ $0.text("Type")=="Video" }),
               let data = try? await Engine.call("source-info",["ID":item.id,"Source":sid],login:account.login),
               !Task.isCancelled {
                var copy = current
                for field in ["MediaStreams","Size","Bitrate","Chapters"] where data[field] != nil { copy[field] = data[field] }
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
