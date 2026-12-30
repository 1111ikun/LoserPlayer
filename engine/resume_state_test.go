package main

import "testing"

func TestHideSurvivesStaleResumePage(t *testing.T) {
	p := pageCache{hidden: map[string]bool{"movie": true}}
	p.reset()
	snapshot := &itemPage{Items: []item{{Id: "movie"}, {Id: "episode"}}, TotalRecordCount: 2}
	snapshot.Items[0].UserData.PlaybackPositionTicks = 123000000
	for range 2 {
		rows := p.withResumeState(snapshot, true)
		if len(rows.Items) != 1 || rows.Items[0].Id != "episode" || rows.TotalRecordCount != 1 {
			t.Fatal("late list revived a hidden item", rows)
		}
	}
	detail := snapshot.Items[0]
	p.applyHidden(&detail)
	if !detail.UserData.HideFromResume || detail.UserData.Played || variant(detail, source{}, "").Position != 0 {
		t.Fatal("detail or version picker still offers resume", detail.UserData)
	}
	grid := p.withResumeState(snapshot, false)
	if !grid.Items[0].UserData.HideFromResume || snapshot.Items[0].UserData.HideFromResume ||
		len(grid.Items) != 2 || snapshot.Items[0].UserData.PlaybackPositionTicks != 123000000 {
		t.Fatal("library item or watch history was lost")
	}
	delete(p.hidden, "movie")
	if len(p.withResumeState(snapshot, true).Items) != 2 {
		t.Fatal("new play could not restore resume")
	}
}
