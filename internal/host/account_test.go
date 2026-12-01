package host

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
)

func withAccounts(t *testing.T, euid int, accounts ...Account) {
	t.Helper()
	origUID, origLookup, origID := geteuid, LookupAccount, LookupAccountID
	geteuid = func() int { return euid }
	LookupAccount = func(name string) (Account, error) {
		for _, a := range accounts {
			if a.Name == name || strconv.Itoa(int(a.UID)) == name {
				return a, nil
			}
		}
		return Account{}, errors.New("unknown user " + name)
	}
	LookupAccountID = func(uid string) (Account, error) {
		for _, a := range accounts {
			if strconv.Itoa(int(a.UID)) == uid {
				return a, nil
			}
		}
		return Account{}, errors.New("unknown id " + uid)
	}
	t.Cleanup(func() { geteuid, LookupAccount, LookupAccountID = origUID, origLookup, origID })
}

var (
	rootAccount  = Account{Name: "root", Home: "/root"}
	aliceAccount = Account{Name: "alice", Home: "/home/alice", UID: 1000, GID: 1000, Groups: []uint32{1000, 998}}
)

func TestCurrentUserIgnoresTheEnvironment(t *testing.T) {
	t.Setenv("USER", "alice")
	t.Setenv("LOGNAME", "alice")
	t.Setenv("SUDO_USER", "alice")
	withAccounts(t, 0, rootAccount, aliceAccount)
	if got := CurrentUser(); got != "root" {
		t.Fatalf("CurrentUser = %q, want root", got)
	}
	withAccounts(t, 1000, rootAccount, aliceAccount)
	t.Setenv("USER", "root")
	if got := CurrentUser(); got != "alice" {
		t.Fatalf("CurrentUser = %q, want alice", got)
	}
	withAccounts(t, 4242)
	if got := CurrentUser(); got != "4242" {
		t.Fatalf("CurrentUser = %q, want the numeric id", got)
	}
}

func TestRunAsSwitchesUserWhenRoot(t *testing.T) {
	t.Setenv("USER", "alice")
	t.Setenv("HOME", "/root")
	t.Setenv("CF_DNS_API_TOKEN", "secret")
	t.Setenv("HTTPS_PROXY", "http://proxy:3128")
	withAccounts(t, 0, rootAccount, aliceAccount)
	orig := lookPath
	lookPath = func(string) (string, error) { return "", errors.New("missing") }
	defer func() { lookPath = orig }()

	cmd := RunAs(context.Background(), "alice", "git", "pull")
	if cmd.Err != nil && cmd.SysProcAttr == nil {
		t.Fatalf("switching user as root must not need sudo: %v", cmd.Err)
	}
	if strings.Join(cmd.Args, " ") != "git pull" {
		t.Fatalf("args = %v", cmd.Args)
	}
	c := cmd.SysProcAttr.Credential
	if c == nil || c.Uid != 1000 || c.Gid != 1000 || len(c.Groups) != 2 || c.Groups[1] != 998 {
		t.Fatalf("credential = %+v", c)
	}
	if !cmd.SysProcAttr.Setsid || cmd.Cancel == nil {
		t.Fatal("the command must run in its own session and be cancellable as a group")
	}
	if cmd.Dir != "/" {
		t.Fatalf("dir = %q", cmd.Dir)
	}
	env := strings.Join(cmd.Env, "\n")
	for _, want := range []string{"HOME=/home/alice", "USER=alice", "LOGNAME=alice", "HTTPS_PROXY=http://proxy:3128"} {
		if !strings.Contains(env, want) {
			t.Errorf("env misses %s:\n%s", want, env)
		}
	}
	if strings.Contains(env, "CF_DNS_API_TOKEN") {
		t.Errorf("env must not be inherited:\n%s", env)
	}
}

func TestRunAsRootNeverFallsBackToTheCaller(t *testing.T) {
	withAccounts(t, 0, rootAccount)
	cmd := RunAs(context.Background(), "ghost", "git", "pull")
	if cmd.Err == nil || !strings.Contains(cmd.Err.Error(), "ghost") {
		t.Fatalf("err = %v", cmd.Err)
	}
	if err := cmd.Run(); err == nil {
		t.Fatal("the command must not run")
	}
	same := RunAs(context.Background(), "root", "git", "pull")
	if same.SysProcAttr.Credential != nil || same.Args[0] != "git" {
		t.Fatalf("running as the same id needs no switch: %+v", same)
	}
}

func TestRunAsComparesIdsNotNames(t *testing.T) {
	t.Setenv("USER", "traefik-manager")
	withAccounts(t, 1000, rootAccount, aliceAccount, Account{Name: "traefik-manager", UID: 990, GID: 990})
	orig := lookPath
	lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	defer func() { lookPath = orig }()
	if got := strings.Join(RunAs(context.Background(), "traefik-manager", "git").Args, " "); got != "sudo -u traefik-manager setsid -w git" {
		t.Fatalf("args = %q", got)
	}
	if got := strings.Join(RunAs(context.Background(), "1000", "git").Args, " "); got != "git" {
		t.Fatalf("args = %q", got)
	}
	if got := strings.Join(RunAs(context.Background(), "4242", "git").Args, " "); got != "sudo -u #4242 setsid -w git" {
		t.Fatalf("args = %q", got)
	}
}

func TestLookupAccountReadsTheRealUser(t *testing.T) {
	uid := strconv.Itoa(os.Geteuid())
	acct, err := lookupAccount(uid)
	if err != nil {
		t.Skipf("no passwd entry for %s: %v", uid, err)
	}
	if strconv.Itoa(int(acct.UID)) != uid || acct.Name == "" || len(acct.Groups) == 0 || acct.Groups[0] != acct.GID {
		t.Fatalf("account = %+v", acct)
	}
	for _, bad := range []string{"", "-x", "no-such-user-xyz"} {
		if _, err := lookupAccount(bad); err == nil {
			t.Errorf("lookupAccount(%q) must fail", bad)
		}
	}
}

func TestCurrentUserPrefersTheIdOverANumericName(t *testing.T) {
	withAccounts(t, 1000, Account{Name: "1000", UID: 7, GID: 7}, aliceAccount)
	if got := CurrentUser(); got != "alice" {
		t.Fatalf("CurrentUser = %q, want alice", got)
	}
}
