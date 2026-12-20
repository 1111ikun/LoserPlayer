import SwiftUI

extension Color {
    static let ink = Color(red:0.043,green:0.063,blue:0.09)
    static let panel = Color(red:0.095,green:0.145,blue:0.19)
    static let lime = Color(red:0.776,green:0.957,blue:0.416)
}

@main
struct LoserPlayerApp: App {
    @StateObject private var account = Account()
    var body: some Scene {
        WindowGroup {
            Group {
                if account.starting { ProgressView("正在连接媒体库…") }
                else if account.login == 0 { LoginPage() }
                else { LibraryTabs().id(account.login) }
            }
            .environmentObject(account)
            .tint(Color.lime)
            .preferredColorScheme(.dark)
            .task(id:account.starting) { await account.restore() }
        }
    }
}

@MainActor final class Account: ObservableObject {
    @Published var login: Int64 = 0
    @Published var starting = true
    @Published var ready = false
    @Published var busy = false
    @Published var server = ""
    @Published var username = ""
    @Published var error = ""
    @Published var profiles: [Record] = []
    @Published var revision = 0
    private var active = ""
    func restore() async {
        guard starting else { return }
        error = ""
        defer { starting = false }
        do {
            if !ready {
                try await Engine.prepare()
                ready = true
            }
            let saved = try await Engine.call("profiles")
            profiles = saved.rows("Profiles")
            if let profile = profiles.first(where:{ $0.text("ID") == saved.text("Active") && !$0.text("ID").isEmpty }) {
                await connect(profile:profile)
            }
        } catch { self.error = error.localizedDescription }
    }
    func connect(profile:Record? = nil, password:String = "", save:Bool = true) async {
        guard ready, !busy else { return }
        busy = true
        error = ""
        defer { busy = false }
        do {
            let account: Record
            if let profile {
                server = profile.text("Server")
                username = profile.text("User")
                account = try await Engine.call("switch",["ID":profile.text("ID")])
            } else {
                server = server.trimmingCharacters(in:.whitespacesAndNewlines)
                account = try await Engine.call("login",["Server":server,"User":username.trimmingCharacters(in:.whitespacesAndNewlines),
                                                          "Password":password,"Save":save])
            }
            active = account.text("Active")
            Engine.images.removeAllObjects()
            login = account.int("LoginID")
            error = account.text("Notice")
        } catch { self.error = error.localizedDescription }
    }
    func signOut() async {
        let previous = login
        login = 0
        error = ""
        busy = true
        Engine.images.removeAllObjects()
        defer { busy = false }
        do {
            try await Engine.call("logout",["ID":active],login:previous)
            profiles = try await Engine.call("profiles").rows("Profiles")
        } catch { self.error = error.localizedDescription }
    }
}

struct Brand: View {
    var body: some View {
        HStack(spacing:11) {
            Image(systemName:"play.fill").font(.title2).foregroundColor(.ink)
                .frame(width:43,height:43).background(Color.lime,in:RoundedRectangle(cornerRadius:14))
            Text("Loser Player").font(.title2.bold())
        }
    }
}

struct LoginPage: View {
    @EnvironmentObject var account: Account
    @State private var password = ""
    @State private var save = true
    @State private var allowHTTP = false
    var plain: Bool { account.server.trimmingCharacters(in:.whitespacesAndNewlines).lowercased().hasPrefix("http://") }
    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment:.leading,spacing:18) {
                    Brand().padding(.top,28)
                    Text("连接媒体服务器").font(.title.bold()).padding(.top,12)
                    ForEach(account.profiles.indices,id:\.self) { i in
                        let p = account.profiles[i]
                        Button { Task { await account.connect(profile:p) } } label: {
                            Label(p.text("Name")+" · "+p.text("User"),systemImage:"person.circle.fill")
                        }.disabled(account.busy)
                    }
                    Group {
                        TextField("服务器地址，包含 http:// 或 https://",text:$account.server)
                            .keyboardType(.URL).textContentType(.URL).onChange(of:account.server) { _ in allowHTTP = false }
                        TextField("用户名",text:$account.username).textContentType(.username)
                        SecureField("密码",text:$password).textContentType(.password)
                    }
                    .textInputAutocapitalization(.never).autocorrectionDisabled()
                    .padding(15).background(Color.panel,in:RoundedRectangle(cornerRadius:14))
                    if plain { Toggle("允许此服务器使用明文 HTTP，凭据可能被读取",isOn:$allowHTTP).font(.footnote) }
                    Toggle("在本机保存登录",isOn:$save)
                    if !account.error.isEmpty { Text(account.error).foregroundColor(.orange).font(.footnote) }
                    if account.ready {
                        Button {
                            Task {
                                await account.connect(password:password,save:save)
                                password = ""
                            }
                        } label: {
                            Text(account.busy ? "连接中…" : "登录").frame(maxWidth:.infinity).padding(.vertical,8)
                        }
                        .buttonStyle(.borderedProminent).foregroundColor(.ink)
                        .disabled(account.busy || account.server.isEmpty || account.username.isEmpty || (plain && !allowHTTP))
                        if !account.server.isEmpty {
                            NavigationLink("网络与代理") { NetworkPage(server:account.server) }
                        }
                    } else {
                        Button("重新打开本机存储") { account.starting = true }
                    }
                }.padding(24).frame(maxWidth:540)
            }.frame(maxWidth:.infinity).background(LinearGradient(colors:[Color.panel,.ink],startPoint:.topLeading,endPoint:.bottomTrailing).ignoresSafeArea())
        }
    }
}

extension Notification.Name {
    static let progressReportFailed = Notification.Name("player.progressReportFailed")
}
struct LibraryTabs: View {
    @State private var progressWarning = false
    @EnvironmentObject var account: Account
    var body: some View {
        TabView {
            NavigationStack { HomePage() }.tabItem { Label("首页",systemImage:"house.fill") }
            NavigationStack { GridPage(kind:"views",name:"媒体库") }.tabItem { Label("媒体库",systemImage:"square.grid.2x2.fill") }
            NavigationStack { GridPage(kind:"search",name:"搜索") }.tabItem { Label("搜索",systemImage:"magnifyingglass") }
            NavigationStack { GridPage(kind:"favorites",name:"收藏") }.tabItem { Label("收藏",systemImage:"heart.fill") }
            NavigationStack {
                List {
                    Brand()
                    Text(account.server).font(.footnote)
                    if !account.error.isEmpty { Text(account.error).foregroundColor(.orange) }
                    NavigationLink("播放设置") { PlaybackSettings() }
                    NavigationLink("播放统计") { StatisticsPage() }
                    NavigationLink("网络与代理") { NetworkPage(server:account.server) }
                    Button("退出登录",role:.destructive) { Task { await account.signOut() } }
                    Text("iPhone   ·   \(Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "")").foregroundColor(.secondary)
                }.navigationTitle("我的")
            }.tabItem { Label("我的",systemImage:"person.fill") }
        }
        .onReceive(NotificationCenter.default.publisher(for:.progressReportFailed)) { event in
            if event.object as? Int64 == account.login { progressWarning = true }
        }
        .alert("未能确认进度已同步",isPresented:$progressWarning) {
            Button("知道了",role:.cancel) {}
        } message: { Text("请检查网络和本机存储。换设备前请核对观看位置。") }
    }
}
