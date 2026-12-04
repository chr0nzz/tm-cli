package ghrelease

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var APIURL = "https://api.github.com"

type Version struct {
	Major, Minor, Patch int
	Pre                 string
	parts               int
}

func ParseVersion(s string) (Version, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if s == "" {
		return Version{}, false
	}
	core, pre, _ := strings.Cut(s, "-")
	if i := strings.Index(core, "+"); i >= 0 {
		core = core[:i]
	}
	fields := strings.Split(core, ".")
	if len(fields) > 3 {
		return Version{}, false
	}
	var nums [3]int
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 {
			return Version{}, false
		}
		nums[i] = n
	}
	return Version{Major: nums[0], Minor: nums[1], Patch: nums[2], Pre: pre, parts: len(fields)}, true
}

func (v Version) String() string {
	s := fmt.Sprintf("v%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

func (v Version) Exact() bool { return v.parts == 3 }

func (v Version) Stable() bool { return v.Pre == "" }

func CompareVersions(a, b Version) int {
	for _, d := range []int{a.Major - b.Major, a.Minor - b.Minor, a.Patch - b.Patch} {
		if d < 0 {
			return -1
		}
		if d > 0 {
			return 1
		}
	}
	switch {
	case a.Pre == b.Pre:
		return 0
	case a.Pre == "":
		return 1
	case b.Pre == "":
		return -1
	case a.Pre < b.Pre:
		return -1
	}
	return 1
}

func (v Version) InLine(line Version) bool {
	if v.Major != line.Major {
		return false
	}
	if line.parts >= 2 && v.Minor != line.Minor {
		return false
	}
	if line.parts >= 3 && v.Patch != line.Patch {
		return false
	}
	return true
}

type release struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

func StableReleases(ctx context.Context, repo string) ([]string, error) {
	url := fmt.Sprintf("%s/repos/%s/releases?per_page=100", APIURL, repo)
	if err := requireHTTPS(url); err != nil {
		return nil, err
	}
	req, err := newRequest(ctx, http.MethodGet, url)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	client := &http.Client{Timeout: timeout, Transport: transport(), CheckRedirect: httpsRedirects}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s: %s", url, resp.Status)
	}
	var list []release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&list); err != nil {
		return nil, fmt.Errorf("parse %s: %w", url, err)
	}
	var out []string
	for _, r := range list {
		if r.Draft || r.Prerelease {
			continue
		}
		if v, ok := ParseVersion(r.TagName); ok && v.Exact() && v.Stable() {
			out = append(out, r.TagName)
		}
	}
	return out, nil
}

func NewestInLine(tags []string, line Version) (string, bool) {
	best := ""
	var bestV Version
	for _, t := range tags {
		v, ok := ParseVersion(t)
		if !ok || !v.Exact() || !v.Stable() || !v.InLine(line) {
			continue
		}
		if best == "" || CompareVersions(v, bestV) > 0 {
			best, bestV = t, v
		}
	}
	return best, best != ""
}

func LatestInLine(ctx context.Context, repo string, line Version) (string, error) {
	tags, err := StableReleases(ctx, repo)
	if err != nil {
		return "", err
	}
	if tag, ok := NewestInLine(tags, line); ok {
		return tag, nil
	}
	return "", fmt.Errorf("no stable %s release matches %s", repo, lineLabel(line))
}

func lineLabel(v Version) string {
	switch v.parts {
	case 1:
		return fmt.Sprintf("v%d", v.Major)
	case 2:
		return fmt.Sprintf("v%d.%d", v.Major, v.Minor)
	}
	return v.String()
}

func (v Version) Label() string { return lineLabel(v) }

var describeSuffix = regexp.MustCompile(`-[0-9]+-g[0-9a-f]+$`)

func ParseBuild(s string) (Version, bool) {
	s = strings.TrimSuffix(strings.TrimSpace(s), "-dirty")
	if loc := describeSuffix.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	v, ok := ParseVersion(s)
	if !ok || !v.Exact() {
		return Version{}, false
	}
	return v, true
}

func Newer(candidate, current string) (newer bool, known bool) {
	cur, ok := ParseBuild(current)
	if !ok {
		return false, false
	}
	cand, ok := ParseVersion(candidate)
	if !ok || !cand.Exact() {
		return false, false
	}
	return CompareVersions(cand, cur) > 0, true
}

func PinLabel(s string) (string, bool) {
	v, ok := ParseVersion(s)
	if !ok || !v.Stable() {
		return "", false
	}
	return v.Label(), true
}
