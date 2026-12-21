package main

import (
	"strings"
	"testing"
)

func TestParseConfig(t *testing.T) {
	for _, c := range []struct {
		name, env  string
		host, bind string
		bad        bool
	}{
		{"Mac: not set", "MYSQL_USER=x\nPUBLISHER=mac\n", "localhost", "127.0.0.1", false},
		{"Mac: empty", "WP_HOST=\nWP_BIND=\n", "localhost", "127.0.0.1", false},
		{"one", "WP_HOST=olamundo.home.arpa\nWP_BIND=0.0.0.0\n", "olamundo.home.arpa", "0.0.0.0", false},
		{"comment and spaces", "WP_HOST=olamundo.home.arpa   # one\nWP_BIND= 0.0.0.0 \n", "olamundo.home.arpa", "0.0.0.0", false},
		{"tab before comment", "WP_HOST=olamundo.home.arpa\t# one\nWP_BIND=0.0.0.0\t#x\n", "olamundo.home.arpa", "0.0.0.0", false},
		{"quoted", "WP_HOST=\"olamundo.home.arpa\"  # one\nWP_BIND='0.0.0.0'\n", "olamundo.home.arpa", "0.0.0.0", false},
		{"bind not loopback nor all", "WP_BIND=10.13.60.20\n", "", "", true},
		{"bind IPv6", "WP_BIND=::\n", "", "", true},
		{"last one wins", "WP_HOST=a\nWP_HOST=b\n", "b", "127.0.0.1", false},
		{"other names ignored", "XWP_HOST=evil\nWP_HOSTS=evil\n", "localhost", "127.0.0.1", false},
		{"not a host name", "WP_HOST=evil.example'/><script>\n", "", "", true},
		{"URL instead of host", "WP_HOST=http://olamundo.home.arpa:8000\n", "", "", true},
		{"not an IP", "WP_BIND=everywhere\n", "", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseConfig(strings.NewReader(c.env))
			if c.bad {
				if err == nil {
					t.Fatalf("accepted %+v", got)
				}
				return
			}
			if err != nil || got.host != c.host || got.bind != c.bind {
				t.Fatalf("got %+v, %v; want host %s bind %s", got, err, c.host, c.bind)
			}
		})
	}
}

func TestConfigURLs(t *testing.T) {
	if testCfg.wpURL() != "http://olamundo.home.arpa:8000" || testCfg.previewURL() != "http://olamundo.home.arpa:8081" {
		t.Fatalf("%s %s", testCfg.wpURL(), testCfg.previewURL())
	}
}

func TestParseConfigProxy(t *testing.T) {
	for _, c := range []struct {
		name, env, proxy string
		bad              bool
	}{
		{"Mac: not set", "WP_HOST=\n", "", false},
		{"Mac: empty", "PROXY_DOMAIN=\n", "", false},
		{"one", "WP_HOST=olamundo.home.arpa\nWP_BIND=0.0.0.0\nPROXY_DOMAIN=proxy.example\n", "proxy.example", false},
		{"comment", "PROXY_DOMAIN=proxy.example  # Caddy\n", "proxy.example", false},
		{"URL instead of domain", "PROXY_DOMAIN=https://proxy.example\n", "", true},
		{"wildcard", "PROXY_DOMAIN=*.proxy.example\n", "", true},
		{"markup", "PROXY_DOMAIN=x'/><script>\n", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseConfig(strings.NewReader(c.env))
			if c.bad {
				if err == nil {
					t.Fatalf("accepted %+v", got)
				}
				return
			}
			if err != nil || got.proxy != c.proxy {
				t.Fatalf("got %+v, %v; want proxy %q", got, err, c.proxy)
			}
		})
	}
}

func TestConfigURLsWithProxy(t *testing.T) {
	if testCfg.panelHost() != "" {
		t.Fatalf("panelHost without proxy = %q", testCfg.panelHost())
	}
	// WordPress stays on http until its own move to HTTPS.
	if testProxyCfg.wpURL() != "http://olamundo.home.arpa:8000" ||
		testProxyCfg.previewURL() != "https://podglad.proxy.example" ||
		testProxyCfg.panelHost() != "panel.proxy.example" {
		t.Fatalf("%s %s %s", testProxyCfg.wpURL(), testProxyCfg.previewURL(), testProxyCfg.panelHost())
	}
}
