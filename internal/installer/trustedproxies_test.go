package installer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

func composeFor(network string) string {
	return "networks:\n  " + network + ":\n    name: " + network + "\n  socket-proxy-net:\n    internal: true\nservices:\n  traefik-manager:\n    image: ghcr.io/chr0nzz/traefik-manager:latest\n    networks:\n      - " + network + "\n      - socket-proxy-net\n    environment:\n      - COOKIE_SECURE=false\n      - TRUSTED_PROXIES=${TRUSTED_PROXIES:-}\n"
}

func stubSubnets(t *testing.T, out string, err error) *[]string {
	t.Helper()
	var calls []string
	prev := networkSubnets
	networkSubnets = func(_ context.Context, name string) (string, error) {
		calls = append(calls, name)
		return out, err
	}
	t.Cleanup(func() { networkSubnets = prev })
	return &calls
}

func loud() (*Installer, *bytes.Buffer) {
	var out bytes.Buffer
	return &Installer{UI: ui.NewPlain(&out)}, &out
}

type asked struct {
	calls []ProxiesQuestion
}

func asking(in *Installer, choice ProxiesChoice, custom string, err error) *asked {
	a := &asked{}
	in.AskProxies = func(q ProxiesQuestion) (ProxiesChoice, string, error) {
		a.calls = append(a.calls, q)
		return choice, custom, err
	}
	return a
}

func neverAsk(t *testing.T, in *Installer) {
	t.Helper()
	in.AskProxies = func(ProxiesQuestion) (ProxiesChoice, string, error) {
		t.Fatal("asked about TRUSTED_PROXIES")
		return 0, "", nil
	}
}

func okCompose(t *testing.T) ([]string, func() string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "compose.log")
	script := filepath.Join(dir, "compose")
	body := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\nexit 0\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return []string{script}, func() string {
		data, _ := os.ReadFile(log)
		return string(data)
	}
}

func shortContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func writeFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

func TestParseSubnets(t *testing.T) {
	cases := []struct {
		name, out, want string
		fails           bool
	}{
		{"v4 only", "172.18.0.0/16\n", "172.18.0.0/16", false},
		{"v4 and v6, v4 first", "fd00:1::/64\n172.18.0.0/16\n", "172.18.0.0/16,fd00:1::/64", false},
		{"host bits are masked", "172.18.0.1/16\n", "172.18.0.0/16", false},
		{"host bits are masked in v6", "fd00:1::5/64\n", "fd00:1::/64", false},
		{"duplicates are dropped", "10.5.0.0/24\n10.5.0.0/24\n", "10.5.0.0/24", false},
		{"no subnet", "\n", "", true},
		{"not a subnet", "Error: No such network\n", "", true},
		{"an address without a prefix", "172.18.0.1\n", "", true},
		{"every v4 address", "0.0.0.0/0\n", "", true},
		{"every v6 address", "172.18.0.0/16\n::/0\n", "", true},
		{"a value with a comma", "172.18.0.0/16,10.5.0.0/16\n", "", true},
		{"a value with a comma and every address", "172.18.0.0/16,0.0.0.0/0\n", "", true},
		{"a subnet and garbage", "172.18.0.0/16\n<no value>\n", "", true},
		{"v4 wider than /8", "10.0.0.0/7\n", "", true},
		{"v6 wider than /16", "172.18.0.0/16\nfd00::/15\n", "", true},
		{"v4 at /8", "10.0.0.0/8\n", "10.0.0.0/8", false},
		{"v6 at /16", "fd00::/16\n", "fd00::/16", false},
	}
	for _, c := range cases {
		got, err := parseSubnets(c.out)
		if c.fails != (err != nil) || got != c.want {
			t.Errorf("%s: got %q, %v", c.name, got, err)
		}
	}
}

func TestNetworkSubnetsInspectsTheNetwork(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	writeFile(t, filepath.Join(bin, "docker"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '"+log+"'\necho 172.18.0.0/16\necho warning >&2\n", 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := realNetworkSubnets(context.Background(), "traefik-net")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "172.18.0.0/16" {
		t.Fatalf("stderr or nothing read: %q", out)
	}
	if got := strings.TrimSpace(readFile(t, log)); got != "network inspect --format {{range .IPAM.Config}}{{println .Subnet}}{{end}} traefik-net" {
		t.Fatalf("ran %q", got)
	}
}

func proxiesFixture(t *testing.T, mode answers.Mode) (*answers.Answers, *state.State) {
	t.Helper()
	a := answers.Defaults(mode)
	a.Dir = t.TempDir()
	if mode == answers.ModeTMDocker {
		a.Access.ViaTraefik = false
		a.Access.Port = "5000"
	}
	a.Finalize()
	writeFile(t, filepath.Join(a.Dir, composeName), composeFor(a.Network.Name), 0o644)
	t.Setenv("TM_REGISTRY", filepath.Join(t.TempDir(), "installs.yml"))
	st := state.New(a, "test", "docker compose")
	st.Path = filepath.Join(a.Dir, ".tm", "state.yml")
	return a, st
}

func TestSetTrustedProxiesWritesTheNetworkSubnet(t *testing.T) {
	for _, mode := range []answers.Mode{answers.ModeFull, answers.ModeTMDocker} {
		for _, c := range []struct{ out, want, value string }{
			{"172.18.0.0/16\n", "TRUSTED_PROXIES='172.18.0.0/16'\n", "172.18.0.0/16"},
			{"172.18.0.0/16\nfd00:1::/64\n", "TRUSTED_PROXIES='172.18.0.0/16,fd00:1::/64'\n", "172.18.0.0/16,fd00:1::/64"},
		} {
			a, st := proxiesFixture(t, mode)
			calls := stubSubnets(t, c.out, nil)
			env := filepath.Join(a.Dir, ".env")
			writeFile(t, env, "TRAEFIK_API_PASSWORD='s3cret'", 0o600)
			st.Own(".env", []byte("TRAEFIK_API_PASSWORD='s3cret'"))
			in, out := loud()
			if changed, err := in.setTrustedProxies(context.Background(), a, st, proxiesInstall); !changed || err != nil {
				t.Fatalf("%s: not set (%v):\n%s", mode, err, out)
			}
			if len(*calls) != 1 || (*calls)[0] != a.Network.Name {
				t.Fatalf("%s: inspected %v, want %s", mode, *calls, a.Network.Name)
			}
			got := readFile(t, env)
			if got != "TRAEFIK_API_PASSWORD='s3cret'\n"+c.want {
				t.Fatalf("%s: .env is\n%s", mode, got)
			}
			if fi, _ := os.Stat(env); fi.Mode().Perm() != 0o600 {
				t.Fatalf("%s: .env mode %v", mode, fi.Mode().Perm())
			}
			if st.OwnedFiles[".env"] != state.Hash([]byte(got)) {
				t.Fatalf("%s: the owned hash of .env was not updated", mode)
			}
			if r := st.TrustedProxies; r == nil || r.Value != c.value || !r.Detected || r.Ignore {
				t.Fatalf("%s: recorded %+v", mode, r)
			}
			if strings.Contains(out.String(), "s3cret") {
				t.Fatalf("%s: printed a secret:\n%s", mode, out)
			}
		}
	}
}

func TestSetTrustedProxiesCreatesAPrivateEnvFile(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	a, st := proxiesFixture(t, answers.ModeTMDocker)
	stubSubnets(t, "172.20.0.0/16\n", nil)
	if changed, _ := quiet().setTrustedProxies(context.Background(), a, st, proxiesInstall); !changed {
		t.Fatal("not set")
	}
	env := filepath.Join(a.Dir, ".env")
	if got := readFile(t, env); got != "TRUSTED_PROXIES='172.20.0.0/16'\n" {
		t.Fatalf(".env is %q", got)
	}
	if fi, _ := os.Stat(env); fi.Mode().Perm() != 0o600 {
		t.Fatalf(".env mode %v", fi.Mode().Perm())
	}
	if _, owned := st.OwnedFiles[".env"]; owned {
		t.Fatal("tm took ownership of a .env it did not render")
	}
}

func TestSetTrustedProxiesFailsClosed(t *testing.T) {
	for _, c := range []struct {
		name string
		out  string
		err  error
	}{
		{"inspect fails", "", errors.New("exit status 1")},
		{"inspect fails after printing a subnet", "172.18.0.0/16\n", errors.New("exit status 1")},
		{"inspect prints garbage", "Error: No such network\n", nil},
		{"inspect prints every address", "0.0.0.0/0\n", nil},
		{"inspect prints a wide subnet", "10.0.0.0/6\n", nil},
		{"inspect prints nothing", "", nil},
	} {
		a, st := proxiesFixture(t, answers.ModeFull)
		stubSubnets(t, c.out, c.err)
		in, out := loud()
		if changed, _ := in.setTrustedProxies(context.Background(), a, st, proxiesInstall); changed {
			t.Fatalf("%s: reported a change", c.name)
		}
		if got := readFile(t, filepath.Join(a.Dir, ".env")); got != "" {
			t.Fatalf("%s: wrote %q", c.name, got)
		}
		if st.TrustedProxies != nil {
			t.Fatalf("%s: recorded %+v", c.name, st.TrustedProxies)
		}
		if !strings.Contains(out.String(), "could not read the subnet of the docker network "+a.Network.Name) || !strings.Contains(out.String(), "built-in default") {
			t.Fatalf("%s: no clear warning:\n%s", c.name, out)
		}
	}
}

func TestSetTrustedProxiesUsesOnlyTheNetworkTraefikManagerJoins(t *testing.T) {
	ref := "    environment:\n      - TRUSTED_PROXIES=${TRUSTED_PROXIES:-}\n"
	svc := "services:\n  traefik-manager:\n    image: ghcr.io/chr0nzz/traefik-manager:latest\n"
	cases := []struct {
		name, compose, override string
	}{
		{"another network", "networks:\n  other:\n    name: other\n" + svc + "    networks:\n      - other\n" + ref, ""},
		{"a second network", "networks:\n  NET:\n    name: NET\n  lan:\n    name: lan\n" + svc + "    networks:\n      - NET\n      - lan\n" + ref, ""},
		{"no networks", svc + ref, ""},
		{"network_mode host", svc + "    network_mode: host\n" + ref, ""},
		{"a key renamed to the network name", "networks:\n  NET:\n    name: elsewhere\n" + svc + "    networks:\n      - NET\n" + ref, ""},
		{"an override that adds a network", "", "services:\n  traefik-manager:\n    networks:\n      - lan\n"},
		{"an override that renames the network", "", "networks:\n  NET:\n    name: elsewhere\n"},
		{"an override with network_mode", "", "services:\n  traefik-manager:\n    network_mode: host\n"},
		{"an override of a renamed service key", "networks:\n  NET:\n    name: NET\nservices:\n  tm:\n    image: ghcr.io/chr0nzz/traefik-manager:latest\n    networks:\n      - NET\n" + ref, "services:\n  tm:\n    networks:\n      - lan\n"},
	}
	for _, c := range cases {
		a, st := proxiesFixture(t, answers.ModeFull)
		if c.compose != "" {
			writeFile(t, filepath.Join(a.Dir, composeName), strings.ReplaceAll(c.compose, "NET", a.Network.Name), 0o644)
		}
		if c.override != "" {
			writeFile(t, filepath.Join(a.Dir, "compose.override.yml"), strings.ReplaceAll(c.override, "NET", a.Network.Name), 0o644)
		}
		calls := stubSubnets(t, "172.18.0.0/16\n", nil)
		in, out := loud()
		if changed, _ := in.setTrustedProxies(context.Background(), a, st, proxiesInstall); changed {
			t.Fatalf("%s: reported a change", c.name)
		}
		if got := readFile(t, filepath.Join(a.Dir, ".env")); got != "" || len(*calls) != 0 {
			t.Fatalf("%s: wrote %q, inspected %v", c.name, got, *calls)
		}
		if !strings.Contains(out.String(), "TRUSTED_PROXIES is not set") {
			t.Fatalf("%s: no warning:\n%s", c.name, out)
		}
	}
	a, st := proxiesFixture(t, answers.ModeFull)
	writeFile(t, filepath.Join(a.Dir, "compose.override.yml"), "services:\n  traefik-manager:\n    labels:\n      - a=b\n", 0o644)
	stubSubnets(t, "172.18.0.0/16\n", nil)
	if changed, _ := quiet().setTrustedProxies(context.Background(), a, st, proxiesInstall); !changed {
		t.Fatal("an override that leaves the networks alone blocked TRUSTED_PROXIES")
	}
}

var userSetEnv = []string{
	"TRUSTED_PROXIES=10.9.8.7\n",
	"TRUSTED_PROXIES=\n",
	"export TRUSTED_PROXIES=10.9.8.7\n",
	"export\tTRUSTED_PROXIES=10.9.8.7\n",
	"  export   TRUSTED_PROXIES=10.9.8.7\n",
	"TRUSTED_PROXIES = 10.9.8.7\n",
	"\tTRUSTED_PROXIES=10.9.8.7\n",
	"TRUSTED_PROXIES: 10.9.8.7\n",
	"TRUSTED_PROXIES\n",
	"A=1\nTRUSTED_PROXIES",
}

var notSetEnv = []string{
	"# TRUSTED_PROXIES=10.9.8.7\n",
	"TRUSTED_PROXIES_X=1\n",
	"exportTRUSTED_PROXIES=1\n",
	"MY_TRUSTED_PROXIES=1\n",
}

func TestEnvHasKeyMatchesComposeDotenv(t *testing.T) {
	for _, env := range userSetEnv {
		if !envHasKey([]byte(env), trustedProxiesKey) {
			t.Errorf("%q: not detected", env)
		}
	}
	for _, env := range notSetEnv {
		if envHasKey([]byte(env), trustedProxiesKey) {
			t.Errorf("%q: detected", env)
		}
	}
}

func TestSetTrustedProxiesKeepsAValueTheUserSet(t *testing.T) {
	type place struct {
		name, env, compose, override string
	}
	var cases []place
	for _, env := range userSetEnv {
		cases = append(cases, place{"in .env " + env, env, "", ""})
	}
	cases = append(cases,
		place{"in docker-compose.yml", "", "REPLACE", ""},
		place{"as a map in docker-compose.yml", "", "services:\n  traefik-manager:\n    image: x\n    environment:\n      TRUSTED_PROXIES: 10.9.8.7\n", ""},
		place{"in an override", "", "", "services:\n  traefik-manager:\n    environment:\n      - TRUSTED_PROXIES=10.9.8.7\n"},
	)
	for _, run := range []proxiesRun{proxiesInstall, proxiesReconfigure, proxiesUpdate} {
		for _, c := range cases {
			a, st := proxiesFixture(t, answers.ModeFull)
			st.TrustedProxies = &state.TrustedProxies{Value: "172.18.0.0/16", Detected: true}
			calls := stubSubnets(t, "172.19.0.0/16\n", nil)
			compose := filepath.Join(a.Dir, composeName)
			switch c.compose {
			case "REPLACE":
				writeFile(t, compose, strings.Replace(readFile(t, compose), "${TRUSTED_PROXIES:-}", "10.9.8.7", 1), 0o644)
			case "":
			default:
				writeFile(t, compose, c.compose, 0o644)
			}
			if c.override != "" {
				writeFile(t, filepath.Join(a.Dir, "compose.override.yml"), c.override, 0o644)
			}
			env := filepath.Join(a.Dir, ".env")
			if c.env != "" {
				writeFile(t, env, c.env, 0o600)
			}
			in := quiet()
			neverAsk(t, in)
			if changed, err := in.setTrustedProxies(context.Background(), a, st, run); changed || err != nil {
				t.Fatalf("run %d, %s: changed %v, %v", run, c.name, changed, err)
			}
			if got := readFile(t, env); got != c.env {
				t.Fatalf("run %d, %s: .env changed to %q", run, c.name, got)
			}
			if len(*calls) != 0 {
				t.Fatalf("run %d, %s: inspected the network", run, c.name)
			}
		}
	}
}

func TestSetTrustedProxiesWritesWhenOnlyACommentNamesTheKey(t *testing.T) {
	for _, env := range notSetEnv {
		a, st := proxiesFixture(t, answers.ModeFull)
		stubSubnets(t, "172.18.0.0/16\n", nil)
		path := filepath.Join(a.Dir, ".env")
		writeFile(t, path, env, 0o600)
		if changed, _ := quiet().setTrustedProxies(context.Background(), a, st, proxiesInstall); !changed {
			t.Fatalf("%q: not set", env)
		}
		if got := readFile(t, path); got != env+"TRUSTED_PROXIES='172.18.0.0/16'\n" {
			t.Fatalf("%q: .env is %q", env, got)
		}
	}
}

func TestSetTrustedProxiesNeedsTheComposeReference(t *testing.T) {
	a, st := proxiesFixture(t, answers.ModeFull)
	calls := stubSubnets(t, "172.18.0.0/16\n", nil)
	writeFile(t, filepath.Join(a.Dir, composeName), "services:\n  traefik-manager:\n    image: x\n", 0o644)
	in, out := loud()
	if changed, _ := in.setTrustedProxies(context.Background(), a, st, proxiesInstall); changed || readFile(t, filepath.Join(a.Dir, ".env")) != "" || len(*calls) != 0 {
		t.Fatal("wrote TRUSTED_PROXIES that docker-compose.yml does not pass on")
	}
	if !strings.Contains(out.String(), "does not pass TRUSTED_PROXIES") {
		t.Fatalf("no warning:\n%s", out)
	}
}

func TestSetTrustedProxiesSkipsAgentsAndUsesLoopbackForANativeTraefik(t *testing.T) {
	for _, mode := range []answers.Mode{answers.ModeAgentDocker, answers.ModeAgentDockerTraefik} {
		a, st := proxiesFixture(t, mode)
		stubSubnets(t, "172.18.0.0/16\n", nil)
		if changed, _ := quiet().setTrustedProxies(context.Background(), a, st, proxiesInstall); changed || readFile(t, filepath.Join(a.Dir, ".env")) != "" {
			t.Fatalf("%s: set TRUSTED_PROXIES for an agent", mode)
		}
	}
	a, st := proxiesFixture(t, answers.ModeTMDocker)
	a.Restart.TraefikSystemd = true
	if !a.NativeTraefik() {
		t.Fatal("answers do not describe a native Traefik")
	}
	calls := stubSubnets(t, "172.18.0.0/16\n", nil)
	if changed, _ := quiet().setTrustedProxies(context.Background(), a, st, proxiesInstall); !changed {
		t.Fatal("not set")
	}
	if got := readFile(t, filepath.Join(a.Dir, ".env")); got != "TRUSTED_PROXIES='127.0.0.1,::1'\n" || len(*calls) != 0 {
		t.Fatalf(".env %q, inspected %v", got, *calls)
	}
}

func TestSetTrustedProxiesRefusesASymlinkedEnv(t *testing.T) {
	for _, run := range []proxiesRun{proxiesInstall, proxiesReconfigure, proxiesUpdate} {
		a, st := proxiesFixture(t, answers.ModeFull)
		st.TrustedProxies = &state.TrustedProxies{Value: "172.18.0.0/16", Detected: true}
		stubSubnets(t, "172.19.0.0/16\n", nil)
		victim := filepath.Join(t.TempDir(), "victim")
		writeFile(t, victim, "TRUSTED_PROXIES='172.18.0.0/16'\n", 0o600)
		env := filepath.Join(a.Dir, ".env")
		if err := os.Symlink(victim, env); err != nil {
			t.Fatal(err)
		}
		in, out := loud()
		asking(in, ProxiesKeep, "", nil)
		if changed, err := in.setTrustedProxies(context.Background(), a, st, run); changed || err != nil {
			t.Fatalf("run %d: changed %v, %v", run, changed, err)
		}
		if fi, _ := os.Lstat(env); fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("run %d: the symlink was replaced", run)
		}
		if got := readFile(t, victim); got != "TRUSTED_PROXIES='172.18.0.0/16'\n" {
			t.Fatalf("run %d: followed the symlink: %q", run, got)
		}
		if !strings.Contains(out.String(), "is a symlink or not a plain file") {
			t.Fatalf("run %d: no clear message:\n%s", run, out)
		}
	}
}

func TestSetTrustedProxiesRefusesAHardLinkedEnv(t *testing.T) {
	a, st := proxiesFixture(t, answers.ModeFull)
	stubSubnets(t, "172.18.0.0/16\n", nil)
	other := filepath.Join(a.Dir, "other")
	writeFile(t, other, "A=1\n", 0o600)
	env := filepath.Join(a.Dir, ".env")
	if err := os.Link(other, env); err != nil {
		t.Fatal(err)
	}
	in, out := loud()
	if changed, _ := in.setTrustedProxies(context.Background(), a, st, proxiesInstall); changed {
		t.Fatal("changed a hard linked .env")
	}
	if got := readFile(t, other); got != "A=1\n" || !strings.Contains(out.String(), "not a plain file") {
		t.Fatalf("other is %q:\n%s", got, out)
	}
}

func secondGroup(t *testing.T) uint32 {
	t.Helper()
	groups, _ := os.Getgroups()
	for _, g := range groups {
		if g != os.Getegid() {
			return uint32(g)
		}
	}
	t.Skip("the test user has no second group")
	return 0
}

func ownerAndMode(t *testing.T, path string) (uint32, uint32, os.FileMode) {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	return st.Uid, st.Gid, fi.Mode().Perm()
}

func TestSetTrustedProxiesKeepsTheOwnerAndModeOfEnv(t *testing.T) {
	gid := secondGroup(t)
	for _, run := range []proxiesRun{proxiesInstall, proxiesReconfigure} {
		a, st := proxiesFixture(t, answers.ModeFull)
		stubSubnets(t, "172.18.0.0/16\n", nil)
		env := filepath.Join(a.Dir, ".env")
		writeFile(t, env, "A=1\n", 0o640)
		if err := os.Chown(env, -1, int(gid)); err != nil {
			t.Fatal(err)
		}
		in := quiet()
		asking(in, ProxiesDetected, "", nil)
		if changed, err := in.setTrustedProxies(context.Background(), a, st, run); !changed || err != nil {
			t.Fatalf("run %d: changed %v, %v", run, changed, err)
		}
		uid, g, mode := ownerAndMode(t, env)
		if int(uid) != os.Geteuid() || g != gid || mode != 0o640 {
			t.Fatalf("run %d: owner %d:%d mode %v", run, uid, g, mode)
		}
	}
}

func TestReconfigurePromptOptions(t *testing.T) {
	cases := []struct {
		name   string
		choice ProxiesChoice
		custom string
		want   string
		rec    state.TrustedProxies
	}{
		{"detected", ProxiesDetected, "", "TRUSTED_PROXIES='172.18.0.0/16'\n", state.TrustedProxies{Value: "172.18.0.0/16", Detected: true}},
		{"keep", ProxiesKeep, "", "TRUSTED_PROXIES='" + answers.V1TrustedProxies + "'\n", state.TrustedProxies{Value: answers.V1TrustedProxies}},
		{"custom", ProxiesCustom, " 100.64.0.5, 192.168.1.9/24 ", "TRUSTED_PROXIES='100.64.0.5,192.168.1.0/24'\n", state.TrustedProxies{Value: "100.64.0.5,192.168.1.0/24"}},
		{"ignore", ProxiesIgnore, "", "", state.TrustedProxies{Ignore: true}},
	}
	for _, c := range cases {
		a, st := proxiesFixture(t, answers.ModeFull)
		stubSubnets(t, "172.18.0.0/16\n", nil)
		in := quiet()
		q := asking(in, c.choice, c.custom, nil)
		changed, err := in.setTrustedProxies(context.Background(), a, st, proxiesReconfigure)
		if err != nil || changed != (c.want != "") {
			t.Fatalf("%s: changed %v, %v", c.name, changed, err)
		}
		if len(q.calls) != 1 || q.calls[0].Detected != "172.18.0.0/16" {
			t.Fatalf("%s: asked %+v", c.name, q.calls)
		}
		if got := readFile(t, filepath.Join(a.Dir, ".env")); got != c.want {
			t.Fatalf("%s: .env is %q", c.name, got)
		}
		if st.TrustedProxies == nil || *st.TrustedProxies != c.rec {
			t.Fatalf("%s: recorded %+v", c.name, st.TrustedProxies)
		}
		again := quiet()
		neverAsk(t, again)
		if changed, err := again.setTrustedProxies(context.Background(), a, st, proxiesReconfigure); changed || err != nil {
			t.Fatalf("%s: a second reconfigure changed %v, %v", c.name, changed, err)
		}
	}
}

func TestReconfigurePromptRefusesABadCustomList(t *testing.T) {
	for _, bad := range []string{"*", "0.0.0.0/0", "::/0", "10.0.0.0/7", "fc00::/7", "10.0.0.1'\nX=1", "", "nope"} {
		a, st := proxiesFixture(t, answers.ModeFull)
		stubSubnets(t, "172.18.0.0/16\n", nil)
		in := quiet()
		asking(in, ProxiesCustom, bad, nil)
		if changed, err := in.setTrustedProxies(context.Background(), a, st, proxiesReconfigure); changed || err == nil {
			t.Fatalf("%q: changed %v, %v", bad, changed, err)
		}
		if got := readFile(t, filepath.Join(a.Dir, ".env")); got != "" || st.TrustedProxies != nil {
			t.Fatalf("%q: wrote %q, recorded %+v", bad, got, st.TrustedProxies)
		}
	}
}

func TestReconfigurePromptWithoutADetectedValue(t *testing.T) {
	a, st := proxiesFixture(t, answers.ModeFull)
	stubSubnets(t, "", errors.New("exit status 1"))
	in, out := loud()
	q := asking(in, ProxiesDetected, "", nil)
	if changed, err := in.setTrustedProxies(context.Background(), a, st, proxiesReconfigure); changed || err == nil {
		t.Fatalf("used a detected value that does not exist: %v, %v", changed, err)
	}
	if len(q.calls) != 1 || q.calls[0].Detected != "" {
		t.Fatalf("asked %+v", q.calls)
	}
	if !strings.Contains(out.String(), "could not read the subnet") {
		t.Fatalf("no warning:\n%s", out)
	}
	in = quiet()
	asking(in, ProxiesKeep, "", nil)
	if changed, _ := in.setTrustedProxies(context.Background(), a, st, proxiesReconfigure); !changed {
		t.Fatal("keep did not write the v1 list")
	}
}

func TestReconfigurePromptAbortWritesNothing(t *testing.T) {
	a, st := proxiesFixture(t, answers.ModeFull)
	stubSubnets(t, "172.18.0.0/16\n", nil)
	in := quiet()
	asking(in, 0, "", ErrAborted)
	if _, err := in.setTrustedProxies(context.Background(), a, st, proxiesReconfigure); !errors.Is(err, ErrAborted) {
		t.Fatalf("err %v", err)
	}
	if readFile(t, filepath.Join(a.Dir, ".env")) != "" || st.TrustedProxies != nil {
		t.Fatal("an aborted prompt wrote something")
	}
}

func TestReconfigureWithoutATerminalWritesNothing(t *testing.T) {
	for _, yes := range []bool{false, true} {
		a, st := proxiesFixture(t, answers.ModeFull)
		stubSubnets(t, "172.18.0.0/16\n", nil)
		in, out := loud()
		in.Yes = yes
		if yes {
			neverAsk(t, in)
		}
		if changed, err := in.setTrustedProxies(context.Background(), a, st, proxiesReconfigure); changed || err != nil {
			t.Fatalf("yes %v: changed %v, %v", yes, changed, err)
		}
		if readFile(t, filepath.Join(a.Dir, ".env")) != "" || st.TrustedProxies != nil {
			t.Fatalf("yes %v: wrote or recorded", yes)
		}
		lines := strings.Count(out.String(), "\n")
		if lines != 1 || !strings.Contains(out.String(), "detected: 172.18.0.0/16") || !strings.Contains(out.String(), filepath.Join(a.Dir, ".env")) {
			t.Fatalf("yes %v: want one line with the detected value and how to set it:\n%s", yes, out)
		}
	}
}

func TestTrustTMProxyRecreatesOnlyTheApp(t *testing.T) {
	for _, change := range []bool{true, false} {
		a, st := proxiesFixture(t, answers.ModeFull)
		stubSubnets(t, "172.18.0.0/16\n", nil)
		if !change {
			writeFile(t, filepath.Join(a.Dir, ".env"), "TRUSTED_PROXIES=10.0.0.1\n", 0o600)
		}
		compose, log := okCompose(t)
		in := quiet()
		asking(in, ProxiesDetected, "", nil)
		in.Compose = compose
		if err := in.trustTMProxy(context.Background(), a, st); err != nil {
			t.Fatal(err)
		}
		got := strings.TrimSpace(log())
		if change && !strings.HasSuffix(got, "up -d traefik-manager") || !change && got != "" {
			t.Fatalf("change %v: compose ran %q", change, got)
		}
	}
}

func TestRefreshRewritesOnlyTheValueTmRecorded(t *testing.T) {
	for _, run := range []proxiesRun{proxiesUpdate, proxiesReconfigure} {
		a, st := proxiesFixture(t, answers.ModeFull)
		st.TrustedProxies = &state.TrustedProxies{Value: "172.18.0.0/16", Detected: true}
		env := filepath.Join(a.Dir, ".env")
		writeFile(t, env, "A='1'\nTRUSTED_PROXIES='172.18.0.0/16'\nB='2'\n", 0o600)
		calls := stubSubnets(t, "172.30.0.0/16\n", nil)
		in := quiet()
		neverAsk(t, in)
		if changed, err := in.setTrustedProxies(context.Background(), a, st, run); !changed || err != nil {
			t.Fatalf("run %d: changed %v, %v", run, changed, err)
		}
		if got := readFile(t, env); got != "A='1'\nTRUSTED_PROXIES='172.30.0.0/16'\nB='2'\n" {
			t.Fatalf("run %d: .env is %q", run, got)
		}
		if len(*calls) != 1 || *st.TrustedProxies != (state.TrustedProxies{Value: "172.30.0.0/16", Detected: true}) {
			t.Fatalf("run %d: inspected %v, recorded %+v", run, *calls, st.TrustedProxies)
		}
		if _, _, mode := ownerAndMode(t, env); mode != 0o600 {
			t.Fatalf("run %d: mode %v", run, mode)
		}
	}
}

func TestRefreshLeavesAnythingElse(t *testing.T) {
	recorded := state.TrustedProxies{Value: "172.18.0.0/16", Detected: true}
	cases := []struct {
		name string
		env  string
		rec  *state.TrustedProxies
	}{
		{"value changed by hand", "TRUSTED_PROXIES='172.18.0.0/24'\n", &recorded},
		{"unquoted by hand", "TRUSTED_PROXIES=172.18.0.0/16\n", &recorded},
		{"exported by hand", "export TRUSTED_PROXIES='172.18.0.0/16'\n", &recorded},
		{"set twice", "TRUSTED_PROXIES='172.18.0.0/16'\nTRUSTED_PROXIES='10.1.0.0/16'\n", &recorded},
		{"no record", "TRUSTED_PROXIES='172.18.0.0/16'\n", nil},
		{"kept the v1 list", "TRUSTED_PROXIES='" + answers.V1TrustedProxies + "'\n", &state.TrustedProxies{Value: answers.V1TrustedProxies}},
		{"custom list", "TRUSTED_PROXIES='172.18.0.0/16'\n", &state.TrustedProxies{Value: "172.18.0.0/16"}},
	}
	for _, run := range []proxiesRun{proxiesUpdate, proxiesReconfigure} {
		for _, c := range cases {
			a, st := proxiesFixture(t, answers.ModeFull)
			st.TrustedProxies = c.rec
			env := filepath.Join(a.Dir, ".env")
			writeFile(t, env, c.env, 0o600)
			calls := stubSubnets(t, "172.30.0.0/16\n", nil)
			in := quiet()
			neverAsk(t, in)
			if changed, err := in.setTrustedProxies(context.Background(), a, st, run); changed || err != nil {
				t.Fatalf("run %d, %s: changed %v, %v", run, c.name, changed, err)
			}
			if got := readFile(t, env); got != c.env || len(*calls) != 0 {
				t.Fatalf("run %d, %s: .env %q, inspected %v", run, c.name, got, *calls)
			}
		}
	}
}

func TestRefreshFailsClosed(t *testing.T) {
	for _, c := range []struct {
		name, out, compose string
		err                error
	}{
		{"inspect fails", "", "", errors.New("exit status 1")},
		{"inspect fails after printing a subnet", "172.30.0.0/16\n", "", errors.New("exit status 1")},
		{"every address", "0.0.0.0/0\n", "", nil},
		{"network renamed outside tm", "172.30.0.0/16\n", "other", nil},
	} {
		a, st := proxiesFixture(t, answers.ModeFull)
		if c.compose != "" {
			writeFile(t, filepath.Join(a.Dir, composeName), composeFor(c.compose), 0o644)
		}
		st.TrustedProxies = &state.TrustedProxies{Value: "172.18.0.0/16", Detected: true}
		env := filepath.Join(a.Dir, ".env")
		writeFile(t, env, "TRUSTED_PROXIES='172.18.0.0/16'\n", 0o600)
		stubSubnets(t, c.out, c.err)
		in, out := loud()
		if changed, _ := in.setTrustedProxies(context.Background(), a, st, proxiesUpdate); changed {
			t.Fatalf("%s: changed", c.name)
		}
		if got := readFile(t, env); got != "TRUSTED_PROXIES='172.18.0.0/16'\n" || st.TrustedProxies.Value != "172.18.0.0/16" {
			t.Fatalf("%s: .env %q, record %+v", c.name, got, st.TrustedProxies)
		}
		if !strings.Contains(out.String(), "stays 172.18.0.0/16") {
			t.Fatalf("%s: no warning:\n%s", c.name, out)
		}
	}
}

func TestReconfigureFollowsANetworkRename(t *testing.T) {
	a, st := proxiesFixture(t, answers.ModeFull)
	st.TrustedProxies = &state.TrustedProxies{Value: "172.18.0.0/16", Detected: true}
	env := filepath.Join(a.Dir, ".env")
	writeFile(t, env, "TRUSTED_PROXIES='172.18.0.0/16'\n", 0o600)
	a.Network.Name = "renamed-net"
	writeFile(t, filepath.Join(a.Dir, composeName), composeFor("renamed-net"), 0o644)
	calls := stubSubnets(t, "172.31.0.0/16\n", nil)
	if changed, _ := quiet().setTrustedProxies(context.Background(), a, st, proxiesReconfigure); !changed {
		t.Fatal("not refreshed")
	}
	if got := readFile(t, env); got != "TRUSTED_PROXIES='172.31.0.0/16'\n" || len(*calls) != 1 || (*calls)[0] != "renamed-net" {
		t.Fatalf(".env %q, inspected %v", got, *calls)
	}
}

type installStep struct {
	args string
	env  bool
}

func runDockerInstall(t *testing.T, a *answers.Answers, subnets string, inspectErr error, noStartFails bool) ([]installStep, *Installer, *bytes.Buffer, *state.State) {
	t.Helper()
	t.Setenv("TM_REGISTRY", filepath.Join(t.TempDir(), "installs.yml"))
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "docker"), "#!/bin/sh\ncase \"$*\" in logs*) printf 'AUTO-GENERATED\\nPassword: x\\n' ;; esac\n", 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := t.TempDir()
	log := filepath.Join(dir, "compose.log")
	fail := ""
	if noStartFails {
		fail = "case \"$*\" in *--no-start) exit 1 ;; esac\n"
	}
	script := filepath.Join(dir, "compose")
	writeFile(t, script, "#!/bin/sh\nif grep -q TRUSTED_PROXIES .env 2>/dev/null; then e=1; else e=0; fi\nprintf '%s|%s\\n' \"$*\" \"$e\" >> '"+log+"'\n"+fail+"exit 0\n", 0o755)
	prev := networkSubnets
	networkSubnets = func(_ context.Context, name string) (string, error) {
		f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString("inspect " + name + "|0\n")
		_ = f.Close()
		return subnets, inspectErr
	}
	t.Cleanup(func() { networkSubnets = prev })
	in, out := loud()
	neverAsk(t, in)
	in.Compose = []string{script}
	st, err := in.Install(context.Background(), a, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var steps []installStep
	for _, l := range strings.Split(strings.TrimSpace(readFile(t, log)), "\n") {
		line, env, _ := strings.Cut(l, "|")
		if _, args, ok := strings.Cut(line, ".yml "); ok {
			line = args
		}
		steps = append(steps, installStep{line, env == "1"})
	}
	return steps, in, out, st
}

func stepNames(steps []installStep) string {
	var names []string
	for _, s := range steps {
		names = append(names, s.args)
	}
	return strings.Join(names, ";")
}

func TestDockerInstallSetsTrustedProxiesBeforeTheFirstStart(t *testing.T) {
	full := answers.Defaults(answers.ModeFull)
	full.Dir = t.TempDir()
	full.Finalize()
	for _, a := range []*answers.Answers{dockerAnswers(t), full} {
		steps, in, _, st := runDockerInstall(t, a, "172.18.0.0/16\n", nil, false)
		want := "pull;up --no-start;inspect " + a.Network.Name + ";up -d"
		if got := stepNames(steps); got != want {
			t.Fatalf("%s: ran %q, want %q", a.Mode, got, want)
		}
		if steps[1].env {
			t.Fatalf("%s: TRUSTED_PROXIES was in .env before the network existed", a.Mode)
		}
		if !steps[3].env {
			t.Fatalf("%s: up -d ran before TRUSTED_PROXIES was written", a.Mode)
		}
		env := filepath.Join(a.Dir, ".env")
		if got := readFile(t, env); !strings.Contains(got, "TRUSTED_PROXIES='172.18.0.0/16'\n") {
			t.Fatalf("%s: .env is %q", a.Mode, got)
		}
		if fi, _ := os.Stat(env); fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: .env mode %v", a.Mode, fi.Mode().Perm())
		}
		if !strings.Contains(readFile(t, filepath.Join(a.Dir, composeName)), "- TRUSTED_PROXIES=${TRUSTED_PROXIES:-}\n") {
			t.Fatalf("%s: docker-compose.yml does not pass TRUSTED_PROXIES", a.Mode)
		}
		if in.TempPassword != "x" {
			t.Fatalf("%s: the temporary password was not read", a.Mode)
		}
		if r := reload(t, st).TrustedProxies; r == nil || *r != (state.TrustedProxies{Value: "172.18.0.0/16", Detected: true}) {
			t.Fatalf("%s: saved record %+v", a.Mode, r)
		}
	}
}

func TestDockerInstallStartsWhenTheSubnetIsUnknown(t *testing.T) {
	for _, c := range []struct {
		name        string
		inspectErr  error
		noStartFail bool
		want        string
	}{
		{"inspect fails", errors.New("exit status 1"), false, "pull;up --no-start;inspect traefik-net;up -d"},
		{"create fails", nil, true, "pull;up --no-start;up -d"},
	} {
		a := dockerAnswers(t)
		steps, in, out, _ := runDockerInstall(t, a, "172.18.0.0/16\n", c.inspectErr, c.noStartFail)
		want := strings.ReplaceAll(c.want, "traefik-net", a.Network.Name)
		if got := stepNames(steps); got != want {
			t.Fatalf("%s: ran %q, want %q", c.name, got, want)
		}
		if strings.Contains(readFile(t, filepath.Join(a.Dir, ".env")), "TRUSTED_PROXIES") {
			t.Fatalf("%s: wrote TRUSTED_PROXIES without a subnet", c.name)
		}
		if !strings.Contains(out.String(), "TRUSTED_PROXIES is not set") {
			t.Fatalf("%s: no warning:\n%s", c.name, out)
		}
		if in.TempPassword != "x" {
			t.Fatalf("%s: the temporary password was not read", c.name)
		}
	}
}

func TestAgentDockerInstallDoesNotCreateFirst(t *testing.T) {
	a := answers.Defaults(answers.ModeAgentDockerTraefik)
	a.Dir = t.TempDir()
	a.Finalize()
	steps, _, _, _ := runDockerInstall(t, a, "172.18.0.0/16\n", nil, false)
	if got := stepNames(steps); got != "pull;up -d" {
		t.Fatalf("ran %q", got)
	}
}

func oldInstall(t *testing.T) *state.State {
	t.Helper()
	a := dockerAnswers(t)
	st := savedState(t, a)
	writeCompose(t, st)
	file := filepath.Join(a.Dir, composeName)
	old := strings.Replace(readFile(t, file), "      - TRUSTED_PROXIES=${TRUSTED_PROXIES:-}\n", "", 1)
	if strings.Contains(old, "TRUSTED_PROXIES") {
		t.Fatal("could not build an old compose file")
	}
	st.Own(composeName, []byte(old))
	writeFile(t, file, old, 0o644)
	return st
}

func TestUpdateNeverSetsAnUnsetValue(t *testing.T) {
	old := oldInstall(t)
	current := savedState(t, dockerAnswers(t))
	writeCompose(t, current)
	ignored := savedState(t, dockerAnswers(t))
	writeCompose(t, ignored)
	ignored.TrustedProxies = &state.TrustedProxies{Ignore: true}
	for name, st := range map[string]*state.State{"old compose": old, "current compose": current, "ignored": ignored} {
		calls := stubSubnets(t, "172.18.0.0/16\n", nil)
		compose := filepath.Join(st.Dir, composeName)
		before := readFile(t, compose)
		compose2, log := okCompose(t)
		in, out := loud()
		neverAsk(t, in)
		in.Compose = compose2
		quickUpdates(t)
		_ = in.UpdateComponents(shortContext(t), st, UpdateOptions{Component: ComponentApp})
		if readFile(t, compose) != before || readFile(t, filepath.Join(st.Dir, ".env")) != "" {
			t.Fatalf("%s: update changed the install", name)
		}
		if len(*calls) != 0 || strings.Contains(out.String(), "TRUSTED_PROXIES") {
			t.Fatalf("%s: inspected %v or printed:\n%s", name, *calls, out)
		}
		if name != "ignored" && reload(t, st).TrustedProxies != nil {
			t.Fatalf("%s: recorded a value", name)
		}
		if !strings.Contains(log(), "up -d traefik-manager") {
			t.Fatalf("%s: the app was not updated:\n%s", name, log())
		}
	}
}

func TestUpdateRefreshesTheRecordedSubnet(t *testing.T) {
	a := dockerAnswers(t)
	a.Access.Port = "1"
	st := savedState(t, a)
	writeCompose(t, st)
	st.TrustedProxies = &state.TrustedProxies{Value: "172.18.0.0/16", Detected: true}
	env := filepath.Join(a.Dir, ".env")
	writeFile(t, env, "TRUSTED_PROXIES='172.18.0.0/16'\n", 0o600)
	stubSubnets(t, "172.29.0.0/16\n", nil)
	compose, log := okCompose(t)
	in := quiet()
	neverAsk(t, in)
	in.Compose = compose
	quickUpdates(t)
	_ = in.UpdateComponents(shortContext(t), st, UpdateOptions{Component: ComponentApp})
	if got := readFile(t, env); got != "TRUSTED_PROXIES='172.29.0.0/16'\n" {
		t.Fatalf(".env is %q", got)
	}
	if r := reload(t, st).TrustedProxies; r == nil || r.Value != "172.29.0.0/16" {
		t.Fatalf("saved record %+v", r)
	}
	if !strings.Contains(log(), "up -d traefik-manager") {
		t.Fatalf("the app was not recreated:\n%s", log())
	}
}

func TestUpdateOfTraefikAloneLeavesTrustedProxies(t *testing.T) {
	a := dockerAnswers(t)
	st := savedState(t, a)
	writeCompose(t, st)
	st.TrustedProxies = &state.TrustedProxies{Value: "172.18.0.0/16", Detected: true}
	writeFile(t, filepath.Join(a.Dir, ".env"), "TRUSTED_PROXIES='172.18.0.0/16'\n", 0o600)
	calls := stubSubnets(t, "172.29.0.0/16\n", nil)
	compose, _ := okCompose(t)
	in := quiet()
	in.Compose = compose
	_ = in.UpdateComponents(context.Background(), st, UpdateOptions{Component: ComponentTraefik})
	if len(*calls) != 0 || readFile(t, filepath.Join(a.Dir, ".env")) != "TRUSTED_PROXIES='172.18.0.0/16'\n" {
		t.Fatal("a Traefik update changed TRUSTED_PROXIES")
	}
}

func TestReconfigureKeepsTrustedProxies(t *testing.T) {
	a := dockerAnswers(t)
	a.CrowdSec.Mode = answers.CrowdSecConnect
	a.CrowdSec.LAPIURL = "http://crowdsec:8080"
	a.Finalize()
	if err := a.GenerateSecrets(); err != nil {
		t.Fatal(err)
	}
	if len(a.SecretKeys()) == 0 {
		t.Fatal("this test needs an install with secrets in .env")
	}
	st := savedState(t, a)
	writeCompose(t, st)
	env := filepath.Join(a.Dir, ".env")
	writeFile(t, env, render.EnvFile(a)+"TRUSTED_PROXIES=10.9.8.7\n", 0o600)
	calls := stubSubnets(t, "172.18.0.0/16\n", nil)
	compose, log := okCompose(t)
	in := quiet()
	neverAsk(t, in)
	in.Compose = compose
	in.Yes = true
	if err := in.Reconfigure(shortContext(t), st, func(*answers.Answers) error { return nil }); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, env)
	if !strings.Contains(got, "\nTRUSTED_PROXIES=10.9.8.7\n") {
		t.Fatalf("reconfigure dropped or changed TRUSTED_PROXIES:\n%s", got)
	}
	for _, k := range a.SecretKeys() {
		if !strings.Contains(got, k+"=") {
			t.Fatalf("reconfigure dropped %s", k)
		}
	}
	if len(*calls) != 0 || strings.Contains(log(), "up -d traefik-manager") {
		t.Fatal("reconfigure acted on a value that is set")
	}
	if fi, _ := os.Stat(env); fi.Mode().Perm() != 0o600 {
		t.Fatalf(".env mode %v", fi.Mode().Perm())
	}
}

func TestReconfigureAsksWhenUnset(t *testing.T) {
	a := dockerAnswers(t)
	st := savedState(t, a)
	writeCompose(t, st)
	stubSubnets(t, "172.18.0.0/16\n", nil)
	compose, log := okCompose(t)
	in := quiet()
	q := asking(in, ProxiesKeep, "", nil)
	in.Compose = compose
	if err := in.Reconfigure(shortContext(t), st, func(*answers.Answers) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(q.calls) != 1 {
		t.Fatalf("asked %d times", len(q.calls))
	}
	if got := readFile(t, filepath.Join(a.Dir, ".env")); got != "TRUSTED_PROXIES='"+answers.V1TrustedProxies+"'\n" {
		t.Fatalf(".env is %q", got)
	}
	if !strings.Contains(log(), "up -d traefik-manager") {
		t.Fatalf("the app was not recreated:\n%s", log())
	}
	if r := reload(t, st).TrustedProxies; r == nil || r.Value != answers.V1TrustedProxies || r.Detected {
		t.Fatalf("saved record %+v", r)
	}
}

func TestReconfigureRemembersIgnore(t *testing.T) {
	a := dockerAnswers(t)
	st := savedState(t, a)
	writeCompose(t, st)
	stubSubnets(t, "172.18.0.0/16\n", nil)
	compose, _ := okCompose(t)
	in := quiet()
	asking(in, ProxiesIgnore, "", nil)
	in.Compose = compose
	if err := in.Reconfigure(shortContext(t), st, func(*answers.Answers) error { return nil }); err != nil {
		t.Fatal(err)
	}
	saved := reload(t, st)
	if saved.TrustedProxies == nil || !saved.TrustedProxies.Ignore || readFile(t, filepath.Join(a.Dir, ".env")) != "" {
		t.Fatalf("ignore not remembered: %+v", saved.TrustedProxies)
	}
	again := quiet()
	neverAsk(t, again)
	again.Compose = compose
	if err := again.Reconfigure(shortContext(t), saved, func(*answers.Answers) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

const oldUnit = "[Service]\nEnvironment=\"SETTINGS_PATH=/var/lib/traefik-manager/manager.yml\"\n"

func nativeProxies(t *testing.T, unit string) *state.State {
	t.Helper()
	fakeSystemctl(t)
	dir := t.TempDir()
	prevUnit, prevEnv, prevShow := tmUnitPath, tmEnvPath, serviceEnvironment
	tmUnitPath, tmEnvPath = filepath.Join(dir, "traefik-manager.service"), filepath.Join(dir, "env")
	serviceEnvironment = func(context.Context) string { return "Environment=HOME=/opt/traefik-manager" }
	t.Cleanup(func() { tmUnitPath, tmEnvPath, serviceEnvironment = prevUnit, prevEnv, prevShow })
	writeFile(t, tmUnitPath, unit, 0o644)
	a := answers.Defaults(answers.ModeFullNative)
	a.Finalize()
	return savedState(t, a)
}

func TestNativeReconfigureAsks(t *testing.T) {
	cases := []struct {
		choice ProxiesChoice
		custom string
		value  string
		omit   bool
		rec    state.TrustedProxies
	}{
		{ProxiesDetected, "", render.LoopbackProxies, false, state.TrustedProxies{Value: render.LoopbackProxies, Detected: true}},
		{ProxiesKeep, "", answers.V1TrustedProxies, false, state.TrustedProxies{Value: answers.V1TrustedProxies}},
		{ProxiesCustom, "100.64.0.5", "100.64.0.5", false, state.TrustedProxies{Value: "100.64.0.5"}},
		{ProxiesIgnore, "", "", true, state.TrustedProxies{Ignore: true}},
	}
	for _, c := range cases {
		st := nativeProxies(t, oldUnit)
		in := quiet()
		q := asking(in, c.choice, c.custom, nil)
		value, omit, err := in.nativeProxiesInput(context.Background(), st)
		if err != nil || value != c.value || omit != c.omit {
			t.Fatalf("choice %d: %q, %v, %v", c.choice, value, omit, err)
		}
		if len(q.calls) != 1 || q.calls[0].Detected != render.LoopbackProxies {
			t.Fatalf("choice %d: asked %+v", c.choice, q.calls)
		}
		if st.TrustedProxies == nil || *st.TrustedProxies != c.rec {
			t.Fatalf("choice %d: recorded %+v", c.choice, st.TrustedProxies)
		}
		again := quiet()
		neverAsk(t, again)
		v2, o2, err := again.nativeProxiesInput(context.Background(), st)
		if err != nil || v2 != c.value || o2 != c.omit {
			t.Fatalf("choice %d: a second reconfigure gave %q, %v, %v", c.choice, v2, o2, err)
		}
	}
}

func TestNativeReconfigureWithoutATerminalOmitsTheValue(t *testing.T) {
	st := nativeProxies(t, oldUnit)
	in, out := loud()
	value, omit, err := in.nativeProxiesInput(context.Background(), st)
	if err != nil || value != "" || !omit || st.TrustedProxies != nil {
		t.Fatalf("%q, %v, %v, %+v", value, omit, err, st.TrustedProxies)
	}
	if strings.Count(out.String(), "\n") != 1 || !strings.Contains(out.String(), "detected: "+render.LoopbackProxies) {
		t.Fatalf("want one line:\n%s", out)
	}
}

func renderedUnit(t *testing.T, st *state.State, value string, omit bool) string {
	t.Helper()
	a := st.Answers.Clone()
	out, err := render.Render(render.Input{Answers: a, User: "alice", Proxies: value, NoProxies: omit})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range out.Files {
		if f.Path == render.NativeUnitPath {
			return f.Content
		}
	}
	t.Fatal("no unit rendered")
	return ""
}

func TestNativeReconfigureKeepsAValueTheUserSet(t *testing.T) {
	cases := []struct {
		name, unit, env, show string
		value                 string
	}{
		{"in the unit", oldUnit + "Environment=\"TRUSTED_PROXIES=10.9.8.7\"\n", "", "Environment=TRUSTED_PROXIES=10.9.8.7", "10.9.8.7"},
		{"in the unit with others", oldUnit + "Environment=A=1 'TRUSTED_PROXIES=10.9.8.7, 192.168.1.0/24' B=2\n", "", "", "10.9.8.7, 192.168.1.0/24"},
		{"in the unit, last wins", oldUnit + "Environment=TRUSTED_PROXIES=10.0.0.1\nEnvironment=TRUSTED_PROXIES=10.9.8.7\n", "", "", "10.9.8.7"},
		{"in the env file", oldUnit, "TRUSTED_PROXIES=10.9.8.7\n", "", ""},
		{"exported in the env file", oldUnit, "export  TRUSTED_PROXIES=10.9.8.7\n", "", ""},
		{"in a drop-in", oldUnit, "", "Environment=TRUSTED_PROXIES=10.9.8.7", ""},
		{"only in a comment, set in a drop-in", oldUnit + "# TRUSTED_PROXIES=1.2.3.4\n", "", "Environment=TRUSTED_PROXIES=10.9.8.7", ""},
	}
	for _, c := range cases {
		st := nativeProxies(t, c.unit)
		if c.env != "" {
			writeFile(t, tmEnvPath, c.env, 0o600)
		}
		if c.show != "" {
			serviceEnvironment = func(context.Context) string { return c.show }
		}
		in := quiet()
		neverAsk(t, in)
		value, omit, err := in.nativeProxiesInput(context.Background(), st)
		if err != nil || value != c.value || omit != (c.value == "") || st.TrustedProxies != nil {
			t.Fatalf("%s: %q, %v, %v", c.name, value, omit, err)
		}
		unit := renderedUnit(t, st, value, omit)
		if c.value == "" && strings.Contains(unit, "TRUSTED_PROXIES") {
			t.Fatalf("%s: the unit sets TRUSTED_PROXIES:\n%s", c.name, unit)
		}
		if c.value != "" && (strings.Count(unit, "TRUSTED_PROXIES") != 1 || !strings.Contains(unit, render.SystemdQuote("TRUSTED_PROXIES="+c.value))) {
			t.Fatalf("%s: the unit does not keep %s:\n%s", c.name, c.value, unit)
		}
	}
}

func TestNativeReconfigureWithoutAUnitOmitsTheValue(t *testing.T) {
	st := nativeProxies(t, oldUnit)
	if err := os.Remove(tmUnitPath); err != nil {
		t.Fatal(err)
	}
	in := quiet()
	neverAsk(t, in)
	value, omit, err := in.nativeProxiesInput(context.Background(), st)
	if err != nil || value != "" || !omit || st.TrustedProxies != nil {
		t.Fatalf("%q, %v, %v", value, omit, err)
	}
	if unit := renderedUnit(t, st, value, omit); strings.Contains(unit, "TRUSTED_PROXIES") {
		t.Fatalf("the unit sets TRUSTED_PROXIES:\n%s", unit)
	}
}

func TestNativeReconfigurePrefersTheUnitOverState(t *testing.T) {
	unitWith := oldUnit + "Environment=\"TRUSTED_PROXIES=10.9.8.7\"\n"
	cases := []struct {
		name, unit, show string
		rec              state.TrustedProxies
		value            string
		omit, warn       bool
	}{
		{"v1 list in state", unitWith, "", state.TrustedProxies{Value: answers.V1TrustedProxies}, "10.9.8.7", false, true},
		{"ignore in state", unitWith, "", state.TrustedProxies{Ignore: true}, "10.9.8.7", false, true},
		{"same value in state", unitWith, "", state.TrustedProxies{Value: "10.9.8.7"}, "10.9.8.7", false, false},
		{"value in a drop-in", oldUnit, "Environment=TRUSTED_PROXIES=10.9.8.7", state.TrustedProxies{Value: "100.64.0.5"}, "100.64.0.5", false, false},
		{"ignore with a drop-in", oldUnit, "Environment=TRUSTED_PROXIES=10.9.8.7", state.TrustedProxies{Ignore: true}, "", true, false},
	}
	for _, c := range cases {
		st := nativeProxies(t, c.unit)
		if c.show != "" {
			serviceEnvironment = func(context.Context) string { return c.show }
		}
		rec := c.rec
		st.TrustedProxies = &rec
		in, out := loud()
		neverAsk(t, in)
		value, omit, err := in.nativeProxiesInput(context.Background(), st)
		if err != nil || value != c.value || omit != c.omit {
			t.Fatalf("%s: %q, %v, %v", c.name, value, omit, err)
		}
		warned := strings.Contains(out.String(), "kept the unit's value")
		if warned != c.warn || (c.warn && strings.Count(out.String(), "\n") != 1) {
			t.Fatalf("%s: output:\n%s", c.name, out)
		}
		if *st.TrustedProxies != c.rec {
			t.Fatalf("%s: state changed to %+v", c.name, st.TrustedProxies)
		}
	}
}

func TestNativeReconfigureStopsWhenTheUnitCannotBeRead(t *testing.T) {
	st := nativeProxies(t, oldUnit)
	if err := os.Remove(tmUnitPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(tmUnitPath, 0o755); err != nil {
		t.Fatal(err)
	}
	in := quiet()
	neverAsk(t, in)
	value, omit, err := in.nativeProxiesInput(context.Background(), st)
	if err == nil || value != "" || omit || !strings.Contains(err.Error(), tmUnitPath) {
		t.Fatalf("%q, %v, %v", value, omit, err)
	}
}

func TestNativeReconfigureRefusesAUnitValueItCannotKeep(t *testing.T) {
	for _, line := range []string{
		"Environment=\"TRUSTED_PROXIES=*\"\n",
		"Environment=\"TRUSTED_PROXIES=10.0.0.1\n",
		"Environment=TRUSTED_PROXIES=10.0.0.1\\x20\n",
		"EnvironmentFile=/etc/TRUSTED_PROXIES\n",
	} {
		st := nativeProxies(t, oldUnit+line)
		in := quiet()
		neverAsk(t, in)
		value, omit, err := in.nativeProxiesInput(context.Background(), st)
		if err == nil || value != "" || omit {
			t.Fatalf("%q: %q, %v, %v", line, value, omit, err)
		}
	}
}

func TestNativeReconfigureIgnoresABadValueInState(t *testing.T) {
	for _, c := range []struct {
		value string
		ok    bool
	}{
		{answers.V1TrustedProxies, true},
		{render.LoopbackProxies, true},
		{"10.9.8.7", true},
		{"0.0.0.0/0", false},
		{"1.0.0.0/4", false},
		{"*", false},
		{"10.9.8.7\"\nExecStartPre=/bin/true", false},
		{"10.9.8.7,10.9.8.7", false},
	} {
		st := nativeProxies(t, oldUnit)
		st.TrustedProxies = &state.TrustedProxies{Value: c.value}
		in := quiet()
		q := asking(in, ProxiesDetected, "", nil)
		value, omit, err := in.nativeProxiesInput(context.Background(), st)
		if err != nil || omit {
			t.Fatalf("%q: %q, %v, %v", c.value, value, omit, err)
		}
		if c.ok && (value != c.value || len(q.calls) != 0) {
			t.Fatalf("%q: got %q, asked %d", c.value, value, len(q.calls))
		}
		if !c.ok && (value != render.LoopbackProxies || len(q.calls) != 1) {
			t.Fatalf("%q: used %q, asked %d", c.value, value, len(q.calls))
		}
	}
}

func TestNativeUpdateNeverTouchesTheUnit(t *testing.T) {
	st := nativeProxies(t, oldUnit)
	st.Own(render.NativeUnitPath, []byte(oldUnit))
	in, out := loud()
	neverAsk(t, in)
	quickUpdates(t)
	_ = in.UpdateComponents(shortContext(t), st, UpdateOptions{Component: ComponentApp})
	if readFile(t, tmUnitPath) != oldUnit || strings.Contains(out.String(), "TRUSTED_PROXIES") {
		t.Fatalf("update changed the unit:\n%s\n%s", readFile(t, tmUnitPath), out)
	}
}

func TestReconfigureInputCarriesTheNativeChoice(t *testing.T) {
	for _, c := range []struct {
		rec   state.TrustedProxies
		value string
		omit  bool
	}{
		{state.TrustedProxies{Value: answers.V1TrustedProxies}, answers.V1TrustedProxies, false},
		{state.TrustedProxies{Ignore: true}, "", true},
	} {
		st := nativeProxies(t, oldUnit)
		st.TrustedProxies = &c.rec
		a := st.Answers.Clone()
		input, err := quiet().reconfigureInput(context.Background(), st, a, "", render.Static{})
		if err != nil || input.Proxies != c.value || input.NoProxies != c.omit || input.Answers != a {
			t.Fatalf("%+v: input %q %v, %v", c.rec, input.Proxies, input.NoProxies, err)
		}
	}
	a, st := proxiesFixture(t, answers.ModeFull)
	st.TrustedProxies = &state.TrustedProxies{Ignore: true}
	if input, _ := quiet().reconfigureInput(context.Background(), st, a, "", render.Static{}); input.Proxies != "" || input.NoProxies {
		t.Fatal("a docker install got a native unit value")
	}
}

func TestUpdateStaysQuietAboutAValueItDoesNotOwn(t *testing.T) {
	removed := savedState(t, dockerAnswers(t))
	writeCompose(t, removed)
	removed.TrustedProxies = &state.TrustedProxies{Value: "172.18.0.0/16", Detected: true}
	writeFile(t, filepath.Join(removed.Dir, ".env"), "A='1'\n", 0o600)

	linked := savedState(t, dockerAnswers(t))
	writeCompose(t, linked)
	victim := filepath.Join(t.TempDir(), "victim")
	writeFile(t, victim, "A='1'\n", 0o600)
	if err := os.Symlink(victim, filepath.Join(linked.Dir, ".env")); err != nil {
		t.Fatal(err)
	}
	for name, st := range map[string]*state.State{"removed by hand": removed, "unset with a symlinked .env": linked} {
		calls := stubSubnets(t, "172.29.0.0/16\n", nil)
		in, out := loud()
		neverAsk(t, in)
		if changed, err := in.setTrustedProxies(context.Background(), st.Answers.Clone(), st, proxiesUpdate); changed || err != nil {
			t.Fatalf("%s: changed %v, %v", name, changed, err)
		}
		if got := readFile(t, filepath.Join(st.Dir, ".env")); got != "A='1'\n" || len(*calls) != 0 || out.Len() != 0 {
			t.Fatalf("%s: .env %q, inspected %v, printed:\n%s", name, got, *calls, out)
		}
	}
}

func sudoLog(t *testing.T, body string) string {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	script := "#!/bin/sh\necho \"$*\" >> '" + log + "'\n" + body
	if err := os.WriteFile(filepath.Join(bin, "sudo"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func unreadableEnv(t *testing.T) (*answers.Answers, *state.State, string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	a, st := proxiesFixture(t, answers.ModeFull)
	st.TrustedProxies = &state.TrustedProxies{Value: "172.18.0.0/16", Detected: true}
	stubSubnets(t, "172.19.0.0/16\n", nil)
	env := filepath.Join(a.Dir, ".env")
	writeFile(t, env, "TRUSTED_PROXIES='172.18.0.0/16'\n", 0o600)
	if err := os.Chmod(env, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(env, 0o600) })
	return a, st, env
}

func TestSetTrustedProxiesRefusesAnUnreadableEnvNotOwnedByRoot(t *testing.T) {
	for _, run := range []proxiesRun{proxiesInstall, proxiesReconfigure, proxiesUpdate} {
		a, st, env := unreadableEnv(t)
		log := sudoLog(t, "printf \"TRUSTED_PROXIES='172.18.0.0/16'\\n\"\n")
		in, out := loud()
		asking(in, ProxiesKeep, "", nil)
		if changed, err := in.setTrustedProxies(context.Background(), a, st, run); changed || err != nil {
			t.Fatalf("run %d: changed %v, %v", run, changed, err)
		}
		if data, err := os.ReadFile(log); err == nil {
			t.Fatalf("run %d: ran sudo: %s", run, data)
		}
		if !strings.Contains(out.String(), "not owned by root") {
			t.Fatalf("run %d: no clear message:\n%s", run, out)
		}
		_ = os.Chmod(env, 0o600)
		if got := readFile(t, env); got != "TRUSTED_PROXIES='172.18.0.0/16'\n" {
			t.Fatalf("run %d: changed .env: %q", run, got)
		}
	}
}

func TestReadEnvReadsARootOwnedEnvWithoutFollowingLinks(t *testing.T) {
	_, _, env := unreadableEnv(t)
	prev := privilegedEnvOwner
	privilegedEnvOwner = uint32(os.Getuid())
	t.Cleanup(func() { privilegedEnvOwner = prev })
	log := sudoLog(t, "printf \"TRUSTED_PROXIES='172.18.0.0/16'\\n\"\n")
	f, err := readEnv(env)
	if err != nil || string(f.data) != "TRUSTED_PROXIES='172.18.0.0/16'\n" {
		t.Fatalf("%q, %v", f.data, err)
	}
	if got := readFile(t, log); got != "dd if="+env+" iflag=nofollow status=none\n" {
		t.Fatalf("ran %q", got)
	}
}

func TestComposeIgnoresATrustedProxiesExport(t *testing.T) {
	a, _ := proxiesFixture(t, answers.ModeFull)
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	script := filepath.Join(bin, "compose")
	body := "#!/bin/sh\nprintf '%s|%s\\n' \"${TRUSTED_PROXIES-unset}\" \"${TM_KEEP-unset}\" >> '" + log + "'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRUSTED_PROXIES", "0.0.0.0/0")
	t.Setenv("TM_KEEP", "yes")
	in := quiet()
	in.Compose = []string{script}
	if err := in.compose(context.Background(), a.Dir, "up", "-d"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, log); got != "unset|yes\n" {
		t.Fatalf("compose saw %q", got)
	}
}
