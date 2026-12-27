package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type watchTestServer struct {
	sync.Mutex
	reads      int
	rows       []item
	writes     []string
	reject     map[string]int
	parentOnly bool
	entered    chan struct{}
	release    chan struct{}
}

func (f *watchTestServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if r.Method == "GET" && path == "/emby/Shows/show/Episodes" {
		f.Lock()
		defer f.Unlock()
		f.reads++
		offset, _ := strconv.Atoi(r.URL.Query().Get("StartIndex"))
		json.NewEncoder(w).Encode(itemPage{Items: f.rows[offset:min(offset+40, len(f.rows))], TotalRecordCount: len(f.rows)})
		return
	}
	if r.Method != "POST" || !strings.HasPrefix(path, "/emby/Users/1/PlayedItems/") {
		http.NotFound(w, r)
		return
	}
	id := strings.TrimPrefix(path, "/emby/Users/1/PlayedItems/")
	if f.entered != nil {
		f.entered <- struct{}{}
		<-f.release
	}
	f.Lock()
	defer f.Unlock()
	f.writes = append(f.writes, id)
	if code := f.reject[id]; code > 0 {
		w.WriteHeader(code)
		return
	}
	for i := range f.rows {
		e := &f.rows[i]
		if e.Id == id || (!f.parentOnly && (id == "show" || e.SeasonId == id)) {
			e.UserData.Played = true
		}
	}
	fmt.Fprint(w, `{"Played":true}`)
}

func batchFixture(t *testing.T, counts ...int) (*client, *watchTestServer) {
	t.Helper()
	isolate(t)
	f := &watchTestServer{reject: map[string]int{}}
	for s, n := range counts {
		for i := 1; i <= n; i++ {
			f.rows = append(f.rows, item{Type: "Episode", Id: fmt.Sprintf("e%d-%d", s, i), SeriesId: "show", SeasonId: fmt.Sprintf("s%d", s), ParentIndexNumber: s, IndexNumber: i})
		}
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return discoveryClient(t, srv.URL), f
}
func batchRange(s, i, t, j int) command {
	return command{ID: "show", Kind: "range", FromSeason: s, FromEpisode: i, ToSeason: t, ToEpisode: j}
}
func commitWatch(t *testing.T, c *client, q command) watchResult {
	t.Helper()
	v, err := c.batchWatch(q)
	if err != nil || v.Job == 0 {
		t.Fatal("preview", v, err)
	}
	v, err = c.batchWatch(command{ID: q.ID, Save: true, Job: v.Job})
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func TestBatchWatchLongSeries(t *testing.T) {
	c, f := batchFixture(t, 3, 200, 3)
	f.rows[3].UserData.Played = true
	if err := c.fetchSeriesForBatchTest(); err != nil {
		t.Fatal(err)
	}
	q := batchRange(1, 1, 1, 150)
	v, err := c.batchWatch(q)
	if err != nil || len(f.writes) != 0 || v.Pending != 149 || v.Total != 150 || v.Job == 0 {
		t.Fatal(v, err)
	}
	if _, err = c.batchWatch(command{ID: "other", Job: v.Job, Save: true}); err == nil {
		t.Fatal("accepted an unrelated series")
	}
	save := command{ID: "show", Job: v.Job, Save: true}
	v, err = c.batchWatch(save)
	if err != nil || v.Completed != 149 || len(f.writes) != 149 || v.Next == nil || v.Next.Id != "e1-151" || v.NextIndex != 150 || v.NextCount != 200 {
		t.Fatal(v, err)
	}
	for _, e := range f.rows {
		if e.UserData.Played != (e.ParentIndexNumber == 1 && e.IndexNumber <= 150) {
			t.Fatal(e.Id)
		}
	}
	if _, err = c.batchWatch(save); err == nil {
		t.Fatal("reused confirmation")
	}
	if v, err = c.batchWatch(q); err != nil || v.Job != 0 || v.Pending != 0 {
		t.Fatal(v, err)
	}
	view, err := readFollowing(c)
	if err != nil || view.Shows["show"].pick().Watched != 150 || view.Shows["show"].pick().Next.Id != "e1-151" {
		t.Fatal("local progress not updated", err)
	}
	v = commitWatch(t, c, command{ID: "show", Kind: "series"})
	if v.Completed != 56 || len(f.writes) != 150 || f.writes[149] != "show" || !f.rows[0].UserData.Played {
		t.Fatal(v, len(f.writes))
	}
}
func (c *client) fetchSeriesForBatchTest() error {
	rows, err := c.readEpisodes(c.ctx, "show")
	if err != nil {
		return err
	}
	return writeFollowing(c, followFile{Shows: map[string]*followed{"show": {Show: item{Id: "show"}, Episodes: rows}}})
}
func TestBatchWatchSeasonAndFallback(t *testing.T) {
	for _, mode := range []string{"native", "reject", "parent-only", "forbidden", "rate-limit"} {
		t.Run(mode, func(t *testing.T) {
			c, f := batchFixture(t, 1, 5, 4, 4)
			f.rows[7].UserData.Played = true
			switch mode {
			case "reject":
				f.reject["s2"] = 405
			case "parent-only":
				f.parentOnly = true
			case "forbidden":
				f.reject["s2"] = 403
			case "rate-limit":
				f.reject["s2"] = 429
			}
			v := commitWatch(t, c, batchRange(2, 1, 2, 4))
			if mode == "forbidden" || mode == "rate-limit" {
				if len(f.writes) != 1 || v.Completed != 0 || !strings.Contains(v.Note, "HTTP") {
					t.Fatal(v, f.writes)
				}
				return
			}
			n := 1
			if mode != "native" {
				n = 4
			}
			if v.Completed != 3 || len(f.writes) != n || f.writes[0] != "s2" || slices.Contains(f.writes, "e2-2") {
				t.Fatal(v, f.writes)
			}
		})
	}
}
func TestBatchWatchCrossSeasonAndValidation(t *testing.T) {
	c, f := batchFixture(t, 1, 4, 4, 4)
	for _, q := range []command{batchRange(1, 1, 1, 8), batchRange(1, 4, 1, 2), batchRange(0, 1, 1, 1), batchRange(2, 1, 1, 2), {ID: "show", Kind: "all"}, {ID: "lp~wrong", Kind: "series"}} {
		if _, err := c.batchWatch(q); err == nil {
			t.Fatal("accepted", q)
		}
	}
	f.rows[2].IndexNumberEnd = 3
	if _, err := c.batchWatch(batchRange(1, 1, 1, 2)); err == nil {
		t.Fatal("split merged video")
	}
	f.rows[2].IndexNumberEnd = 0
	f.rows[2].IsMissing = true
	f.rows[8].IsVirtualItem = true
	v := commitWatch(t, c, batchRange(1, 1, 3, 2))
	if v.Completed != 8 || len(f.writes) != 4 || !slices.Contains(f.writes, "s1") || !slices.Contains(f.writes, "s2") || f.rows[0].UserData.Played || f.rows[11].UserData.Played {
		t.Fatal(v, f.writes)
	}
}
func TestBatchMultipleSeasonsShareOneVerification(t *testing.T) {
	c, f := batchFixture(t, 1, 3, 4, 5, 6)
	v := commitWatch(t, c, batchRange(1, 1, 3, 5))
	if v.Completed != 12 || f.reads != 3 || !slices.Equal(f.writes, []string{"s1", "s2", "s3"}) || v.Next == nil || v.Next.Id != "e4-1" {
		t.Fatal(v, f.reads, f.writes)
	}
}
func TestBatchWatchRefreshPlanAndRetry(t *testing.T) {
	c, f := batchFixture(t, 1, 5)
	q := batchRange(1, 1, 1, 5)
	v, _ := c.batchWatch(q)
	f.rows = append(f.rows, item{Id: "e1-6", SeriesId: "show", SeasonId: "s1", IndexNumber: 6, ParentIndexNumber: 1})
	v, err := c.batchWatch(command{ID: "show", Job: v.Job, Save: true})
	if err != nil || v.Completed != 5 || f.rows[6].UserData.Played || len(f.writes) != 5 {
		t.Fatal(v, err, f.writes)
	}
	f.rows[2].UserData.Played = false
	f.reject["e1-2"] = 500
	v = commitWatch(t, c, q)
	if v.Completed != 0 || v.Pending != 1 || !strings.Contains(v.Note, "500") || v.Next != nil {
		t.Fatal(v)
	}
	delete(f.reject, "e1-2")
	v = commitWatch(t, c, q)
	if v.Completed != 1 || v.IDs[0] != "e1-2" {
		t.Fatal(v)
	}
	v, _ = c.batchWatch(command{ID: "show", Kind: "series"})
	c.batch.plan.created = time.Now().Add(-3 * time.Minute)
	if _, err = c.batchWatch(command{ID: "show", Job: v.Job, Save: true}); err == nil {
		t.Fatal("expired preview")
	}
}
func TestBatchWatchStopInFlight(t *testing.T) {
	c, f := batchFixture(t, 0, 200)
	f.entered = make(chan struct{}, 200)
	f.release = make(chan struct{})
	v, err := c.batchWatch(batchRange(1, 1, 1, 150))
	if err != nil {
		t.Fatal(err)
	}
	job := v.Job
	result := make(chan watchResult, 1)
	go func() { v, _ := c.batchWatch(command{ID: "show", Save: true, Job: job}); result <- v }()
	select {
	case <-f.entered:
	case <-time.After(3 * time.Second):
		close(f.release)
		t.Fatal("no request")
	}
	status, err := c.batchWatch(command{ID: "show", Job: job, Kind: "stop"})
	close(f.release)
	v = <-result
	if err != nil || status.Job != job || v.Completed < 1 || v.Completed > 3 || v.Completed != len(f.writes) || v.Next != nil {
		t.Fatal(v, status, err)
	}
}
