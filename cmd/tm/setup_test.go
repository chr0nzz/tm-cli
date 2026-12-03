package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func setupBin(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"sh", "uname", "mktemp", "grep", "rm", "id", "cat"} {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s not found", name)
		}
		if err := os.Symlink(p, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func writeTool(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func runSetup(t *testing.T, bin string) (string, error) {
	t.Helper()
	script, err := filepath.Abs("../../setup.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(bin, "sh"), script)
	cmd.Env = []string{"PATH=" + bin, "HOME=" + t.TempDir(), "TM_INSTALL_ONLY=1"}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestSetupRefusesWgetWithoutCurl(t *testing.T) {
	bin := setupBin(t)
	marker := filepath.Join(t.TempDir(), "wget-ran")
	writeTool(t, bin, "wget", "case \"$1\" in --help) echo '  --https-only'; exit 0;; esac\n: > "+marker+"\nexit 1\n")
	out, err := runSetup(t, bin)
	if err == nil {
		t.Fatalf("setup.sh succeeded without curl: %s", out)
	}
	if !strings.Contains(out, "curl is required") {
		t.Fatalf("missing curl message: %s", out)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("setup.sh ran wget")
	}
}

func TestSetupCurlRefusesPlainRedirects(t *testing.T) {
	bin := setupBin(t)
	args := filepath.Join(t.TempDir(), "curl-args")
	writeTool(t, bin, "curl", "echo \"$@\" >> "+args+"\nexit 1\n")
	out, err := runSetup(t, bin)
	if err == nil {
		t.Fatalf("setup.sh succeeded with a failing curl: %s", out)
	}
	got, readErr := os.ReadFile(args)
	if readErr != nil {
		t.Fatalf("curl was not run: %s", out)
	}
	for _, want := range []string{"--proto =https", "--proto-redir =https", "--max-filesize", "https://github.com/"} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("curl args %q miss %q", got, want)
		}
	}
}
