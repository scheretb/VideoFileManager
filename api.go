package main

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
)

//go:embed web
var webFiles embed.FS

// Opening the page repeatedly shouldn't walk the disks each time.
const scanMaxAge = 30 * time.Second

type channelView struct {
	Name string `json:"name"`
	Channel
	Episodes int   `json:"episodes"`
	Bytes    int64 `json:"bytes"`
	Due      int   `json:"due"`    // at the next scheduled cleanup
	DueNow   int   `json:"dueNow"` // if a cleanup ran right now
}

type stateView struct {
	Channels    []channelView `json:"channels"`
	CleanupTime string        `json:"cleanupTime"`
	DateBasis   string        `json:"dateBasis"`
	NextRun     time.Time     `json:"nextRun"`
	LastRun     *time.Time    `json:"lastRun"`
	Error       string        `json:"error,omitempty"`
}

type episodeView struct {
	Path       string    `json:"path"`
	Title      string    `json:"title"`
	Folder     string    `json:"folder,omitempty"`
	Size       int64     `json:"size"`
	Downloaded time.Time `json:"downloaded"`
	Never      bool      `json:"never"`
	// DeleteOn has the cleanup that would remove it for each keep time, so the
	// page can show the effect of a setting before it is saved.
	DeleteOn map[string]time.Time `json:"deleteOn"`
}

func (l *Library) handler() http.Handler {
	mux := http.NewServeMux()
	web, _ := fs.Sub(webFiles, "web")
	files := http.FileServerFS(web)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {})

	api := func(pattern string, h func(r *http.Request) (any, int, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
			l.mu.Lock()
			v, code, err := h(r)
			// Encode under the lock, since v can point into the state.
			if err != nil {
				v = map[string]string{"error": err.Error()}
			}
			b, _ := json.Marshal(v)
			l.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(code)
			w.Write(b)
		})
	}
	api("GET /api/state", l.getState)
	api("GET /api/episodes", l.getEpisodes)
	api("GET /api/history", l.getHistory)
	api("PUT /api/channel", l.putChannel)
	api("PUT /api/episode", l.putEpisode)
	api("PUT /api/settings", l.putSettings)
	api("POST /api/cleanup", l.postCleanup)
	// Stops other web sites open in the same browser from changing settings.
	return http.NewCrossOriginProtection().Handler(mux)
}

type apiError string

func (e apiError) Error() string { return string(e) }

func bad(msg string) (any, int, error) { return nil, http.StatusBadRequest, apiError(msg) }

// saved finishes a change with the refreshed overview.
func (l *Library) saved() (any, int, error) {
	if err := l.st.save(l.statePath); err != nil {
		return nil, http.StatusInternalServerError, apiError("Couldn't write to the config folder: " + err.Error())
	}
	return l.view(), http.StatusOK, nil
}

func (l *Library) refresh() {
	if l.now().Sub(l.scanned) > scanMaxAge {
		l.scan()
	}
}

func (l *Library) view() stateView {
	v := stateView{
		Channels: []channelView{}, CleanupTime: l.st.CleanupTime, DateBasis: l.st.DateBasis,
		NextRun: l.scheduled(l.now()),
	}
	if !l.st.LastRun.IsZero() {
		v.LastRun = &l.st.LastRun
	}
	if l.scanErr != nil {
		v.Error = l.scanErr.Error()
	}
	index := map[string]int{}
	for _, n := range l.names {
		index[n] = len(v.Channels)
		v.Channels = append(v.Channels, channelView{Name: n, Channel: *l.channel(n)})
	}
	for rel, e := range l.st.Episodes {
		i, ok := index[channelOf(rel)]
		if !ok || e.MissingSince != nil {
			continue
		}
		c := &v.Channels[i]
		c.Episodes++
		c.Bytes += e.Size
		if l.due(rel, e, v.NextRun) {
			c.Due++
		}
		if l.due(rel, e, l.now()) {
			c.DueNow++
		}
	}
	slices.SortFunc(v.Channels, func(a, b channelView) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return v
}

func (l *Library) getState(r *http.Request) (any, int, error) {
	l.refresh()
	return l.view(), http.StatusOK, nil
}

func (l *Library) getEpisodes(r *http.Request) (any, int, error) {
	l.refresh()
	name := r.URL.Query().Get("channel")
	if !slices.Contains(l.names, name) {
		return nil, http.StatusNotFound, apiError("That channel folder isn't there any more.")
	}
	now := l.now()
	out := []episodeView{}
	for rel, e := range l.st.Episodes {
		if channelOf(rel) != name || e.MissingSince != nil {
			continue
		}
		base := path.Base(rel)
		v := episodeView{
			Path: rel, Title: strings.TrimSuffix(base, path.Ext(base)), Size: e.Size,
			Downloaded: l.downloaded(e), Never: e.Never, DeleteOn: map[string]time.Time{},
		}
		if dir := strings.TrimPrefix(path.Dir(rel), name); dir != "" {
			v.Folder = dir[1:]
		}
		for _, k := range retentions {
			x := expiry(v.Downloaded, k)
			if x.Before(now) {
				x = now
			}
			v.DeleteOn[k] = l.scheduled(x)
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b episodeView) int {
		if c := b.Downloaded.Compare(a.Downloaded); c != 0 {
			return c
		}
		return strings.Compare(b.Path, a.Path)
	})
	return out, http.StatusOK, nil
}

func (l *Library) getHistory(r *http.Request) (any, int, error) {
	if l.st.History == nil {
		return []Deletion{}, http.StatusOK, nil
	}
	return l.st.History, http.StatusOK, nil
}

func (l *Library) putChannel(r *http.Request) (any, int, error) {
	var in struct {
		Name string `json:"name"`
		Channel
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || !slices.Contains(retentions, in.Keep) {
		return bad("Pick how long to keep episodes.")
	}
	if !slices.Contains(l.names, in.Name) {
		return nil, http.StatusNotFound, apiError("That channel folder isn't there any more.")
	}
	l.st.Channels[in.Name] = &Channel{Delete: in.Delete, Keep: in.Keep}
	return l.saved()
}

func (l *Library) putEpisode(r *http.Request) (any, int, error) {
	var in struct {
		Path  string `json:"path"`
		Never *bool  `json:"never"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Never == nil {
		return bad("That request wasn't understood.")
	}
	e := l.st.Episodes[in.Path]
	if e == nil {
		return nil, http.StatusNotFound, apiError("That episode isn't there any more.")
	}
	e.Never = *in.Never
	return l.saved()
}

func (l *Library) putSettings(r *http.Request) (any, int, error) {
	var in struct {
		CleanupTime string `json:"cleanupTime"`
		DateBasis   string `json:"dateBasis"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		return bad("That request wasn't understood.")
	}
	t, err := time.Parse("15:04", in.CleanupTime)
	if err != nil {
		return bad("Enter a cleanup time.")
	}
	if in.DateBasis != BasisArrived && in.DateBasis != BasisModified {
		return bad("Pick which date counts as the download date.")
	}
	if c := t.Format("15:04"); c != l.st.CleanupTime {
		l.st.CleanupTime, l.st.LastCheck = c, l.now()
	}
	l.st.DateBasis = in.DateBasis
	return l.saved()
}

func (l *Library) postCleanup(r *http.Request) (any, int, error) {
	res, err := l.cleanup()
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	return map[string]any{"result": res, "state": l.view()}, http.StatusOK, nil
}
