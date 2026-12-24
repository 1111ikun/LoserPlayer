import SwiftUI

struct Artwork: View {
    let item:Record
    var mode = 0
    @State private var image:UIImage?
    @EnvironmentObject var account:Account
    var body:some View {
        let episode = mode == 2 && item.text("Type") == "Episode"
        Rectangle().fill(episode ? Color.ink : Color.panel).overlay {
            if let image { Image(uiImage:image).resizable().scaledToFill() }
            else if !episode && mode != 7 { Image(systemName:"play.fill").foregroundColor(Color.white.opacity(0.28)) }
        }.clipped().clipShape(RoundedRectangle(cornerRadius:13))
        .task(id:"\(account.login)|\(item.id)|\(mode)") {
            image = nil
            var picture = await Engine.poster(item,mode,account.login)
            if picture == nil && mode == 7 && !Task.isCancelled {
                picture = await Engine.poster(item,0,account.login)
            }
            if !Task.isCancelled { image = picture }
        }
    }
}

struct MediaLink<Content:View>: View {
    let item: Record
    @ViewBuilder let label: () -> Content
    var body:some View {
        NavigationLink {
            switch item.text("Type") {
            case "CollectionFolder","UserView","Folder":
                GridPage(kind:"library",name:item.title,id:item.id)
            case "Person":
                GridPage(kind:"person",name:item.title,id:item.id)
            case "Season":
                DetailPage(id:item.text("SeriesId"),initialSeason:item.id)
            default:
                DetailPage(id:item.id)
            }
        } label: { label() }.buttonStyle(.plain)
    }
}

struct MediaCard:View {
    let item:Record
    var wide = false
    var body:some View {
        MediaLink(item:item) {
            VStack(alignment:.leading,spacing:7) {
                Artwork(item:item,mode:wide ? 1 : 0).aspectRatio(wide ? 16.0/9 : 0.68,contentMode:.fit)
                    .overlay(alignment:.bottom) {
                        if item.position > 0 && item.int("RunTimeTicks") > 0 {
                            ProgressView(value:min(1,Double(item.position)/item.number("RunTimeTicks"))).tint(.lime)
                        }
                    }
                Text(item.title).font(.subheadline.weight(.medium)).lineLimit(1)
                if item.int("ProductionYear") > 0 {
                    Text(String(item.int("ProductionYear"))).font(.caption).foregroundColor(.secondary)
                }
            }
        }
    }
}

struct Shelf:View {
    let title:String
    let records:[Record]
    var wide = false
    var resume:((Record)->Void)?
    var action:((Record,Bool)->Void)?
    var body:some View {
        if !records.isEmpty {
            VStack(alignment:.leading,spacing:12) {
                HStack {
                    Text(title).font(.title3.bold())
                    Spacer()
                    if resume != nil { NavigationLink("查看全部") { GridPage(kind:"resume",name:"继续观看") } }
                }.padding(.horizontal,17)
                ScrollView(.horizontal,showsIndicators:false) {
                    LazyHStack(alignment:.top,spacing:12) {
                        ForEach(records.indices,id:\.self) { index in
                            let item = records[index]
                            MediaCard(item:item,wide:wide).frame(width:wide ? 197 : 123)
                                .overlay(alignment:.topLeading) {
                                    if let resume {
                                        Button { resume(item) } label: {
                                            Label(clockTime(Double(item.position)/1e7),systemImage:"play.fill")
                                                .font(.caption.bold()).padding(9).background(.black.opacity(0.8),in:Capsule())
                                        }.padding(6).accessibilityLabel("续播 "+item.title)
                                    }
                                }
                                .contextMenu {
                                    if let action {
                                        Button("从继续观看移除") { action(item,false) }
                                        Button("标记已看") { action(item,true) }
                                    }
                                }
                        }
                    }.padding(.horizontal,17)
                }.frame(height:wide ? 165 : 237,alignment:.top)
            }
        }
    }
}

struct HomePage:View {
    @EnvironmentObject var account:Account
    @State private var latest:[Record] = []
    @State private var resume:[Record] = []
    @State private var views:[Record] = []
    @State private var problem = ""
    @State private var resumeError = ""
    @State private var request:PlayRequest?
    @State private var pending:PlayRequest?
    @State private var versionItem:Record = [:]
    @State private var choosing = false
    @State private var starting = false
    @State private var resumeRequest = UUID()
    @State private var resumeOwner:Int64 = 0
    @State private var slide = 0
    @State private var busy = false
    var body:some View {
        ScrollView {
            LazyVStack(alignment:.leading,spacing:20) {
                Brand().padding(.horizontal,17)
                if busy && latest.isEmpty { ProgressView().frame(maxWidth:.infinity) }
                if !problem.isEmpty {
                    Text(problem).foregroundColor(.orange).padding(.horizontal)
                    Button("重试") { Task { await load() } }.padding(.horizontal)
                }
                if !latest.isEmpty {
                    let count = min(6,latest.count)
                    TabView(selection:$slide) {
                        ForEach(0..<count,id:\.self) { i in
                            let item = latest[i]
                            MediaLink(item:item) {
                                VStack(spacing:10) {
                                    GeometryReader { area in
                                        let width = area.size.width
                                        ZStack {
                                            if count > 2 {
                                                Artwork(item:latest[(i+count-1)%count])
                                                    .frame(width:115,height:145).opacity(0.62).offset(x:-width*0.56)
                                            }
                                            if count > 1 {
                                                Artwork(item:latest[(i+1)%count])
                                                    .frame(width:115,height:145).opacity(0.62).offset(x:width*0.56)
                                            }
                                            Artwork(item:item,mode:7)
                                                .frame(width:width*0.79,height:area.size.height)
                                                .overlay(RoundedRectangle(cornerRadius:13).stroke(.white.opacity(0.22)))
                                        }.frame(width:width,height:area.size.height).clipped()
                                    }
                                    Text(item.title).font(.title3.bold()).lineLimit(1).padding(.horizontal,16)
                                }.padding(.bottom,34)
                            }.tag(i)
                        }
                    }.tabViewStyle(.page).frame(height:257)
                    .task(id:slide) {
                        do { try await Task.sleep(nanoseconds:6_500_000_000) } catch { return }
                        if latest.count > 1 { withAnimation { slide = (slide+1)%min(6,latest.count) } }
                    }
                }
                if !resumeError.isEmpty {
                    HStack {
                        Text(resumeError).foregroundColor(.orange)
                        Spacer()
                        Button("重试") { Task { await refreshResume() } }
                    }.padding(.horizontal,17)
                }
                if starting { ProgressView().frame(maxWidth:.infinity) }
                Shelf(title:"继续观看",records:resume,wide:true,resume:{ item in
                    Task { await play(item) }
                },action:{ item,played in Task { await change(item,played) } })
                Shelf(title:"最近添加",records:latest)
                Shelf(title:"媒体库",records:views,wide:true)
                ForEach(views.indices,id:\.self) { i in LibraryShelf(library:views[i]).id(views[i].id) }
            }.padding(.vertical,12)
        }.background(Color.ink)
        .refreshable { await load() }
        .task(id:account.revision) { await load() }
        .fullScreenCover(item:$request,onDismiss:{ account.revision += 1 }) {
            PlaybackScreen(request:$0,login:account.login)
        }
        .confirmationDialog("选择播放版本",isPresented:$choosing) {
            ForEach(versionItem.rows("MediaSources"),id:\.id) { source in
                Button(source.title.isEmpty ? "原画" : source.title) { begin(versionItem,source) }
            }
        }
        .alert("选择播放位置",isPresented:Binding(get:{ pending != nil },set:{ if !$0 { pending = nil } }),presenting:pending) { choice in
            let local = choice.item.int("LocalPositionTicks")
            Button("本机  "+clockTime(Double(local)/1e7)) {
                request = PlayRequest(item:choice.item,source:choice.source,start:local,audio:nil,subtitle:nil)
            }
            Button("服务器  "+clockTime(Double(choice.start)/1e7)) { request = choice }
            Button("取消",role:.cancel) {}
        } message: { _ in
            Text("上次退出时未能同步进度。请选择从哪里开始。")
        }
    }
    private func begin(_ item:Record,_ source:Record) {
        let choice = PlayRequest(item:item,source:source,start:item.position,audio:nil,subtitle:nil)
        if item.int("LocalPositionTicks") > 0 { pending = choice }
        else { request = choice }
    }
    private func play(_ item:Record) async {
        guard !starting else { return }
        let owner = account.login
        starting = true
        defer { starting = false }
        do {
            var detail = try await Engine.call("detail",["ID":item.id],login:owner)
            guard owner==account.login else { return }
            if detail["UserData"] == nil { detail["UserData"] = item["UserData"] }
            let sources = detail.rows("MediaSources")
            if sources.count>1 { versionItem = detail; choosing = true }
            else { begin(detail,sources.first ?? [:]) }
        } catch { if owner==account.login { resumeError = "无法加载影片，请再次点续播" } }
    }
    private func change(_ item:Record,_ played:Bool) async {
        let owner = account.login
        do {
            try await Engine.call(played ? "mark-played" : "hide-resume",["ID":item.id],login:owner)
            guard owner==account.login else { return }
            resume.removeAll { $0.id==item.id }
            await refreshResume()
        } catch { if owner==account.login { resumeError = "更新失败，请确认服务器支持该操作" } }
    }
    private func refreshResume() async {
        let owner = account.login
        let ticket = UUID()
        resumeRequest = ticket
        if owner != resumeOwner { resume = []; resumeOwner = owner }
        do {
            let items = try await Engine.call("browse",["Kind":"home-resume","Refresh":true],login:owner).rows()
            guard account.login==owner, resumeRequest==ticket, !Task.isCancelled else { return }
            resume = items.filter { !$0.object("UserData").flag("Played") }
            resumeError = ""
        } catch {
            guard account.login==owner, resumeRequest==ticket, !Task.isCancelled else { return }
            if ["登录","HTTP 401","HTTP 403"].contains(where:{error.localizedDescription.contains($0)}) { resume = [] }
            resumeError = resume.isEmpty ? "继续观看加载失败" : "继续观看更新失败，显示上次记录"
        }
    }
    private func load() async {
        guard !busy else { return }
        busy = true
        problem = ""
        defer { busy = false }
        let owner = account.login
        async let resumed:Void = refreshResume()
        await withTaskGroup(of:(String,[Record],String).self) { group in
            for kind in ["latest","views","preview"] {
                group.addTask {
                    do {
                        let data = try await Engine.call(kind=="preview" ? "preview" : "browse",["Kind":kind],login:owner)
                        return (kind,data.rows(),"")
                    } catch { return (kind,[],error.localizedDescription) }
                }
            }
            for await (kind,items,message) in group {
                guard !Task.isCancelled, account.login == owner else { return }
                switch kind {
                case "views": views = items
                case "latest": latest = items; problem = message; slide = 0
                default: if latest.isEmpty { latest = items }
                }
            }
        }
        await resumed
    }
}

struct LibraryShelf:View {
    let library:Record
    @State private var items:[Record]?
    @EnvironmentObject var account:Account
    var body:some View {
        Group {
            if let items { Shelf(title:library.title+" · 最近添加",records:items) }
            else { ProgressView().frame(maxWidth:.infinity,minHeight:180) }
        }.task(id:account.revision) {
            let page = try? await Engine.call("browse",["Kind":"shelf","ID":library.id],login:account.login)
            if !Task.isCancelled { items = page?.rows() ?? [] }
        }
    }
}

struct GridPage:View {
    let kind:String
    let name:String
    var id = ""
    @EnvironmentObject var account:Account
    @State private var query = ""
    @State private var term = ""
    @State private var items:[Record] = []
    @State private var done = false
    @State private var busy = false
    @State private var error = ""
    @State private var generation = UUID()
    var body:some View {
        VStack {
            if kind=="search" {
                TextField("搜索电影或电视剧",text:$query).padding().background(Color.panel,in:RoundedRectangle(cornerRadius:13))
                    .padding(.horizontal).submitLabel(.search).onSubmit { term = query.trimmingCharacters(in:.whitespacesAndNewlines); reload() }
            }
            ScrollView {
                LazyVGrid(columns:[GridItem(.adaptive(minimum:kind=="views" ? 155 : 100),spacing:12)],spacing:16) {
                    ForEach(items.indices,id:\.self) { index in MediaCard(item:items[index],wide:kind=="views") }
                }.padding()
                if busy { ProgressView() }
                if !error.isEmpty { Text(error).foregroundColor(.orange); Button("重试") { Task { await load() } } }
                else if !done && !busy && !items.isEmpty { Button("加载更多") { Task { await load() } }.padding() }
                else if done && items.isEmpty { Text("暂无内容").foregroundColor(.secondary) }
            }
        }.background(Color.ink).navigationTitle(name).navigationBarTitleDisplayMode(.inline)
        .task(id:account.revision) { reload() }
    }
    private func reload() {
        generation = UUID()
        items = []
        busy = false
        done = false
        error = ""
        Task { await load() }
    }
    private func load() async {
        guard !busy && !done && (kind != "search" || !term.isEmpty) else { return }
        let current = generation
        busy = true
        error = ""
        defer { if generation == current { busy = false } }
        do {
            let page = try await Engine.call("browse",["Kind":kind,"ID":id,"Text":term,"Offset":items.count,"Refresh":kind=="resume"],login:account.login)
            guard current == generation else { return }
            let more = page.rows()
            items += more
            let total = page.int("TotalRecordCount")
            done = kind=="views" || more.isEmpty || (total > 0 ? Int64(items.count) >= total : more.count<24)
        } catch { if current == generation { self.error = error.localizedDescription } }
    }
}
