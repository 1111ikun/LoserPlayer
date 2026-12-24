import SwiftUI

struct PlaybackSettings:View {
    @State private var prefs:Record = [:]
    @State private var used:Int64 = 0
    @State private var message = ""
    @State private var saving = false
    @State private var clear = false
    var body:some View {
        Form {
            if prefs.isEmpty { ProgressView() }
            else {
                Section("播放") {
                    toggle("硬件解码","Software",inverted:true)
                    toggle("转换为 SDR","SDR")
                    toggle("自动播放下一集","AutoNext")
                    toggle("自动跳过片头","AutoIntro")
                    toggle("自动跳过片尾","AutoCredits")
                    adjust("片头秒数","Intro",0...3600,5)
                    adjust("片尾提前秒数","Credits",0...3600,5)
                    adjust("快进与快退秒数","Jump",1...120,1)
                }
                Section("预读与缓存") {
                    adjust("提前缓存 %","Percent",0...100,5)
                    adjust("提前缓存 MiB","MiB",0...1048576,64)
                    adjust("提前缓存秒数","Seconds",0...86400,5)
                    Text("三项按折算后的最大值生效，全部为零时使用 20%。计费网络会限制预读。").font(.footnote)
                    adjust("缓存上限 GiB","CacheGiB",1...4096,1)
                    Button("清理缓存 · "+bytes(used),role:.destructive) { clear = true }
                }
                Section("播放统计") { adjust("保留天数","HistoryDays",7...180,1) }
                Button("保存设置") {
                    Task {
                        saving = true
                        defer { saving = false }
                        do {
                            try await Engine.call("save-settings",["Settings":prefs])
                            message = "设置已保存"
                            await load()
                        } catch { message = error.localizedDescription }
                    }
                }.disabled(saving)
            }
            if !message.isEmpty { Text(message) }
        }
        .navigationTitle("播放设置").task { await load() }
        .confirmationDialog("清理已缓存的视频和图片？",isPresented:$clear) {
            Button("清理",role:.destructive) {
                Task {
                    do { try await Engine.call("clear-cache"); await load(); message = "缓存已清理" }
                    catch { message = error.localizedDescription }
                }
            }
        }
    }
    func adjust(_ title:String,_ key:String,_ range:ClosedRange<Int>,_ step:Int) -> some View {
        Stepper(title+"   "+String(prefs.int(key)),value:Binding(get:{ Int(prefs.int(key)) },set:{ prefs[key] = $0 }),in:range,step:step)
    }
    func toggle(_ title:String,_ key:String,inverted:Bool = false) -> some View {
        Toggle(title,isOn:Binding(get:{ prefs.flag(key) != inverted },set:{ prefs[key] = $0 != inverted }))
    }
    func load() async {
        do {
            let result = try await Engine.call("settings")
            prefs = result.object("Values")
            used = result.int("VideoUsed")
        } catch { message = error.localizedDescription }
    }
}

struct StatisticsPage:View {
    @EnvironmentObject var account:Account
    @State private var stats:Record = [:]
    @State private var error = ""
    @State private var offset = 0
    var body:some View {
        List {
            if !error.isEmpty { Text(error).foregroundColor(.orange) }
            Section("本机播放 · 最近 \(stats.int("Days")) 天") {
                LabeledContent("播放次数",value:String(stats.int("Count")))
                LabeledContent("观看时长",value:clockTime(stats.number("WatchedMs")/1000))
                LabeledContent("下载流量",value:bytes(stats.int("Received")))
                LabeledContent("代理流量",value:bytes(stats.int("Proxied")))
                LabeledContent("缓存复用",value:bytes(stats.int("Reused")))
            }
            let routes = stats.rows("Routes")
            Section("线路用量") {
                ForEach(routes.indices,id:\.self) { n in
                    LabeledContent(routes[n].text("Name"),value:bytes(routes[n].int("Bytes")))
                }
            }
            let rows = stats.rows("Rows")
            Section("播放记录") {
                ForEach(rows.indices,id:\.self) { n in
                    let row = rows[n]
                    VStack(alignment:.leading,spacing:6) {
                        Text(row.text("Title")).font(.headline)
                        Text(row.text("Date")+"   ·   "+clockTime(row.number("PositionMs")/1000)).font(.caption)
                        Text(row.text("Route")+"   ·   "+bytes(row.int("Received"))).font(.caption).foregroundColor(.secondary)
                    }
                }
                if offset>0 { Button("返回最新记录") { offset = 0 } }
                if !rows.isEmpty && offset+rows.count < Int(stats.int("Count")) { Button("下一页") { offset += rows.count } }
            }
        }.navigationTitle("播放统计")
        .task(id:offset) {
            do { stats = try await Engine.call("history",["Offset":offset],login:account.login) }
            catch { self.error = error.localizedDescription }
        }
    }
}

struct NetworkPage:View {
    let server:String
    @EnvironmentObject var account:Account
    @State private var data:Record = [:]
    @State private var rules:Record = [:]
    @State private var address = ""
    @State private var link = ""
    @State private var tmdb = ""
    @State private var via = ""
    @State private var status = ""
    @State private var job:Int64 = 0
    @State private var video = false
    @State private var checks:[Record] = []
    @State private var results:[Record] = []
    @State private var remove = ""
    var nodes:[Record] { data.rows("Sources").flatMap { $0.rows("Nodes") } }
    var body:some View {
        Form {
            if job != 0 { HStack { ProgressView(); Text("正在处理…"); Spacer(); Button("取消") { cancel() } } }
            if !status.isEmpty { Text(status).font(.footnote) }
            Group {
                Section("服务器线路") {
                    route("页面","Page")
                    route("播放","Video")
                    Toggle("仅跨域时切换播放线路",isOn:Binding(get:{rules.flag("SameOriginPage")},set:{ apply(["SameOriginPage":$0]) }))
                    Text("线路仅在播放器内生效。关闭跨域限制后，播放地址与页面同域也可使用不同线路。").font(.footnote)
                }
                speedSection
                Section("首页横图") {
                    Text(data.flag("TMDBEnabled") ? "已启用 TMDB，无法获取时使用服务器横图。" : "默认使用媒体服务器原图。启用后将向 TMDB 请求对应影片或剧集 ID 的横图。").font(.footnote)
                    SecureField("TMDB API Read Access Token 或 API Key",text:$tmdb)
                        .textInputAutocapitalization(.never).autocorrectionDisabled()
                    Button("保存并启用") { run("tmdb") }.disabled(tmdb.isEmpty)
                    if data.flag("TMDBEnabled") { Button("移除并关闭") { run("tmdb-clear") } }
                    Image("TMDB").resizable().scaledToFit().frame(width:84)
                    Text("This product uses the TMDB API but is not endorsed or certified by TMDB.").font(.caption)
                }
                Section("订阅与节点") {
                    TextField("订阅地址或单个节点链接",text:$link).autocorrectionDisabled().textInputAutocapitalization(.never)
                    Picker("更新线路",selection:$via) {
                        Text("本地直连").tag("")
                        Text("CF 优选").tag("cf")
                        nodeOptions
                    }
                    Button("添加订阅") { run("feed") }.disabled(link.isEmpty)
                    Button("添加单个节点") { run("node") }.disabled(link.isEmpty)
                }
                let feeds = data.rows("Sources")
                ForEach(feeds.indices,id:\.self) { n in
                    let feed = feeds[n]
                    Section(feed.text("Name")) {
                        Button("测试节点") { run("test-nodes",feed.text("ID")) }
                        if feed.flag("Remote") { Button("更新订阅") { run("refresh",feed.text("ID")) } }
                        Button("移除",role:.destructive) { remove = feed.text("ID") }
                    }
                }
                if !checks.isEmpty { Section("节点测试") {
                    ForEach(checks.indices,id:\.self) { n in
                        let row = checks[n]
                        let node = nodes.first { $0.text("ID")==row.text("ID") }
                        LabeledContent(node?.text("Name") ?? "节点",value:row.flag("OK") ? "\(row.int("MS")) ms" : row.text("Status"))
                    }
                } }
            }.disabled(job != 0)
        }
        .navigationTitle("网络与代理").navigationBarTitleDisplayMode(.inline)
        .task { run("get") }.onDisappear { cancel() }
        .confirmationDialog("移除此订阅或节点？",isPresented:Binding(get:{!remove.isEmpty},set:{if !$0 {remove = ""}})) {
            Button("移除",role:.destructive) { run("remove",remove) }
        }
    }
    var speedSection:some View {
        Section("Cloudflare 优选") {
            Picker("测速域名",selection:$video) {
                Text("页面").tag(false)
                Text("播放").tag(true)
            }.pickerStyle(.segmented).onChange(of:video) { _ in results = [] }
            if video {
                TextField("播放地址，仅填写协议和域名",text:$address)
                    .autocorrectionDisabled().textInputAutocapitalization(.never).onChange(of:address) { _ in results = [] }
            }
            let key = video ? "VideoIP" : "PageIP"
            if !rules.text(key).isEmpty {
                Button("清除优选  "+rules.text(key)) { apply([key:""]) }
            }
            Text("仅测速 IPv4，每次最多使用约 200 MB 样本流量。").font(.footnote)
            Button("开始优选") { run("edges") }
            ForEach(results.indices,id:\.self) { n in
                let row = results[n]
                Button(row.text("IP")+"   "+String(format:"%.2f Mbps",row.number("Mbps"))) {
                    var next:Record = [key:row.text("IP")]
                    if video { next["VideoOrigin"] = address }
                    apply(next)
                }
            }
        }
    }
    var nodeOptions:some View {
        ForEach(nodes.indices,id:\.self) { n in Text(nodes[n].text("Name")).tag(nodes[n].text("ID")) }
    }
    func route(_ title:String,_ field:String) -> some View {
        Picker(title,selection:Binding(get:{ rules.text(field) },set:{ id in
            var changes:Record = [field:id,field+"IP":""]
            if field=="Page" && rules.text("Video").isEmpty { changes["VideoIP"] = "" }
            apply(changes)
        })) {
            if field=="Video" { Text("跟随页面").tag(""); Text("直连").tag("direct") }
            else { Text("直连").tag("") }
            nodeOptions
        }
    }
    func apply(_ changes:Record) { run("apply",next:rules.merging(changes) { _,new in new }) }
    func cancel() {
        let key = job
        if key != 0 { Task { _ = try? await Engine.call("network",["Kind":"cancel","Key":key]) } }
    }
    func run(_ kind:String,_ id:String = "",next:Record? = nil) {
        guard job == 0 else { return }
        let ticket = Int64.random(in:1...Int64.max)
        job = ticket
        var config = next ?? rules
        if video && kind=="edges" { config["VideoOrigin"] = address; config["VideoIP"] = "" }
        let request:Record = ["Server":server,"Kind":kind,"Key":ticket,"ID":id,"Rules":config,"Via":via,
                              "Password": kind=="tmdb" ? tmdb : (kind=="feed" || kind=="node" ? link.trimmingCharacters(in:.whitespacesAndNewlines) : ""),
                              "Source":video ? "video" : "page"]
        status = ""
        Task {
            defer { job = 0 }
            do {
                let response = try await Engine.call("network",request,login:account.login)
                status = response.text("Notice")
                if kind=="edges" { results = response.rows("Results"); return }
                if kind=="test-nodes" { checks = response.rows("Checks"); return }
                data = response
                rules = data.object("Rules")
                address = [rules.text("VideoOrigin"),data.text("Last"),data.text("Origin")].first { !$0.isEmpty } ?? ""
                if kind=="tmdb" || kind=="tmdb-clear" { tmdb = ""; Engine.images.removeAllObjects() }
                if kind=="feed" || kind=="node" { link = "" }
                if kind=="remove" { checks = []; via = "" }
                results = []
            } catch { status = error.localizedDescription }
        }
    }
}
