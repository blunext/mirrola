package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
)

// siteConfig is this computer's address and listen address, read from
// wordpress/.env like the Makefile and docker compose do: WordPress is at
// http://<host>:8000, the preview at http://<host>:8081, and both, like the
// panel, listen on bind (127.0.0.1 on the Mac; 0.0.0.0 on one, where the
// UniFi firewall decides who gets in).
type siteConfig struct {
	host string // WP_HOST, default localhost
	bind string // WP_BIND, default 127.0.0.1
}

var hostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

// readConfig reads WP_HOST and WP_BIND from an .env file; empty or missing
// values are the Mac's defaults. A missing file is an error: the panel is
// useless without the .env the tools container needs too.
func readConfig(path string) (siteConfig, error) {
	f, err := os.Open(path)
	if err != nil {
		return siteConfig{}, fmt.Errorf("nie mogę odczytać %s: %w", path, err)
	}
	defer f.Close()
	return parseConfig(f)
}

func parseConfig(f io.Reader) (siteConfig, error) {
	vals := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		name, value, ok := strings.Cut(sc.Text(), "=")
		if !ok || (name != "WP_HOST" && name != "WP_BIND") {
			continue
		}
		// An unquoted .env value ends at " #" (a comment), as in compose.
		if i := strings.Index(value, " #"); i >= 0 {
			value = value[:i]
		}
		vals[name] = strings.TrimSpace(value)
	}
	if err := sc.Err(); err != nil {
		return siteConfig{}, err
	}
	return newConfig(vals["WP_HOST"], vals["WP_BIND"])
}

// newConfig checks the values (the host goes into the page and the allowed
// Host headers) and fills in the defaults.
func newConfig(host, bind string) (siteConfig, error) {
	c := siteConfig{host: host, bind: bind}
	if c.host == "" {
		c.host = "localhost"
	}
	if c.bind == "" {
		c.bind = "127.0.0.1"
	}
	if !hostRe.MatchString(c.host) {
		return siteConfig{}, fmt.Errorf("WP_HOST w wordpress/.env to nie nazwa hosta: %q", c.host)
	}
	if net.ParseIP(c.bind) == nil {
		return siteConfig{}, errors.New("WP_BIND w wordpress/.env to nie adres IP: " + c.bind)
	}
	return c, nil
}

// wpURL is WordPress's address, previewURL the preview's, both as the
// authors' browsers reach them (no trailing slash).
func (c siteConfig) wpURL() string      { return "http://" + c.host + ":8000" }
func (c siteConfig) previewURL() string { return "http://" + c.host + ":8081" }
