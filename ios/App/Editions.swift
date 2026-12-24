import Foundation
#if canImport(SwiftUI)
import SwiftUI
#endif

/// The header, track controls and the list below similar titles use one selection.
struct EditionSelection {
    var index = 0
    var audio = -2
    var subtitle = -2
    var enriched:Record = [:]

    mutating func load(_ item:Record, previous:Record) {
        let last = current(previous).id
        let preferred = item.text("PreferredSourceId")
        let sources = item.rows("MediaSources")
        let next = sources.firstIndex { !last.isEmpty && $0.id == last }
            ?? sources.firstIndex { !preferred.isEmpty && $0.id == preferred } ?? 0
        self = EditionSelection(index:next)
    }

    func current(_ item:Record) -> Record {
        let sources = item.rows("MediaSources")
        guard sources.indices.contains(index) else { return [:] }
        let raw = sources[index]
        return !raw.id.isEmpty && enriched.id == raw.id ? enriched : raw
    }

    static func quality(_ source:Record) -> String {
        guard let video = source.rows("MediaStreams").first(where:{ $0.text("Type") == "Video" }) else { return "" }
        let w = video.int("Width"), h = video.int("Height")
        if w >= 7000 || h >= 4000 { return "8K" }
        if w >= 3500 || h >= 2000 { return "4K" }
        if w >= 2400 || h >= 1350 { return "1440p" }
        if w >= 1800 || h >= 1000 { return "1080p" }
        if w >= 1200 || h >= 700 { return "720p" }
        return h > 0 ? "\(h)p" : ""
    }

    static func facts(_ source:Record) -> String {
        let tracks = source.rows("MediaStreams")
        let video = tracks.first { $0.text("Type") == "Video" } ?? [:]
        let width = video.int("Width"), height = video.int("Height")
        let range = video.text("VideoRangeType").isEmpty ? video.text("VideoRange") : video.text("VideoRangeType")
        var parts = [quality(source),width > 0 && height > 0 ? "\(width) × \(height)" : "",
                     video.text("Codec").uppercased(),range,source.text("Container").uppercased()]
        if source.int("Size") > 0 { parts.append(bytes(source.int("Size"))) }
        if source.int("Bitrate") > 0 { parts.append(String(format:"%.1f Mbps",source.number("Bitrate") / 1e6)) }
        for (kind, label) in [("Audio","音轨"),("Subtitle","字幕")] {
            let count = tracks.filter { $0.text("Type") == kind }.count
            if count > 0 { parts.append("\(count) 条\(label)") }
        }
        let facts = parts.filter { !$0.isEmpty }.joined(separator:"  ·  ")
        return facts.isEmpty ? "暂无视频参数" : facts
    }

    func trackSummary(_ item:Record) -> String {
        let tracks = current(item).rows("MediaStreams")
        func label(_ kind:String, _ id:Int) -> String {
            if id == -1 { return "关闭" }
            return tracks.first { $0.text("Type") == kind && $0.int("Index") == Int64(id) }?.trackName ?? "自动"
        }
        return "音轨  " + label("Audio",audio) + "    ·    字幕  " + label("Subtitle",subtitle)
    }
}

#if canImport(SwiftUI)
struct EditionBadge:View {
    let source:Record
    var body:some View {
        let quality = EditionSelection.quality(source)
        if !quality.isEmpty {
            Text(quality).font(.caption.weight(.medium)).fixedSize()
                .padding(.horizontal,7).padding(.vertical,3)
                .overlay(RoundedRectangle(cornerRadius:5).stroke(.white.opacity(0.5)))
        }
    }
}

struct EditionList:View {
    let item:Record
    @Binding var selection:EditionSelection
    var body:some View {
        let versions = item.rows("MediaSources")
        if !versions.isEmpty {
            VStack(alignment:.leading,spacing:12) {
                Text("视频信息").font(.title3.bold())
                ForEach(versions.indices,id:\.self) { i in
                    let active = i == selection.index
                    let source = active ? selection.current(item) : versions[i]
                    Button {
                        if !active { selection = EditionSelection(index:i) }
                    } label: {
                        VStack(alignment:.leading,spacing:8) {
                            HStack {
                                Text(source.text("Name").isEmpty ? "版本 \(i+1)" : source.text("Name")).font(.headline)
                                Spacer()
                                Text(active ? "✓  当前版本" : "选择版本  ›").font(.caption).fixedSize()
                            }.foregroundColor(active ? .lime : .primary)
                            Text(EditionSelection.facts(source)).font(.caption).foregroundColor(.secondary)
                            if active { Text(selection.trackSummary(item)).font(.caption).foregroundColor(.lime) }
                        }.multilineTextAlignment(.leading).padding(14)
                        .background(active ? Color.lime.opacity(0.1) : Color.panel,in:RoundedRectangle(cornerRadius:14))
                    }.buttonStyle(.plain)
                }
            }.padding(.horizontal,17)
        }
    }
}
#endif
