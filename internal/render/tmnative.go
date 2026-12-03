package render

import (
	"errors"
	"path/filepath"
	"regexp"

	"gopkg.in/yaml.v3"

	"github.com/chr0nzz/tm-cli/internal/answers"
)

const (
	NativeRouteFile     = "traefik-manager.yml"
	containerSignalDir  = "/signals"
	containerDynamicDir = "/app/config/dynamic"
)

type Routing struct {
	EntryPoint string
	TLS        bool
	Resolver   string
}

var routingNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

func StaticRouting(data []byte) Routing {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return Routing{}
	}
	root := plainNode(&doc)
	var resolvers []string
	if rs := plainNode(mapValue(root, "certificatesResolvers")); rs != nil && rs.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(rs.Content); i += 2 {
			if routingNameRe.MatchString(rs.Content[i].Value) {
				resolvers = append(resolvers, rs.Content[i].Value)
			}
		}
	}
	eps := plainNode(mapValue(root, "entryPoints"))
	if eps == nil || eps.Kind != yaml.MappingNode {
		return Routing{}
	}
	var r, plain Routing
	for i := 0; i+1 < len(eps.Content); i += 2 {
		name := eps.Content[i].Value
		if !routingNameRe.MatchString(name) {
			continue
		}
		tls := mapValue(mapValue(eps.Content[i+1], "http"), "tls")
		if tls == nil && name != "websecure" {
			if plain.EntryPoint == "" || name == "web" {
				plain.EntryPoint = name
			}
			continue
		}
		if r.EntryPoint != "" && name != "websecure" {
			continue
		}
		r = Routing{EntryPoint: name, TLS: true}
		if res := mapValue(tls, "certResolver"); res != nil && routingNameRe.MatchString(res.Value) {
			r.Resolver = res.Value
		}
	}
	if r.EntryPoint == "" {
		return plain
	}
	if r.Resolver == "" && len(resolvers) == 1 {
		r.Resolver = resolvers[0]
	}
	return r
}

type tmNativeView struct {
	Image       string
	User        string
	Volumes     []string
	Env         []string
	HealthCheck string
}

type routeView struct {
	Host        string
	EntryPoint  string
	TLS         bool
	Resolver    string
	URL         string
	Middlewares []string
}

func newRouteView(a *answers.Answers, found Routing) routeView {
	v := routeView{Host: a.Hosts.Manager, URL: "http://" + a.ManagerHostPort(), Middlewares: a.Access.Middlewares}
	switch {
	case found.TLS:
		v.EntryPoint, v.TLS, v.Resolver = found.EntryPoint, true, found.Resolver
		if v.Resolver == "" && a.TLS.Method != answers.TLSNone {
			v.Resolver = answers.CertResolver
		}
	case a.TLS.Method != answers.TLSNone:
		v.EntryPoint, v.TLS, v.Resolver = a.EntryPoint(), true, answers.CertResolver
	case found.EntryPoint != "":
		v.EntryPoint = found.EntryPoint
	default:
		v.EntryPoint = a.EntryPoint()
	}
	return v
}

func SignalDir(a *answers.Answers) string {
	return filepath.Dir(a.Restart.SignalFile)
}

func newTMNativeView(a *answers.Answers, user string) tmNativeView {
	restart := a.UsesRestart()
	v := tmNativeView{
		Image:       answers.ManagerImage + ":" + a.ImageTag(),
		User:        user,
		HealthCheck: "curl -fsS http://" + a.ManagerHostPort() + "/ || exit 1",
	}
	v.Volumes = append(v.Volumes, "./config:/app/config", "./backups:/app/backups")
	single := a.Config.Layout == answers.LayoutSingle
	if single {
		v.Volumes = append(v.Volumes, a.Config.Path+":/app/config/dynamic.yml")
	} else {
		v.Volumes = append(v.Volumes, a.Config.Dir+":"+containerDynamicDir)
	}
	if a.Mounts.AccessLogs {
		v.Volumes = append(v.Volumes, a.Mounts.AccessLogPath+":/app/logs/access.log:ro")
	}
	if a.Mounts.Certs {
		v.Volumes = append(v.Volumes, a.Mounts.AcmePath+":/app/acme.json"+acmeMountMode(a))
	}
	if a.Mounts.StaticConfig {
		mode := ":ro"
		if a.Restart.Method != answers.RestartNone {
			mode = ":rw"
		}
		v.Volumes = append(v.Volumes, a.Mounts.StaticConfigPath+":/app/traefik.yml"+mode)
	}
	if restart {
		v.Volumes = append(v.Volumes, SignalDir(a)+":"+containerSignalDir)
	}
	v.Env = append(v.Env,
		"GUNICORN_BIND="+a.ManagerHostPort(),
		"COOKIE_SECURE="+boolString(a.Hosts.Manager != "" || a.TLS.Method != answers.TLSNone),
		"TRAEFIK_API_URL=http://127.0.0.1:"+a.Network.TraefikAPIPort,
	)
	if !single {
		v.Env = append(v.Env, "CONFIG_DIR="+containerDynamicDir)
	}
	if a.Mounts.StaticConfig {
		v.Env = append(v.Env, "STATIC_CONFIG_PATH=/app/traefik.yml")
	}
	if restart {
		v.Env = append(v.Env,
			"RESTART_METHOD="+a.Restart.Method,
			"SIGNAL_FILE_PATH="+containerSignalDir+"/"+filepath.Base(a.Restart.SignalFile),
		)
	}
	v.Env = append(v.Env, crowdsecEnv(a)...)
	return v
}

func renderTMDockerNative(a *answers.Answers, plan BouncerPlan, in Input) (*Output, error) {
	if in.ContainerUser == "" {
		return nil, errors.New("render: the uid:gid of the traefik-manager user is required for tm-docker with a native Traefik")
	}
	b := &builder{}
	b.dir("config")
	b.dir("backups")
	b.tmpl("docker-compose.yml", 0o644, "compose-tm-native.tmpl", newTMNativeView(a, in.ContainerUser))
	b.env(a)
	if a.Config.Layout == answers.LayoutSingle {
		b.dynamicFile(a.Config.Path, true, dashboardBouncer(a, plan, dashboardView{}))
	}
	if err := answers.ValidateMiddlewares("access.middlewares", a.Access.Middlewares); err != nil {
		return nil, err
	}
	if a.Hosts.Manager != "" && a.Config.Layout == answers.LayoutDirectory {
		b.systemTmpl(filepath.Join(a.Config.Dir, NativeRouteFile), 0o644, "tm-route.yml.tmpl", newRouteView(a, in.Routing))
	}
	if a.UsesRestart() {
		w := restartWatcherView{
			SignalFile:    a.Restart.SignalFile,
			SignalFileArg: SystemdQuote(a.Restart.SignalFile),
			Service:       a.Restart.TraefikService,
			ServiceArg:    SystemdQuote(a.Restart.TraefikService),
		}
		b.render(File{Path: RestartPathUnit, Mode: 0o644, CreateOnly: true, Privileged: true}, "traefik-restart.path.tmpl", w)
		b.render(File{Path: RestartServiceUnit, Mode: 0o644, CreateOnly: true, Privileged: true}, "traefik-restart.service.tmpl", w)
	}
	b.bouncerStatic(plan)
	b.bouncerMiddleware(a, plan)
	return b.result()
}
