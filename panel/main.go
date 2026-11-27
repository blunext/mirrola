// Command panel is the authors' panel: a page in the browser with a few
// buttons (start a session, save, preview, publish, end) that run the same
// docker compose commands as the Makefile. It listens only on 127.0.0.1.
//
//	go run ./panel [-port 8090] [-open=false]
//
// The page itself is panel.html (embedded); panel.html?demo=play shows every
// state without touching Docker.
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
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func main() {
	port := flag.Int("port", 8090, "port on 127.0.0.1")
	open := flag.Bool("open", true, "open the panel in the browser")
	repo := flag.String("repo", "", "the mirrola repository (default: the current directory, else the program's own)")
	flag.Parse()

	dir, err := findRepo(*repo)
	if err != nil {
		log.Fatal(err)
	}
	if runtime.GOOS == "darwin" {
		extendPath()
	}
	run := newRunner(filepath.Join(dir, "wordpress"), dockerExec)
	run.probe = probeWP
	go watchWP(context.Background(), run, probeWP, 3*time.Second)

	token, err := newToken()
	if err != nil {
		log.Fatalf("token: %v", err)
	}
	panel := newServer(*port, token, run)
	panel.acts.previewOn.Store(true) // remove a preview left over from an earlier run
	srv := &http.Server{
		Addr:              fmt.Sprintf("127.0.0.1:%d", *port),
		Handler:           panel.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		// Usually the panel is already running (Windows autostart): then
		// only open its page. Anything else on the port is not ours.
		if !panelRunning(pageURL(*port)) {
			log.Fatalf("port %d jest zajęty przez inny program: %v", *port, err)
		}
		log.Printf("panel już działa: %s", pageURL(*port))
		if *open {
			openBrowser(pageURL(*port))
		}
		return
	}
	log.Printf("Panel: %s (repo %s)", pageURL(*port), dir)
	if *open {
		openBrowser(pageURL(*port))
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

// panelRunning reports whether a panel answers at url.
func panelRunning(url string) bool {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(url + "api/state")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.Header.Get("X-Olamundo-Panel") == "1"
}

// extendPath: started from Finder or as a login item, a Mac program gets
// only /usr/bin:/bin:/usr/sbin:/sbin, without docker (Docker Desktop,
// Homebrew) or rdctl (Rancher Desktop).
func extendPath() {
	dirs := filepath.SplitList(os.Getenv("PATH"))
	have := map[string]bool{}
	for _, d := range dirs {
		have[d] = true
	}
	extra := []string{"/usr/local/bin", "/opt/homebrew/bin", "/Applications/Docker.app/Contents/Resources/bin"}
	if home, err := os.UserHomeDir(); err == nil {
		extra = append(extra, filepath.Join(home, ".rd", "bin"), filepath.Join(home, ".docker", "bin"))
	}
	for _, d := range extra {
		if !have[d] {
			dirs = append(dirs, d)
		}
	}
	os.Setenv("PATH", strings.Join(dirs, string(os.PathListSeparator))) //nolint:errcheck
}

func pageURL(port int) string { return fmt.Sprintf("http://127.0.0.1:%d/", port) }

// newToken returns the per-process secret the page must send with every
// action: another site open in the browser can make it POST to 127.0.0.1,
// but it can't read this page, so it doesn't know the token.
func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		log.Printf("nie mogę otworzyć przeglądarki: %v (otwórz %s)", err, url)
		return
	}
	go cmd.Wait() //nolint:errcheck // only reaps the process
}
