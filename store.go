package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Retention choices offered in the web page.
const (
	Week      = "week"
	Month     = "month"
	SixMonths = "6months"
	Year      = "year"
)

var retentions = []string{Week, Month, SixMonths, Year}

// expiry returns when an episode downloaded at t passes the given keep time.
func expiry(t time.Time, keep string) time.Time {
	switch keep {
	case Week:
		return t.AddDate(0, 0, 7)
	case Month:
		return t.AddDate(0, 1, 0)
	case SixMonths:
		return t.AddDate(0, 6, 0)
	default:
		return t.AddDate(1, 0, 0)
	}
}

// Which date counts as the download date.
const (
	BasisArrived  = "arrived"  // when the file landed on this disk
	BasisModified = "modified" // the file's own modified date
)

type Channel struct {
	Delete bool   `json:"delete"`
	Keep   string `json:"keep"`
}

// Episode is what we remember about one video file. The key in State.Episodes
// is its path relative to the videos folder, e.g. "Some Channel/2026/ep1.mp4".
type Episode struct {
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	// Arrived is captured the first time the file is seen and then kept, so
	// Unraid's mover or a permissions reset doesn't restart the clock.
	Arrived time.Time `json:"arrived"`
	Never   bool      `json:"never,omitempty"` // never delete
	// MissingSince is set when the file isn't on disk. The record is held on to
	// so a rename or an unmounted share doesn't lose the never-delete mark.
	MissingSince *time.Time `json:"missingSince,omitempty"`
}

func (e *Episode) sameFile(size int64, modified time.Time) bool {
	d := e.Modified.Sub(modified).Abs()
	return e.Size == size && d < 2*time.Second
}

type Deletion struct {
	Time  time.Time `json:"time"`
	Path  string    `json:"path"`
	Size  int64     `json:"size"`
	Error string    `json:"error,omitempty"`
}

type State struct {
	CleanupTime string              `json:"cleanupTime"` // "15:04"
	DateBasis   string              `json:"dateBasis"`
	Channels    map[string]*Channel `json:"channels"`
	Episodes    map[string]*Episode `json:"episodes"`
	History     []Deletion          `json:"history"` // newest first
	// LastCheck is the moment up to which scheduled cleanups are accounted for.
	// Changing the cleanup time also moves it, so that never triggers a run.
	LastCheck time.Time `json:"lastCheck"`
	LastRun   time.Time `json:"lastRun"`
}

func loadState(path string, now time.Time) (*State, error) {
	s := &State{CleanupTime: "03:00", DateBasis: BasisArrived, LastCheck: now}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		// Starting over would forget the never-delete marks, so stop instead.
		if err := json.Unmarshal(b, s); err != nil {
			return nil, fmt.Errorf("%s is damaged (%w); restore it from a backup, or delete it to start over", path, err)
		}
	}
	if s.Channels == nil {
		s.Channels = map[string]*Channel{}
	}
	if s.Episodes == nil {
		s.Episodes = map[string]*Episode{}
	}
	return s, nil
}

// save replaces the file in one step, so a crash can't leave half of it.
func (s *State) save(path string) error {
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "state-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
