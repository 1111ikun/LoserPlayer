// Local GUI fixture. Run: go run tools/fixture/main.go <video.mp4>.
// LP_TEST_SERIES=1 with a poster directory adds upcoming dates and comments.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type obj = map[string]any

func main() {
	if len(os.Args) < 2 {
		log.Fatal("pass one local MP4 file")
	}
	file := os.Args[1]
	f, err := os.Stat(file)
	if err != nil || !f.Mode().IsRegular() {
		log.Fatal("map a single video file")
	}
	src := obj{"Id": "v1", "ItemId": "video", "Name": "原画 · H.264 / AAC", "Container": "mp4", "Size": f.Size(), "MediaStreams": []obj{
		{"Type": "Audio", "Index": 1, "DisplayTitle": "测试音轨 · AAC"},
		{"Type": "Subtitle", "Index": 2, "DisplayTitle": "简体中文", "IsExternal": true, "DeliveryUrl": "/sub.srt", "Codec": "srt"},
		{"Type": "Subtitle", "Index": 3, "DisplayTitle": "英语", "IsExternal": true, "DeliveryUrl": "/api/subtitles/video?path=test.en.srt", "Codec": "srt"},
	}, "DirectStreamUrl": "/Videos/video/stream?Static=true"}
	m := obj{"Id": "video", "Type": "Movie", "Name": "星海 · 播放测试", "ProductionYear": 2026, "Overview": "通过本机 Emby 测试服务播放指定文件。此视频包含一条用于验证外挂字幕的测试轨道。", "RunTimeTicks": 300000000, "UserData": obj{"PlaybackPositionTicks": 210000000}, "MediaSources": []obj{src}}
	// Keep serving the initial snapshot even after Stopped to reproduce
	// slow media-server progress updates without an external account.
	if os.Getenv("LP_TEST_NEW_MOVIE") == "1" {
		m["UserData"] = obj{}
	}
	// Optional, explicitly chosen local poster/fanart pairs for visual tests.
	rows := []obj{}
	assets := map[string]string{}
	for i, dir := range os.Args[2:] {
		it := maps.Clone(m)
		id := fmt.Sprintf("sample%d", i)
		it["Id"] = id
		it["Name"] = strings.Split(filepath.Base(dir), " (")[0]
		it["Genres"] = []string{"剧情", "悬疑"}
		it["CommunityRating"] = 8.2
		if i == 0 {
			it["Type"] = "Series"
			delete(it, "MediaSources")
		}
		it["Overview"] = "一段意外的旅程，牵起彼此交错的命运。随着尘封的往事逐渐浮出水面，故事的主人公不得不在责任与自由之间做出选择。"
		it["UserData"] = obj{"PlaybackPositionTicks": (i%7 + 1) * 35000000}
		rows = append(rows, it)
		assets["/emby/Items/"+id+"/Images/Backdrop"] = filepath.Join(dir, "fanart.jpg")
		assets["/emby/Items/"+id+"/Images/Primary"] = filepath.Join(dir, "poster.jpg")
	}
	if len(rows) == 0 {
		rows = append(rows, m)
	}
	episodes := map[string][]obj{}
	if len(os.Args) > 2 {
		images, _ := filepath.Glob(filepath.Join(os.Args[2], "Season 1", "*-thumb.jpg"))
		for season, n := range []int{1, 8, 27} {
			sid := fmt.Sprintf("s%d", season)
			for i := 1; i <= n; i++ {
				id := fmt.Sprintf("ep%d_%d", season, i)
				ep := maps.Clone(m)
				ep["Id"], ep["Type"], ep["Name"] = id, "Episode", fmt.Sprintf("第 %d 集", i)
				ep["SeriesId"], ep["SeriesName"], ep["SeasonId"] = "sample0", rows[0]["Name"], sid
				ep["ParentIndexNumber"], ep["IndexNumber"] = season, i
				ep["UserData"] = obj{"Played": i == 1}
				if os.Getenv("LP_TEST_MARKERS") == "1" {
					ep["Chapters"] = []obj{
						{"Name": "片头", "MarkerType": "IntroStart", "StartPositionTicks": 0},
						{"Name": "正文", "MarkerType": "IntroEnd", "StartPositionTicks": 60000000},
						{"Name": "片尾", "MarkerType": "CreditsStart", "StartPositionTicks": 210000000},
					}
				}
				if i == 2 {
					ep["UserData"] = obj{"PlaybackPositionTicks": 120000000}
				}
				episodes[sid] = append(episodes[sid], ep)
				if len(images) > 0 {
					assets["/emby/Items/"+id+"/Images/Primary"] = images[(i-1)%len(images)]
				}
			}
		}
		people := []obj{}
		for i := 0; i < 10; i++ {
			id := fmt.Sprintf("person%d", i)
			people = append(people, obj{"Name": fmt.Sprintf("演员 %d", i+1), "Id": id, "Role": "主演", "PrimaryImageTag": "poster"})
			assets["/emby/Items/"+id+"/Images/Primary"] = assets[fmt.Sprintf("/emby/Items/sample%d/Images/Primary", i%len(rows))]
		}
		// Exercise clients with both ID-based and name-only credits.
		delete(people[1], "Id")
		rows[0]["People"] = people
	}
	// Opt in with one poster directory. Exercise series hearts across new
	// episodes and direct resume of a movie with more than one edition.
	testHome := os.Getenv("LP_TEST_HOME") == "1" && len(episodes["s1"]) >= 3
	grouped := os.Getenv("LP_TEST_GROUPED") == "1"
	var liked atomic.Bool
	liked.Store(os.Getenv("LP_TEST_FAVORITE") == "1")
	if testHome {
		alternate := maps.Clone(src)
		alternate["Id"], alternate["Name"] = "v2", "测试版本 2"
		m["MediaSources"] = []obj{src, alternate}
	}
	slow := os.Getenv("LP_SLOW_FIXTURE") == "1"
	log.SetFlags(log.Lmicroseconds)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/test")
		if os.Getenv("LP_SLOW_DETAIL") == "1" {
			if strings.Contains(p, "/Images/Backdrop") || strings.HasPrefix(p, "/emby/Users/1/Items/sample") {
				log.Print(p)
			}
			if strings.HasPrefix(p, "/emby/Users/1/Items/sample") {
				time.Sleep(2100 * time.Millisecond)
			}
		}
		if os.Getenv("LP_SLOW_HOME") == "1" && (strings.HasSuffix(p, "/Latest") || strings.HasSuffix(p, "/Views") || strings.HasSuffix(p, "/Resume")) {
			time.Sleep(3100 * time.Millisecond)
		}
		if slow {
			switch {
			case p == "/emby/Users/1/Items/Latest" && r.URL.Query().Get("ParentId") == "":
				time.Sleep(1500 * time.Millisecond)
			case p == "/emby/Users/1/Items/Resume":
				time.Sleep(900 * time.Millisecond)
			case strings.Contains(p, "/FavoriteItems/") || p == "/emby/Sessions/Logout" || p == "/emby/Users/1/Items":
				time.Sleep(850 * time.Millisecond)
			case strings.Contains(p, "/Images/"):
				time.Sleep(120 * time.Millisecond)
			}
		}
		send := func(x any) { w.Header().Set("Content-Type", "application/json"); json.NewEncoder(w).Encode(x) }
		if testHome {
			switch p {
			case "/emby/Users/1/Items/Latest":
				if grouped {
					row := maps.Clone(rows[0])
					row["UserData"] = obj{"IsFavorite": false}
					log.Printf("MG grouped Latest false, actual favorite %v", liked.Load())
					send([]obj{row, m})
					return
				}
				ep := episodes["s1"][1]
				if liked.Load() {
					ep = episodes["s1"][2]
				}
				send([]obj{ep, m})
				return
			case "/emby/Users/1/Items/Resume":
				send(obj{"Items": []obj{m, episodes["s1"][1]}, "TotalRecordCount": 2})
				return
			case "/emby/Users/1/Items/sample0":
				row := maps.Clone(rows[0])
				confirmed := liked.Load()
				if grouped {
					time.Sleep(500 * time.Millisecond)
				}
				row["UserData"] = obj{"IsFavorite": confirmed}
				log.Println("series favorite", confirmed)
				send(row)
				return
			}
		}
		if os.Getenv("LP_TEST_SERIES") == "1" {
			switch {
			case p == "/emby/Shows/Upcoming":
				var dates []obj
				for i := 0; i < 3; i++ {
					dates = append(dates, obj{"SeriesId": "sample0", "Type": "Episode", "ParentIndexNumber": 2,
						"IndexNumber": 27 + i, "PremiereDate": time.Now().AddDate(0, 0, i).Format(time.DateOnly)})
				}
				send(obj{"Items": dates})
				return
			case strings.HasPrefix(p, "/emby/api/danmu/") && strings.HasSuffix(p, "/raw"):
				log.Print("local comments requested")
				w.Header().Set("Content-Type", "application/xml")
				fmt.Fprint(w, "<i>")
				for t := 0; t < 60; t += 6 {
					fmt.Fprintf(w, "<d p=\"%d,1,25,16777215\">这个镜头真好看[微笑][tv_呕吐]</d><d p=\"%d,5,25,12712042\">追剧打卡[眨眼]🎉</d><d p=\"%d,1,25,10547967\">期待下一集[笑哭N]［旺柴］【捂脸2】</d>", t, t+1, t+3)
				}
				fmt.Fprint(w, "</i>")
				return
			}
		}
		if file, ok := assets[p]; ok {
			if strings.Contains(p, "/person") {
				log.Printf("cast %s %s %s", p, time.Now().Format("15:04:05.000"), r.URL.Query().Get("MaxWidth"))
				time.Sleep(200 * time.Millisecond)
			}
			http.ServeFile(w, r, file)
			return
		}
		if q := r.URL.Query(); p == "/emby/Users/1/Items" && (q.Has("PersonIds") || q.Has("Person")) {
			log.Printf("credits %s", q.Encode())
			if q.Has("ParentId") {
				http.NotFound(w, r)
				return
			}
			credits := rows[:0]
			switch {
			case q.Get("PersonIds") == "person0":
				credits = rows[:min(2, len(rows))]
			case q.Get("Person") == "演员 2":
				credits = rows[:1]
			}
			send(obj{"Items": credits, "TotalRecordCount": len(credits)})
			return
		}
		if strings.Contains(p, "/FavoriteItems/") {
			if os.Getenv("LP_FAIL_FAVORITE") == "1" {
				w.WriteHeader(500)
				return
			}
			if testHome {
				log.Println(r.Method, p)
				if strings.HasSuffix(p, "/sample0") {
					liked.Store(r.Method == "POST")
				}
			}
			send(obj{"IsFavorite": r.Method == "POST"})
			return
		}
		if strings.HasPrefix(p, "/emby/Users/1/Items/ep") {
			for _, season := range episodes {
				for _, ep := range season {
					if strings.HasSuffix(p, "/"+ep["Id"].(string)) {
						send(ep)
						return
					}
				}
			}
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(p, "/emby/Users/1/Items/sample") {
			for _, row := range rows {
				if p == "/emby/Users/1/Items/"+row["Id"].(string) {
					send(row)
					return
				}
			}
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(p, "/PlaybackInfo") {
			p = "/emby/Items/video/PlaybackInfo"
		}
		switch p {
		case "/emby/Users/1/Views":
			send(obj{"Items": []obj{{"Type": "CollectionFolder", "Name": "欧美剧", "Id": "shows"}, {"Type": "UserView", "Name": "电影", "Id": "movies"}}})
		case "/emby/Shows/sample0/Seasons":
			send(obj{"Items": []obj{{"Type": "Season", "Name": "特别篇", "Id": "s0", "IndexNumber": 0}, {"Type": "Season", "Name": "第 1 季", "Id": "s1", "IndexNumber": 1}, {"Type": "Season", "Name": "第 2 季", "Id": "s2", "IndexNumber": 2}}})
		case "/emby/Shows/sample0/Episodes":
			season := episodes[r.URL.Query().Get("SeasonId")]
			if r.URL.Query().Get("SeasonId") == "" {
				season = append(season, episodes["s0"]...)
				season = append(season, episodes["s1"]...)
				season = append(season, episodes["s2"]...)
			}
			start, _ := strconv.Atoi(r.URL.Query().Get("StartIndex"))
			start = max(0, min(start, len(season)))
			log.Printf("season %s offset %d", r.URL.Query().Get("SeasonId"), start)
			send(obj{"Items": season[start:min(len(season), start+24)], "TotalRecordCount": len(season)})
		case "/emby/Users/AuthenticateByName":
			send(obj{"User": obj{"Id": "1"}, "AccessToken": "local"})
		case "/emby/Users/Me":
			send(obj{"Id": "1", "Name": "tester"})
		case "/emby/Users/1/Items/video":
			send(m)
		case "/emby/Users/1/Items/Latest":
			if r.URL.Query().Get("ParentId") == "movies" && len(rows) > 3 {
				send(rows[3:])
				return
			}
			send(rows)
		case "/emby/Users/1/Items/Resume":
			send(obj{"Items": rows[min(1, len(rows)-1):], "TotalRecordCount": len(rows)})
		case "/emby/Items/video/PlaybackInfo":
			var q obj
			json.NewDecoder(r.Body).Decode(&q)
			log.Println("start ticks", q["StartTimeTicks"])
			send(obj{"PlaySessionId": "fixture", "MediaSources": []obj{src}})
		case "/Videos/video/stream":
			w.Header().Set("Cache-Control", "private, max-age=300")
			http.Redirect(w, r, "/node?signature=local", 302)
		case "/node":
			log.Println("Range", r.Header.Get("Range"))
			http.ServeFile(w, r, file)
		case "/sub.srt":
			log.Println("subtitle requested")
			fmt.Fprint(w, "1\n00:00:00,100 --> 00:00:29,900\nLoser Player · 测试字幕\n")
		case "/emby/api/subtitles/video":
			log.Println("English subtitle requested")
			fmt.Fprint(w, "WEBVTT\n\n00:00:00.100 --> 00:00:29.900\nLoser Player · English subtitles\n")
		case "/emby/Items/video/Images/Primary":
			w.WriteHeader(404)
		case "/emby/Sessions/Playing", "/emby/Sessions/Playing/Progress", "/emby/Sessions/Playing/Stopped":
			var q obj
			json.NewDecoder(r.Body).Decode(&q)
			log.Println(p, q["EventName"], q["PositionTicks"])
			w.WriteHeader(204)
		default:
			send(obj{"Items": rows, "TotalRecordCount": len(rows)})
		}
	})
	log.Fatal((&http.Server{Addr: "127.0.0.1:39427", Handler: handler, ReadHeaderTimeout: 3 * time.Second}).ListenAndServe())
}
