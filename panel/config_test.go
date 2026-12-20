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
