package render

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/chr0nzz/tm-cli/internal/answers"
)

func nativeTraefikAnswers(t *testing.T) *answers.Answers {
	t.Helper()
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = "/opt/traefik-manager"
	a.Hosts.Manager = "manager.example.test"
	a.TLS = answers.TLS{Method: answers.TLSNone}
	a.Config = answers.Config{Layout: answers.LayoutDirectory, Dir: "/etc/traefik/dynamic"}
	a.Mounts = answers.Mounts{
		AccessLogs: true, AccessLogPath: "/var/log/traefik/access.log",
		Certs: true, AcmePath: "/var/lib/traefik/acme.json",
		StaticConfig: true, StaticConfigPath: "/etc/traefik/traefik.yml",
	}
	a.Restart = answers.Restart{Method: answers.RestartPoisonPill, TraefikSystemd: true, TraefikService: "traefik"}
	a.CrowdSec = answers.CrowdSec{Mode: answers.CrowdSecConnect, LAPIURL: "http://127.0.0.1:8081", MachineID: "traefik-manager"}
	a.Network = answers.Network{External: false, TraefikAPIPort: "8080"}
	a.Access = answers.Access{ViaTraefik: false, Port: "5955"}
	a.Finalize()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	a.SetSecret(answers.SecretCrowdSecAPIKey, "bouncer-secret")
	a.SetSecret(answers.SecretCrowdSecMachinePassword, "machine-secret")
	return a
}

func renderNative(t *testing.T, a *answers.Answers, routing Routing) *Output {
	t.Helper()
	out, err := Render(Input{Answers: a, ContainerUser: "60003:60003", Routing: routing})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTMDockerNativeTraefikCompose(t *testing.T) {
	a := nativeTraefikAnswers(t)
	out := renderNative(t, a, Routing{})
	f, ok := findFile(out, "docker-compose.yml")
	if !ok {
		t.Fatal("no docker-compose.yml")
	}
	c := f.Content
	for _, want := range []string{
		"    network_mode: host\n",
		`    user: "60003:60003"` + "\n",
		"      - GUNICORN_BIND=127.0.0.1:5955\n",
		"      - /etc/traefik/dynamic:/app/config/dynamic\n",
		"      - /var/lib/traefik-manager/signals:/signals\n",
		"      - ./config:/app/config\n",
		"      - ./backups:/app/backups\n",
		"      - /var/lib/traefik/acme.json:/app/acme.json:ro\n",
		"      - /var/log/traefik/access.log:/app/logs/access.log:ro\n",
		"      - /etc/traefik/traefik.yml:/app/traefik.yml:rw\n",
		"      - SIGNAL_FILE_PATH=/signals/restart.sig\n",
		"      - TRAEFIK_API_URL=http://127.0.0.1:8080\n",
		"      - COOKIE_SECURE=true\n",
		"      - CROWDSEC_LAPI_URL=http://127.0.0.1:8081\n",
		"      - CROWDSEC_MACHINE_ID=traefik-manager\n",
		"      - CROWDSEC_MACHINE_PASSWORD=${CROWDSEC_MACHINE_PASSWORD}\n",
		"curl -fsS http://127.0.0.1:5955/ || exit 1",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("compose is missing %q:\n%s", want, c)
		}
	}
	for _, bad := range []string{"ports:", "networks:", "0.0.0.0", "TRAEFIK_CONTAINER", "tm-signals", "./config:/app/config/dynamic", "traefik.enable", "secret"} {
		if strings.Contains(c, bad) {
			t.Errorf("compose must not contain %q:\n%s", bad, c)
		}
	}
	env, ok := findFile(out, ".env")
	if !ok || env.Mode != 0o600 || !strings.Contains(env.Content, "CROWDSEC_MACHINE_PASSWORD='machine-secret'") {
		t.Fatalf("secrets must stay in .env (0600): %+v", env)
	}
}

func TestTMDockerNativeTraefikRouteAndWatcher(t *testing.T) {
	a := nativeTraefikAnswers(t)
	out := renderNative(t, a, Routing{EntryPoint: "websecure", TLS: true, Resolver: "le"})
	route, ok := findFile(out, "/etc/traefik/dynamic/"+NativeRouteFile)
	if !ok || !route.Privileged {
		t.Fatalf("no route file in config.dir: %+v", out.Files)
	}
	for _, want := range []string{"Host(`manager.example.test`)", "        - websecure\n", "certResolver: le\n", `- url: "http://127.0.0.1:5955"`} {
		if !strings.Contains(route.Content, want) {
			t.Errorf("route is missing %q:\n%s", want, route.Content)
		}
	}
	path, ok := findFile(out, RestartPathUnit)
	if !ok || !path.CreateOnly || !strings.Contains(path.Content, "PathExists=/var/lib/traefik-manager/signals/restart.sig\n") {
		t.Fatalf("watcher unit missing or not create-only: %+v", path)
	}
	svc, ok := findFile(out, RestartServiceUnit)
	if !ok || !strings.Contains(svc.Content, `ExecStart=/bin/systemctl restart "traefik"`) {
		t.Fatalf("restart service unit missing: %+v", svc)
	}
	for _, d := range out.Dirs {
		if d != "config" && d != "backups" {
			t.Errorf("unexpected dir %q", d)
		}
	}
}

func TestTMDockerNativeTraefikWithoutHostHasNoRoute(t *testing.T) {
	a := nativeTraefikAnswers(t)
	a.Hosts.Manager = ""
	a.Finalize()
	out := renderNative(t, a, Routing{})
	if _, ok := findFile(out, "/etc/traefik/dynamic/"+NativeRouteFile); ok {
		t.Fatal("a route was written without hosts.manager")
	}
	f, _ := findFile(out, "docker-compose.yml")
	if !strings.Contains(f.Content, "COOKIE_SECURE=false") {
		t.Fatalf("plain loopback access needs COOKIE_SECURE=false:\n%s", f.Content)
	}
}

func TestTMDockerNativeTraefikNeedsContainerUser(t *testing.T) {
	a := nativeTraefikAnswers(t)
	if _, err := Render(Input{Answers: a}); err == nil {
		t.Fatal("expected an error without the container user")
	}
}

func TestTMDockerNativeTraefikCustomSignalFile(t *testing.T) {
	a := nativeTraefikAnswers(t)
	a.Restart.SignalFile = "/run/tm-signal/pill.sig"
	a.Finalize()
	out := renderNative(t, a, Routing{})
	f, _ := findFile(out, "docker-compose.yml")
	for _, want := range []string{"/run/tm-signal:/signals\n", "SIGNAL_FILE_PATH=/signals/pill.sig\n"} {
		if !strings.Contains(f.Content, want) {
			t.Errorf("compose is missing %q:\n%s", want, f.Content)
		}
	}
}

func TestTMDockerDockerTraefikStillUsesTheBridge(t *testing.T) {
	a := answers.Defaults(answers.ModeTMDocker)
	a.Dir = "/opt/traefik-manager"
	a.Access = answers.Access{ViaTraefik: false, Port: "5955"}
	a.Finalize()
	out, err := Render(Input{Answers: a})
	if err != nil {
		t.Fatal(err)
	}
	f, _ := findFile(out, "docker-compose.yml")
	if strings.Contains(f.Content, "network_mode") || !strings.Contains(f.Content, `"5955:5000"`) {
		t.Fatalf("Docker Traefik layout changed:\n%s", f.Content)
	}
}

func TestStaticRouting(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want Routing
	}{
		{"tls entry point with resolver", "entryPoints:\n  web:\n    address: :80\n  https:\n    address: :443\n    http:\n      tls:\n        certResolver: cf\n", Routing{EntryPoint: "https", TLS: true, Resolver: "cf"}},
		{"websecure with the only resolver", "entryPoints:\n  web: {address: ':80'}\n  websecure: {address: ':443'}\ncertificatesResolvers:\n  le:\n    acme: {}\n", Routing{EntryPoint: "websecure", TLS: true, Resolver: "le"}},
		{"plain only", "entryPoints:\n  web:\n    address: :80\n", Routing{EntryPoint: "web"}},
		{"hostile names ignored", "entryPoints:\n  \"bad name\":\n    http:\n      tls:\n        certResolver: \"x\\ny\"\n", Routing{}},
		{"not yaml", ":\n  - [", Routing{}},
	}
	for _, c := range cases {
		if got := StaticRouting([]byte(c.yaml)); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestTMDockerNativeTraefikUsesTheCustomImage(t *testing.T) {
	a := nativeTraefikAnswers(t)
	a.Images = answers.Images{Registry: "registry.example.test", Tag: "dev"}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	out := renderNative(t, a, Routing{})
	f, _ := findFile(out, "docker-compose.yml")
	if !strings.Contains(f.Content, "    image: registry.example.test/traefik-manager:dev\n") {
		t.Fatalf("custom registry and tag not applied:\n%s", f.Content)
	}
}

func TestTMDockerNativeTraefikRouteMiddlewares(t *testing.T) {
	a := nativeTraefikAnswers(t)
	plain := renderNative(t, a, Routing{EntryPoint: "websecure", TLS: true, Resolver: "le"})
	before, _ := findFile(plain, "/etc/traefik/dynamic/"+NativeRouteFile)
	if strings.Contains(before.Content, "middlewares") {
		t.Fatalf("a route without access.middlewares lists middlewares:\n%s", before.Content)
	}
	a.Access.Middlewares = []string{"tailnet-only@file", "secure-headers"}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	out := renderNative(t, a, Routing{EntryPoint: "websecure", TLS: true, Resolver: "le"})
	route, _ := findFile(out, "/etc/traefik/dynamic/"+NativeRouteFile)
	want := "      service: traefik-manager\n      middlewares:\n        - \"tailnet-only@file\"\n        - \"secure-headers\"\n      tls:\n        certResolver: le\n"
	if !strings.Contains(route.Content, want) {
		t.Fatalf("route:\n%s\nwant:\n%s", route.Content, want)
	}
	var doc struct {
		HTTP struct {
			Routers map[string]struct {
				Middlewares []string `yaml:"middlewares"`
				Service     string   `yaml:"service"`
			} `yaml:"routers"`
		} `yaml:"http"`
	}
	if err := yaml.Unmarshal([]byte(route.Content), &doc); err != nil {
		t.Fatal(err)
	}
	r := doc.HTTP.Routers["traefik-manager"]
	if strings.Join(r.Middlewares, ",") != "tailnet-only@file,secure-headers" || r.Service != "traefik-manager" {
		t.Fatalf("parsed router %+v", r)
	}
	compose, _ := findFile(out, "docker-compose.yml")
	plainCompose, _ := findFile(plain, "docker-compose.yml")
	if compose.Content != plainCompose.Content {
		t.Fatal("access.middlewares changed docker-compose.yml")
	}
}

func TestTMDockerNativeTraefikRenderRefusesBadMiddlewares(t *testing.T) {
	for _, bad := range []string{"a\n      service: evil", "x: y", "a@b@c", ""} {
		a := nativeTraefikAnswers(t)
		a.Access.Middlewares = []string{bad}
		if _, err := Render(Input{Answers: a, ContainerUser: "60003:60003"}); err == nil {
			t.Errorf("%q rendered", bad)
		}
	}
}
