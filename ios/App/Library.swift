import SwiftUI

struct Artwork: View {
    let item:Record
    var mode = 0
    @State private var image:UIImage?
    @EnvironmentObject var account:Account
    var body:some View {
        Rectangle().fill(Color.panel).overlay {
            if let image { Image(uiImage:image).resizable().scaledToFill() }
            else { Image(systemName:"play.fill").foregroundColor(Color.white.opacity(0.28)) }
        }.clipped().clipShape(RoundedRectangle(cornerRadius:13))
        .task(id:"\(account.login)|\(item.id)|\(mode)") {
            let picture = await Engine.poster(item,mode,account.login)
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
    var body:some View {
        if !records.isEmpty {
            VStack(alignment:.leading,spacing:12) {
                Text(title).font(.title3.bold()).padding(.horizontal,17)
                ScrollView(.horizontal,showsIndicators:false) {
                    LazyHStack(alignment:.top,spacing:12) {
                        ForEach(records.indices,id:\.self) { index in
                            MediaCard(item:records[index],wide:wide).frame(width:wide ? 197 : 123)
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
                    TabView(selection:$slide) {
                        ForEach(0..<min(6,latest.count),id:\.self) { i in
                            let item = latest[i]
                            MediaLink(item:item) {
                                Artwork(item:item,mode:2)
                                    .overlay(LinearGradient(colors:[.clear,.black.opacity(0.9)],startPoint:.center,endPoint:.bottom))
                                    .overlay(alignment:.bottomLeading) {
                                        Text(item.title).font(.title2.bold()).lineLimit(2).padding(16).padding(.bottom,22)
                                    }.clipShape(RoundedRectangle(cornerRadius:17))
                            }.tag(i)
                        }
                    }.tabViewStyle(.page).frame(height:228).padding(.horizontal,16)
                    .task(id:slide) {
                        do { try await Task.sleep(nanoseconds:6_500_000_000) } catch { return }
                        if latest.count > 1 { withAnimation { slide = (slide+1)%min(6,latest.count) } }
                    }
                }
                Shelf(title:"继续观看",records:resume,wide:true)
                Shelf(title:"最近添加",records:latest)
                Shelf(title:"媒体库",records:views,wide:true)
                ForEach(views.indices,id:\.self) { i in LibraryShelf(library:views[i]).id(views[i].id) }
            }.padding(.vertical,12)
        }.background(Color.ink)
        .refreshable { await load() }
        .task(id:account.revision) { await load() }
    }
    private func load() async {
        guard !busy else { return }
        busy = true
        problem = ""
        defer { busy = false }
        let owner = account.login
        await withTaskGroup(of:(String,[Record],String).self) { group in
            for kind in ["home-resume","latest","views","preview"] {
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
                case "home-resume": resume = items
                case "views": views = items
                case "latest": latest = items; problem = message; slide = 0
                default: if latest.isEmpty { latest = items }
                }
            }
        }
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
            let page = try await Engine.call("browse",["Kind":kind,"ID":id,"Text":term,"Offset":items.count],login:account.login)
            guard current == generation else { return }
            let more = page.rows()
            items += more
            let total = page.int("TotalRecordCount")
            done = kind=="views" || more.isEmpty || (total > 0 ? Int64(items.count) >= total : more.count<24)
        } catch { if current == generation { self.error = error.localizedDescription } }
    }
}
