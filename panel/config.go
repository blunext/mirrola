package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// siteConfig is this computer's address and listen address, read from
// wordpress/.env like the Makefile and docker compose do: without a proxy
// WordPress is at http://<host>:8000 and the preview at http://<host>:8081;
// both, like the panel, listen on bind (127.0.0.1 on the Mac, and on one
// behind the proxy; 0.0.0.0 makes them reachable from the network, behind
// the UniFi firewall).
//
// With PROXY_DOMAIN set (one: the domain of the lab's HTTPS proxy, Caddy), the
// panel is also reached at https://panel.<proxy>, the preview at
// https://podglad.<proxy> and WordPress only at https://olamundo.<proxy> (its
// address in the database); the proxy forwards to the ports above.
type siteConfig struct {
	host  string // WP_HOST, default localhost
	bind  string // WP_BIND, default 127.0.0.1
	proxy string // PROXY_DOMAIN, default none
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
		if !ok || (name != "WP_HOST" && name != "WP_BIND" && name != "PROXY_DOMAIN") {
			continue
		}
		vals[name] = envValue(value)
	}
	if err := sc.Err(); err != nil {
		return siteConfig{}, err
	}
	return newConfig(vals["WP_HOST"], vals["WP_BIND"], vals["PROXY_DOMAIN"])
}

// envValue reads a value the way compose does: in quotes ("x" or 'x') the
// value is what's inside; unquoted, a comment starts at whitespace + "#".
func envValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') {
		if end := strings.IndexByte(v[1:], v[0]); end >= 0 {
			return v[1 : 1+end]
		}
	}
	if m := commentRe.FindStringIndex(v); m != nil {
		v = v[:m[0]]
	}
	return strings.TrimSpace(v)
}

var commentRe = regexp.MustCompile(`\s#`)

// newConfig checks the values (the host goes into the page and the allowed
// Host headers) and fills in the defaults.
func newConfig(host, bind, proxy string) (siteConfig, error) {
	c := siteConfig{host: host, bind: bind, proxy: proxy}
	if c.host == "" {
		c.host = "localhost"
	}
	if c.bind == "" {
		c.bind = "127.0.0.1"
	}
	if !hostRe.MatchString(c.host) {
		return siteConfig{}, fmt.Errorf("WP_HOST w wordpress/.env to nie nazwa hosta: %q", c.host)
	}
	if c.proxy != "" && !hostRe.MatchString(c.proxy) {
		return siteConfig{}, fmt.Errorf("PROXY_DOMAIN w wordpress/.env to nie nazwa domeny: %q", c.proxy)
	}
	// The preview is checked on 127.0.0.1 (previewCheck): with any other
	// address it would never answer there.
	if c.bind != "127.0.0.1" && c.bind != "0.0.0.0" {
		return siteConfig{}, errors.New("WP_BIND w wordpress/.env musi być 127.0.0.1 albo 0.0.0.0, jest: " + c.bind)
	}
	return c, nil
}

// wpURL is WordPress's address, previewURL the preview's, both as the
// authors' browsers reach them (no trailing slash). wpURL is the address
// olamundo.sh gives WordPress (LOCAL_URL): the two must agree.
func (c siteConfig) wpURL() string {
	if c.proxy != "" {
		return "https://olamundo." + c.proxy
	}
	return "http://" + c.host + ":8000"
}
func (c siteConfig) previewURL() string {
	if c.proxy != "" {
		return "https://podglad." + c.proxy
	}
	return "http://" + c.host + ":8081"
}

// panelHost is the panel's name behind the proxy, or "" without one.
func (c siteConfig) panelHost() string {
	if c.proxy == "" {
		return ""
	}
	return "panel." + c.proxy
}
