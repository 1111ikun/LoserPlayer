import Foundation
@main
struct TimelineChecks {
    static func main() {
        let markers = [
            Chapter(at:36,title:"IntroStart",marker:"IntroStart"),
            Chapter(at:96,title:"IntroEnd",marker:"IntroEnd"),
            Chapter(at:540,title:"CreditsStart",marker:"CreditsStart"),
            Chapter(at:580,title:"CreditsEnd",marker:"CreditsEnd")
        ]
        let line = Timeline(server:markers,file:[Chapter(at:36.03,title:"Opening")],duration:600,head:30,tail:25)
        precondition(line.intro == 36..<96 && line.credits == 540..<580)
        precondition(line.chapters.count == 4 && line.chapters[0].name == "片头开始")
        let chapterNames=Timeline(server:[Chapter(at:15,title:"00:00:15.000",marker:"IntroStart"),Chapter(at:90,title:"正片",marker:"IntroEnd")],
            file:[Chapter(at:15.02,title:"星海序曲")],duration:600)
        precondition(chapterNames.chapters[0].name=="片头开始 · 星海序曲")
        precondition(chapterNames.chapters[1].name=="片头结束 · 正片")
        let plain = Timeline(duration:1200,head:30)
        precondition(plain.chapters.isEmpty && plain.intro == 0..<30 && plain.credits == 1140..<1200)
        let numbered = Timeline(server:[Chapter(at:0,title:"Chapter 1"),Chapter(at:60,title:"正片")],duration:600)
        precondition(numbered.intro == nil && numbered.credits == 570..<600)
        let embedded = Timeline(file:[Chapter(at:1,title:"片头"),Chapter(at:51,title:"第一幕"),Chapter(at:480,title:"ED")],duration:500,head:30,tail:12)
        precondition(embedded.intro == 1..<51 && embedded.credits == 480..<500)
        precondition(Timeline(duration:0).intro == nil)
        print("Timeline checks passed")
    }
}
