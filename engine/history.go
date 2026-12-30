package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// Populated by routeMux at the actual RoundTrip, including the last hop of
// a 302. A label change or an in-flight rule swap cannot relabel old bytes.
type usedLaneKey struct{}
type videoRoute struct {
	ID, Name, Edge, Entry string
	Proxy                 bool
}

func (r videoRoute) label() string {
	if r.Edge != "" {
		return r.Name + "-CF优选 · " + r.Edge
	}
	if r.Entry != "" {
		return r.Name + "（入口 " + r.Entry + "）"
	}
	return r.Name
}

// Called with statMu held. Include cancelled prefetches in proxy quotas.
func (s *stream) recordTraffic(r videoRoute, n int64) videoRoute {
	if r.Name == "" {
		r.Name = "直连"
	}
	if s.traffic == nil {
		s.traffic = make(map[videoRoute]int64)
	}
	s.traffic[r] += n
	if r.Proxy {
		s.stats.ProxyBytes += n
	}
	return r
}
func (s *stream) accountDownload(r videoRoute, n int64, unique int64, complete int64) {
	s.statMu.Lock()
	defer s.statMu.Unlock()
	r = s.recordTraffic(r, n)
	m := &s.stats
	if complete != 0 {
		m.IndexReadMs = complete
	}
	if m.Received == 0 {
		m.FirstMs = time.Since(s.start).Milliseconds()
	}
	m.Received += n
	m.Unique += unique
	m.Route = r.label()
	m.RouteBytes = s.traffic[r]
}

type playLog struct {
	id, owner, title, media string
	started                 int64
}

func ownerID(c *client) string { return digest(serverKey(c.root) + "\x00" + c.user) }
func newPlayLog(c *client, q command, source string) playLog {
	var id [16]byte
	_, _ = rand.Read(id[:])
	title := shortName(q.Title)
	if title == "" {
		title = "未命名视频"
	}
	return playLog{hex.EncodeToString(id[:]), ownerID(c), title, digest(q.ID + "\x00" + source), time.Now().Unix()}
}

const schema = `
CREATE TABLE IF NOT EXISTS series_options (id TEXT PRIMARY KEY,data BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS monthly (owner TEXT NOT NULL,month INTEGER NOT NULL,bytes INTEGER NOT NULL,PRIMARY KEY(owner,month));
CREATE TABLE IF NOT EXISTS plays (
 id TEXT PRIMARY KEY, owner TEXT NOT NULL, media TEXT NOT NULL, title TEXT NOT NULL,
 started INTEGER NOT NULL, updated INTEGER NOT NULL, watched_ms INTEGER NOT NULL,
 position_ms INTEGER NOT NULL, duration_ms INTEGER NOT NULL, received INTEGER NOT NULL,
 proxied INTEGER NOT NULL, reused INTEGER NOT NULL, ended INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS plays_scope ON plays(owner,started DESC);
CREATE TABLE IF NOT EXISTS resume_status (
 item TEXT PRIMARY KEY, play TEXT NOT NULL REFERENCES plays(id) ON DELETE CASCADE, pending INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS resume_versions (
 detail TEXT PRIMARY KEY, file TEXT NOT NULL, play TEXT NOT NULL REFERENCES plays(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS play_art (play TEXT PRIMARY KEY REFERENCES plays(id) ON DELETE CASCADE, item TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS traffic (
 play TEXT NOT NULL REFERENCES plays(id) ON DELETE CASCADE, route TEXT NOT NULL,
 name TEXT NOT NULL, proxy INTEGER NOT NULL, bytes INTEGER NOT NULL, PRIMARY KEY(play,route));
`

func openHistory() (*sql.DB, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	root = filepath.Join(root, "LoserPlayer")
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	file := filepath.Join(root, "playback.sqlite3")
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.Close()
	path := filepath.ToSlash(file)
	if runtime.GOOS == "windows" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path}
	db, err := sql.Open("sqlite3", u.String()+"?_busy_timeout=2500&_foreign_keys=on&_journal_mode=WAL&_synchronous=NORMAL&_secure_delete=on")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	// Upgrade prior history once. Only the current month's cumulative bytes
	// survive the shorter configurable playback history.
	var version int
	if db.QueryRow("PRAGMA user_version").Scan(&version) == nil && version < 2 {
		if _, err = db.Exec("INSERT INTO monthly SELECT owner,?,SUM(proxied) FROM plays WHERE started>=? GROUP BY owner ON CONFLICT(owner,month) DO UPDATE SET bytes=max(monthly.bytes,excluded.bytes)", monthStart(), monthStart()); err == nil {
			_, err = db.Exec("PRAGMA user_version=2")
		}
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}
func expire(db *sql.DB, days int) error {
	if days < 7 || days > 180 {
		return errors.New("统计保留时间应为 7–180 天")
	}
	_, _ = db.Exec("DELETE FROM monthly WHERE month < ?", monthStart())
	_, err := db.Exec("DELETE FROM plays WHERE updated < ?", time.Now().Add(-time.Duration(days)*24*time.Hour).Unix())
	return err
}
func pruneHistory(days int) {
	if db, e := openHistory(); e == nil {
		defer db.Close()
		_ = expire(db, days)
	}
}

// Resolve a current detail fingerprint to the file used by a previous play.
// A cold start still needs fresh detail and the same account / source ID.
func (c *client) storedVersion(db *sql.DB, q command, src source, detail string) string {
	if db == nil {
		return detail
	}
	var key string
	err := db.QueryRow("SELECT file FROM resume_versions JOIN plays ON play=id WHERE detail=? AND owner=? AND media=?",
		detail, ownerID(c), digest(q.ID+"\x00"+src.Id)).Scan(&key)
	if err == nil && videoName.MatchString(key+".lpvideo") {
		return key
	}
	return detail
}

// The reporting queue is independent of the decoder. Every write replaces
// cumulative totals for this play, so retries cannot double count traffic.
func (s *stream) saveHistory(q command) error {
	l := s.log
	if l.id == "" {
		return nil
	}
	s.statMu.Lock()
	m := s.stats
	traffic := make(map[videoRoute]int64, len(s.traffic))
	for r, n := range s.traffic {
		traffic[r] = n
	}
	s.statMu.Unlock()
	db, err := openHistory()
	if err != nil {
		return err
	}
	defer db.Close()
	if q.Event == "Start" {
		if err = expire(db, s.prefs.HistoryDays); err != nil {
			return err
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = s.remember(tx, q); err != nil {
		return err
	}
	if m.ProxyBytes > 0 {
		// Each update carries cumulative counters. Only charge the difference.
		_, err = tx.Exec("INSERT INTO monthly(owner,month,bytes) VALUES (?,?,max(0,?-coalesce((SELECT proxied FROM plays WHERE id=?),0))) ON CONFLICT(owner,month) DO UPDATE SET bytes=bytes+excluded.bytes", l.owner, monthStart(), m.ProxyBytes, l.id)
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec("INSERT INTO plays VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET updated=excluded.updated,watched_ms=excluded.watched_ms,position_ms=excluded.position_ms,duration_ms=excluded.duration_ms,received=excluded.received,proxied=excluded.proxied,reused=excluded.reused,ended=excluded.ended", l.id, l.owner, l.media, l.title, l.started, time.Now().Unix(), max(0, q.WatchedMs), max(0, q.Position/10000), max(0, q.Duration/10000), m.Received+m.NextBytes, m.ProxyBytes, m.Reused, q.Completed)
	if err != nil {
		return err
	}
	// Only a validated start can associate the two server responses. Both
	// keys include owner, item and source. No URL, token or session is saved.
	if q.Event == "Start" && s.detailKey != "" && s.cacheKey != "" {
		if s.detailKey == s.cacheKey {
			_, err = tx.Exec("DELETE FROM resume_versions WHERE detail=?", s.detailKey)
		} else {
			_, err = tx.Exec("INSERT OR REPLACE INTO resume_versions VALUES(?,?,?)", s.detailKey, s.cacheKey, l.id)
		}
		if err != nil {
			return err
		}
	}
	if shareID(s.session.item) {
		if _, err = tx.Exec("INSERT OR IGNORE INTO play_art VALUES(?,?)", l.id, s.session.item); err != nil {
			return err
		}
	}
	for r, n := range traffic {
		if _, err = tx.Exec("INSERT OR REPLACE INTO traffic VALUES(?,?,?,?,?)", l.id, digest(r.ID+"\x00"+r.label()), r.label(), r.Proxy, n); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type historyRow struct {
	Title, Date, Route, Item                                     string
	WatchedMs, PositionMs, DurationMs, Received, Proxied, Reused int64
	Completed                                                    bool
}
type routeUsage struct {
	Name  string
	Proxy bool
	Bytes int64
}
type historyDay struct {
	Label     string
	WatchedMs int64
}
type historyPage struct {
	Daily                                []historyDay
	Days, Count, Offset                  int
	WatchedMs, Received, Proxied, Reused int64
	Rows                                 []historyRow
	MonthProxy, QuotaGiB                 int64
	Routes                               []routeUsage
}

func history(c *client, offset int) (historyPage, error) { return historyRange(c, offset, 0) }
func historyRange(c *client, offset, days int) (historyPage, error) {
	prefs, e := readSettings()
	h := historyPage{Days: prefs.HistoryDays, Offset: max(0, offset)}
	if e != nil {
		return h, e
	}
	db, e := openHistory()
	if e != nil {
		return h, e
	}
	defer db.Close()
	if e = expire(db, h.Days); e != nil {
		return h, e
	}
	h.MonthProxy = monthly(db, ownerID(c))
	if cfg, err := readSettings(); err == nil {
		h.QuotaGiB = int64(cfg.QuotaGiB)
	}
	tx, e := db.Begin()
	if e != nil {
		return h, e
	}
	defer tx.Rollback()
	owner := ownerID(c)
	var since, until int64 = 0, 1 << 62
	if days == 7 || days == 30 {
		now := time.Now()
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		since, until = today.AddDate(0, 0, 1-days).Unix(), today.AddDate(0, 0, 1).Unix()
		indices := map[string]int{}
		for i := 0; i < days; i++ {
			label := today.AddDate(0, 0, 1-days+i).Format("01/02")
			indices[label] = i
			h.Daily = append(h.Daily, historyDay{Label: label})
		}
		entries, err := tx.Query("SELECT started,watched_ms FROM plays WHERE owner=? AND started>=? AND started<?", owner, since, until)
		if err != nil {
			return h, err
		}
		for entries.Next() {
			var start, ms int64
			if err = entries.Scan(&start, &ms); err != nil {
				entries.Close()
				return h, err
			}
			h.Daily[indices[time.Unix(start, 0).Format("01/02")]].WatchedMs += ms
		}
		if err = entries.Err(); err != nil {
			return h, err
		}
	}
	e = tx.QueryRow("SELECT count(*),coalesce(sum(watched_ms),0),coalesce(sum(received),0),coalesce(sum(proxied),0),coalesce(sum(reused),0) FROM plays WHERE owner=? AND started>=? AND started<?", owner, since, until).Scan(&h.Count, &h.WatchedMs, &h.Received, &h.Proxied, &h.Reused)
	if e != nil {
		return h, e
	}
	if h.Offset >= h.Count {
		h.Offset = max(0, h.Count-1) / 20 * 20
	}
	rows, e := tx.Query("SELECT coalesce((SELECT item FROM play_art WHERE play=plays.id),''),title,started,watched_ms,position_ms,duration_ms,received,proxied,reused,ended,coalesce((SELECT group_concat(name || '  ' || CASE WHEN bytes<1024 THEN bytes||' B' WHEN bytes<1048576 THEN printf('%.1f KiB',bytes/1024.0) WHEN bytes<1073741824 THEN printf('%.1f MiB',bytes/1048576.0) ELSE printf('%.2f GiB',bytes/1073741824.0) END,' / ') FROM traffic WHERE play=plays.id),'本地缓存') FROM plays WHERE owner=? AND started>=? AND started<? ORDER BY started DESC,rowid DESC LIMIT 20 OFFSET ?", owner, since, until, h.Offset)
	if e != nil {
		return h, e
	}
	for rows.Next() {
		var r historyRow
		var start int64
		if e = rows.Scan(&r.Item, &r.Title, &start, &r.WatchedMs, &r.PositionMs, &r.DurationMs, &r.Received, &r.Proxied, &r.Reused, &r.Completed, &r.Route); e != nil {
			rows.Close()
			return h, e
		}
		r.Date = time.Unix(start, 0).Format("01-02 15:04")
		h.Rows = append(h.Rows, r)
	}
	if e = rows.Err(); e != nil {
		return h, e
	}
	rows, e = tx.Query("SELECT name,proxy,sum(bytes) FROM traffic JOIN plays ON plays.id=traffic.play WHERE owner=? AND started>=? AND started<? GROUP BY route,name,proxy ORDER BY sum(bytes) DESC", owner, since, until)
	if e != nil {
		return h, e
	}
	defer rows.Close()
	for rows.Next() {
		var r routeUsage
		if e = rows.Scan(&r.Name, &r.Proxy, &r.Bytes); e != nil {
			return h, e
		}
		h.Routes = append(h.Routes, r)
	}
	return h, rows.Err()
}

// Keep a failure marker against the existing history row. A delayed response
// from a previous player must not replace the outcome of a newer viewing.
// Never replay an old Stopped message over progress from another device.
func resumeID(c *client, id string) string {
	return digest(ownerID(c) + "\x00" + id)
}

func (s *stream) setSyncResult(pending bool) error {
	if s.log.id == "" || s.session.item == "" {
		return nil
	}
	db, err := openHistory()
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO resume_status(item,play,pending)
		VALUES(?,?,?) ON CONFLICT(item) DO UPDATE SET play=excluded.play,pending=excluded.pending
		WHERE (SELECT rowid FROM plays WHERE id=excluded.play) >=
		      (SELECT rowid FROM plays WHERE id=resume_status.play)`, resumeID(s.c, s.session.item), s.log.id, pending)
	return err
}

func (c *client) clearPending(ids ...string) {
	if len(ids) == 0 {
		return
	}
	db, err := openHistory()
	if err != nil {
		return
	}
	defer db.Close()
	for len(ids) > 0 {
		n := min(256, len(ids))
		args := make([]any, n)
		for i, id := range ids[:n] {
			args[i] = resumeID(c, id)
		}
		_, _ = db.Exec("UPDATE resume_status SET pending=0 WHERE item IN (?"+strings.Repeat(",?", n-1)+")", args...)
		ids = ids[n:]
	}
}

func (c *client) localPositions(rows []item) {
	if c.loginID == 0 || len(rows) == 0 {
		return
	}
	db, err := openHistory()
	if err != nil {
		return
	}
	defer db.Close()
	owner := ownerID(c)
	stmt, err := db.Prepare(`SELECT position_ms, pending, media FROM resume_status JOIN plays ON play=id
		WHERE item=? AND owner=? AND ended=0 AND position_ms>0`)
	if err != nil {
		return
	}
	defer stmt.Close()
	for i := range rows {
		it := &rows[i]
		if it.Id == "" || it.UserData.HideFromResume {
			continue
		}
		var ms int64
		var pending bool
		var media string
		if stmt.QueryRow(resumeID(c, it.Id), owner).Scan(&ms, &pending, &media) != nil {
			continue
		}
		// A direct resume should return to the edition actually watched,
		// even if the server now lists another edition first.
		if len(it.MediaSources) > 1 {
			for _, src := range it.MediaSources {
				if digest(it.Id+"\x00"+src.Id) == media {
					it.ResumeSourceId = src.Id
					break
				}
			}
		}
		if pending && ms > 0 && ms < 1e12 {
			pos := ms * 10000
			if (it.RunTimeTicks <= 0 || pos < it.RunTimeTicks) && pos/10000 != it.UserData.PlaybackPositionTicks/10000 {
				it.LocalPositionTicks = pos
			}
		}
	}
}
