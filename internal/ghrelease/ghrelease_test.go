package ghrelease

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeVersion(t *testing.T) {
	cases := map[string]string{
		"1.2.3":     "v1.2.3",
		"v1.2.3":    "v1.2.3",
		"latest":    "latest",
		"":          "latest",
		" 1.12.0 ":  "v1.12.0",
		"1.12.0-1":  "v1.12.0-1",
		"v1.12.0-1": "v1.12.0-1",
	}
	for in, want := range cases {
		if got := NormalizeVersion(in); got != want {
			t.Errorf("NormalizeVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAssetURL(t *testing.T) {
	cases := []struct {
		repo, version, asset, want string
	}{
		{Repo, "latest", "tm-linux-amd64", "https://github.com/chr0nzz/tm-cli/releases/latest/download/tm-linux-amd64"},
		{Repo, "v1.12.0", "SHA256SUMS", "https://github.com/chr0nzz/tm-cli/releases/download/v1.12.0/SHA256SUMS"},
		{Repo, "1.12.0", "tm-linux-arm64", "https://github.com/chr0nzz/tm-cli/releases/download/v1.12.0/tm-linux-arm64"},
		{AgentRepo, "", "tma-linux-armv7", "https://github.com/chr0nzz/traefik-manager/releases/latest/download/tma-linux-armv7"},
	}
	for _, c := range cases {
		if got := AssetURL(c.repo, c.version, c.asset); got != c.want {
			t.Errorf("AssetURL(%q, %q, %q) = %q, want %q", c.repo, c.version, c.asset, got, c.want)
		}
	}
}

func sumOf(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

func TestVerify(t *testing.T) {
	data := []byte("binary contents")
	other := []byte("other binary")
	sums := []byte(sumOf(other) + "  tm-linux-arm64\n" + sumOf(data) + "  tm-linux-amd64\n")
	if err := Verify(sums, "tm-linux-amd64", data); err != nil {
		t.Errorf("good sum rejected: %v", err)
	}
	if err := Verify(sums, "tm-linux-arm64", other); err != nil {
		t.Errorf("good sum rejected: %v", err)
	}
	err := Verify(sums, "tm-linux-amd64", other)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch for tm-linux-amd64") {
		t.Errorf("bad sum accepted: %v", err)
	}
	err = Verify(sums, "tm-linux-armv7", data)
	if err == nil || !strings.Contains(err.Error(), "no checksum for tm-linux-armv7") {
		t.Errorf("missing entry: %v", err)
	}
	binary := []byte(strings.ToUpper(sumOf(data)) + " *tm-linux-amd64\r\n")
	if err := Verify(binary, "tm-linux-amd64", data); err != nil {
		t.Errorf("binary marker and uppercase hex rejected: %v", err)
	}
	if err := Verify([]byte("zz  tm-linux-amd64\n"), "tm-linux-amd64", data); err == nil || !strings.Contains(err.Error(), "malformed") {
		t.Errorf("malformed hash accepted: %v", err)
	}
	if err := Verify(nil, "tm-linux-amd64", data); err == nil {
		t.Errorf("empty sums accepted")
	}
}

func useServer(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	orig, roots := BaseURL, tlsRoots
	BaseURL = srv.URL
	tlsRoots = x509.NewCertPool()
	tlsRoots.AddCert(srv.Certificate())
	t.Cleanup(func() {
		BaseURL, tlsRoots = orig, roots
		srv.Close()
	})
	return srv
}

func TestLatestVersion(t *testing.T) {
	var gotUA, gotMethod string
	useServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotMethod = r.Method
		switch r.URL.Path {
		case "/chr0nzz/tm-cli/releases/latest":
			w.Header().Set("Location", "https://github.com/chr0nzz/tm-cli/releases/tag/v1.12.0")
			w.WriteHeader(http.StatusFound)
		case "/none/none/releases/latest":
			w.WriteHeader(http.StatusNotFound)
		case "/odd/odd/releases/latest":
			w.Header().Set("Location", "https://github.com/odd/odd/releases")
			w.WriteHeader(http.StatusFound)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	UserAgent = "tm/test"
	ctx := context.Background()
	v, err := LatestVersion(ctx, Repo)
	if err != nil || v != "v1.12.0" {
		t.Errorf("LatestVersion = %q, %v", v, err)
	}
	if gotUA != "tm/test" || gotMethod != http.MethodHead {
		t.Errorf("request ua=%q method=%q", gotUA, gotMethod)
	}
	if _, err := LatestVersion(ctx, "none/none"); err == nil || !strings.Contains(err.Error(), "no releases found for none/none") {
		t.Errorf("404 error = %v", err)
	}
	if _, err := LatestVersion(ctx, "odd/odd"); err == nil {
		t.Errorf("redirect without tag accepted")
	}
	if _, err := LatestVersion(ctx, "plain/plain"); err == nil {
		t.Errorf("200 without redirect accepted")
	}
}

func TestDownload(t *testing.T) {
	data := []byte("#!/bin/sh\necho tm\n")
	sums := sumOf(data) + "  tm-linux-amd64\n" + sumOf([]byte("x")) + "  tm-linux-arm64\n"
	var hits []string
	useServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		switch r.URL.Path {
		case "/chr0nzz/tm-cli/releases/download/v1.0.0/tm-linux-amd64":
			w.Write(data)
		case "/chr0nzz/tm-cli/releases/download/v1.0.0/tm-linux-arm64":
			w.Write([]byte("corrupted"))
		case "/chr0nzz/tm-cli/releases/download/v1.0.0/SHA256SUMS", "/chr0nzz/tm-cli/releases/latest/download/SHA256SUMS":
			w.Write([]byte(sums))
		case "/chr0nzz/tm-cli/releases/latest/download/tm-linux-amd64":
			w.Write(data)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	ctx := context.Background()
	dir := t.TempDir()
	dest := filepath.Join(dir, "bin", "tm")
	if err := Download(ctx, Repo, "1.0.0", "tm-linux-amd64", dest, 0o755); err != nil {
		t.Fatalf("Download: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(data) {
		t.Fatalf("installed content = %q, %v", got, err)
	}
	fi, _ := os.Stat(dest)
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("mode = %o", fi.Mode().Perm())
	}
	if len(hits) != 2 || !strings.HasSuffix(hits[0], "/SHA256SUMS") {
		t.Errorf("expected sums first then asset, got %v", hits)
	}
	dest2 := filepath.Join(dir, "tm-latest")
	if err := Download(ctx, Repo, "latest", "tm-linux-amd64", dest2, 0o700); err != nil {
		t.Errorf("latest download: %v", err)
	}
	err = Download(ctx, Repo, "v1.0.0", "tm-linux-arm64", filepath.Join(dir, "bad"), 0o755)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch for tm-linux-arm64") {
		t.Errorf("mismatch error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "bad")); statErr == nil {
		t.Errorf("corrupted asset was installed")
	}
	err = Download(ctx, Repo, "v1.0.0", "tm-linux-armv7", filepath.Join(dir, "missing"), 0o755)
	if err == nil || !strings.Contains(err.Error(), "no checksum for tm-linux-armv7") {
		t.Errorf("missing entry error = %v", err)
	}
	err = Download(ctx, Repo, "v9.9.9", "tm-linux-amd64", filepath.Join(dir, "nover"), 0o755)
	if err == nil || !strings.Contains(err.Error(), "asset not found: ") || !strings.Contains(err.Error(), "/releases/download/v9.9.9/SHA256SUMS") {
		t.Errorf("404 error = %v", err)
	}
	entries, _ := os.ReadDir(os.TempDir())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "tm-download-") {
			info, err := e.Info()
			if err == nil && time.Since(info.ModTime()) < time.Minute {
				t.Errorf("temp dir %s not cleaned up", e.Name())
			}
		}
	}
}

func TestIdleReaderStall(t *testing.T) {
	origTimeout := timeout
	timeout = 200 * time.Millisecond
	t.Cleanup(func() { timeout = origTimeout })
	useServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/SHA256SUMS") {
			w.Write([]byte(sumOf([]byte("never")) + "  tm-linux-amd64\n"))
			return
		}
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(600 * time.Millisecond)
	}))
	start := time.Now()
	err := Download(context.Background(), Repo, "v1.0.0", "tm-linux-amd64", filepath.Join(t.TempDir(), "tm"), 0o755)
	if err == nil || !strings.Contains(err.Error(), "stalled") {
		t.Errorf("expected stall error, got %v", err)
	}
	if time.Since(start) > time.Second {
		t.Errorf("stall detection took %s", time.Since(start))
	}
}

func TestDownloadAllowUnverified(t *testing.T) {
	data := []byte("#!/bin/sh\necho tma\n")
	useServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chr0nzz/traefik-manager/releases/latest/download/tma-linux-amd64":
			w.Write(data)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	dest := filepath.Join(t.TempDir(), "tma")
	verified, err := DownloadAllowUnverified(context.Background(), AgentRepo, "latest", "tma-linux-amd64", dest, 0o755)
	if err != nil {
		t.Fatalf("DownloadAllowUnverified: %v", err)
	}
	if verified {
		t.Fatal("expected unverified download when SHA256SUMS is missing")
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(data) {
		t.Fatalf("installed content = %q, %v", got, err)
	}
	if err := Download(context.Background(), AgentRepo, "latest", "tma-linux-amd64", dest, 0o755); err == nil {
		t.Fatal("strict Download must fail without SHA256SUMS")
	}
}

func TestLatestVersionFollowsARenamedRepo(t *testing.T) {
	var hits []string
	useServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		switch r.URL.Path {
		case "/chr0nzz/old-name/releases/latest":
			w.Header().Set("Location", BaseURL+"/chr0nzz/new-name/releases/latest")
			w.WriteHeader(http.StatusMovedPermanently)
		case "/chr0nzz/new-name/releases/latest":
			w.Header().Set("Location", BaseURL+"/chr0nzz/new-name/releases/tag/v1.12.0")
			w.WriteHeader(http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	got, err := LatestVersion(context.Background(), "chr0nzz/old-name")
	if err != nil {
		t.Fatalf("a renamed repo must still resolve: %v", err)
	}
	if got != "v1.12.0" {
		t.Fatalf("version = %q, want v1.12.0", got)
	}
	if len(hits) != 2 {
		t.Fatalf("expected the repo redirect to be followed once, got %v", hits)
	}
}

func TestLatestVersionStopsOnARedirectLoop(t *testing.T) {
	useServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", BaseURL+"/chr0nzz/loop/releases/latest")
		w.WriteHeader(http.StatusMovedPermanently)
	}))
	if _, err := LatestVersion(context.Background(), "chr0nzz/loop"); err == nil ||
		!strings.Contains(err.Error(), "too many redirects") {
		t.Fatalf("expected a redirect-loop error, got %v", err)
	}
}

func TestTraefikAssetNames(t *testing.T) {
	if got := TraefikAsset("3.7.12", "amd64"); got != "traefik_v3.7.12_linux_amd64.tar.gz" {
		t.Errorf("asset = %q", got)
	}
	if got := TraefikAsset("v3.7.12", "armv7"); got != "traefik_v3.7.12_linux_armv7.tar.gz" {
		t.Errorf("armv7 asset = %q", got)
	}
	if got := TraefikChecksums("v3.7.12"); got != "traefik_v3.7.12_checksums.txt" {
		t.Errorf("checksums = %q", got)
	}
	want := "https://github.com/traefik/traefik/releases/download/v3.7.12/traefik_v3.7.12_linux_arm64.tar.gz"
	if got := AssetURL(TraefikRepo, "v3.7.12", TraefikAsset("v3.7.12", "arm64")); got != want {
		t.Errorf("url = %q, want %q", got, want)
	}
}

func traefikTarball(t *testing.T, members map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range members {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFetchTraefikBinary(t *testing.T) {
	binary := []byte("#!/bin/sh\necho traefik\n")
	good := traefikTarball(t, map[string][]byte{"LICENSE.md": []byte("license"), "./traefik": binary})
	noMember := traefikTarball(t, map[string][]byte{"LICENSE.md": []byte("license")})
	sums := sumOf(good) + "  traefik_v3.7.12_linux_amd64.tar.gz\n" +
		sumOf([]byte("other")) + "  traefik_v3.7.12_linux_arm64.tar.gz\n" +
		sumOf(noMember) + "  traefik_v3.7.12_linux_armv7.tar.gz\n"
	useServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/traefik/traefik/releases/download/v3.7.12/traefik_v3.7.12_checksums.txt":
			w.Write([]byte(sums))
		case "/traefik/traefik/releases/download/v3.7.12/traefik_v3.7.12_linux_amd64.tar.gz":
			w.Write(good)
		case "/traefik/traefik/releases/download/v3.7.12/traefik_v3.7.12_linux_arm64.tar.gz":
			w.Write(good)
		case "/traefik/traefik/releases/download/v3.7.12/traefik_v3.7.12_linux_armv7.tar.gz":
			w.Write(noMember)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	ctx := context.Background()
	got, err := FetchTraefikBinary(ctx, "3.7.12", "amd64")
	if err != nil {
		t.Fatalf("FetchTraefikBinary: %v", err)
	}
	if string(got) != string(binary) {
		t.Fatalf("extracted binary = %q", got)
	}
	_, err = FetchTraefikBinary(ctx, "v3.7.12", "arm64")
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch for traefik_v3.7.12_linux_arm64.tar.gz") {
		t.Fatalf("corrupted tarball accepted: %v", err)
	}
	_, err = FetchTraefikBinary(ctx, "v3.7.12", "armv7")
	if err == nil || !strings.Contains(err.Error(), "no traefik member") {
		t.Fatalf("tarball without the binary accepted: %v", err)
	}
	_, err = FetchTraefikBinary(ctx, "v3.7.12", "s390x")
	if err == nil || !strings.Contains(err.Error(), "no checksum for traefik_v3.7.12_linux_s390x.tar.gz") {
		t.Fatalf("asset without a checksum accepted: %v", err)
	}
	if _, err := FetchTraefikBinary(ctx, "latest", "amd64"); err == nil {
		t.Fatal("latest must be refused, the version is pinned by the caller")
	}
	_, err = FetchTraefikBinary(ctx, "v9.9.9", "amd64")
	if err == nil || !strings.Contains(err.Error(), "asset not found") {
		t.Fatalf("missing release error = %v", err)
	}
}

func TestDownloadsStayOnHTTPS(t *testing.T) {
	data := []byte("tm binary")
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, SumsFile) {
			w.Write([]byte(sumOf(data) + "  tm-linux-amd64\n"))
			return
		}
		w.Write(data)
	}))
	defer plain.Close()
	useServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/releases/latest") {
			w.Header().Set("Location", plain.URL+"/chr0nzz/tm-cli/releases/latest")
			w.WriteHeader(http.StatusFound)
			return
		}
		if strings.HasSuffix(r.URL.Path, SumsFile) {
			w.Write([]byte(sumOf(data) + "  tm-linux-amd64\n"))
			return
		}
		http.Redirect(w, r, plain.URL+r.URL.Path, http.StatusFound)
	}))
	dest := filepath.Join(t.TempDir(), "tm")
	err := Download(context.Background(), Repo, "v1.0.0", "tm-linux-amd64", dest, 0o755)
	if !errors.Is(err, errInsecureURL) {
		t.Fatalf("redirect to http: want a refusal, got %v", err)
	}
	if _, err := os.Stat(dest); err == nil {
		t.Fatal("a file was written")
	}
	if _, err := LatestVersion(context.Background(), Repo); !errors.Is(err, errInsecureURL) {
		t.Fatalf("latest lookup through http: want a refusal, got %v", err)
	}
	BaseURL = plain.URL
	if err := Download(context.Background(), Repo, "v1.0.0", "tm-linux-amd64", dest, 0o755); !errors.Is(err, errInsecureURL) {
		t.Fatalf("http base: want a refusal, got %v", err)
	}
	if _, err := LatestVersion(context.Background(), Repo); !errors.Is(err, errInsecureURL) {
		t.Fatalf("http latest: want a refusal, got %v", err)
	}
	APIURL = plain.URL
	t.Cleanup(func() { APIURL = "https://api.github.com" })
	if _, err := StableReleases(context.Background(), TraefikRepo); !errors.Is(err, errInsecureURL) {
		t.Fatalf("http api: want a refusal, got %v", err)
	}
}

func TestDownloadsHaveASizeLimit(t *testing.T) {
	data := []byte(strings.Repeat("x", 64))
	saved := maxDownload
	t.Cleanup(func() { maxDownload = saved })
	maxDownload = 32
	for _, chunked := range []bool{false, true} {
		useServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, SumsFile) {
				w.Write([]byte(sumOf(data) + "  tm-linux-amd64\n"))
				return
			}
			if chunked {
				w.Write(data[:8])
				w.(http.Flusher).Flush()
				w.Write(data[8:])
				return
			}
			w.Write(data)
		}))
		dest := filepath.Join(t.TempDir(), "tm")
		err := Download(context.Background(), Repo, "v1.0.0", "tm-linux-amd64", dest, 0o755)
		if err == nil || !strings.Contains(err.Error(), "tm accepts") {
			t.Fatalf("chunked %v: want a size refusal, got %v", chunked, err)
		}
		if _, err := os.Stat(dest); err == nil {
			t.Fatalf("chunked %v: a file was written", chunked)
		}
	}
	saved2 := maxMember
	t.Cleanup(func() { maxMember = saved2 })
	maxMember = 8
	tarball := traefikTarball(t, map[string][]byte{"traefik": []byte("a much longer binary")})
	if _, err := extractTarMember(tarball, "traefik"); err == nil || !strings.Contains(err.Error(), "tm accepts") {
		t.Fatalf("oversized member: want a refusal, got %v", err)
	}
}
