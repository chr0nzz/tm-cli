package ghrelease

import (
	"context"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseVersion(t *testing.T) {
	cases := map[string]string{
		"v3.8.0":       "v3.8.0",
		"3.8.1":        "v3.8.1",
		"v3.10.0-rc1":  "v3.10.0-rc1",
		"v3.8.0+build": "v3.8.0",
	}
	for in, want := range cases {
		v, ok := ParseVersion(in)
		if !ok || v.String() != want {
			t.Errorf("ParseVersion(%q) = %v %v, want %s", in, v, ok, want)
		}
	}
	for _, in := range []string{"", "latest", "v3.x", "1.2.3.4", "v-1"} {
		if _, ok := ParseVersion(in); ok {
			t.Errorf("ParseVersion(%q) should fail", in)
		}
	}
	if v, _ := ParseVersion("v3.8"); v.Exact() || v.Label() != "v3.8" {
		t.Errorf("a minor line is not exact: %v", v)
	}
}

func TestCompareVersions(t *testing.T) {
	order := []string{"v2.11.20", "v3.0.0-rc1", "v3.0.0", "v3.9.0", "v3.10.0", "v4.0.0"}
	for i := 0; i+1 < len(order); i++ {
		a, _ := ParseVersion(order[i])
		b, _ := ParseVersion(order[i+1])
		if CompareVersions(a, b) != -1 || CompareVersions(b, a) != 1 {
			t.Errorf("%s should sort before %s", order[i], order[i+1])
		}
	}
	a, _ := ParseVersion("v3.8.0")
	if CompareVersions(a, a) != 0 {
		t.Error("equal versions")
	}
}

func TestNewestInLine(t *testing.T) {
	tags := []string{"v4.0.0", "v3.10.1", "v3.9.4", "v3.11.0-rc1", "v2.11.30", "v3.9.10", "nightly"}
	cases := map[string]string{"v3": "v3.10.1", "v3.9": "v3.9.10", "v2": "v2.11.30", "v3.9.4": "v3.9.4", "v5": ""}
	for line, want := range cases {
		lv, _ := ParseVersion(line)
		got, ok := NewestInLine(tags, lv)
		if got != want || ok != (want != "") {
			t.Errorf("NewestInLine(%s) = %q %v, want %q", line, got, ok, want)
		}
	}
}

func TestStableReleasesSkipsDraftsAndPrereleases(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/traefik/traefik/releases" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`[{"tag_name":"v3.11.0-rc1","prerelease":true},{"tag_name":"v3.10.2"},{"tag_name":"v3.10.3","draft":true},{"tag_name":"v2.11.30"}]`))
	}))
	defer srv.Close()
	saved, roots := APIURL, tlsRoots
	APIURL = srv.URL
	tlsRoots = x509.NewCertPool()
	tlsRoots.AddCert(srv.Certificate())
	t.Cleanup(func() { APIURL, tlsRoots = saved, roots })
	line, _ := ParseVersion("v3")
	got, err := LatestInLine(context.Background(), TraefikRepo, line)
	if err != nil || got != "v3.10.2" {
		t.Fatalf("LatestInLine = %q %v", got, err)
	}
	line, _ = ParseVersion("v4")
	if _, err := LatestInLine(context.Background(), TraefikRepo, line); err == nil {
		t.Fatal("no v4 release should be an error")
	}
}

func TestParseBuild(t *testing.T) {
	cases := map[string]string{
		"1.16.1":                       "1.16.1",
		"v1.16.1":                      "1.16.1",
		"1.16.1-dirty":                 "1.16.1",
		"1.16.1-3-gabc1234":            "1.16.1",
		"v1.16.1-12-g0123456789-dirty": "1.16.1",
		"1.16.2-beta.1-3-gabc1234":     "1.16.2-beta.1",
		"1.16":                         "",
		"1":                            "",
		"dev":                          "",
		"abc1234":                      "",
		"":                             "",
	}
	for in, want := range cases {
		v, ok := ParseBuild(in)
		if want == "" {
			if ok {
				t.Errorf("%q: parsed as %s, want not a build version", in, v)
			}
			continue
		}
		if !ok || strings.TrimPrefix(v.String(), "v") != want {
			t.Errorf("%q: got %s %v, want %s", in, v, ok, want)
		}
	}
}

func TestNewer(t *testing.T) {
	cases := []struct {
		candidate, current string
		newer, known       bool
	}{
		{"v1.16.2", "1.16.1", true, true},
		{"v1.16.1", "1.16.1", false, true},
		{"v1.16.1", "1.16.1-dirty", false, true},
		{"v1.16.1", "1.16.1-4-gabc1234", false, true},
		{"v1.16.0", "1.16.1", false, true},
		{"v1.16.2", "dev", false, false},
		{"v1.16", "1.16.1", false, false},
		{"v1.16.2", "1.16", false, false},
	}
	for _, c := range cases {
		newer, known := Newer(c.candidate, c.current)
		if newer != c.newer || known != c.known {
			t.Errorf("Newer(%q, %q) = %v %v, want %v %v", c.candidate, c.current, newer, known, c.newer, c.known)
		}
	}
}
