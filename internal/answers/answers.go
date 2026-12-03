package answers

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

type Mode string

const (
	ModeFull               Mode = "full"
	ModeFullNative         Mode = "full-native"
	ModeTMDocker           Mode = "tm-docker"
	ModeTMNative           Mode = "tm-native"
	ModeAgentDocker        Mode = "agent-docker"
	ModeAgentDockerTraefik Mode = "agent-docker-traefik"
	ModeAgentBinary        Mode = "agent-binary"
)

var Modes = []Mode{ModeFull, ModeFullNative, ModeTMDocker, ModeTMNative, ModeAgentDocker, ModeAgentDockerTraefik, ModeAgentBinary}

func (m Mode) Valid() bool {
	for _, k := range Modes {
		if k == m {
			return true
		}
	}
	return false
}

func (m Mode) IsDocker() bool {
	return m == ModeFull || m == ModeTMDocker || m == ModeAgentDocker || m == ModeAgentDockerTraefik
}

func (m Mode) IsAgent() bool {
	return m == ModeAgentDocker || m == ModeAgentDockerTraefik || m == ModeAgentBinary
}

func (m Mode) IsSystemd() bool {
	return m == ModeFullNative || m == ModeTMNative || m == ModeAgentBinary
}

func (m Mode) HasTraefik() bool {
	return m == ModeFull || m == ModeFullNative || m == ModeAgentDockerTraefik
}

func (m Mode) CrowdSecLAPIURL() string {
	if m.IsSystemd() {
		return NativeLAPIURL
	}
	return DefaultLAPIURL
}

func (a *Answers) NativeLAPIPort() string {
	if a.CrowdSec.LAPIPort != "" {
		return a.CrowdSec.LAPIPort
	}
	return NativeLAPIPort
}

func (a *Answers) NativeLAPIURL() string {
	return "http://127.0.0.1:" + a.NativeLAPIPort()
}

func (m Mode) Label() string {
	switch m {
	case ModeFull:
		return "Traefik + Traefik Manager (full stack)"
	case ModeFullNative:
		return "Traefik + Traefik Manager (Linux services)"
	case ModeTMDocker:
		return "Traefik Manager only (Docker)"
	case ModeTMNative:
		return "Traefik Manager only (Linux service)"
	case ModeAgentDocker:
		return "Agent (Docker, alongside existing Traefik)"
	case ModeAgentDockerTraefik:
		return "Agent + Traefik (Docker)"
	case ModeAgentBinary:
		return "Agent binary (systemd service, no Docker)"
	}
	return string(m)
}

const (
	DeploymentExternal = "external"
	DeploymentInternal = "internal"

	TLSNone = "none"
	TLSHTTP = "http"
	TLSDNS  = "dns"

	LayoutSingle    = "single"
	LayoutDirectory = "directory"

	RestartNone       = "none"
	RestartProxy      = "proxy"
	RestartPoisonPill = "poison-pill"
	RestartSocket     = "socket"

	CrowdSecNone    = "none"
	CrowdSecInstall = "install"
	CrowdSecConnect = "connect"

	CertResolver     = "letsencrypt"
	DNSProviderOther = "other"

	ChannelStable = "stable"
	ChannelBeta   = "beta"

	ManagerImage = "ghcr.io/chr0nzz/traefik-manager"
	AgentImage   = "ghcr.io/chr0nzz/traefik-manager-agent"
)

type Hosts struct {
	Dashboard string `yaml:"dashboard,omitempty"`
	Manager   string `yaml:"manager,omitempty"`
	Agent     string `yaml:"agent,omitempty"`
}

type TLS struct {
	Method       string            `yaml:"method"`
	Provider     string            `yaml:"provider,omitempty"`
	LegoProvider string            `yaml:"lego_provider,omitempty"`
	Email        string            `yaml:"email,omitempty"`
	Vars         map[string]string `yaml:"vars,omitempty"`
	SecretVars   []string          `yaml:"secret_vars,omitempty"`
	HTTP3        bool              `yaml:"http3,omitempty"`
}

func (t TLS) ProviderID() string {
	if t.Provider == DNSProviderOther {
		return t.LegoProvider
	}
	return t.Provider
}

type Config struct {
	Layout string `yaml:"layout"`
	Path   string `yaml:"path,omitempty"`
	Dir    string `yaml:"dir,omitempty"`
}

type Mounts struct {
	AccessLogs       bool   `yaml:"access_logs"`
	AccessLogPath    string `yaml:"access_log_path,omitempty"`
	Certs            bool   `yaml:"certs"`
	AcmePath         string `yaml:"acme_path,omitempty"`
	CertsWritable    bool   `yaml:"certs_writable,omitempty"`
	StaticConfig     bool   `yaml:"static_config"`
	StaticConfigPath string `yaml:"static_config_path,omitempty"`
	Plugins          bool   `yaml:"plugins"`
	PluginsDir       string `yaml:"plugins_dir,omitempty"`
}

type Restart struct {
	Method         string `yaml:"method"`
	Container      string `yaml:"container,omitempty"`
	TraefikSystemd bool   `yaml:"traefik_systemd"`
	TraefikService string `yaml:"traefik_service,omitempty"`
	SignalFile     string `yaml:"signal_file,omitempty"`
	DockerHost     string `yaml:"docker_host,omitempty"`
}

type CrowdSec struct {
	Mode          string `yaml:"mode"`
	LAPIURL       string `yaml:"lapi_url,omitempty"`
	MachineID     string `yaml:"machine_id,omitempty"`
	AlertLimit    string `yaml:"alert_limit,omitempty"`
	LAPIPort      string `yaml:"lapi_port,omitempty"`
	BouncerPlugin bool   `yaml:"bouncer_plugin,omitempty"`
}

type Network struct {
	Name           string `yaml:"name,omitempty"`
	External       bool   `yaml:"external"`
	TraefikAPIPort string `yaml:"traefik_api_port,omitempty"`
}

type Access struct {
	ViaTraefik  bool     `yaml:"via_traefik"`
	Port        string   `yaml:"port,omitempty"`
	Middlewares []string `yaml:"middlewares,omitempty"`
}

type Native struct {
	InstallDir  string `yaml:"install_dir,omitempty"`
	DataDir     string `yaml:"data_dir,omitempty"`
	Port        string `yaml:"port,omitempty"`
	ServiceUser bool   `yaml:"service_user"`
}

type Git struct {
	Enabled  bool   `yaml:"enabled"`
	Repo     string `yaml:"repo,omitempty"`
	Branch   string `yaml:"branch,omitempty"`
	User     string `yaml:"user,omitempty"`
	AutoPush bool   `yaml:"auto_push"`
}

type Agent struct {
	TraefikURL    string `yaml:"traefik_url,omitempty"`
	InsecureTLS   bool   `yaml:"insecure_tls"`
	BasicAuth     bool   `yaml:"basic_auth"`
	BasicAuthUser string `yaml:"basic_auth_user,omitempty"`
	ConfigPath    string `yaml:"config_path,omitempty"`
	Port          string `yaml:"port,omitempty"`
	Git           Git    `yaml:"git"`
}

type Answers struct {
	Mode       Mode              `yaml:"mode"`
	Channel    string            `yaml:"channel,omitempty"`
	Images     Images            `yaml:"images,omitempty"`
	Dir        string            `yaml:"dir,omitempty"`
	Deployment string            `yaml:"deployment,omitempty"`
	Domain     string            `yaml:"domain,omitempty"`
	Hosts      Hosts             `yaml:"hosts"`
	Dashboard  bool              `yaml:"dashboard"`
	TLS        TLS               `yaml:"tls"`
	Config     Config            `yaml:"config"`
	Mounts     Mounts            `yaml:"mounts"`
	Restart    Restart           `yaml:"restart"`
	CrowdSec   CrowdSec          `yaml:"crowdsec"`
	Network    Network           `yaml:"network"`
	Access     Access            `yaml:"access"`
	Native     Native            `yaml:"native"`
	Agent      Agent             `yaml:"agent"`
	Secrets    map[string]string `yaml:"secrets,omitempty"`
}

const (
	DefaultAccessLogPath    = "/var/log/traefik/access.log"
	DefaultAcmePath         = "/etc/traefik/acme.json"
	DefaultStaticConfigPath = "/etc/traefik/traefik.yml"
	DefaultPluginsDir       = "/etc/traefik/plugins"
	DefaultNetwork          = "traefik-net"
	DefaultTMNetwork        = "traefik-manager-net"
	DefaultLAPIURL          = "http://crowdsec:8080"
	DefaultSignalFile       = "/signals/restart.sig"
	DefaultNativeSignalFile = "/var/lib/traefik-manager/signals/restart.sig"
	DefaultSocketProxyHost  = "tcp://socket-proxy:2375"
	AgentBinaryPath         = "/usr/local/bin/tma"
	AgentConfigPathTraefik  = "/etc/traefik/config"
	TraefikBinaryPath       = "/usr/local/bin/traefik"
	NativeTraefikConfigDir  = "/etc/traefik"
	NativeTraefikDynamicDir = "/etc/traefik/dynamic"
	NativeTraefikStateDir   = "/var/lib/traefik"
	NativeTraefikLogDir     = "/var/log/traefik"
	NativeAcmePath          = "/var/lib/traefik/acme.json"
	NativeDynamicPath       = "/etc/traefik/dynamic/dynamic.yml"
	NativeLAPIURL           = "http://127.0.0.1:8080"
	NativeLAPIPort          = "8080"
	CrowdSecMachineID       = "traefik-manager"
)

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return "/root"
	}
	return h
}

func Defaults(mode Mode) *Answers {
	a := &Answers{
		Mode:       mode,
		Channel:    ChannelStable,
		Deployment: DeploymentExternal,
		Dashboard:  true,
		TLS:        TLS{Method: TLSHTTP},
		Config:     Config{Layout: LayoutSingle, Path: "/etc/traefik/dynamic.yml", Dir: "/etc/traefik/conf.d"},
		Mounts: Mounts{
			AccessLogs:       true,
			AccessLogPath:    DefaultAccessLogPath,
			Certs:            true,
			AcmePath:         DefaultAcmePath,
			StaticConfigPath: DefaultStaticConfigPath,
			PluginsDir:       DefaultPluginsDir,
		},
		Restart:  Restart{Method: RestartNone, Container: "traefik", TraefikService: "traefik", SignalFile: DefaultSignalFile, DockerHost: DefaultSocketProxyHost},
		CrowdSec: CrowdSec{Mode: CrowdSecNone, LAPIURL: DefaultLAPIURL},
		Network:  Network{Name: DefaultNetwork, TraefikAPIPort: "8080"},
		Access:   Access{ViaTraefik: true, Port: "5000"},
		Native:   Native{InstallDir: "/opt/traefik-manager", DataDir: "/var/lib/traefik-manager", Port: "5000", ServiceUser: true},
		Agent: Agent{
			TraefikURL: "http://traefik:8080",
			ConfigPath: "/app/config",
			Port:       "8090",
			Git:        Git{Branch: "main", AutoPush: true},
		},
	}
	switch mode {
	case ModeFull:
		a.Dir = filepath.Join(homeDir(), "traefik-stack")
	case ModeFullNative:
		a.Config.Path = NativeDynamicPath
		a.Config.Dir = NativeTraefikDynamicDir
		a.Mounts.AcmePath = NativeAcmePath
		a.Restart.SignalFile = DefaultNativeSignalFile
		a.CrowdSec.LAPIURL = a.NativeLAPIURL()
	case ModeTMDocker:
		a.Dir = filepath.Join(homeDir(), "traefik-manager")
		a.Network.External = true
	case ModeTMNative:
		a.Restart.SignalFile = DefaultNativeSignalFile
		a.CrowdSec.LAPIURL = a.NativeLAPIURL()
	case ModeAgentDocker:
		a.Dir = "/opt/traefik-manager-agent"
		a.Mounts.AccessLogs = false
		a.Mounts.Certs = false
	case ModeAgentDockerTraefik:
		a.Dir = "/opt/traefik-manager-agent"
		a.Agent.ConfigPath = AgentConfigPathTraefik
	case ModeAgentBinary:
		a.Mounts.AccessLogs = false
		a.Mounts.Certs = false
		a.CrowdSec.LAPIURL = a.NativeLAPIURL()
	}
	return a
}

func (a *Answers) Clone() *Answers {
	c := *a
	if a.TLS.Vars != nil {
		c.TLS.Vars = make(map[string]string, len(a.TLS.Vars))
		for k, v := range a.TLS.Vars {
			c.TLS.Vars[k] = v
		}
	}
	c.TLS.SecretVars = append([]string(nil), a.TLS.SecretVars...)
	c.Access.Middlewares = append([]string(nil), a.Access.Middlewares...)
	if a.Secrets != nil {
		c.Secrets = make(map[string]string, len(a.Secrets))
		for k, v := range a.Secrets {
			c.Secrets[k] = v
		}
	}
	return &c
}

func (a *Answers) GitBranch() string {
	if a.Channel == ChannelBeta {
		return "dev"
	}
	return "main"
}

func (a *Answers) Finalize() {
	if a.Channel == "" {
		a.Channel = ChannelStable
	}
	switch a.Mode {
	case ModeTMNative, ModeAgentDocker, ModeAgentBinary:
		a.TLS = TLS{Method: TLSNone}
	}
	if a.Domain != "" {
		if a.Hosts.Dashboard == "" {
			a.Hosts.Dashboard = "traefik." + a.Domain
		}
		if a.Hosts.Manager == "" {
			a.Hosts.Manager = "manager." + a.Domain
		}
	}
	if a.TLS.Method != TLSDNS {
		a.TLS.Provider = ""
		a.TLS.LegoProvider = ""
		a.TLS.Vars = nil
		a.TLS.SecretVars = nil
	}
	if a.TLS.Provider != DNSProviderOther {
		a.TLS.LegoProvider = ""
	}
	if a.TLS.Method == TLSNone {
		a.TLS.Email = ""
	}
	if a.TLS.Method == TLSNone || !a.Mode.HasTraefik() {
		a.TLS.HTTP3 = false
	}
	a.finalizeCertRemoval()
	switch a.Mode {
	case ModeFull:
		if !a.UsesRestart() {
			a.Restart.Method = RestartNone
		}
		a.Restart.Container = "traefik"
	case ModeFullNative:
		a.Hosts.Manager = ""
		a.Native.ServiceUser = true
		a.Network.Name = ""
		a.Config.Path = NativeDynamicPath
		a.Config.Dir = NativeTraefikDynamicDir
		a.Mounts.AccessLogs = true
		a.Mounts.AccessLogPath = DefaultAccessLogPath
		a.Mounts.Certs = a.TLS.Method != TLSNone
		a.Mounts.AcmePath = NativeAcmePath
		a.Mounts.StaticConfigPath = DefaultStaticConfigPath
		a.Mounts.Plugins = false
		a.finalizeCertRemoval()
		if a.UsesRestart() {
			a.Restart.Method = RestartPoisonPill
			a.Restart.TraefikSystemd = true
			a.Restart.TraefikService = "traefik"
			if a.Restart.SignalFile == "" {
				a.Restart.SignalFile = DefaultNativeSignalFile
			}
		} else {
			a.Restart.Method = RestartNone
			a.Restart.TraefikSystemd = false
		}
	case ModeTMDocker:
		if a.TLS.Method == TLSDNS {
			a.TLS = TLS{Method: TLSHTTP, Email: a.TLS.Email}
		}
		if a.Network.Name == "" {
			if a.Network.External {
				a.Network.Name = DefaultNetwork
			} else {
				a.Network.Name = DefaultTMNetwork
			}
		}
		if a.NativeTraefik() {
			a.finalizeNativeTraefik()
			break
		}
		if a.Access.ViaTraefik {
			a.Access.Port = ""
		} else {
			a.TLS = TLS{Method: TLSNone}
		}
		if !a.UsesRestart() {
			a.Restart.Method = RestartNone
		}
	case ModeTMNative:
		if !a.Mounts.StaticConfig {
			a.Restart.Method = RestartNone
			a.Restart.TraefikSystemd = false
		}
		if a.Restart.TraefikSystemd {
			a.Restart.Method = RestartPoisonPill
		}
	case ModeAgentDockerTraefik:
		a.Agent.TraefikURL = "http://traefik:" + a.Network.TraefikAPIPort
		a.Agent.ConfigPath = AgentConfigPathTraefik
		a.Agent.InsecureTLS = false
		a.Agent.BasicAuth = false
		a.Agent.BasicAuthUser = ""
		a.Mounts.AccessLogs = true
		a.Mounts.AccessLogPath = DefaultAccessLogPath
		a.Mounts.Certs = a.TLS.Method != TLSNone
		a.Mounts.AcmePath = DefaultAcmePath
		a.Mounts.StaticConfig = false
		a.finalizeCertRemoval()
		if !a.Dashboard {
			a.Hosts.Dashboard = ""
		}
		if !a.Access.ViaTraefik {
			a.Hosts.Agent = ""
		}
		if a.Restart.Method == RestartPoisonPill {
			a.Restart.SignalFile = DefaultSignalFile
		}
		if a.Restart.Method == RestartProxy {
			a.Restart.DockerHost = DefaultSocketProxyHost
		}
	}
	a.finalizeCrowdSec()
	if a.Mode.IsAgent() {
		if !a.Agent.Git.Enabled {
			a.Agent.Git.Repo = ""
			a.Agent.Git.User = ""
		}
		if !a.Agent.BasicAuth {
			a.Agent.BasicAuthUser = ""
		}
		if !strings.HasPrefix(a.Agent.TraefikURL, "https://") {
			a.Agent.InsecureTLS = false
		}
	}
	if a.Mode.IsDocker() && a.Dir != "" {
		a.Dir = expandHome(a.Dir)
	}
}

func (a *Answers) finalizeNativeTraefik() {
	a.Access.ViaTraefik = false
	if a.Access.Port == "" {
		a.Access.Port = "5000"
	}
	if a.Hosts.Manager == "" {
		a.TLS = TLS{Method: TLSNone}
	}
	if a.Restart.TraefikService == "" {
		a.Restart.TraefikService = "traefik"
	}
	if !a.UsesRestart() {
		a.Restart.Method = RestartNone
		return
	}
	a.Restart.Method = RestartPoisonPill
	if a.Restart.SignalFile == "" || a.Restart.SignalFile == DefaultSignalFile {
		a.Restart.SignalFile = DefaultNativeSignalFile
	}
}

func (a *Answers) finalizeCrowdSec() {
	switch a.CrowdSec.Mode {
	case CrowdSecInstall:
		if a.Mode.IsSystemd() {
			a.CrowdSec.LAPIURL = a.NativeLAPIURL()
		} else {
			a.CrowdSec.LAPIURL = a.Mode.CrowdSecLAPIURL()
		}
		a.Mounts.AccessLogs = true
		if a.Mounts.AccessLogPath == "" {
			a.Mounts.AccessLogPath = DefaultAccessLogPath
		}
	case CrowdSecConnect:
		if a.CrowdSec.LAPIURL == "" {
			a.CrowdSec.LAPIURL = a.Mode.CrowdSecLAPIURL()
		}
		a.CrowdSec.LAPIPort = ""
	case CrowdSecNone:
		a.CrowdSec.AlertLimit = ""
		a.CrowdSec.LAPIPort = ""
	}
	if !a.BouncerPluginAvailable() {
		a.CrowdSec.BouncerPlugin = false
	}
	if a.Mode.IsAgent() || a.CrowdSec.Mode == CrowdSecNone {
		a.CrowdSec.MachineID = ""
		return
	}
	if a.CrowdSec.Mode == CrowdSecInstall {
		a.CrowdSec.MachineID = CrowdSecMachineID
	}
	if a.nativeMachineDefault() && a.Secrets[SecretCrowdSecMachinePassword] != "" {
		a.CrowdSec.MachineID = CrowdSecMachineID
	}
}

func (a *Answers) nativeMachineDefault() bool {
	return a.NativeTraefik() && a.CrowdSec.Mode == CrowdSecConnect && a.CrowdSec.MachineID == ""
}

func (a *Answers) BouncerPluginAvailable() bool {
	if a.CrowdSec.Mode == CrowdSecNone {
		return false
	}
	return a.Mode.HasTraefik() || a.Mounts.StaticConfig
}

func (a *Answers) NativeTraefik() bool {
	return a.Mode == ModeTMDocker && a.Restart.TraefikSystemd
}

func (a *Answers) ManagerHostPort() string {
	return "127.0.0.1:" + a.Access.Port
}

func (a *Answers) UsesRestart() bool {
	return a.Mounts.StaticConfig || a.Mounts.CertsWritable
}

func (a *Answers) finalizeCertRemoval() {
	if !a.Mounts.Certs {
		a.Mounts.CertsWritable = false
	}
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return filepath.Join(homeDir(), strings.TrimPrefix(p, "~"))
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func (a *Answers) EntryPoint() string {
	if a.TLS.Method == TLSNone {
		return "web"
	}
	return "websecure"
}

func (a *Answers) Scheme() string {
	if a.TLS.Method == TLSNone {
		return "http"
	}
	return "https"
}

func (a *Answers) Validate() error {
	if !a.Mode.Valid() {
		return fmt.Errorf("unknown mode %q (valid: %s)", a.Mode, joinModes())
	}
	if err := oneOf("channel", a.Channel, ChannelStable, ChannelBeta); err != nil {
		return err
	}
	if err := a.ValidateImages(); err != nil {
		return err
	}
	if a.Channel == ChannelBeta && a.Mode == ModeAgentBinary {
		return fmt.Errorf("there is no beta build of the agent binary, it ships only in releases: use the stable channel, or run the agent with docker")
	}
	if a.Mode.IsDocker() && a.Dir == "" {
		return fmt.Errorf("dir is required")
	}
	if len(a.Access.Middlewares) > 0 && !a.NativeTraefik() {
		return fmt.Errorf("access.middlewares is only used by tm-docker with a native Traefik (restart.traefik_systemd true), where tm writes the Traefik Manager route as a file: remove it from the answers")
	}
	if err := oneOf("tls.method", a.TLS.Method, TLSNone, TLSHTTP, TLSDNS); err != nil {
		return err
	}
	if err := oneOf("config.layout", a.Config.Layout, LayoutSingle, LayoutDirectory); err != nil {
		return err
	}
	if err := oneOf("restart.method", a.Restart.Method, RestartNone, RestartProxy, RestartPoisonPill, RestartSocket); err != nil {
		return err
	}
	if err := oneOf("crowdsec.mode", a.CrowdSec.Mode, CrowdSecNone, CrowdSecInstall, CrowdSecConnect); err != nil {
		return err
	}
	if a.CrowdSec.LAPIPort != "" {
		if err := port("crowdsec.lapi_port", a.CrowdSec.LAPIPort); err != nil {
			return err
		}
		if !a.Mode.IsSystemd() {
			return fmt.Errorf("crowdsec.lapi_port only applies to a native CrowdSec install, the container one is reached on its own network")
		}
	}
	if a.CrowdSec.AlertLimit != "" {
		n, err := strconv.Atoi(a.CrowdSec.AlertLimit)
		if err != nil || n < 0 || n > 100000 {
			return fmt.Errorf("crowdsec.alert_limit must be a number from 0 to 100000, got %q", a.CrowdSec.AlertLimit)
		}
	}
	if a.CrowdSec.Mode == CrowdSecInstall && a.Mounts.AccessLogPath == "" {
		return fmt.Errorf("mounts.access_log_path is required when crowdsec.mode is install: crowdsec has nothing to read otherwise")
	}
	if a.CrowdSec.Mode == CrowdSecConnect && a.CrowdSec.LAPIURL == "" {
		return fmt.Errorf("crowdsec.lapi_url is required")
	}
	if err := a.validateCrowdSecValues(); err != nil {
		return err
	}
	if a.CrowdSec.BouncerPlugin {
		if a.CrowdSec.Mode == CrowdSecNone {
			return fmt.Errorf("crowdsec.bouncer_plugin needs crowdsec.mode install or connect: the bouncer has no local API to ask")
		}
		if !a.BouncerPluginAvailable() {
			return fmt.Errorf("crowdsec.bouncer_plugin needs mounts.static_config for %s: the plugin is declared in traefik.yml", a.Mode)
		}
	}
	if err := a.crowdSecPortConflict(); err != nil {
		return err
	}
	if a.TLS.Method != TLSNone && a.TLS.Email == "" && a.Mode != ModeTMDocker {
		return fmt.Errorf("tls.email is required for Let's Encrypt")
	}
	if a.Mounts.StaticConfig && a.Restart.Method == RestartNone && !a.Mode.IsAgent() {
		return fmt.Errorf("restart.method is required when mounts.static_config is true (proxy, poison-pill, or socket)")
	}
	if a.Mounts.CertsWritable {
		if a.Mode == ModeTMNative {
			return fmt.Errorf("mounts.certs_writable is not available for tm-native: Traefik refuses an acme.json that another user can write, use full-native or tm-docker")
		}
		if a.Restart.Method == RestartNone {
			return fmt.Errorf("restart.method is required when mounts.certs_writable is true, Traefik only reads acme.json at startup (proxy, poison-pill, or socket)")
		}
	}
	if err := a.validateNames(); err != nil {
		return err
	}
	if err := a.validatePaths(); err != nil {
		return err
	}
	if a.TLS.Method == TLSDNS {
		if a.TLS.Provider == "" {
			return fmt.Errorf("tls.provider is required for the DNS challenge")
		}
		if _, ok := FindDNSProvider(a.TLS.Provider); !ok && a.TLS.Provider != DNSProviderOther {
			return fmt.Errorf("unknown tls.provider %q (known: %s, or %q)", a.TLS.Provider, joinProviders(), DNSProviderOther)
		}
		if a.TLS.Provider == DNSProviderOther {
			if a.TLS.LegoProvider == "" || a.TLS.LegoProvider == DNSProviderOther {
				return fmt.Errorf("tls.lego_provider (the lego provider id) is required when tls.provider is %q", DNSProviderOther)
			}
			if len(a.TLS.SecretVars) == 0 && len(a.TLS.Vars) == 0 {
				return fmt.Errorf("tls.secret_vars or tls.vars is required when tls.provider is %q", DNSProviderOther)
			}
		}
	}
	switch a.Mode {
	case ModeFull:
		if err := oneOf("deployment", a.Deployment, DeploymentExternal, DeploymentInternal); err != nil {
			return err
		}
		if a.Domain == "" {
			return fmt.Errorf("domain is required")
		}
		if a.Hosts.Dashboard == "" || a.Hosts.Manager == "" {
			return fmt.Errorf("hosts.dashboard and hosts.manager are required")
		}
		if err := port("network.traefik_api_port", a.Network.TraefikAPIPort); err != nil {
			return err
		}
		if a.Network.Name == "" {
			return fmt.Errorf("network.name is required")
		}
	case ModeFullNative:
		if err := oneOf("deployment", a.Deployment, DeploymentExternal, DeploymentInternal); err != nil {
			return err
		}
		if a.Native.InstallDir == "" || a.Native.DataDir == "" {
			return fmt.Errorf("native.install_dir and native.data_dir are required")
		}
		if err := port("native.port", a.Native.Port); err != nil {
			return err
		}
		if err := port("network.traefik_api_port", a.Network.TraefikAPIPort); err != nil {
			return err
		}
		if a.TLS.Method != TLSNone {
			if a.Domain == "" {
				return fmt.Errorf("domain is required when TLS is on")
			}
			if a.Hosts.Dashboard == "" {
				return fmt.Errorf("hosts.dashboard is required when TLS is on")
			}
		}
		if a.CrowdSec.Mode == CrowdSecConnect {
			for _, local := range []string{"http://127.0.0.1:", "http://localhost:"} {
				if strings.TrimRight(a.CrowdSec.LAPIURL, "/") == local+a.Network.TraefikAPIPort {
					return fmt.Errorf("crowdsec.lapi_url %s collides with the Traefik API port: change network.traefik_api_port", a.CrowdSec.LAPIURL)
				}
			}
		}
	case ModeTMDocker:
		if a.TLS.Method == TLSDNS {
			a.TLS = TLS{Method: TLSHTTP, Email: a.TLS.Email}
		}
		if a.Network.Name == "" {
			return fmt.Errorf("network.name is required")
		}
		if a.NativeTraefik() {
			if err := a.validateNativeTraefik(); err != nil {
				return err
			}
		} else if a.Access.ViaTraefik {
			if a.Hosts.Manager == "" {
				return fmt.Errorf("hosts.manager is required when access.via_traefik is true")
			}
		} else if err := port("access.port", a.Access.Port); err != nil {
			return err
		}
	case ModeTMNative:
		if a.Native.InstallDir == "" || a.Native.DataDir == "" {
			return fmt.Errorf("native.install_dir and native.data_dir are required")
		}
		if err := port("native.port", a.Native.Port); err != nil {
			return err
		}
		if a.Config.Layout == LayoutSingle && a.Config.Path == "" {
			return fmt.Errorf("config.path is required")
		}
		if a.Config.Layout == LayoutDirectory && a.Config.Dir == "" {
			return fmt.Errorf("config.dir is required")
		}
		if a.Mounts.StaticConfig {
			if a.Mounts.StaticConfigPath == "" {
				return fmt.Errorf("mounts.static_config_path is required")
			}
			if a.Restart.Method == RestartProxy {
				return fmt.Errorf("restart.method proxy is not available for the Linux service install")
			}
			if a.Restart.Method == RestartPoisonPill && a.Restart.SignalFile == "" {
				return fmt.Errorf("restart.signal_file is required")
			}
		}
	case ModeAgentDocker, ModeAgentBinary:
		if a.Agent.TraefikURL == "" {
			return fmt.Errorf("agent.traefik_url is required")
		}
		if a.Agent.ConfigPath == "" {
			return fmt.Errorf("agent.config_path is required")
		}
		if err := port("agent.port", a.Agent.Port); err != nil {
			return err
		}
		if a.Mode == ModeAgentDocker && a.Dir == "" {
			return fmt.Errorf("dir is required")
		}
	case ModeAgentDockerTraefik:
		if err := oneOf("deployment", a.Deployment, DeploymentExternal, DeploymentInternal); err != nil {
			return err
		}
		if err := port("network.traefik_api_port", a.Network.TraefikAPIPort); err != nil {
			return err
		}
		if err := port("agent.port", a.Agent.Port); err != nil {
			return err
		}
		if a.Network.Name == "" {
			return fmt.Errorf("network.name is required")
		}
	}
	if a.Mode.IsAgent() {
		if a.Agent.Git.Enabled && a.Agent.Git.Repo == "" {
			return fmt.Errorf("agent.git.repo is required when git backup is enabled")
		}
	}
	return nil
}

func (a *Answers) validateNativeTraefik() error {
	if err := strictPort("access.port", a.Access.Port); err != nil {
		return fmt.Errorf("%w: with a native Traefik, Traefik Manager listens on 127.0.0.1 only and access.port is just the port", err)
	}
	if err := strictPort("network.traefik_api_port", a.Network.TraefikAPIPort); err != nil {
		return err
	}
	if a.Access.Port == a.Network.TraefikAPIPort {
		return fmt.Errorf("access.port %s is the Traefik API port: change access.port", a.Access.Port)
	}
	if !serviceName(a.Restart.TraefikService) {
		return fmt.Errorf("restart.traefik_service must be a service unit like traefik, traefik.service or traefik@main, got %q", a.Restart.TraefikService)
	}
	if a.CrowdSec.Mode == CrowdSecInstall {
		return fmt.Errorf("crowdsec.mode install is not available for tm-docker with a native Traefik: install CrowdSec on the host and use crowdsec.mode connect")
	}
	if a.UsesRestart() && a.Restart.Method != RestartPoisonPill {
		return fmt.Errorf("restart.method must be poison-pill with a native Traefik: the traefik-restart.path unit restarts %s", a.Restart.TraefikService)
	}
	paths := []struct {
		field string
		value string
		on    bool
	}{
		{"config.dir", a.Config.Dir, a.Config.Layout == LayoutDirectory},
		{"config.path", a.Config.Path, a.Config.Layout == LayoutSingle},
		{"mounts.access_log_path", a.Mounts.AccessLogPath, a.Mounts.AccessLogs},
		{"mounts.acme_path", a.Mounts.AcmePath, a.Mounts.Certs},
		{"mounts.static_config_path", a.Mounts.StaticConfigPath, a.Mounts.StaticConfig},
		{"restart.signal_file", a.Restart.SignalFile, a.UsesRestart()},
	}
	for _, p := range paths {
		if !p.on {
			continue
		}
		if err := hostMountPath(p.field, p.value); err != nil {
			return err
		}
	}
	if len(a.Access.Middlewares) > 0 {
		if a.Hosts.Manager == "" || a.Config.Layout != LayoutDirectory {
			return fmt.Errorf("access.middlewares needs hosts.manager and config.layout directory: tm writes the Traefik Manager route file only then")
		}
		if err := ValidateMiddlewares("access.middlewares", a.Access.Middlewares); err != nil {
			return err
		}
	}
	if a.UsesRestart() {
		if filepath.Dir(a.Restart.SignalFile) == "/" {
			return fmt.Errorf("restart.signal_file must be in its own directory, the whole directory is mounted into the container, got %q", a.Restart.SignalFile)
		}
	}
	return nil
}

func hostMountPath(field, value string) error {
	if err := absPath(field, value); err != nil {
		return err
	}
	if !strings.HasPrefix(value, "/") || filepath.Clean(value) != value || value == "/" {
		return fmt.Errorf("%s must be a clean absolute path without .. or a trailing slash, got %q", field, value)
	}
	if strings.ContainsAny(value, ":,\"$`\\% ") {
		return fmt.Errorf("%s contains characters that are not allowed in a mount path: %q", field, value)
	}
	return nil
}

func (a *Answers) crowdSecPortConflict() error {
	if a.CrowdSec.Mode != CrowdSecInstall || !a.Mode.IsSystemd() {
		return nil
	}
	port := a.NativeLAPIPort()
	switch a.Mode {
	case ModeFullNative:
		if a.Network.TraefikAPIPort == port {
			return fmt.Errorf("network.traefik_api_port %s is the port the CrowdSec LAPI listens on: change network.traefik_api_port, or set crowdsec.lapi_port", port)
		}
	case ModeTMNative:
		if a.Native.Port == port {
			return fmt.Errorf("native.port %s is the port the CrowdSec LAPI listens on: change native.port, or set crowdsec.lapi_port", port)
		}
	case ModeAgentBinary:
		if a.Agent.Port == port {
			return fmt.Errorf("agent.port %s is the port the CrowdSec LAPI listens on: change agent.port, or set crowdsec.lapi_port", port)
		}
		if a.isLocalLAPIAddress(a.Agent.TraefikURL) {
			return fmt.Errorf("agent.traefik_url %s is the address the CrowdSec LAPI listens on: move the Traefik API to another port, or set crowdsec.lapi_port", a.Agent.TraefikURL)
		}
	}
	return nil
}

func (a *Answers) isLocalLAPIAddress(url string) bool {
	u := strings.TrimRight(url, "/")
	port := a.NativeLAPIPort()
	return u == "http://127.0.0.1:"+port || u == "http://localhost:"+port
}

var (
	hostnameRe    = regexp.MustCompile(`^\*?[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
	dockerNameRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	unitNameRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@:_.-]*$`)
	serviceNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@_.-]{0,250}$`)
	strictPortRe  = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)
	machineIDRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	lapiURLRe     = regexp.MustCompile(`^https?://[A-Za-z0-9._~:/\[\]-]+$`)
	legoRe        = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	emailRe       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._%+-]*@[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)+$`)
	envNameRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	tcpHostRe     = regexp.MustCompile(`^tcp://([A-Za-z0-9_]([A-Za-z0-9_.-]*[A-Za-z0-9_])?|\[[0-9A-Fa-f:.]+\]):([0-9]{1,5})$`)
	composeVarRe  = regexp.MustCompile(`\$[A-Za-z_{]`)
)

func ValidDockerHost(v string) error {
	if m := tcpHostRe.FindStringSubmatch(v); m != nil {
		if strings.HasPrefix(m[1], "[") {
			ip := net.ParseIP(strings.Trim(m[1], "[]"))
			if ip == nil || ip.To4() != nil {
				return fmt.Errorf("must be tcp://host:port, got %q", v)
			}
		}
		if n, err := strconv.Atoi(m[3]); err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("must use a port between 1 and 65535, got %q", v)
		}
		return nil
	}
	if strings.HasPrefix(v, "unix:") {
		return fmt.Errorf("cannot be a unix socket, use restart.method: socket for the local Docker socket")
	}
	return fmt.Errorf("must be tcp://host:port, got %q", v)
}

func yamlPlainSafe(field, value string) error {
	if strings.Contains(value, " #") {
		return fmt.Errorf("%s cannot contain a space followed by #", field)
	}
	if strings.Contains(value, "${") {
		return fmt.Errorf("%s cannot contain ${", field)
	}
	if strings.HasSuffix(value, ":") || strings.HasSuffix(value, " ") {
		return fmt.Errorf("%s cannot end with a colon or a space", field)
	}
	return nil
}

func hasControl(v string) bool {
	for _, r := range v {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == '\ufeff' {
			return true
		}
	}
	return false
}

func matches(field, value string, re *regexp.Regexp) error {
	if value == "" {
		return fmt.Errorf("%s is required", field)
	}
	if !re.MatchString(value) {
		return fmt.Errorf("%s contains characters that are not allowed: %q", field, value)
	}
	return nil
}

func absPath(field, value string) error {
	if value == "" {
		return fmt.Errorf("%s is required", field)
	}
	if hasControl(value) {
		return fmt.Errorf("%s contains a control character", field)
	}
	if !strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "~") {
		return fmt.Errorf("%s must be an absolute path, got %q", field, value)
	}
	if strings.Contains(value, ": ") || strings.Contains(value, "'") {
		return fmt.Errorf("%s contains characters that are not allowed in a path here: %q", field, value)
	}
	if strings.Contains(value, "$") {
		return fmt.Errorf("%s cannot contain $", field)
	}
	return yamlPlainSafe(field, value)
}

func (a *Answers) validateCrowdSecValues() error {
	if a.CrowdSec.Mode == CrowdSecNone {
		return nil
	}
	if a.CrowdSec.LAPIURL != "" {
		if err := lapiURL(a.CrowdSec.LAPIURL); err != nil {
			return err
		}
	}
	if a.CrowdSec.MachineID != "" && !machineIDRe.MatchString(a.CrowdSec.MachineID) {
		return fmt.Errorf("crowdsec.machine_id must be 1 to 64 letters, digits, dots, dashes or underscores, starting with a letter or digit, got %q", a.CrowdSec.MachineID)
	}
	return nil
}

func lapiURL(value string) error {
	bad := fmt.Errorf("crowdsec.lapi_url must be a single http or https URL like http://127.0.0.1:8080, got %q", value)
	if len(value) > 2048 || !lapiURLRe.MatchString(value) {
		return bad
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || strings.HasSuffix(u.Host, ":") {
		return bad
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
			return bad
		}
	}
	return nil
}

func singleLine(field, value string) error {
	if hasControl(value) {
		return fmt.Errorf("%s contains a control character", field)
	}
	if strings.Contains(value, ": ") {
		return fmt.Errorf("%s cannot contain a colon followed by a space", field)
	}
	if strings.Contains(value, "'") {
		return fmt.Errorf("%s cannot contain a single quote", field)
	}
	return nil
}

func (a *Answers) validateNames() error {
	hosts := [][2]string{
		{"hosts.dashboard", a.Hosts.Dashboard},
		{"hosts.manager", a.Hosts.Manager},
		{"hosts.agent", a.Hosts.Agent},
		{"domain", a.Domain},
	}
	for _, h := range hosts {
		if h[1] == "" {
			continue
		}
		if err := matches(h[0], h[1], hostnameRe); err != nil {
			return err
		}
	}
	if a.Network.Name != "" {
		if err := matches("network.name", a.Network.Name, dockerNameRe); err != nil {
			return err
		}
	}
	if a.Restart.Container != "" {
		if err := matches("restart.container", a.Restart.Container, dockerNameRe); err != nil {
			return err
		}
	}
	if a.Restart.DockerHost != "" {
		if err := ValidDockerHost(a.Restart.DockerHost); err != nil {
			return fmt.Errorf("restart.docker_host %w", err)
		}
	}
	if a.Restart.TraefikSystemd {
		if err := matches("restart.traefik_service", a.Restart.TraefikService, unitNameRe); err != nil {
			return err
		}
	}
	if a.TLS.Method != TLSNone && a.TLS.Email != "" {
		if hasControl(a.TLS.Email) {
			return fmt.Errorf("tls.email contains a control character")
		}
		if err := matches("tls.email", a.TLS.Email, emailRe); err != nil {
			return err
		}
	}
	if a.TLS.Provider == DNSProviderOther && a.TLS.LegoProvider != "" {
		if err := matches("tls.lego_provider", a.TLS.LegoProvider, legoRe); err != nil {
			return err
		}
	}
	for name, v := range a.TLS.Vars {
		if err := matches("tls.vars key", name, envNameRe); err != nil {
			return err
		}
		if err := singleLine("tls.vars."+name, v); err != nil {
			return err
		}
		if err := yamlPlainSafe("tls.vars."+name, v); err != nil {
			return err
		}
		if composeVarRe.MatchString(v) {
			return fmt.Errorf("tls.vars.%s cannot contain $ followed by a name", name)
		}
	}
	for _, name := range a.TLS.SecretVars {
		if err := matches("tls.secret_vars entry", name, envNameRe); err != nil {
			return err
		}
	}
	for key, value := range a.Secrets {
		if err := matches("secret name", key, envNameRe); err != nil {
			return err
		}
		if hasControl(value) {
			return fmt.Errorf("the value of %s contains a control character; a secret must be a single line", key)
		}
		if strings.Contains(value, "'") {
			return fmt.Errorf("the value of %s contains a single quote, which docker compose and systemd cannot read back from an env file; change the secret", key)
		}
	}
	if a.Mode.IsAgent() {
		if err := singleLine("agent.traefik_url", a.Agent.TraefikURL); err != nil {
			return err
		}
		if err := singleLine("agent.basic_auth_user", a.Agent.BasicAuthUser); err != nil {
			return err
		}
		if a.Agent.Git.Enabled {
			for _, f := range [][2]string{
				{"agent.git.repo", a.Agent.Git.Repo},
				{"agent.git.branch", a.Agent.Git.Branch},
				{"agent.git.user", a.Agent.Git.User},
			} {
				if err := singleLine(f[0], f[1]); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (a *Answers) validatePaths() error {
	checks := []struct {
		field string
		value string
		on    bool
	}{
		{"mounts.access_log_path", a.Mounts.AccessLogPath, a.Mounts.AccessLogs && !a.Mode.HasTraefik()},
		{"mounts.acme_path", a.Mounts.AcmePath, a.Mounts.Certs && !a.Mode.HasTraefik()},
		{"mounts.static_config_path", a.Mounts.StaticConfigPath, a.Mounts.StaticConfig && !a.Mode.HasTraefik()},
		{"mounts.plugins_dir", a.Mounts.PluginsDir, a.Mounts.Plugins},
		{"restart.signal_file", a.Restart.SignalFile, a.UsesRestart() && a.Restart.Method == RestartPoisonPill && a.Mode != ModeFull},
		{"config.path", a.Config.Path, (a.Mode == ModeTMNative || a.Mode == ModeFullNative) && a.Config.Layout == LayoutSingle},
		{"config.dir", a.Config.Dir, (a.Mode == ModeTMNative || a.Mode == ModeFullNative) && a.Config.Layout == LayoutDirectory},
		{"native.install_dir", a.Native.InstallDir, a.Mode == ModeTMNative || a.Mode == ModeFullNative},
		{"native.data_dir", a.Native.DataDir, a.Mode == ModeTMNative || a.Mode == ModeFullNative},
		{"agent.config_path", a.Agent.ConfigPath, a.Mode == ModeAgentDocker || a.Mode == ModeAgentBinary},
		{"dir", a.Dir, a.Mode.IsDocker()},
	}
	for _, c := range checks {
		if !c.on {
			continue
		}
		if err := absPath(c.field, c.value); err != nil {
			return err
		}
	}
	return nil
}

func oneOf(field, value string, allowed ...string) error {
	for _, v := range allowed {
		if v == value {
			return nil
		}
	}
	return fmt.Errorf("%s must be one of %s, got %q", field, strings.Join(allowed, ", "), value)
}

var unitTypes = map[string]bool{"service": true, "socket": true, "device": true, "mount": true, "automount": true, "swap": true, "target": true, "path": true, "timer": true, "slice": true, "scope": true}

func ValidServiceName(v string) bool {
	return serviceName(v)
}

func serviceName(v string) bool {
	if !serviceNameRe.MatchString(v) {
		return false
	}
	name := strings.TrimSuffix(v, ".service")
	if name == "" || strings.HasSuffix(name, "@") || strings.HasSuffix(name, ".") || strings.Count(name, "@") > 1 || strings.HasPrefix(name, "@") {
		return false
	}
	if len(name)+len(".service") > 255 {
		return false
	}
	for _, part := range strings.Split(name, ".")[1:] {
		if unitTypes[part] {
			return false
		}
	}
	return true
}

const (
	MaxMiddlewares      = 16
	MaxMiddlewareLength = 128
)

var middlewareRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*(@[A-Za-z0-9][A-Za-z0-9_-]*)?$`)

func ValidateMiddlewares(field string, list []string) error {
	if len(list) > MaxMiddlewares {
		return fmt.Errorf("%s has %d entries, tm accepts at most %d", field, len(list), MaxMiddlewares)
	}
	seen := map[string]bool{}
	for _, m := range list {
		if len(m) > MaxMiddlewareLength {
			return fmt.Errorf("%s entry %q is longer than %d characters", field, m, MaxMiddlewareLength)
		}
		if !middlewareRe.MatchString(m) {
			return fmt.Errorf("%s entry %q is not a Traefik middleware reference: use letters, digits, - and _, with an optional @provider such as tailnet-only@file", field, m)
		}
		if seen[m] {
			return fmt.Errorf("%s lists %q twice", field, m)
		}
		seen[m] = true
	}
	return nil
}

func ParseMiddlewares(s string) []string {
	out := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
	if len(out) == 0 {
		return nil
	}
	return out
}

func strictPort(field, value string) error {
	if !strictPortRe.MatchString(value) {
		return fmt.Errorf("%s must be a port number from 1 to 65535, got %q", field, value)
	}
	return port(field, value)
}

func port(field, value string) error {
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("%s must be a port number, got %q", field, value)
	}
	return nil
}

func joinModes() string {
	s := make([]string, len(Modes))
	for i, m := range Modes {
		s[i] = string(m)
	}
	return strings.Join(s, ", ")
}

type DNSVar struct {
	Name    string
	Prompt  string
	Default string
	Secret  bool
}

type DNSProvider struct {
	ID    string
	Label string
	Vars  []DNSVar
}

var DNSProviders = []DNSProvider{
	{ID: "cloudflare", Label: "Cloudflare", Vars: []DNSVar{
		{Name: "CF_DNS_API_TOKEN", Prompt: "Cloudflare API Token (DNS-scoped token)", Secret: true},
	}},
	{ID: "route53", Label: "Route 53 (AWS)", Vars: []DNSVar{
		{Name: "AWS_ACCESS_KEY_ID", Prompt: "AWS Access Key ID", Secret: true},
		{Name: "AWS_SECRET_ACCESS_KEY", Prompt: "AWS Secret Access Key", Secret: true},
		{Name: "AWS_REGION", Prompt: "AWS Region", Default: "us-east-1"},
	}},
	{ID: "digitalocean", Label: "DigitalOcean", Vars: []DNSVar{
		{Name: "DO_AUTH_TOKEN", Prompt: "DigitalOcean API Token", Secret: true},
	}},
	{ID: "namecheap", Label: "Namecheap", Vars: []DNSVar{
		{Name: "NAMECHEAP_API_USER", Prompt: "Namecheap API User"},
		{Name: "NAMECHEAP_API_KEY", Prompt: "Namecheap API Key", Secret: true},
	}},
	{ID: "duckdns", Label: "DuckDNS", Vars: []DNSVar{
		{Name: "DUCKDNS_TOKEN", Prompt: "DuckDNS Token", Secret: true},
	}},
	{ID: "desec", Label: "deSEC", Vars: []DNSVar{
		{Name: "DESEC_TOKEN", Prompt: "deSEC Token", Secret: true},
	}},
}

func FindDNSProvider(id string) (DNSProvider, bool) {
	for _, p := range DNSProviders {
		if p.ID == id {
			return p, true
		}
	}
	return DNSProvider{}, false
}

func joinProviders() string {
	s := make([]string, len(DNSProviders))
	for i, p := range DNSProviders {
		s[i] = p.ID
	}
	return strings.Join(s, ", ")
}

func (a *Answers) DNSVars() []DNSVar {
	if a.TLS.Method != TLSDNS {
		return nil
	}
	if p, ok := FindDNSProvider(a.TLS.Provider); ok {
		return p.Vars
	}
	var vars []DNSVar
	for _, n := range a.TLS.SecretVars {
		vars = append(vars, DNSVar{Name: n, Prompt: n, Secret: true})
	}
	for n := range a.TLS.Vars {
		vars = append(vars, DNSVar{Name: n, Prompt: n})
	}
	return vars
}

const (
	SecretTMAAPIKey               = "TMA_API_KEY"
	SecretTraefikAPIPassword      = "TRAEFIK_API_PASSWORD"
	SecretCrowdSecAPIKey          = "CROWDSEC_API_KEY"
	SecretCrowdSecMachinePassword = "CROWDSEC_MACHINE_PASSWORD"
	SecretGitBackupToken          = "GIT_BACKUP_TOKEN"
)

type SecretSpec struct {
	Key       string
	Prompt    string
	Required  bool
	Generated bool
	Bytes     int
}

func (a *Answers) SecretSpecs() []SecretSpec {
	var specs []SecretSpec
	for _, v := range a.DNSVars() {
		if v.Secret {
			specs = append(specs, SecretSpec{Key: v.Name, Prompt: v.Prompt, Required: true})
		}
	}
	switch a.CrowdSec.Mode {
	case CrowdSecInstall:
		specs = append(specs, SecretSpec{Key: SecretCrowdSecAPIKey, Prompt: "CrowdSec bouncer key", Generated: true, Bytes: 32})
		if !a.Mode.IsAgent() {
			specs = append(specs, SecretSpec{Key: SecretCrowdSecMachinePassword, Prompt: "CrowdSec machine password", Generated: true, Bytes: 24})
		}
	case CrowdSecConnect:
		specs = append(specs, SecretSpec{Key: SecretCrowdSecAPIKey, Prompt: "CrowdSec API key (bouncer, for decisions)", Required: true})
		if !a.Mode.IsAgent() && a.CrowdSec.MachineID != "" {
			specs = append(specs, SecretSpec{Key: SecretCrowdSecMachinePassword, Prompt: "CrowdSec machine password", Required: true})
		}
	}
	if a.Mode.IsAgent() {
		specs = append(specs, SecretSpec{Key: SecretTMAAPIKey, Prompt: "API key (TMA_API_KEY)", Required: true})
		if a.Agent.BasicAuth {
			specs = append(specs, SecretSpec{Key: SecretTraefikAPIPassword, Prompt: "Traefik API password"})
		}
		if a.Agent.Git.Enabled {
			specs = append(specs, SecretSpec{Key: SecretGitBackupToken, Prompt: "Git access token"})
		}
	}
	return specs
}

func (a *Answers) MissingSecrets() []string {
	var missing []string
	for _, s := range a.SecretSpecs() {
		if s.Required && a.Secrets[s.Key] == "" {
			missing = append(missing, s.Key)
		}
	}
	return missing
}

func (a *Answers) LoadSecretsFromEnv() {
	if a.nativeMachineDefault() && a.Secrets[SecretCrowdSecMachinePassword] == "" {
		if v := os.Getenv(SecretCrowdSecMachinePassword); v != "" {
			a.SetSecret(SecretCrowdSecMachinePassword, v)
		}
	}
	for _, s := range a.SecretSpecs() {
		if a.Secrets[s.Key] != "" {
			continue
		}
		if v := os.Getenv(s.Key); v != "" {
			a.SetSecret(s.Key, v)
		}
	}
}

func (a *Answers) GenerateSecrets() error {
	for _, s := range a.SecretSpecs() {
		if !s.Generated || a.Secrets[s.Key] != "" {
			continue
		}
		b := make([]byte, s.Bytes)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		a.SetSecret(s.Key, hex.EncodeToString(b))
	}
	return nil
}

func (a *Answers) SetSecret(key, value string) {
	if a.Secrets == nil {
		a.Secrets = map[string]string{}
	}
	a.Secrets[key] = value
}

func (a *Answers) SecretKeys() []string {
	var keys []string
	for _, s := range a.SecretSpecs() {
		keys = append(keys, s.Key)
	}
	return keys
}

func (a *Answers) Sections() []string {
	switch a.Mode {
	case ModeFull:
		return []string{"dir", "deployment", "domain", "hosts", "dashboard", "tls", "config", "mounts", "restart", "crowdsec", "network"}
	case ModeFullNative:
		return []string{"native", "deployment", "domain", "hosts", "dashboard", "tls", "config", "mounts", "restart", "crowdsec", "network"}
	case ModeTMDocker:
		return []string{"dir", "hosts", "tls", "config", "mounts", "restart", "crowdsec", "network", "access"}
	case ModeTMNative:
		return []string{"native", "config", "mounts", "restart", "crowdsec"}
	case ModeAgentDocker:
		return []string{"dir", "agent", "mounts", "restart", "crowdsec"}
	case ModeAgentDockerTraefik:
		return []string{"dir", "deployment", "dashboard", "hosts", "tls", "config", "network", "access", "agent", "mounts", "restart", "crowdsec"}
	case ModeAgentBinary:
		return []string{"agent", "mounts", "restart", "crowdsec"}
	}
	return nil
}

func (a Answers) MarshalYAML() (any, error) {
	root := &yaml.Node{Kind: yaml.MappingNode}
	add := func(key string, v any) error {
		var n yaml.Node
		if err := n.Encode(v); err != nil {
			return err
		}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, &n)
		return nil
	}
	if err := add("mode", string(a.Mode)); err != nil {
		return nil, err
	}
	if a.Channel != "" && a.Channel != ChannelStable {
		if err := add("channel", a.Channel); err != nil {
			return nil, err
		}
	}
	if a.Images.Custom() {
		if err := add("images", a.Images); err != nil {
			return nil, err
		}
	}
	for _, s := range a.Sections() {
		var v any
		switch s {
		case "dir":
			v = a.Dir
		case "deployment":
			v = a.Deployment
		case "domain":
			v = a.Domain
		case "hosts":
			v = a.Hosts
		case "dashboard":
			v = a.Dashboard
		case "tls":
			v = a.TLS
		case "config":
			v = a.Config
		case "mounts":
			v = a.Mounts
		case "restart":
			v = a.Restart
		case "crowdsec":
			v = a.CrowdSec
		case "network":
			v = a.Network
		case "access":
			v = a.Access
		case "native":
			v = a.Native
		case "agent":
			v = a.Agent
		}
		if err := add(s, v); err != nil {
			return nil, err
		}
	}
	return root, nil
}

type plain Answers

func (a *Answers) UnmarshalYAML(n *yaml.Node) error {
	var head struct {
		Mode Mode `yaml:"mode"`
	}
	if err := n.Decode(&head); err != nil {
		return err
	}
	if head.Mode == "" {
		return fmt.Errorf("answers have no mode (valid: %s)", joinModes())
	}
	if !head.Mode.Valid() {
		return fmt.Errorf("unknown mode %q (valid: %s)", head.Mode, joinModes())
	}
	*a = *Defaults(head.Mode)
	return n.Decode((*plain)(a))
}

func Parse(data []byte) (*Answers, error) {
	var a Answers
	if err := yaml.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("parse answers: %w", err)
	}
	if a.Mode == "" {
		return nil, fmt.Errorf("answers file has no mode (valid: %s)", joinModes())
	}
	return &a, nil
}

func Load(path string) (*Answers, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

func (a *Answers) Dump() ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(a); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
