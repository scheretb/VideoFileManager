package main

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type env struct {
	*testing.T
	lib   *Library
	root  string
	clock time.Time
}

func setup(t *testing.T) *env {
	e := &env{T: t, root: t.TempDir(), clock: time.Date(2026, 6, 15, 12, 0, 0, 0, time.Local)}
	lib, err := newLibrary(e.root, filepath.Join(t.TempDir(), "state.json"), func() time.Time { return e.clock })
	if err != nil {
		t.Fatal(err)
	}
	lib.statTime = func(fi fs.FileInfo) time.Time { return fi.ModTime() }
	e.lib = lib
	return e
}

// add writes a file that is the given number of days old.
func (e *env) add(rel string, days int) {
	e.Helper()
	p := filepath.Join(e.root, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(rel), 0o644); err != nil {
		e.Fatal(err)
	}
	at := e.clock.AddDate(0, 0, -days)
	os.Chtimes(p, at, at)
}

func (e *env) exists(rel string, want bool) {
	e.Helper()
	_, err := os.Lstat(filepath.Join(e.root, rel))
	if got := err == nil; got != want {
		e.Errorf("%s: on disk = %v, want %v", rel, got, want)
	}
}

func (e *env) clean() Result {
	e.Helper()
	r, err := e.lib.cleanup()
	if err != nil {
		e.Fatal(err)
	}
	return r
}

func TestOnlyOldEpisodesInEnabledChannelsAreDeleted(t *testing.T) {
	e := setup(t)
	e.add("On/old.mp4", 8)
	e.add("On/new.mp4", 6)
	e.add("On/kept.mp4", 400)
	e.add("On/notes.txt", 400)
	e.add("Off/old.mp4", 400)
	e.add("loose.mp4", 400)
	e.lib.scan()
	e.lib.st.Channels["On"] = &Channel{Delete: true, Keep: Week}
	e.lib.st.Episodes["On/kept.mp4"].Never = true
	if r := e.clean(); r.Deleted != 1 || r.Failed != 0 {
		t.Errorf("result %+v", r)
	}
	e.exists("On/old.mp4", false)
	for _, p := range []string{"On/new.mp4", "On/kept.mp4", "On/notes.txt", "Off/old.mp4", "loose.mp4"} {
		e.exists(p, true)
	}
}

func TestCompanionsAndEmptyFoldersGoWithTheEpisode(t *testing.T) {
	e := setup(t)
	for _, s := range []string{".mp4", ".nfo", ".en.srt", ".info.json", "-thumb.jpg"} {
		e.add("C/2026/Part 1"+s, 30)
	}
	e.add("C/x/Part 1.mp4", 30)
	e.add("C/x/Part 1.jpg", 30)
	e.add("C/x/Part 1.5.nfo", 30)
	e.add("C/x/Part 1.live.mp4", 1)
	e.add("C/x/Part 1.live.srt", 1)
	e.lib.st.Channels["C"] = &Channel{Delete: true, Keep: Week}
	e.clean()
	e.exists("C/2026", false)
	e.exists("C", true)
	e.exists("C/x/Part 1.jpg", false)
	e.exists("C/x/Part 1.5.nfo", true)
	e.exists("C/x/Part 1.live.mp4", true)
	e.exists("C/x/Part 1.live.srt", true)
}

func TestLinksAreNeverFollowed(t *testing.T) {
	e := setup(t)
	out := filepath.Join(t.TempDir(), "outside.mp4")
	os.WriteFile(out, nil, 0o644)
	old := e.clock.AddDate(-2, 0, 0)
	os.Chtimes(out, old, old)
	e.add("C/a.mp4", 1)
	os.Symlink(filepath.Dir(out), filepath.Join(e.root, "C/dir"))
	os.Symlink(out, filepath.Join(e.root, "C/link.mp4"))
	e.lib.st.Channels["C"] = &Channel{Delete: true, Keep: Week}
	e.clean()
	if _, err := os.Stat(out); err != nil {
		t.Error(err)
	}
	e.exists("C/link.mp4", true)
}

func TestNeverDeleteSurvivesRenameMissingShareAndRestart(t *testing.T) {
	e := setup(t)
	e.add("C/a.mp4", 100)
	e.lib.scan()
	e.lib.st.Episodes["C/a.mp4"].Never = true
	os.Rename(filepath.Join(e.root, "C"), filepath.Join(e.root, ".gone"))
	e.lib.scan()
	e.clock = e.clock.AddDate(0, 3, 0)
	e.lib.scan()
	os.Rename(filepath.Join(e.root, ".gone"), filepath.Join(e.root, "C"))
	os.Rename(filepath.Join(e.root, "C/a.mp4"), filepath.Join(e.root, "C/b.mp4"))
	e.lib.scan()
	var err error
	if e.lib.st, err = loadState(e.lib.statePath, e.clock); err != nil {
		t.Fatal(err)
	}
	e.lib.st.Channels["C"] = &Channel{Delete: true, Keep: Week}
	e.clean()
	e.exists("C/b.mp4", true)
}

func TestArrivalDateIsRememberedUntilTheFileIsReplaced(t *testing.T) {
	e := setup(t)
	e.add("C/a.mp4", 5)
	e.lib.scan()
	first := e.lib.st.Episodes["C/a.mp4"].Arrived
	e.lib.statTime = func(fs.FileInfo) time.Time { return e.clock } // mover touched it
	e.lib.scan()
	if got := e.lib.st.Episodes["C/a.mp4"].Arrived; !got.Equal(first) {
		t.Errorf("arrival moved to %v", got)
	}
	e.add("C/a.mp4", 0) // downloaded again
	e.lib.scan()
	if got := e.lib.st.Episodes["C/a.mp4"].Arrived; !got.Equal(e.clock) {
		t.Errorf("replaced file kept arrival %v", got)
	}
}

func TestDamagedStateStopsTheApp(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(p, []byte("{"), 0o644)
	if _, err := loadState(p, time.Now()); err == nil {
		t.Error("want an error")
	}
}

func TestNothingIsDeletedWhenStateCannotBeSaved(t *testing.T) {
	e := setup(t)
	e.add("C/a.mp4", 100)
	e.lib.st.Channels["C"] = &Channel{Delete: true, Keep: Week}
	e.lib.statePath = filepath.Join(t.TempDir(), "missing", "state.json")
	if _, err := e.lib.cleanup(); err == nil {
		t.Error("want an error")
	}
	e.exists("C/a.mp4", true)
}

func TestDailySchedule(t *testing.T) {
	e := setup(t) // noon, cleanup at 03:00
	ran := func(want bool) {
		t.Helper()
		before := e.lib.st.LastRun
		e.lib.tick()
		if got := !e.lib.st.LastRun.Equal(before); got != want {
			t.Errorf("at %v: ran = %v, want %v", e.clock, got, want)
		}
	}
	ran(false)
	e.clock = e.clock.Add(14*time.Hour + 59*time.Minute)
	ran(false)
	e.clock = e.clock.Add(time.Minute)
	ran(true)
	e.clock = e.clock.Add(30 * time.Second)
	ran(false)
	e.clock = e.clock.AddDate(0, 0, 3) // stopped for days: catch up once
	ran(true)
	ran(false)

	// Picking a time that has already passed today waits until tomorrow.
	req := httptest.NewRequest("PUT", "/api/settings", strings.NewReader(`{"cleanupTime":"01:00","dateBasis":"arrived"}`))
	w := httptest.NewRecorder()
	e.lib.handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatal(w.Body)
	}
	ran(false)
	e.clock = e.clock.AddDate(0, 0, 1)
	ran(true)
}

func TestOtherSitesCannotChangeAnything(t *testing.T) {
	e := setup(t)
	req := httptest.NewRequest("POST", "/api/cleanup", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	e.lib.handler().ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Errorf("got %d", w.Code)
	}
}
