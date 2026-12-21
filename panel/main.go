// Command panel is the authors' panel on one: a page in the browser with
// three buttons (save, preview, publish) that run the same docker compose
// commands as the Makefile. WordPress itself runs all the time; starting
// and stopping it is the owner's job (make).
//
//	go run ./panel [-port 8090] [-repo DIR]
//
// It listens on WP_BIND from wordpress/.env (127.0.0.1 on the Mac, 0.0.0.0
// on one, where the UniFi firewall decides who reaches it) and answers only
// to WP_HOST, 127.0.0.1 and localhost. The page itself is panel.html
// (embedded); /?demo=play shows every state without touching Docker.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func main() {
	port := flag.Int("port", 8090, "port")
	repo := flag.String("repo", "", "the mirrola repository (default: the current directory, else the program's own)")
	flag.Parse()

	dir, err := findRepo(*repo)
	if err != nil {
		log.Fatal(err)
	}
	cfg, err := readConfig(filepath.Join(dir, "wordpress", ".env"))
	if err != nil {
		log.Fatal(err)
	}
	run := newRunner(filepath.Join(dir, "wordpress"), dockerExec)
	run.probe = probeWP
	go watchWP(context.Background(), run, probeWP, 3*time.Second)

	token, err := newToken()
	if err != nil {
		log.Fatalf("token: %v", err)
	}
	panel := newServer(*port, token, run, cfg)
	panel.acts.previewOn.Store(true) // remove a preview left over from an earlier run
	srv := &http.Server{
		Addr:              net.JoinHostPort(cfg.bind, strconv.Itoa(*port)),
		Handler:           panel.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		log.Fatalf("nie mogę słuchać na %s: %v", srv.Addr, err)
	}
	log.Printf("Panel: http://%s:%d/ (nasłuch %s, repo %s)", cfg.host, *port, srv.Addr, dir)
	if ph := cfg.panelHost(); ph != "" {
		log.Printf("Panel przez proxy HTTPS: https://%s/", ph)
	}
	log.Fatal(srv.Serve(ln))
}

// findRepo returns the repository the panel works in: the one given, else
// the current directory (go run ./panel), else the program's own directory
// (the built program lives in the repo root).
func findRepo(given string) (string, error) {
	var tries []string
	if given != "" {
		tries = []string{given}
	} else {
		if wd, err := os.Getwd(); err == nil {
			tries = append(tries, wd)
		}
		if exe, err := os.Executable(); err == nil {
			tries = append(tries, filepath.Dir(exe))
		}
	}
	for _, d := range tries {
		if _, err := os.Stat(filepath.Join(d, "wordpress", "docker-compose.yml")); err == nil {
			return filepath.Abs(d)
		}
	}
	return "", fmt.Errorf("nie znalazłem repo mirrola (wordpress/docker-compose.yml) w: %s", strings.Join(tries, ", "))
}

// newToken returns the per-process secret the page must send with every
// action: another site open in the browser can make it POST to the panel,
// but it can't read this page, so it doesn't know the token.
func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
