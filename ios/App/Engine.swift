import Foundation
import Security
import UIKit

typealias Record = [String: Any]
extension Dictionary where Key == String, Value == Any {
    func text(_ key: String) -> String { self[key] as? String ?? "" }
    func int(_ key: String) -> Int64 { (self[key] as? NSNumber)?.int64Value ?? 0 }
    func number(_ key: String) -> Double { (self[key] as? NSNumber)?.doubleValue ?? 0 }
    func flag(_ key: String) -> Bool { (self[key] as? NSNumber)?.boolValue ?? false }
    func object(_ key: String) -> Record { self[key] as? Record ?? [:] }
    func rows(_ key: String = "Items") -> [Record] { self[key] as? [Record] ?? [] }
    var id: String { text("Id") }
    var position: Int64 {
        let ticks = object("UserData").int("PlaybackPositionTicks")
        let total = int("RunTimeTicks")
        return ticks > 0 && (total <= 0 || ticks < total) && !object("UserData").flag("Played") ? ticks : 0
    }
    var title: String {
        guard text("Type") == "Episode" else { return text("Name") }
        let code = String(format: "S%02ldE%02ld", Int(int("ParentIndexNumber")), Int(int("IndexNumber")))
        return [text("SeriesName"),code,text("Name")].filter { !$0.isEmpty }.joined(separator: " · ")
    }
    var trackName: String {
        let fallback = [text("Language"), text("Title"), text("Codec").uppercased()]
            .filter { !$0.isEmpty }.joined(separator: " · ")
        let name = text("DisplayTitle").isEmpty ? fallback : text("DisplayTitle")
        return (name.isEmpty ? "轨道 \(int("Index"))" : name) + (flag("IsExternal") ? " · 外挂" : "")
    }
}
struct PlayerError: LocalizedError {
    let message: String
    init(_ value: String) { message = value }
    var errorDescription: String? { message }
}
func clockTime(_ seconds: Double) -> String {
    let t = seconds.isFinite ? Int(min(max(0,seconds),1e9)) : 0
    return t >= 3600 ? String(format:"%d:%02d:%02d",t/3600,t/60%60,t%60) : String(format:"%02d:%02d",t/60,t%60)
}
func bytes(_ n: Int64) -> String { ByteCountFormatter.string(fromByteCount: n, countStyle: .binary) }

enum Engine {
    static let images = NSCache<NSString, UIImage>()
    private static let decodes = DispatchQueue(label: "artwork", qos: .userInitiated, attributes: .concurrent)
    private static let imageSlots = DispatchSemaphore(value: 6)

    private static func keychainError(_ status: OSStatus) -> PlayerError {
        switch status {
        case errSecInteractionNotAllowed:
            return PlayerError("请解锁手机后重试")
        case errSecMissingEntitlement:
            return PlayerError("当前安装包缺少钥匙串权限，请使用正确的签名重新安装")
        default:
            return PlayerError("无法访问钥匙串（\(status)），请稍后重试")
        }
    }

    private static func storageKey() throws -> Data {
        let query: Record = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: Bundle.main.bundleIdentifier ?? "dev.loser.player.ios",
            kSecAttrAccount as String: "LocalStorage.v1"
        ]
        var lookup = query
        lookup[kSecReturnData as String] = true
        var found: CFTypeRef?
        let status = SecItemCopyMatching(lookup as CFDictionary, &found)
        if status == errSecSuccess {
            guard let existing = found as? Data, existing.count == 32 else { throw PlayerError("无法读取本地密钥") }
            return existing
        }
        guard status == errSecItemNotFound else { throw keychainError(status) }
        var raw = Data(count:32)
        let result = raw.withUnsafeMutableBytes { SecRandomCopyBytes(kSecRandomDefault, 32, $0.baseAddress!) }
        guard result == errSecSuccess else { throw PlayerError("无法创建本地密钥") }
        var entry = query
        entry[kSecValueData as String] = raw
        entry[kSecAttrAccessible as String] = kSecAttrAccessibleWhenUnlockedThisDeviceOnly
        let added = SecItemAdd(entry as CFDictionary,nil)
        guard added == errSecSuccess else { throw keychainError(added) }
        return raw
    }

    static func prepare() async throws {
        try await Task.detached(priority: .userInitiated) {
            let fm = FileManager.default
            let cache = try fm.url(for:.cachesDirectory,in:.userDomainMask,appropriateFor:nil,create:true)
            var config = try fm.url(for:.applicationSupportDirectory,in:.userDomainMask,appropriateFor:nil,create:true)
                .appendingPathComponent("LoserPlayer",isDirectory:true)
            try fm.createDirectory(at:config,withIntermediateDirectories:true)
            var flags = URLResourceValues()
            flags.isExcludedFromBackup = true
            try config.setResourceValues(flags)
            var key = try storageKey()
            defer { key.resetBytes(in:0..<32) }
            let result = key.withUnsafeBytes {
                lp_setup(NSHomeDirectory(),cache.path,TimeZone.current.identifier,$0.bindMemory(to: UInt8.self).baseAddress)
            }
            guard result == 1 else { throw PlayerError("无法打开本机存储") }
            images.totalCostLimit = 48*1024*1024
        }.value
    }
    private static func encode(_ request: Record) throws -> String {
        let data = try JSONSerialization.data(withJSONObject:request)
        return String(decoding:data,as:UTF8.self)
    }
    static func sync(_ op:String, _ fields:Record = [:]) throws -> Record {
        var request = fields
        request["Op"] = op
        guard let raw = lp_request(try encode(request)) else { throw PlayerError("请求未完成") }
        defer { lp_release(raw) }
        let value = try JSONSerialization.jsonObject(with:Data(bytes:raw,count:strlen(raw)),options:.fragmentsAllowed)
        if let row = value as? Record {
            if let error = row["error"] as? String { throw PlayerError(error) }
            return row
        }
        if let items = value as? [Record] { return ["Items":items] }
        return ["Value":value]
    }
    @discardableResult
    static func call(_ op:String, _ fields:Record = [:], login:Int64 = 0) async throws -> Record {
        var request = fields
        if login > 0 { request["LoginID"] = login }
        let arguments = request
        return try await Task.detached(priority:.userInitiated) { try sync(op, arguments) }.value
    }

    static func poster(_ item:Record, _ mode:Int, _ login:Int64) async -> UIImage? {
        guard login != 0, !item.id.isEmpty else { return nil }
        let tags = item.object("ImageTags")
        let backdrop = (item["BackdropImageTags"] as? [String])?.first
        let parent = (item["ParentBackdropImageTags"] as? [String])?.first
        let folder = ["UserView","CollectionFolder","Folder"].contains(item.text("Type"))
        var choices = [(String,String,String)]()
        let episode = mode == 2 && item.text("Type") == "Episode"
        let landscape = episode || mode == 7
        if mode == 7 {
            let child = ["Episode","Season"].contains(item.text("Type"))
            let owner = child ? item.text("SeriesId") : item.id
            guard !owner.isEmpty else { return nil }
            let kind = child || item.text("Type") == "Series" ? "TMDBSeries" : "TMDBMovie"
            let provider = child ? "" : item.object("ProviderIds").text("Tmdb")
            let tag = child ? (item.text("ParentBackdropItemId") == owner ? parent : nil) : backdrop
            choices.append((owner,kind,provider))
            choices.append((owner,"Backdrop",tag ?? ""))
            choices.append((owner,"BackdropSized",tag ?? ""))
            choices.append((owner,"Thumb",child ? "" : tags.text("Thumb")))
        } else if episode {
            if let tag = backdrop, !tag.isEmpty { choices.append((item.id,"Backdrop",tag)) }
            if !tags.text("Thumb").isEmpty { choices.append((item.id,"Thumb",tags.text("Thumb"))) }
            let owner = item.text("PrimaryImageItemId")
            let tag = tags.text("Primary").isEmpty ? item.text("PrimaryImageTag") : tags.text("Primary")
            if !tag.isEmpty && (owner.isEmpty || owner == item.id) { choices.append((item.id,"Primary",tag)) }
        } else {
            if mode > 0 && !folder && (item.text("Type") != "Episode" || mode == 2) {
                if let tag = backdrop { choices.append((item.id,"Backdrop",tag)) }
                else if let tag = parent { choices.append((item.text("ParentBackdropItemId"),"Backdrop",tag)) }
                if !tags.text("Thumb").isEmpty { choices.append((item.id,"Thumb",tags.text("Thumb"))) }
            }
            let primary = item.text("PrimaryImageItemId")
            choices.append((primary.isEmpty ? item.id : primary,"Primary",
                            tags.text("Primary").isEmpty ? item.text("PrimaryImageTag") : tags.text("Primary")))
            if folder { choices.append((item.id,"Thumb",tags.text("Thumb"))) }
            if !item.text("SeriesPrimaryImageTag").isEmpty {
                choices.append((item.text("SeriesId"),"Primary",item.text("SeriesPrimaryImageTag")))
            }
        }
        for (id,kind,tag) in choices where !id.isEmpty {
            if Task.isCancelled { return nil }
            let key = "\(login)/\(id)/\(kind)/\(tag)/\(mode)" as NSString
            if let hit = images.object(forKey:key) {
                if !landscape || hit.size.width > hit.size.height { return hit }
                continue
            }
            let imageKind = kind == "BackdropSized" ? "Backdrop" : kind
            let sizeMode = kind == "BackdropSized" || (mode == 7 && kind == "Thumb") ? 2 : mode
            let picture: UIImage? = await withCheckedContinuation { continuation in
                decodes.async {
                    imageSlots.wait()
                    defer { imageSlots.signal() }
                    if let hit = images.object(forKey:key) { continuation.resume(returning:hit); return }
                    var size: Int32 = 0
                    guard let query = try? encode(["LoginID":login,"ID":id,"Kind":imageKind,"Text":tag,"Offset":sizeMode]),
                          let raw = lp_image(query,&size) else { continuation.resume(returning:nil); return }
                    defer { lp_release(raw) }
                    let bitmap = UIImage(data:Data(bytes:raw,count:Int(size)))?.preparingForDisplay()
                    if let image = bitmap, let cg = image.cgImage {
                        images.setObject(image,forKey:key,cost:cg.bytesPerRow*cg.height)
                    }
                    continuation.resume(returning:bitmap)
                }
            }
            if let image = picture, !landscape || image.size.width > image.size.height { return image }
        }
        return nil
    }
}
