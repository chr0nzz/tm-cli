package installer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/render"
	"github.com/chr0nzz/tm-cli/internal/state"
	"github.com/chr0nzz/tm-cli/internal/ui"
)

const refCompose = "services:\n  traefik-manager:\n    image: ghcr.io/chr0nzz/traefik-manager:latest\n    environment:\n      - COOKIE_SECURE=false\n      - TRUSTED_PROXIES=${TRUSTED_PROXIES:-}\n"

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
		{"duplicates are dropped", "10.5.0.0/24\n10.5.0.0/24\n", "10.5.0.0/24", false},
		{"no subnet", "\n", "", true},
		{"not a subnet", "Error: No such network\n", "", true},
		{"an address without a prefix", "172.18.0.1\n", "", true},
		{"every v4 address", "0.0.0.0/0\n", "", true},
		{"every v6 address", "172.18.0.0/16\n::/0\n", "", true},
		{"a value with a comma", "172.18.0.0/16,0.0.0.0/0\n", "", true},
		{"a subnet and garbage", "172.18.0.0/16\n<no value>\n", "", true},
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

func proxiesInstall(t *testing.T, mode answers.Mode) (*answers.Answers, *state.State) {
	t.Helper()
	a := answers.Defaults(mode)
	a.Dir = t.TempDir()
	if mode == answers.ModeTMDocker {
		a.Access.ViaTraefik = false
		a.Access.Port = "5000"
	}
	a.Finalize()
	writeFile(t, filepath.Join(a.Dir, composeName), refCompose, 0o644)
	return a, state.New(a, "test", "docker compose")
}

func TestSetTrustedProxiesWritesTheNetworkSubnet(t *testing.T) {
	for _, mode := range []answers.Mode{answers.ModeFull, answers.ModeTMDocker} {
		for _, c := range []struct{ out, want string }{
			{"172.18.0.0/16\n", "TRUSTED_PROXIES='172.18.0.0/16'\n"},
			{"172.18.0.0/16\nfd00:1::/64\n", "TRUSTED_PROXIES='172.18.0.0/16,fd00:1::/64'\n"},
		} {
			a, st := proxiesInstall(t, mode)
			calls := stubSubnets(t, c.out, nil)
			env := filepath.Join(a.Dir, ".env")
			writeFile(t, env, "TRAEFIK_API_PASSWORD='s3cret'", 0o600)
			st.Own(".env", []byte("TRAEFIK_API_PASSWORD='s3cret'"))
			in, out := loud()
			if !in.setTrustedProxies(context.Background(), a, st) {
				t.Fatalf("%s: not set:\n%s", mode, out)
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
			if strings.Contains(out.String(), "s3cret") {
				t.Fatalf("%s: printed a secret:\n%s", mode, out)
			}
		}
	}
}

func TestSetTrustedProxiesCreatesAPrivateEnvFile(t *testing.T) {
	a, st := proxiesInstall(t, answers.ModeTMDocker)
	stubSubnets(t, "172.20.0.0/16\n", nil)
	if !quiet().setTrustedProxies(context.Background(), a, st) {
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
		{"inspect prints garbage", "Error: No such network\n", nil},
		{"inspect prints every address", "0.0.0.0/0\n", nil},
		{"inspect prints nothing", "", nil},
	} {
		a, st := proxiesInstall(t, answers.ModeFull)
		stubSubnets(t, c.out, c.err)
		in, out := loud()
		if in.setTrustedProxies(context.Background(), a, st) {
			t.Fatalf("%s: reported a change", c.name)
		}
		if got := readFile(t, filepath.Join(a.Dir, ".env")); got != "" {
			t.Fatalf("%s: wrote %q", c.name, got)
		}
		if !strings.Contains(out.String(), "could not read the subnet of the docker network "+a.Network.Name) || !strings.Contains(out.String(), "built-in default") {
			t.Fatalf("%s: no clear warning:\n%s", c.name, out)
		}
	}
}

func TestSetTrustedProxiesKeepsAValueTheUserSet(t *testing.T) {
	cases := []struct {
		name, env, compose, override string
	}{
		{"in .env", "TRUSTED_PROXIES=10.9.8.7\n", refCompose, ""},
		{"empty in .env", "TRUSTED_PROXIES=\n", refCompose, ""},
		{"exported in .env", "export TRUSTED_PROXIES=10.9.8.7\n", refCompose, ""},
		{"in docker-compose.yml", "", strings.Replace(refCompose, "${TRUSTED_PROXIES:-}", "10.9.8.7", 1), ""},
		{"as a map in docker-compose.yml", "", "services:\n  traefik-manager:\n    image: x\n    environment:\n      TRUSTED_PROXIES: 10.9.8.7\n", ""},
		{"in an override", "", refCompose, "services:\n  traefik-manager:\n    environment:\n      - TRUSTED_PROXIES=10.9.8.7\n"},
	}
	for _, c := range cases {
		a, st := proxiesInstall(t, answers.ModeFull)
		calls := stubSubnets(t, "172.18.0.0/16\n", nil)
		writeFile(t, filepath.Join(a.Dir, composeName), c.compose, 0o644)
		if c.override != "" {
			writeFile(t, filepath.Join(a.Dir, "compose.override.yml"), c.override, 0o644)
		}
		env := filepath.Join(a.Dir, ".env")
		if c.env != "" {
			writeFile(t, env, c.env, 0o600)
		}
		if quiet().setTrustedProxies(context.Background(), a, st) {
			t.Fatalf("%s: reported a change", c.name)
		}
		if got := readFile(t, env); got != c.env {
			t.Fatalf("%s: .env changed to %q", c.name, got)
		}
		if len(*calls) != 0 {
			t.Fatalf("%s: inspected the network", c.name)
		}
	}
}

func TestSetTrustedProxiesNeedsTheComposeReference(t *testing.T) {
	a, st := proxiesInstall(t, answers.ModeFull)
	calls := stubSubnets(t, "172.18.0.0/16\n", nil)
	writeFile(t, filepath.Join(a.Dir, composeName), "services:\n  traefik-manager:\n    image: x\n", 0o644)
	in, out := loud()
	if in.setTrustedProxies(context.Background(), a, st) || readFile(t, filepath.Join(a.Dir, ".env")) != "" || len(*calls) != 0 {
		t.Fatal("wrote TRUSTED_PROXIES that docker-compose.yml does not pass on")
	}
	if !strings.Contains(out.String(), "does not pass TRUSTED_PROXIES") {
		t.Fatalf("no warning:\n%s", out)
	}
}

func TestSetTrustedProxiesSkipsAgentsAndUsesLoopbackForANativeTraefik(t *testing.T) {
	for _, mode := range []answers.Mode{answers.ModeAgentDocker, answers.ModeAgentDockerTraefik} {
		a, st := proxiesInstall(t, mode)
		stubSubnets(t, "172.18.0.0/16\n", nil)
		if quiet().setTrustedProxies(context.Background(), a, st) || readFile(t, filepath.Join(a.Dir, ".env")) != "" {
			t.Fatalf("%s: set TRUSTED_PROXIES for an agent", mode)
		}
	}
	a, st := proxiesInstall(t, answers.ModeTMDocker)
	a.Restart.TraefikSystemd = true
	if !a.NativeTraefik() {
		t.Fatal("answers do not describe a native Traefik")
	}
	calls := stubSubnets(t, "172.18.0.0/16\n", nil)
	if !quiet().setTrustedProxies(context.Background(), a, st) {
		t.Fatal("not set")
	}
	if got := readFile(t, filepath.Join(a.Dir, ".env")); got != "TRUSTED_PROXIES='127.0.0.1,::1'\n" || len(*calls) != 0 {
		t.Fatalf(".env %q, inspected %v", got, *calls)
	}
}

func TestTrustTMProxyRecreatesOnlyTheApp(t *testing.T) {
	for _, change := range []bool{true, false} {
		a, st := proxiesInstall(t, answers.ModeFull)
		stubSubnets(t, "172.18.0.0/16\n", nil)
		if !change {
			writeFile(t, filepath.Join(a.Dir, ".env"), "TRUSTED_PROXIES=10.0.0.1\n", 0o600)
		}
		compose, log := okCompose(t)
		in := quiet()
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

type installStep struct {
	args string
	env  bool
}

func runDockerInstall(t *testing.T, a *answers.Answers, subnets string, inspectErr error, noStartFails bool) ([]installStep, *Installer, *bytes.Buffer) {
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
	in.Compose = []string{script}
	if _, err := in.Install(context.Background(), a, Options{}); err != nil {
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
	return steps, in, out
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
		steps, in, _ := runDockerInstall(t, a, "172.18.0.0/16\n", nil, false)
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
		steps, in, out := runDockerInstall(t, a, "172.18.0.0/16\n", c.inspectErr, c.noStartFail)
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
	steps, _, _ := runDockerInstall(t, a, "172.18.0.0/16\n", nil, false)
	if got := stepNames(steps); got != "pull;up -d" {
		t.Fatalf("ran %q", got)
	}
}

func oldInstall(t *testing.T, edited bool) *state.State {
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
	if edited {
		old += "# mine\n"
	}
	writeFile(t, file, old, 0o644)
	return st
}

func TestUpdateAddsTrustedProxiesToAnOldInstall(t *testing.T) {
	st := oldInstall(t, false)
	stubSubnets(t, "172.18.0.0/16\n", nil)
	if err := quiet().updateComposeProxies(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	compose := readFile(t, filepath.Join(st.Dir, composeName))
	if !strings.Contains(compose, "- TRUSTED_PROXIES=${TRUSTED_PROXIES:-}\n") {
		t.Fatalf("docker-compose.yml not updated:\n%s", compose)
	}
	if st.OwnedFiles[composeName] != state.Hash([]byte(compose)) {
		t.Fatal("the new compose file is not recorded")
	}
	if got := readFile(t, filepath.Join(st.Dir, ".env")); got != "TRUSTED_PROXIES='172.18.0.0/16'\n" {
		t.Fatalf(".env is %q", got)
	}
	if reload(t, st).OwnedFiles[composeName] != state.Hash([]byte(compose)) {
		t.Fatal("state was not saved")
	}
}

func TestUpdateLeavesAnEditedComposeFile(t *testing.T) {
	st := oldInstall(t, true)
	stubSubnets(t, "172.18.0.0/16\n", nil)
	file := filepath.Join(st.Dir, composeName)
	before := readFile(t, file)
	in, out := loud()
	if err := in.updateComposeProxies(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	if readFile(t, file) != before || readFile(t, filepath.Join(st.Dir, ".env")) != "" {
		t.Fatal("changed an edited install")
	}
	if !strings.Contains(out.String(), "does not pass TRUSTED_PROXIES") {
		t.Fatalf("no hint:\n%s", out)
	}
}

func TestUpdateSetsTrustedProxiesOnlyWhenUnset(t *testing.T) {
	for _, preset := range []string{"", "TRUSTED_PROXIES=10.9.8.7\n"} {
		a := dockerAnswers(t)
		a.Access.Port = "1"
		st := savedState(t, a)
		writeCompose(t, st)
		env := filepath.Join(a.Dir, ".env")
		if preset != "" {
			writeFile(t, env, preset, 0o600)
		}
		stubSubnets(t, "172.18.0.0/16\n", nil)
		compose, log := okCompose(t)
		in := quiet()
		in.Compose = compose
		quickUpdates(t)
		_ = in.UpdateComponents(shortContext(t), st, UpdateOptions{Component: ComponentApp})
		want := preset
		if preset == "" {
			want = "TRUSTED_PROXIES='172.18.0.0/16'\n"
		}
		if got := readFile(t, env); got != want {
			t.Fatalf("preset %q: .env is %q", preset, got)
		}
		if !strings.Contains(log(), "up -d traefik-manager") {
			t.Fatalf("preset %q: the app was not recreated:\n%s", preset, log())
		}
	}
}

func TestUpdateOfTraefikAloneLeavesTrustedProxies(t *testing.T) {
	a := dockerAnswers(t)
	st := savedState(t, a)
	writeCompose(t, st)
	calls := stubSubnets(t, "172.18.0.0/16\n", nil)
	compose, _ := okCompose(t)
	in := quiet()
	in.Compose = compose
	_ = in.UpdateComponents(context.Background(), st, UpdateOptions{Component: ComponentTraefik})
	if len(*calls) != 0 || readFile(t, filepath.Join(a.Dir, ".env")) != "" {
		t.Fatal("a Traefik update set TRUSTED_PROXIES")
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

func TestReconfigureSetsTrustedProxiesWhenUnset(t *testing.T) {
	a := dockerAnswers(t)
	st := savedState(t, a)
	writeCompose(t, st)
	stubSubnets(t, "172.18.0.0/16\n", nil)
	compose, log := okCompose(t)
	in := quiet()
	in.Compose = compose
	in.Yes = true
	if err := in.Reconfigure(shortContext(t), st, func(*answers.Answers) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(a.Dir, ".env")); got != "TRUSTED_PROXIES='172.18.0.0/16'\n" {
		t.Fatalf(".env is %q", got)
	}
	if !strings.Contains(log(), "up -d traefik-manager") {
		t.Fatalf("the app was not recreated:\n%s", log())
	}
}

const oldUnit = "[Service]\nEnvironment=\"SETTINGS_PATH=/var/lib/traefik-manager/manager.yml\"\n"

func nativeProxies(t *testing.T, unit string, owned bool) (*state.State, string) {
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
	st := savedState(t, a)
	if owned {
		st.Own(render.NativeUnitPath, []byte(unit))
	}
	return st, tmUnitPath
}

func TestNativeUpdateAddsLoopbackToAnOldUnit(t *testing.T) {
	st, unit := nativeProxies(t, oldUnit, true)
	changed, err := quiet().updateUnitProxies(context.Background(), st)
	if err != nil || !changed {
		t.Fatalf("changed %v, %v", changed, err)
	}
	got := readFile(t, unit)
	if !strings.Contains(got, "Environment=\"TRUSTED_PROXIES=127.0.0.1,::1\"\n") {
		t.Fatalf("unit is\n%s", got)
	}
	if st.OwnedFiles[render.NativeUnitPath] != state.Hash([]byte(got)) {
		t.Fatal("the new unit is not recorded")
	}
}

func TestNativeUpdateKeepsAValueTheUserSet(t *testing.T) {
	cases := []struct {
		name, unit, env, show string
		owned                 bool
	}{
		{"in the unit", oldUnit + "Environment=\"TRUSTED_PROXIES=10.9.8.7\"\n", "", "", true},
		{"in the env file", oldUnit, "TRUSTED_PROXIES=10.9.8.7\n", "", true},
		{"in a drop-in", oldUnit, "", "Environment=TRUSTED_PROXIES=10.9.8.7", true},
		{"unit edited by hand", oldUnit, "", "", false},
	}
	for _, c := range cases {
		st, unit := nativeProxies(t, c.unit, c.owned)
		if !c.owned {
			st.Own(render.NativeUnitPath, []byte("something tm wrote earlier"))
		}
		if c.env != "" {
			writeFile(t, tmEnvPath, c.env, 0o600)
		}
		if c.show != "" {
			serviceEnvironment = func(context.Context) string { return c.show }
		}
		changed, err := quiet().updateUnitProxies(context.Background(), st)
		if err != nil || changed || readFile(t, unit) != c.unit {
			t.Fatalf("%s: changed %v, %v, unit\n%s", c.name, changed, err, readFile(t, unit))
		}
	}
}

func TestNativeUpdateSkipsOtherModes(t *testing.T) {
	for _, mode := range []answers.Mode{answers.ModeAgentBinary, answers.ModeTMDocker} {
		st, unit := nativeProxies(t, oldUnit, true)
		st.Mode = mode
		if changed, _ := quiet().updateUnitProxies(context.Background(), st); changed || readFile(t, unit) != oldUnit {
			t.Fatalf("%s: changed a unit", mode)
		}
	}
}

func TestUpdateLeavesAComposeFileTmDidNotRecord(t *testing.T) {
	st := oldInstall(t, false)
	delete(st.OwnedFiles, composeName)
	stubSubnets(t, "172.18.0.0/16\n", nil)
	file := filepath.Join(st.Dir, composeName)
	before := readFile(t, file)
	if err := quiet().updateComposeProxies(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	if readFile(t, file) != before {
		t.Fatal("rewrote a compose file tm did not record")
	}
}
