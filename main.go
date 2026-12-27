// Video File Manager deletes old episodes from per-channel folders on a daily
// schedule, with a web page for choosing what to keep.
package main

import (
	"cmp"
	"flag"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
	_ "time/tzdata"
)

func main() {
	health := flag.Bool("health", false, "check that the running app answers, then exit")
	flag.Parse()
	port := cmp.Or(os.Getenv("PORT"), "8080")
	if *health {
		c := http.Client{Timeout: 5 * time.Second}
		r, err := c.Get("http://127.0.0.1:" + port + "/health")
		if err != nil || r.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		return
	}

	config := cmp.Or(os.Getenv("CONFIG_DIR"), "/config")
	videos := cmp.Or(os.Getenv("VIDEOS_DIR"), "/videos")
	if err := dropRoot(config); err != nil {
		log.Fatal(err)
	}
	lib, err := newLibrary(videos, filepath.Join(config, "state.json"), time.Now)
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		// The pause leaves time to reach the page after a start before a
		// cleanup that was missed while stopped goes ahead.
		time.Sleep(2 * time.Minute)
		for {
			lib.tick()
			time.Sleep(30 * time.Second)
		}
	}()
	log.Printf("watching %s, web page on port %s", videos, port)
	srv := &http.Server{Addr: ":" + port, Handler: lib.handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

// dropRoot switches to PUID/PGID (Unraid's nobody:users by default) when the
// container starts as root, after making the config folder writable for them.
func dropRoot(config string) error {
	if os.Getuid() != 0 {
		return nil
	}
	uid, err := strconv.Atoi(cmp.Or(os.Getenv("PUID"), "99"))
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(cmp.Or(os.Getenv("PGID"), "100"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(config, 0o755); err != nil {
		return err
	}
	for _, p := range []string{config, filepath.Join(config, "state.json")} {
		if err := os.Chown(p, uid, gid); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := syscall.Setgroups([]int{gid}); err != nil {
		return err
	}
	if err := syscall.Setgid(gid); err != nil {
		return err
	}
	return syscall.Setuid(uid)
}
