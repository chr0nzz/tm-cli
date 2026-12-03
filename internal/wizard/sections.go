package wizard

import (
	"errors"
	"strconv"
	"strings"

	"charm.land/huh/v2"

	"github.com/chr0nzz/tm-cli/internal/answers"
	"github.com/chr0nzz/tm-cli/internal/render"
)

const (
	crowdsecInfo      = "CrowdSec detects intrusions and bans malicious IPs. Visible in the CrowdSec tab in Traefik Manager."
	crowdsecNoBouncer = "tm does not attach the CrowdSec bouncer to Traefik, so decisions are visible but not enforced yet."
	bouncerAsk        = "Install the CrowdSec bouncer plugin for Traefik?"
	bouncerInfo       = "Declares the plugin in traefik.yml and writes a crowdsec middleware. You attach that middleware to your own routers, tm never touches them."

	nativeInstallLabel = "Install on this server (CrowdSec package)"

	layoutInfo = "Single file is simpler. Directory (one .yml per service) is easier at scale."
	mountsInfo = "Expose extra Traefik data to Traefik Manager for richer visibility."
	agentPaths = "Expose extra Traefik data to the agent for richer visibility."

	certRemovalAsk  = "Allow removing certificates from the Certs tab?"
	certRemovalInfo = "Gives write access to acme.json and needs a restart method, because Traefik only reads acme.json at startup."
)

var deploymentOptions = []huh.Option[string]{
	huh.NewOption("External (internet-facing)", answers.DeploymentExternal),
	huh.NewOption("Internal only (LAN / VPN / Tailscale)", answers.DeploymentInternal),
}

var layoutOptions = []huh.Option[string]{
	huh.NewOption("Single file (dynamic.yml)", answers.LayoutSingle),
	huh.NewOption("Directory - one .yml file per service", answers.LayoutDirectory),
}

var dockerRestartOptions = []huh.Option[string]{
	huh.NewOption("Docker socket proxy (recommended - one extra container, no direct socket access)", answers.RestartProxy),
	huh.NewOption("Poison pill (no extra container - adds a healthcheck to Traefik compose)", answers.RestartPoisonPill),
	huh.NewOption("Direct Docker socket (simplest - full Docker access, higher risk)", answers.RestartSocket),
}

var nativeRestartOptions = []huh.Option[string]{
	huh.NewOption("Poison pill (recommended - signal file, no Docker socket needed)", answers.RestartPoisonPill),
	huh.NewOption("Direct Docker socket (requires TM user to have Docker group access)", answers.RestartSocket),
}

var agentRestartOptions = []huh.Option[string]{
	huh.NewOption("None", answers.RestartNone),
	huh.NewOption("Socket proxy (recommended - no direct socket access)", answers.RestartProxy),
	huh.NewOption("Poison pill (signal file, no Docker socket)", answers.RestartPoisonPill),
	huh.NewOption("Direct Docker socket", answers.RestartSocket),
}

func layoutSelect(value *string) *huh.Select[string] {
	return selectOne("Dynamic config layout", value, layoutOptions...).Description(layoutInfo)
}

func (w *wizard) configLayout() error {
	return w.form(layoutSelect(&w.a.Config.Layout))
}

type mount struct {
	ask   string
	path  string
	on    *bool
	value *string
	def   string
}

func (w *wizard) mounts(info string, items []mount) error {
	fields := make([]huh.Field, 0, len(items))
	for _, m := range items {
		fields = append(fields, confirm(m.ask, m.on))
	}
	if err := w.groups(huh.NewGroup(fields...).Description(info)); err != nil {
		return err
	}
	var paths []huh.Field
	for _, m := range items {
		if !*m.on || m.path == "" {
			continue
		}
		*m.value = orDefault(*m.value, m.def)
		paths = append(paths, pathInput(m.path, m.value))
	}
	if len(paths) == 0 {
		return nil
	}
	return w.form(paths...)
}

func (w *wizard) restartMethodDocker(askContainer bool) error {
	a := w.a
	fields := []huh.Field{
		selectOne("How should TM restart Traefik?", &a.Restart.Method, dockerRestartOptions...).
			Description("TM restarts Traefik after static config changes and certificate removals."),
	}
	if askContainer {
		a.Restart.Container = orDefault(a.Restart.Container, "traefik")
		fields = append(fields, containerInput(&a.Restart.Container))
	} else {
		a.Restart.Container = "traefik"
	}
	return w.groups(huh.NewGroup(fields...).Title("Traefik restart"))
}

func (w *wizard) certRemoval(certs bool) error {
	if !certs {
		w.a.Mounts.CertsWritable = false
		return nil
	}
	return w.groups(huh.NewGroup(confirm(certRemovalAsk, &w.a.Mounts.CertsWritable)).Description(certRemovalInfo))
}

func (w *wizard) fullGeneral() error {
	return w.form(pathInput("Install directory", &w.a.Dir))
}

func (w *wizard) fullDeployment() error {
	return w.form(selectOne("Where will this be accessed from?", &w.a.Deployment, deploymentOptions...).
		Description("Internal = LAN / VPN / Tailscale only.  External = reachable from the internet."))
}

func (w *wizard) fullDomain() error {
	a := w.a
	old := a.Domain
	if err := w.form(requiredInput("Your domain (e.g. example.com)", &a.Domain, "a domain is required")); err != nil {
		return err
	}
	if a.Hosts.Dashboard == "" || (old != "" && a.Hosts.Dashboard == "traefik."+old) {
		a.Hosts.Dashboard = "traefik." + a.Domain
	}
	if a.Hosts.Manager == "" || (old != "" && a.Hosts.Manager == "manager."+old) {
		a.Hosts.Manager = "manager." + a.Domain
	}
	return w.form(
		requiredInput("Traefik dashboard subdomain", &a.Hosts.Dashboard, "a hostname is required"),
		requiredInput("Traefik Manager subdomain", &a.Hosts.Manager, "a hostname is required"),
		confirm("Enable Traefik API dashboard UI?", &a.Dashboard),
	)
}

func (w *wizard) fullTLS() error {
	return w.tls()
}

func (w *wizard) fullMounts() error {
	a := w.a
	err := w.mounts(mountsInfo, []mount{
		{ask: "Mount access logs?", on: &a.Mounts.AccessLogs},
		{ask: "Mount SSL certs (acme.json)?", on: &a.Mounts.Certs},
		{ask: "Mount Traefik static config (traefik.yml)?", on: &a.Mounts.StaticConfig},
	})
	if err != nil {
		return err
	}
	if err := w.certRemoval(a.Mounts.Certs); err != nil {
		return err
	}
	if !a.UsesRestart() {
		a.Restart.Method = answers.RestartNone
		return nil
	}
	return w.restartMethodDocker(false)
}

func alertLimitInput(a *answers.Answers) *huh.Input {
	return input("Alert limit (empty keeps the default of 500)", &a.CrowdSec.AlertLimit).
		Description("How many alerts the CrowdSec tab fetches from the LAPI, 0 to 100000.").
		Validate(func(v string) error {
			v = strings.TrimSpace(v)
			if v == "" {
				return nil
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 100000 {
				return errors.New("a number from 0 to 100000, or empty for the default")
			}
			return nil
		})
}

func (w *wizard) crowdSecManager(installLabel string, askLogPath bool, check func(string) error) error {
	a := w.a
	add := a.CrowdSec.Mode != answers.CrowdSecNone
	err := w.groups(huh.NewGroup(confirm("Add CrowdSec?", &add)).Description(crowdsecInfo))
	if err != nil {
		return err
	}
	if !add {
		a.CrowdSec.Mode = answers.CrowdSecNone
		return nil
	}
	err = w.form(selectOne("CrowdSec setup", &a.CrowdSec.Mode,
		huh.NewOption(installLabel, answers.CrowdSecInstall),
		huh.NewOption("Connect to existing instance", answers.CrowdSecConnect),
	))
	if err != nil {
		return err
	}
	if a.CrowdSec.Mode == answers.CrowdSecConnect {
		if err := w.crowdsecConnectManager(a.Mode.CrowdSecLAPIURL(), check); err != nil {
			return err
		}
		return w.bouncerPlugin()
	}
	if askLogPath {
		a.Mounts.AccessLogPath = orDefault(a.Mounts.AccessLogPath, answers.DefaultAccessLogPath)
		if err := w.form(pathInput("Path to the Traefik access log", &a.Mounts.AccessLogPath)); err != nil {
			return err
		}
	}
	if !a.Mounts.AccessLogs {
		w.u.Warn("CrowdSec reads Traefik access logs - enabling access log mount.")
		a.Mounts.AccessLogs = true
	}
	if err := w.form(alertLimitInput(a)); err != nil {
		return err
	}
	return w.bouncerPlugin()
}

func (w *wizard) bouncerPlugin() error {
	a := w.a
	if !a.BouncerPluginAvailable() {
		a.CrowdSec.BouncerPlugin = false
		w.u.Info(crowdsecNoBouncer)
		return nil
	}
	if err := w.groups(huh.NewGroup(confirm(bouncerAsk, &a.CrowdSec.BouncerPlugin)).Description(bouncerInfo)); err != nil {
		return err
	}
	if a.CrowdSec.BouncerPlugin {
		w.u.Info("nothing is blocked until you add " + render.BouncerRef + " to a router's middlewares.")
		return nil
	}
	w.u.Info(crowdsecNoBouncer)
	return nil
}

func (w *wizard) fullCrowdSec() error {
	return w.crowdSecManager("Install as part of this stack", false, nil)
}

func (w *wizard) tmdCrowdSec() error {
	return w.crowdSecManager("Install alongside Traefik Manager (container)", true, nil)
}

func (w *wizard) tmnCrowdSec() error {
	return w.crowdSecManager(nativeInstallLabel, true, nil)
}

func (w *wizard) crowdsecConnectManager(defaultLAPI string, check func(string) error) error {
	a := w.a
	a.CrowdSec.LAPIURL = orDefault(a.CrowdSec.LAPIURL, defaultLAPI)
	if check == nil {
		check = nonEmpty("a lapi url is required")
	}
	err := w.form(
		checkedInput("CrowdSec LAPI URL", &a.CrowdSec.LAPIURL, check),
		w.secret(answers.SecretCrowdSecAPIKey, "CrowdSec API key (bouncer, for decisions)", "a crowdsec api key is required"),
		input("CrowdSec machine ID (optional, for alerts)", &a.CrowdSec.MachineID).
			Description("Machine credentials are needed to view alerts and unban (the bouncer key cannot). Create one with: cscli machines add traefik-manager --auto"),
		alertLimitInput(a),
	)
	if err != nil {
		return err
	}
	if a.CrowdSec.MachineID == "" {
		return nil
	}
	return w.form(w.secret(answers.SecretCrowdSecMachinePassword, "CrowdSec machine password", "a machine password is required when a machine id is set"))
}

func (w *wizard) fullNetwork() error {
	a := w.a
	return w.form(
		requiredInput("Docker network name", &a.Network.Name, "a network name is required"),
		portInput("Traefik internal API port", &a.Network.TraefikAPIPort),
	)
}

func (w *wizard) fnoGeneral() error {
	a := w.a
	return w.form(
		pathInput("Install directory", &a.Native.InstallDir),
		pathInput("Data directory", &a.Native.DataDir),
		portInput("Traefik Manager port", &a.Native.Port),
		portInput("Traefik internal API port", &a.Network.TraefikAPIPort),
	)
}

func (w *wizard) fnoDomain() error {
	a := w.a
	old := a.Domain
	domain := input("Your domain (e.g. example.com)", &a.Domain).
		Description("Used for the Traefik dashboard route. Leave empty to skip it.")
	if a.TLS.Method != answers.TLSNone {
		domain = requiredInput("Your domain (e.g. example.com)", &a.Domain, "a domain is required")
	}
	if err := w.form(domain); err != nil {
		return err
	}
	if a.Domain == "" {
		a.Hosts.Dashboard = ""
		return w.form(confirm("Enable Traefik API dashboard UI?", &a.Dashboard))
	}
	if a.Hosts.Dashboard == "" || (old != "" && a.Hosts.Dashboard == "traefik."+old) {
		a.Hosts.Dashboard = "traefik." + a.Domain
	}
	return w.form(
		requiredInput("Traefik dashboard subdomain", &a.Hosts.Dashboard, "a hostname is required"),
		confirm("Enable Traefik API dashboard UI?", &a.Dashboard),
	)
}

func (w *wizard) fnoMounts() error {
	err := w.groups(huh.NewGroup(confirm("Enable the static config editor (traefik.yml)?", &w.a.Mounts.StaticConfig)).
		Description("Lets Traefik Manager edit " + answers.DefaultStaticConfigPath + " and restart Traefik after saving."))
	if err != nil {
		return err
	}
	return w.certRemoval(w.a.TLS.Method != answers.TLSNone)
}

func (w *wizard) fnoCrowdSec() error {
	a := w.a
	err := w.crowdSecManager(nativeInstallLabel, false, func(s string) error {
		s = strings.TrimSpace(s)
		if s == "" {
			return errors.New("a lapi url is required")
		}
		for _, local := range []string{"http://127.0.0.1:", "http://localhost:"} {
			if strings.TrimRight(s, "/") == local+a.Network.TraefikAPIPort {
				return errors.New("port " + a.Network.TraefikAPIPort + " is the Traefik API port on this install, use the port your LAPI listens on")
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if a.CrowdSec.Mode != answers.CrowdSecInstall || a.Network.TraefikAPIPort != answers.NativeLAPIPort {
		return nil
	}
	w.u.Warn("CrowdSec listens on 127.0.0.1:" + answers.NativeLAPIPort + ", which is this install's Traefik API port.")
	return w.form(checkedInput("Traefik internal API port", &a.Network.TraefikAPIPort, freeOfLAPI))
}

func freeOfLAPI(s string) error {
	if err := validPort(s); err != nil {
		return err
	}
	if strings.TrimSpace(s) == answers.NativeLAPIPort {
		return errors.New("port " + answers.NativeLAPIPort + " is taken by the CrowdSec LAPI, choose another")
	}
	return nil
}

func (w *wizard) tmdGeneral() error {
	return w.form(pathInput("Install directory", &w.a.Dir))
}

func (w *wizard) tmdNetwork() error {
	a := w.a
	err := w.groups(huh.NewGroup(selectOne("How is Traefik running on this server?", &a.Restart.TraefikSystemd,
		huh.NewOption("Docker", false),
		huh.NewOption("Linux service (systemd)", true),
	)).Description("With a Linux service Traefik, Traefik Manager uses the host network and listens on 127.0.0.1 only."))
	if err != nil {
		return err
	}
	if a.Restart.TraefikSystemd {
		a.Network.External = false
		return w.form(portInput("Traefik API port on 127.0.0.1", &a.Network.TraefikAPIPort))
	}
	if err := w.form(confirm("Connect to an existing Traefik Docker network?", &a.Network.External)); err != nil {
		return err
	}
	if a.Network.External {
		if a.Network.Name == "" || a.Network.Name == answers.DefaultTMNetwork {
			a.Network.Name = answers.DefaultNetwork
		}
		return w.form(requiredInput("Traefik network name", &a.Network.Name, "a network name is required"))
	}
	if a.Network.Name == "" || a.Network.Name == answers.DefaultNetwork {
		a.Network.Name = answers.DefaultTMNetwork
	}
	return w.form(requiredInput("Docker network name", &a.Network.Name, "a network name is required"))
}

func (w *wizard) tmdAccess() error {
	a := w.a
	if a.Restart.TraefikSystemd {
		a.Access.ViaTraefik = false
		a.Access.Port = orDefault(a.Access.Port, "5000")
		middlewares := strings.Join(a.Access.Middlewares, ", ")
		err := w.form(
			portInput("Port on 127.0.0.1", &a.Access.Port),
			input("Traefik Manager domain (optional, adds a Traefik route)", &a.Hosts.Manager),
			middlewaresInput(&middlewares),
		)
		if err != nil {
			return err
		}
		a.Access.Middlewares = nil
		if a.Hosts.Manager != "" {
			a.Access.Middlewares = answers.ParseMiddlewares(middlewares)
		}
		return nil
	}
	a.Access.Middlewares = nil
	if err := w.form(confirm("Expose via Traefik labels (requires Traefik on same network)?", &a.Access.ViaTraefik)); err != nil {
		return err
	}
	if !a.Access.ViaTraefik {
		a.Access.Port = orDefault(a.Access.Port, "5000")
		a.TLS = answers.TLS{Method: answers.TLSNone}
		return w.form(portInput("Port to expose on host", &a.Access.Port))
	}
	err := w.form(requiredInput("Traefik Manager domain (e.g. manager.example.com)", &a.Hosts.Manager, "a domain is required for Traefik labels"))
	if err != nil {
		return err
	}
	return w.tlsExisting()
}

func (w *wizard) tmdConfig() error {
	a := w.a
	if err := w.configLayout(); err != nil {
		return err
	}
	if !a.Restart.TraefikSystemd {
		return nil
	}
	if a.Config.Layout == answers.LayoutSingle {
		a.Config.Path = orDefault(a.Config.Path, answers.NativeDynamicPath)
		return w.form(pathInput("Path to Traefik dynamic config file", &a.Config.Path))
	}
	if a.Config.Dir == "" || a.Config.Dir == "/etc/traefik/conf.d" {
		a.Config.Dir = answers.NativeTraefikDynamicDir
	}
	return w.form(pathInput("Path to Traefik dynamic config directory", &a.Config.Dir))
}

func (w *wizard) tmdMounts() error {
	a := w.a
	err := w.mounts(mountsInfo, []mount{
		{ask: "Mount access logs?", path: "Path to Traefik access log", on: &a.Mounts.AccessLogs, value: &a.Mounts.AccessLogPath, def: answers.DefaultAccessLogPath},
		{ask: "Mount SSL certs (acme.json)?", path: "Path to acme.json", on: &a.Mounts.Certs, value: &a.Mounts.AcmePath, def: answers.DefaultAcmePath},
		{ask: "Mount Traefik static config (traefik.yml)?", path: "Path to traefik.yml", on: &a.Mounts.StaticConfig, value: &a.Mounts.StaticConfigPath, def: answers.DefaultStaticConfigPath},
	})
	if err != nil {
		return err
	}
	if err := w.certRemoval(a.Mounts.Certs); err != nil {
		return err
	}
	if !a.UsesRestart() {
		a.Restart.Method = answers.RestartNone
		return nil
	}
	if a.Restart.TraefikSystemd {
		a.Restart.Method = answers.RestartPoisonPill
		a.Restart.TraefikService = orDefault(a.Restart.TraefikService, "traefik")
		if a.Restart.SignalFile == "" || a.Restart.SignalFile == answers.DefaultSignalFile {
			a.Restart.SignalFile = answers.DefaultNativeSignalFile
		}
		return w.form(
			requiredInput("Traefik service name", &a.Restart.TraefikService, "a service name is required"),
			pathInput("Signal file path", &a.Restart.SignalFile),
		)
	}
	return w.restartMethodDocker(true)
}

func (w *wizard) tmnGeneral() error {
	a := w.a
	return w.form(
		pathInput("Install directory", &a.Native.InstallDir),
		pathInput("Data directory", &a.Native.DataDir),
		portInput("Port", &a.Native.Port),
	)
}

func (w *wizard) tmnUser() error {
	return w.form(confirm("Create a dedicated system user (traefik-manager)?", &w.a.Native.ServiceUser))
}

func (w *wizard) tmnConfig() error {
	a := w.a
	if err := w.configLayout(); err != nil {
		return err
	}
	if a.Config.Layout == answers.LayoutSingle {
		a.Config.Path = orDefault(a.Config.Path, "/etc/traefik/dynamic.yml")
		return w.form(pathInput("Path to Traefik dynamic config file", &a.Config.Path))
	}
	a.Config.Dir = orDefault(a.Config.Dir, "/etc/traefik/conf.d")
	return w.form(pathInput("Path to Traefik dynamic config directory", &a.Config.Dir))
}

func (w *wizard) tmnMounts() error {
	a := w.a
	err := w.mounts(mountsInfo, []mount{
		{ask: "Mount SSL certs (acme.json)?", path: "Path to acme.json", on: &a.Mounts.Certs, value: &a.Mounts.AcmePath, def: answers.DefaultAcmePath},
		{ask: "Mount access logs?", path: "Path to Traefik access log", on: &a.Mounts.AccessLogs, value: &a.Mounts.AccessLogPath, def: answers.DefaultAccessLogPath},
		{ask: "Mount Traefik static config (traefik.yml)?", path: "Path to traefik.yml", on: &a.Mounts.StaticConfig, value: &a.Mounts.StaticConfigPath, def: answers.DefaultStaticConfigPath},
	})
	if err != nil {
		return err
	}
	if !a.Mounts.StaticConfig {
		a.Restart.Method = answers.RestartNone
		a.Restart.TraefikSystemd = false
		return nil
	}
	return w.restartMethodNative()
}

func (w *wizard) restartMethodNative() error {
	a := w.a
	err := w.groups(huh.NewGroup(selectOne("How is Traefik running on this server?", &a.Restart.TraefikSystemd,
		huh.NewOption("Docker", false),
		huh.NewOption("Linux service (systemd)", true),
	)).Title("Static Config Editor"))
	if err != nil {
		return err
	}
	if a.Restart.TraefikSystemd {
		a.Restart.Method = answers.RestartPoisonPill
		a.Restart.TraefikService = orDefault(a.Restart.TraefikService, "traefik")
		a.Restart.SignalFile = orDefault(a.Restart.SignalFile, answers.DefaultNativeSignalFile)
		return w.form(
			requiredInput("Traefik service name", &a.Restart.TraefikService, "a service name is required"),
			pathInput("Signal file path", &a.Restart.SignalFile),
		)
	}
	err = w.form(selectOne("Restart method", &a.Restart.Method, nativeRestartOptions...).
		Description("Choose how TM should restart Traefik after saving static config changes."))
	if err != nil {
		return err
	}
	if a.Restart.Method == answers.RestartSocket {
		a.Restart.Container = orDefault(a.Restart.Container, "traefik")
		return w.form(containerInput(&a.Restart.Container))
	}
	a.Restart.SignalFile = orDefault(a.Restart.SignalFile, answers.DefaultNativeSignalFile)
	return w.form(pathInput("Signal file path", &a.Restart.SignalFile))
}

func (w *wizard) agentAPIKey() error {
	return w.groups(huh.NewGroup(w.secret(answers.SecretTMAAPIKey, "API key (TMA_API_KEY)", "api key is required")).
		Description("Generate this in TM Settings -> Agents before running the installer."))
}

func (w *wizard) agentTraefik() error {
	a := w.a
	fields := []huh.Field{
		checkedInput("Traefik API URL", &a.Agent.TraefikURL, validURL),
		pathInput("Dynamic config path", &a.Agent.ConfigPath),
	}
	if a.Mode == answers.ModeAgentBinary {
		fields = append(fields, portInput("Agent port", &a.Agent.Port))
	}
	if err := w.form(fields...); err != nil {
		return err
	}
	fields = nil
	if strings.HasPrefix(a.Agent.TraefikURL, "https://") {
		fields = append(fields, confirm("Skip TLS verification? (needed for self-signed / Cloudflare Origin certs)", &a.Agent.InsecureTLS))
	} else {
		a.Agent.InsecureTLS = false
	}
	fields = append(fields,
		confirm("Is the Traefik API behind basic auth (username / password)?", &a.Agent.BasicAuth),
		confirm("Mount static config (traefik.yml)?", &a.Mounts.StaticConfig),
	)
	if err := w.form(fields...); err != nil {
		return err
	}
	fields = nil
	if a.Agent.BasicAuth {
		fields = append(fields,
			requiredInput("Traefik API username", &a.Agent.BasicAuthUser, "a username is required"),
			w.secret(answers.SecretTraefikAPIPassword, "Traefik API password", ""),
		)
	} else {
		a.Agent.BasicAuthUser = ""
	}
	if a.Mounts.StaticConfig {
		a.Mounts.StaticConfigPath = orDefault(a.Mounts.StaticConfigPath, answers.DefaultStaticConfigPath)
		fields = append(fields, pathInput("Static config path", &a.Mounts.StaticConfigPath))
	}
	if len(fields) == 0 {
		return nil
	}
	return w.form(fields...)
}

func (w *wizard) agentTraefikInstall() error {
	a := w.a
	err := w.groups(huh.NewGroup(
		selectOne("Where will this be accessed from?", &a.Deployment, deploymentOptions...),
		confirm("Enable Traefik dashboard?", &a.Dashboard),
	).Description("Traefik will be deployed on the same server alongside the agent."))
	if err != nil {
		return err
	}
	if a.Dashboard {
		if err := w.form(input("Dashboard hostname (e.g. traefik.example.com)", &a.Hosts.Dashboard)); err != nil {
			return err
		}
	} else {
		a.Hosts.Dashboard = ""
	}
	w.u.Section("TLS / Certificates")
	if err := w.tls(); err != nil {
		return err
	}
	w.u.Section("Dynamic Config")
	err = w.form(
		layoutSelect(&a.Config.Layout),
		requiredInput("Docker network name", &a.Network.Name, "a network name is required"),
		portInput("Traefik internal API port", &a.Network.TraefikAPIPort),
	)
	if err != nil {
		return err
	}
	w.u.Section("Agent access")
	err = w.groups(huh.NewGroup(confirm("Expose agent via Traefik label (recommended for HTTPS)?", &a.Access.ViaTraefik)).
		Description("The agent port is always bound. A Traefik label adds a hostname + TLS route on top."))
	if err != nil {
		return err
	}
	if !a.Access.ViaTraefik {
		a.Hosts.Agent = ""
		return nil
	}
	return w.form(input("Agent hostname (e.g. agent.example.com)", &a.Hosts.Agent))
}

func (w *wizard) agentPaths() error {
	a := w.a
	info := agentPaths
	var items []mount
	if a.Mode == answers.ModeAgentDockerTraefik {
		info += " Access logs and acme.json are always mounted for this install."
	} else {
		items = append(items,
			mount{ask: "Mount ACME / certs (acme.json)?", path: "ACME path", on: &a.Mounts.Certs, value: &a.Mounts.AcmePath, def: answers.DefaultAcmePath},
			mount{ask: "Mount access logs?", path: "Access log path", on: &a.Mounts.AccessLogs, value: &a.Mounts.AccessLogPath, def: answers.DefaultAccessLogPath},
		)
	}
	items = append(items, mount{ask: "Mount plugins directory?", path: "Plugins dir", on: &a.Mounts.Plugins, value: &a.Mounts.PluginsDir, def: answers.DefaultPluginsDir})
	if err := w.mounts(info, items); err != nil {
		return err
	}
	certs := a.Mounts.Certs
	if a.Mode == answers.ModeAgentDockerTraefik {
		certs = a.TLS.Method != answers.TLSNone
	}
	return w.certRemoval(certs)
}

func (w *wizard) agentRestart() error {
	a := w.a
	options := agentRestartOptions
	if a.Mounts.CertsWritable {
		options = options[1:]
		if a.Restart.Method == answers.RestartNone {
			a.Restart.Method = answers.RestartProxy
		}
	}
	err := w.groups(huh.NewGroup(selectOne("Restart method", &a.Restart.Method, options...)).
		Description("Allows the agent to restart Traefik after static config changes and certificate removals."))
	if err != nil {
		return err
	}
	a.Restart.Container = orDefault(a.Restart.Container, "traefik")
	switch a.Restart.Method {
	case answers.RestartProxy:
		a.Restart.DockerHost = orDefault(a.Restart.DockerHost, answers.DefaultSocketProxyHost)
		return w.form(
			requiredInput("Docker host", &a.Restart.DockerHost, "a docker host is required"),
			containerInput(&a.Restart.Container),
		)
	case answers.RestartPoisonPill:
		a.Restart.SignalFile = orDefault(a.Restart.SignalFile, answers.DefaultSignalFile)
		return w.form(pathInput("Signal file path", &a.Restart.SignalFile))
	case answers.RestartSocket:
		return w.form(containerInput(&a.Restart.Container))
	}
	return nil
}

func (w *wizard) agentCrowdSec() error {
	a := w.a
	installLabel := "Install alongside agent"
	if a.Mode == answers.ModeAgentBinary {
		installLabel = nativeInstallLabel
	}
	opts := []huh.Option[string]{
		huh.NewOption("None", answers.CrowdSecNone),
		huh.NewOption(installLabel, answers.CrowdSecInstall),
		huh.NewOption("Connect to existing instance", answers.CrowdSecConnect),
	}
	if err := w.form(selectOne("CrowdSec integration", &a.CrowdSec.Mode, opts...)); err != nil {
		return err
	}
	switch a.CrowdSec.Mode {
	case answers.CrowdSecInstall:
		a.CrowdSec.LAPIURL = a.Mode.CrowdSecLAPIURL()
		if !a.Mounts.AccessLogs {
			w.u.Warn("CrowdSec reads Traefik access logs - enabling access log mount.")
			a.Mounts.AccessLogs = true
			a.Mounts.AccessLogPath = orDefault(a.Mounts.AccessLogPath, answers.DefaultAccessLogPath)
			if err := w.form(pathInput("Access log path", &a.Mounts.AccessLogPath)); err != nil {
				return err
			}
		}
		if err := w.form(alertLimitInput(a)); err != nil {
			return err
		}
		return w.bouncerPlugin()
	case answers.CrowdSecConnect:
		a.CrowdSec.LAPIURL = orDefault(a.CrowdSec.LAPIURL, a.Mode.CrowdSecLAPIURL())
		err := w.form(
			requiredInput("LAPI URL", &a.CrowdSec.LAPIURL, "a lapi url is required"),
			w.secret(answers.SecretCrowdSecAPIKey, "API key", "a crowdsec api key is required"),
			alertLimitInput(a),
		)
		if err != nil {
			return err
		}
		return w.bouncerPlugin()
	}
	a.CrowdSec.BouncerPlugin = false
	return nil
}

func (w *wizard) agentGit() error {
	a := w.a
	if err := w.form(confirm("Enable git backup?", &a.Agent.Git.Enabled)); err != nil {
		return err
	}
	if !a.Agent.Git.Enabled {
		return nil
	}
	a.Agent.Git.Branch = orDefault(a.Agent.Git.Branch, "main")
	return w.form(
		requiredInput("Repository URL", &a.Agent.Git.Repo, "a repository url is required"),
		requiredInput("Branch", &a.Agent.Git.Branch, "a branch is required"),
		input("Username", &a.Agent.Git.User),
		w.secret(answers.SecretGitBackupToken, "Access token", ""),
		confirm("Auto-push on config change?", &a.Agent.Git.AutoPush),
	)
}

func (w *wizard) agentLocation() error {
	a := w.a
	return w.form(
		pathInput("Install directory", &a.Dir),
		portInput("Agent port", &a.Agent.Port),
	)
}
