package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const historyLimit = 500

var videoExts = map[string]bool{
	".mp4": true, ".mkv": true, ".webm": true, ".avi": true, ".mov": true, ".m4v": true,
	".ts": true, ".m2ts": true, ".flv": true, ".wmv": true, ".mpg": true, ".mpeg": true,
	".ogv": true, ".3gp": true,
}

// companionSuffix matches what may follow an episode's name in the files that
// belong to it: "ep1.nfo", "ep1.en.srt", "ep1.info.json", "ep1-thumb.jpg".
// Middle parts must start with a letter so "Part 1" never claims "Part 1.5.nfo".
var companionSuffix = regexp.MustCompile(`(?i)^(-thumb|-poster|-fanart)?(\.[a-z][a-z0-9_-]*)*\.(nfo|jpe?g|png|webp|srt|vtt|ass|ssa|sub|idx|lrc|json|description|txt)$`)

// Library owns the videos folder and the saved state. One lock covers both, so
// a never-delete tick can't slip in halfway through deleting that episode.
type Library struct {
	root      string
	statePath string
	now       func() time.Time

	mu       sync.Mutex
	st       *State
	names    []string // channel folders on disk, sorted
	scanned  time.Time
	scanErr  error
	statTime func(fs.FileInfo) time.Time // arrival date; replaced in tests
}

func newLibrary(root, statePath string, now func() time.Time) (*Library, error) {
	st, err := loadState(statePath, now())
	if err != nil {
		return nil, err
	}
	return &Library{root: root, statePath: statePath, now: now, st: st, statTime: changeTime}, nil
}

// changeTime is when the file was written to, moved or renamed on this disk. It is
// never earlier than the download, unlike the modified date, which yt-dlp can
// set to the upload date.
func changeTime(fi fs.FileInfo) time.Time {
	if s, ok := fi.Sys().(*syscall.Stat_t); ok {
		return time.Unix(s.Ctim.Unix())
	}
	return fi.ModTime()
}

func isVideo(name string) bool { return videoExts[strings.ToLower(path.Ext(name))] }

func channelOf(rel string) string { c, _, _ := strings.Cut(rel, "/"); return c }

func (l *Library) channel(name string) *Channel {
	if c := l.st.Channels[name]; c != nil {
		return c
	}
	return &Channel{Delete: false, Keep: Month}
}

func (l *Library) downloaded(e *Episode) time.Time {
	if l.st.DateBasis == BasisModified {
		return e.Modified
	}
	return e.Arrived
}

// scan brings the remembered episodes in line with what is on disk.
func (l *Library) scan() error {
	l.scanErr = l.scanDisk()
	l.scanned = l.now()
	if l.scanErr != nil {
		log.Printf("scan: %v", l.scanErr)
		return l.scanErr
	}
	return l.st.save(l.statePath)
}

func (l *Library) scanDisk() error {
	entries, err := os.ReadDir(l.root)
	if err != nil {
		return fmt.Errorf("can't read the videos folder: %w", err)
	}
	now := l.now()
	l.names = nil
	seen := map[string]bool{}
	type found struct {
		rel string
		fi  fs.FileInfo
	}
	var fresh []found
	for _, d := range entries {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") || !utf8.ValidString(d.Name()) {
			continue
		}
		l.names = append(l.names, d.Name())
		// WalkDir doesn't follow links, so nothing outside the folder is reached.
		_ = filepath.WalkDir(filepath.Join(l.root, d.Name()), func(p string, f fs.DirEntry, err error) error {
			if err != nil {
				log.Printf("scan: skipping %s: %v", p, err)
				return nil
			}
			if f.IsDir() && strings.HasPrefix(f.Name(), ".") {
				return fs.SkipDir
			}
			if !f.Type().IsRegular() || strings.HasPrefix(f.Name(), ".") || !isVideo(f.Name()) || !utf8.ValidString(p) {
				return nil
			}
			fi, err := f.Info()
			if err != nil {
				return nil
			}
			r, err := filepath.Rel(l.root, p)
			if err != nil {
				return nil
			}
			rel := filepath.ToSlash(r)
			seen[rel] = true
			if e := l.st.Episodes[rel]; e != nil && e.sameFile(fi.Size(), fi.ModTime()) {
				e.MissingSince = nil
			} else if e != nil { // same name, new contents: downloaded again
				e.Size, e.Modified, e.Arrived, e.MissingSince = fi.Size(), fi.ModTime(), l.statTime(fi), nil
			} else {
				fresh = append(fresh, found{rel, fi})
			}
			return nil
		})
	}
	for rel, e := range l.st.Episodes {
		if !seen[rel] && e.MissingSince == nil {
			t := now
			e.MissingSince = &t
		}
	}
	for _, f := range fresh {
		e := &Episode{Size: f.fi.Size(), Modified: f.fi.ModTime(), Arrived: l.statTime(f.fi)}
		// A renamed or moved episode keeps its date and never-delete mark.
		for old, o := range l.st.Episodes {
			if o.MissingSince != nil && o.sameFile(e.Size, e.Modified) {
				if o.Arrived.Before(e.Arrived) {
					e.Arrived = o.Arrived
				}
				e.Never = e.Never || o.Never
				delete(l.st.Episodes, old)
			}
		}
		l.st.Episodes[f.rel] = e
	}
	for rel, e := range l.st.Episodes {
		if e.MissingSince != nil && !e.Never && now.Sub(*e.MissingSince) > 30*24*time.Hour {
			delete(l.st.Episodes, rel)
		}
	}
	return nil
}

// due reports whether an episode may be deleted at time t.
func (l *Library) due(rel string, e *Episode, t time.Time) bool {
	c := l.channel(channelOf(rel))
	return c.Delete && !e.Never && e.MissingSince == nil && !expiry(l.downloaded(e), c.Keep).After(t)
}

type Result struct {
	Deleted int   `json:"deleted"`
	Failed  int   `json:"failed"`
	Bytes   int64 `json:"bytes"`
}

// cleanup deletes every episode that is past its channel's keep time.
func (l *Library) cleanup() (Result, error) {
	var res Result
	now := l.now()
	l.st.LastCheck = now
	// scan also proves the state can be saved before anything is deleted.
	if err := l.scan(); err != nil {
		return res, err
	}
	var rels []string
	for rel, e := range l.st.Episodes {
		if l.due(rel, e, now) {
			rels = append(rels, rel)
		}
	}
	slices.Sort(rels)
	for _, rel := range rels {
		e := l.st.Episodes[rel]
		d := Deletion{Time: now, Path: rel, Size: e.Size}
		if err := l.remove(rel, e); err != nil {
			d.Error = err.Error()
			res.Failed++
			log.Printf("cleanup: could not delete %s: %v", rel, err)
		} else {
			delete(l.st.Episodes, rel)
			res.Deleted++
			res.Bytes += e.Size
			log.Printf("cleanup: deleted %s", rel)
		}
		l.st.History = append([]Deletion{d}, l.st.History...)
	}
	if len(l.st.History) > historyLimit {
		l.st.History = l.st.History[:historyLimit]
	}
	l.st.LastRun = now
	log.Printf("cleanup: finished, %d deleted, %d failed", res.Deleted, res.Failed)
	return res, l.st.save(l.statePath)
}

// remove deletes an episode, the files that belong to it, and any folder that
// leaves empty. The channel folder itself always stays.
func (l *Library) remove(rel string, e *Episode) error {
	full := filepath.Join(l.root, filepath.FromSlash(rel))
	fi, err := os.Lstat(full)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || !e.sameFile(fi.Size(), fi.ModTime()) {
		return errors.New("the file changed since it was checked, so it was left alone")
	}
	if err := os.Remove(full); err != nil {
		return err
	}
	dir := filepath.Dir(full)
	for _, name := range companions(dir, filepath.Base(full)) {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			log.Printf("cleanup: could not delete %s: %v", filepath.Join(dir, name), err)
		}
	}
	channelDir := filepath.Join(l.root, channelOf(rel))
	for dir != channelDir && strings.HasPrefix(dir, channelDir+string(filepath.Separator)) {
		if os.Remove(dir) != nil { // refuses unless empty
			break
		}
		dir = filepath.Dir(dir)
	}
	return nil
}

// companions lists the subtitle, thumbnail and metadata files of a video that
// was just removed. Files another video could also claim are left out.
func companions(dir, video string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	belongs := func(stem, name string) bool {
		rest, ok := strings.CutPrefix(name, stem)
		return ok && companionSuffix.MatchString(rest)
	}
	stem := strings.TrimSuffix(video, filepath.Ext(video))
	var others, out []string
	for _, d := range entries {
		if isVideo(d.Name()) {
			others = append(others, strings.TrimSuffix(d.Name(), filepath.Ext(d.Name())))
		}
	}
	for _, d := range entries {
		n := d.Name()
		if !d.Type().IsRegular() || isVideo(n) || !belongs(stem, n) {
			continue
		}
		if !slices.ContainsFunc(others, func(o string) bool { return belongs(o, n) }) {
			out = append(out, n)
		}
	}
	return out
}

// scheduled returns the first cleanup at or after t.
func (l *Library) scheduled(t time.Time) time.Time {
	c, _ := time.Parse("15:04", l.st.CleanupTime)
	t = t.Local()
	s := time.Date(t.Year(), t.Month(), t.Day(), c.Hour(), c.Minute(), 0, 0, time.Local)
	if s.Before(t) {
		s = time.Date(t.Year(), t.Month(), t.Day()+1, c.Hour(), c.Minute(), 0, 0, time.Local)
	}
	return s
}

// tick runs the daily cleanup once its time has passed, including one that was
// missed while the container was stopped.
func (l *Library) tick() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.now().Before(l.scheduled(l.st.LastCheck.Add(time.Second))) {
		return
	}
	if _, err := l.cleanup(); err != nil {
		log.Printf("cleanup: stopped: %v", err)
	}
}
