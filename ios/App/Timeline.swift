import Foundation

struct Chapter: Identifiable, Equatable {
    let at:Double
    let end:Double
    let title:String
    let marker:String
    var id:Double { at }
    var name:String {
        if !title.isEmpty && title.lowercased() != marker { return title }
        switch marker {
        case "introstart": return "片头开始"
        case "introend": return "片头结束"
        case "creditsstart","outrostart": return "片尾开始"
        case "creditsend","outroend": return "片尾结束"
        default: return title.isEmpty ? "章节" : title
        }
    }
    init(at:Double,end:Double = 0,title:String,marker:String = "") {
        self.at = at
        self.end = end
        self.title = title
        self.marker = marker.lowercased().filter { $0.isLetter }
    }
}
struct Timeline {
    var chapters:[Chapter] = []
    var intro:Range<Double>?
    var credits:Range<Double>?
    init(server:[Chapter] = [],file:[Chapter] = [],duration:Double = 0,head:Double = 0,tail:Double = 0) {
        guard duration > 0 else { return }
        for point in (server+file).filter({ $0.at>=0 && $0.at<duration }).sorted(by:{ $0.at<$1.at }) {
            if let prior = chapters.last, point.at-prior.at < 0.05 {
                if (prior.marker.isEmpty || prior.marker=="chapter") && (!point.marker.isEmpty || prior.title.isEmpty) {
                    chapters[chapters.count-1] = point
                }
            } else { chapters.append(point) }
        }
        for rows in [server,file] {
            let marked = rows.sorted { $0.at<$1.at }
            let first = marked.first { $0.marker=="introstart" } ?? marked.first {
                $0.at < duration*0.35 && ["intro","opening","op","片头","片頭","片头曲"].contains($0.title.lowercased())
            }
            let start = first?.at ?? 0
            let end = marked.first { $0.marker=="introend" && $0.at>start }?.at
            let following = first.flatMap { c in marked.first { $0.at>c.at }?.at }
            let stop = end ?? ((first?.end ?? 0)>start ? first?.end : following) ?? 0
            if intro == nil && start >= 0 && stop>start && stop<duration*0.55 && (end != nil || stop-start<=360) {
                intro = start..<stop
            }
            if credits == nil, let point = marked.first(where:{
                $0.at>duration*0.5 && $0.at<duration && (["creditsstart","outrostart"].contains($0.marker)
                || ["ed","ending","credits","end credits","片尾","片尾曲"].contains($0.title.lowercased()))
            }) {
                let boundary = marked.first { $0.at>point.at }?.at ?? duration
                let limit = point.end>point.at ? min(point.end,boundary) : boundary
                credits = point.at..<min(duration,limit)
            }
        }
        if credits == nil { credits = (tail>0 && tail<duration ? duration-tail : duration*0.95)..<duration }
        if intro == nil && head>0 && head<(credits?.lowerBound ?? duration) { intro = 0..<head }
    }
}
