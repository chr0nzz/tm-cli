# tm

One-command installer and CLI for [Traefik](https://github.com/traefik/traefik) and [Traefik Manager](https://github.com/chr0nzz/traefik-manager).

Formerly `traefik-stack`. The one-liner, the install directory and every existing install are unchanged.

`tm` is a CLI that asks what you want to install and how, generates all required config files, starts the services, and manages the install afterwards.

---

## Quick start

```bash
curl -fsSL https://get-traefik.xyzlab.dev | bash
```

Or if you prefer to review the bootstrap before running:

```bash
curl -fsSL https://get-traefik.xyzlab.dev -o setup.sh
chmod +x setup.sh
./setup.sh
```

The bootstrap is a short POSIX sh script that:

- Checks the OS is Linux and maps the architecture (amd64, arm64, armv7)
- Downloads `tm-linux-<arch>` and `SHA256SUMS` from the GitHub release, with curl over HTTPS only, also after redirects (wget is not used: install curl first)
- Verifies the checksum
- Installs `tm` to `/usr/local/bin` (sudo if needed, `~/.local/bin` without sudo)
- Runs `tm install`, passing through any arguments

| Variable | Effect |
|---|---|
| `TM_VERSION=1.16.0` | Install that release instead of the latest |
| `TM_INSTALL_ONLY=1` | Install `tm` and stop, without running `tm install` |

```bash
curl -fsSL https://get-traefik.xyzlab.dev | TM_VERSION=1.16.0 bash
curl -fsSL https://get-traefik.xyzlab.dev | bash -s -- --mode agent
```

---

## Commands

| Command | What it does |
|---|---|
| `tm install` | Runs the wizard and installs. On an existing install, offers update or reconfigure |
| `tm status` | Mode, directory, Traefik and CrowdSec versions, services (with the Traefik and CrowdSec units tm manages), URLs, health |
| `tm update [app\|traefik\|crowdsec]` | Updates the install and the Traefik and CrowdSec tm manages, then restarts. Skips the rebuild when nothing changed, `--force` does it anyway. See [Updating](#updating) |
| `tm logs [service]` | Follows the logs (`--no-follow`, `-n <lines>`) |
| `tm restart [target]`, `tm start [target]`, `tm stop [target]` | No target: the whole install. `tm restart` restarts the app, Traefik and CrowdSec tm manages (including adopted units), keeps going after a failure and reports every one that failed. Targets: `tm` (Traefik Manager), `tma` (agent), `traefik`, `crowdsec`, or a compose service name on Docker. Targets the install does not manage are refused |
| `tm password` | Prints the temporary password from the logs |
| `tm password reset` | Asks for a new password and sets it (`--random`, `--stdin`, `--disable-otp`) |
| `tm reconfigure [--section <id>]` | Re-runs the wizard pre-filled, regenerates tm-owned files, restarts (`--list` shows the sections) |
| `tm add crowdsec` | Adds CrowdSec to an existing install |
| `tm doctor` | Checks Docker, ports, DNS, `acme.json`, socket proxy settings, health endpoints, CrowdSec |
| `tm uninstall` | Stops the services and removes the files tm wrote, keeping any you changed. `--purge` also removes configs, data and volumes. `--self` removes `tm` itself and leaves installs running |
| `tm forget [dir]` | Removes an install from the list `tm` knows about. Its files and services stay. Pass `--dir` later to use it again |
| `tm version` | Prints the version |
| `tm self-update` | Updates `tm` itself (`--version` picks a release). Never installs an older release, or replaces a development build, without `--force` |
| `tm completion bash\|zsh\|fish` | Shell completion |

Commands find the install from `--dir` or `TM_DIR`, then the current directory, then the installs `tm` already knows about.

| Found through | Used when |
|---|---|
| `--dir`, `TM_DIR` | Always. Check the directory first when it belongs to another user |
| Current directory | The directory, `.tm`, `.tm/state.yml` and `docker-compose.yml` belong to you or root, are not symbolic links, and only their owner can change them. Group write is accepted for the owner's private group. Otherwise `tm` stops and asks for `--dir` |
| `~/.config/tm/installs.yml`, `TM_REGISTRY` | The file belongs to you or root and only its owner can change it. Otherwise `tm` stops and asks for `--dir` |
| `/etc/traefik-manager/tm-state.yml`, `/etc/traefik-manager-agent/tm-state.yml` | Your list of installs is empty. The same rules apply |

With several known installs, `tm` asks which one to use, or which one to stop listing. Without a terminal it lists them and stops: pass `--dir`, or run `tm forget --dir <dir>`. For an agent binary or native install, `--dir` is the directory of its state file, for example `--dir /etc/traefik-manager-agent`. A forgotten install stays off the list, also when the list is empty, until a `tm` command with `--dir` changes it. The list belongs to the user running `tm`: `sudo tm` uses root's list.

`tm install`, `tm update`, `tm reconfigure`, `tm add` and `tm uninstall` create the install's state directory (`.tm`, `/etc/traefik-manager` or `/etc/traefik-manager-agent`) and lock `tm.lock` in it. The file is `0600` and belongs to root or the install owner: `tm` stops on a symbolic link or a file of another user. A second run stops and names the run that holds it. The lock goes away when that run exits, also after a crash. `tm update --check` takes no lock.

`sudo tm` in a directory that belongs to your user needs `--dir`: `sudo tm update --dir ~/traefik-stack`. A `.tm/state.yml` is only used for the directory it is in: after moving an install, change `dir` in that file.

---

## Install modes

| Mode | Menu | Installs |
|---|---|---|
| `full` | Traefik + Traefik Manager (full stack), Docker | Traefik and Traefik Manager via Docker Compose |
| `full-native` | Traefik + Traefik Manager (full stack), Linux service (systemd) | Traefik binary and Traefik Manager as systemd services, no Docker |
| `tm-docker` | Traefik Manager only, Docker | Traefik Manager container next to an existing Traefik |
| `tm-native` | Traefik Manager only, Linux service (systemd) | Traefik Manager as a systemd service, no Docker |
| `agent-docker` | Traefik Manager Agent, Docker - Agent only | Agent container next to an existing Traefik |
| `agent-docker-traefik` | Traefik Manager Agent, Docker - Agent + Traefik | Traefik and the agent via Docker Compose |
| `agent-binary` | Traefik Manager Agent, Binary - Agent only | `tma` binary as a systemd service |

`tm-docker` also runs next to a Traefik that is a Linux service: see [tm-docker with a native Traefik](#tm-docker-with-a-native-traefik).

`tm install --mode <mode>` skips the menu. `--mode agent` (or `TMA_INSTALL=1`) asks only which agent method. The wizard keeps the same sections and review screen as before and writes nothing until you confirm. Full details per mode: [traefik-manager.xyzlab.dev/tm-cli](https://traefik-manager.xyzlab.dev/tm-cli)

---

## Non-interactive

```bash
tm install --answers answers.yml --yes
```

`answers.yml` for the full stack with Let's Encrypt DNS on Cloudflare and CrowdSec. Keys you leave out take their defaults:

```yaml
mode: full
dir: /srv/traefik-stack
domain: example.com
tls:
  method: dns
  provider: cloudflare
  email: admin@example.com
config:
  layout: directory
mounts:
  static_config: true
restart:
  method: proxy
crowdsec:
  mode: install
```

`tls.http3: true` turns on HTTP/3: `http3: {}` on the `websecure` entrypoint, plus `443:443/udp` in the compose file for the Docker modes. It needs TLS and a mode that installs Traefik (`full`, `full-native`, `agent-docker-traefik`), and is off by default.

`mounts.certs_writable: true` lets the Certs tab remove certificates: `acme.json` is mounted read-write and a `restart.method` is required, because Traefik only reads it at startup. Not available for `tm-native`.

`restart.docker_host` (with `restart.method: proxy`) takes `tcp://host:port`, default `tcp://socket-proxy:2375`. For the local Docker socket use `restart.method: socket`.

| Value | Refused |
|---|---|
| `tls.email` | Anything other than letters, digits, `.`, `_`, `%`, `+`, `-` before the `@`, or a domain other than letters, digits, `.`, `-` |
| Paths | ` #`, `$`, a trailing `:` or space |
| `tls.vars` values | ` #`, `${`, `$NAME`, a trailing `:` or space |

`tm install --dump-answers answers.yml` writes the answers of a wizard run to a file (no secrets) to start from. DNS providers: `cloudflare`, `route53`, `digitalocean`, `namecheap`, `duckdns`, `desec`, or `other` with `lego_provider`, `vars` and `secret_vars` for any other lego provider.

Secrets come from environment variables of the same name (`CF_DNS_API_TOKEN=... tm install --answers answers.yml --yes`) or a `secrets:` map in the answers file. A missing required secret is asked for on a terminal; without one the install stops and lists the names.

| Key | Used by |
|---|---|
| `TMA_API_KEY`, `TRAEFIK_API_PASSWORD`, `GIT_BACKUP_TOKEN` | Agent: API key, Traefik basic auth password, git backup token |
| `CROWDSEC_API_KEY`, `CROWDSEC_MACHINE_PASSWORD` | CrowdSec (generated when installed as part of the stack) |
| `CF_DNS_API_TOKEN`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `DO_AUTH_TOKEN`, `NAMECHEAP_API_KEY`, `DUCKDNS_TOKEN`, `DESEC_TOKEN` | DNS challenge, per provider |

Flags on `tm install`:

| Flag | Effect |
|---|---|
| `--mode` | `full`, `full-native`, `tm-docker`, `tm-native`, `agent-docker`, `agent-docker-traefik`, `agent-binary`, `agent` |
| `--dir` | Install directory (Docker modes) |
| `--yes` | Assumes yes for confirmations, including installing Docker, and skips the firewall pause |
| `--api-key` | Agent API key (`TMA_API_KEY`) |
| `--traefik-url` | Agent: Traefik API URL |
| `--allow-unverified` | Install the `tma` binary from a release that publishes no `SHA256SUMS` |

```bash
tm install --mode agent-docker --api-key <key> --traefik-url http://traefik:8080
```

`--dry-run` renders every file and starts nothing; `--output` picks the directory (default: the install directory):

```bash
tm install --dry-run --answers answers.yml --output ./out
```

### tm-docker with a native Traefik

`restart.traefik_systemd: true` in a `tm-docker` answers file (or "Linux service" in the wizard) means Traefik runs as a systemd service on the same host:

```yaml
mode: tm-docker
dir: /opt/traefik-manager
hosts: {manager: manager.example.com}
config: {layout: directory, dir: /etc/traefik/dynamic}
mounts:
  access_logs: true
  access_log_path: /var/log/traefik/access.log
  certs: true
  acme_path: /var/lib/traefik/acme.json
  static_config: true
  static_config_path: /etc/traefik/traefik.yml
restart: {method: poison-pill, traefik_systemd: true, traefik_service: traefik}
crowdsec: {mode: connect, lapi_url: http://127.0.0.1:8081}
network: {traefik_api_port: "8080"}
access: {port: "5955", middlewares: [tailnet-only@file]}
```

| Part | Native Traefik | Docker Traefik |
|---|---|---|
| Network | `network_mode: host`, no `ports:`, no compose network | Compose network, `ports:` when not via Traefik |
| Listens on | `127.0.0.1:<access.port>` (`GUNICORN_BIND`), never `0.0.0.0` | `0.0.0.0:5000` in the container |
| Reached through | File route `traefik-manager.yml` in `config.dir`, written when `hosts.manager` is set | Docker labels or the host port |
| Dynamic config | `config.dir` (or `config.path`) mounted at `/app/config/dynamic` | `./config` |
| Restart | `dirname(restart.signal_file)` mounted at `/signals`, `traefik-restart.path` restarts `restart.traefik_service` | Named volume, socket proxy or socket |
| Runs as | uid:gid of the `traefik-manager` user (`user:`), created when missing | Image default |
| Traefik API | `TRAEFIK_API_URL=http://127.0.0.1:<network.traefik_api_port>` | `http://traefik:8080` |

| Key | Native Traefik |
|---|---|
| `access.port` | Port on 127.0.0.1, `1` to `65535`, digits only, default `5000`. `access.via_traefik` does not apply |
| `access.middlewares` | Middlewares on the route in `traefik-manager.yml`, for example `[tailnet-only@file]`. Letters, digits, `-`, `_`, optional `@provider`, at most 16 of up to 128 characters. Needs `hosts.manager` and `config.layout: directory`. Refused in every other layout |
| `config.dir`, `config.path`, mount paths | Clean absolute paths, no `..`, `:` or `%` |
| `restart.traefik_service` | A service unit: `traefik`, `traefik.service`, `traefik@main`, `traefik.v3.service`. No other unit types (`.timer`, `.target`, `.socket`) |
| `network.traefik_api_port` | `1` to `65535`, digits only |
| `restart.method` | `poison-pill` or `none`. `restart.signal_file` defaults to `/var/lib/traefik-manager/signals/restart.sig` |
| `crowdsec.mode` | `connect` or `none`. `crowdsec.machine_id` defaults to `traefik-manager` when `CROWDSEC_MACHINE_PASSWORD` is set |
| `tls.method` | The route uses the TLS entry point and resolver of the Traefik static config. When none is found: `websecure` and `letsencrypt` with `tls.method: http`, `web` without |
| `COOKIE_SECURE` | `true` when `hosts.manager` is set |

| Ownership | tm |
|---|---|
| `config.dir` and the signal directory, missing | Creates them for `traefik-manager` |
| Same, existing | Uses them when `traefik-manager` can write them (owner or group), refuses otherwise and never changes their owner |
| Any of them, writable by every user, or a symbolic link | Refuses |
| `./config`, `./backups` | Gives them to `traefik-manager` when tm creates them, leaves existing ones as they are |
| `traefik.yml`, `acme.json`, access log | Must exist as regular files, refuses otherwise (`--dry-run` warns) |
| `traefik.yml` not writable by `traefik-manager` | Refuses and prints the fix: `sudo chgrp traefik-manager <path> && sudo chmod g+rw <path>`. Never changes the file |
| `acme.json` or access log not readable by `traefik-manager` | Warns with the fix. `acme.json` must stay mode 600 for Traefik |
| `traefik-manager.yml` changed since tm wrote it, or not written by tm | Install and reconfigure refuse to replace it. Uninstall leaves it |
| Parent directories of `traefik.yml`, `acme.json`, access log | Keep them owned by root and not writable by other users: tm checks the files, not their parents |
| `traefik-restart.path`, `.service` | Written only when missing, then enabled |

| Know before use | |
|---|---|
| Host network | The container reaches every service on the host loopback (Traefik API, CrowdSec LAPI, others). Any local user reaches `127.0.0.1:<access.port>` directly, around Traefik middlewares: keep Traefik Manager auth on, auth off behind forward-auth is not safe here |
| Traefik as root | Write access to `traefik.yml` (`mounts.static_config`) is effectively root on the host |
| `access.middlewares` | Guards the route through Traefik, not Traefik Manager itself: Traefik Manager writes the dynamic config folder and can change or drop them |

`tm doctor` checks the host network, that no port is published, the loopback bind, the watcher, that the container user can write the dynamic config and signal directories and `traefik.yml`, and can read `acme.json` and the access log.

| Traefik and CrowdSec | Native Traefik layout |
|---|---|
| Install | Records the Traefik binary and unit of `restart.traefik_service`, and the CrowdSec package and unit when `crowdsec.mode` is `connect` and `crowdsec.service` exists. Never installs CrowdSec |
| Existing install | `sudo tm update --adopt --check` records both, then shows them |
| `tm update`, `tm update traefik`, `tm update crowdsec` | App through compose, Traefik binary and CrowdSec package like a Linux service install. `--pin`, `--major`, `--hub` apply |
| `tm status`, `tm update --check` | List the Traefik and CrowdSec units and versions |
| `tm restart` | Restarts the container, then the recorded Traefik and CrowdSec units. `tm restart traefik`, `tm restart crowdsec` restart one unit |

With `config.layout: single` no route file is written: add the route in Traefik Manager.

---

## Updating

`tm update` updates everything tm manages. Name a component to update only that one.

| Command | What it does |
|---|---|
| `tm update` | App, Traefik and CrowdSec |
| `tm update app` | Traefik Manager or the agent only |
| `tm update traefik` | Traefik only |
| `tm update crowdsec` | CrowdSec only |
| `tm update --check` | Shows installed and latest versions, changes nothing |

| Install | Traefik | CrowdSec |
|---|---|---|
| Docker modes | Pulls and recreates the `traefik` service | Pulls and recreates the `crowdsec` service |
| `full-native` | Replaces `/usr/local/bin/traefik` | Upgrades the `crowdsec` package |
| `tm-native`, `agent-binary` | After `--adopt` | When tm installed it, or after `--adopt` |

| Flag | What it does |
|---|---|
| `--adopt` | Records a native Traefik (systemd unit and binary) or CrowdSec that tm did not install, so tm updates it |
| `--major` | Lets Traefik move to a new major version. Without it tm stays on the newest release of the installed major, and stops when it cannot read the installed version. On Docker, a `traefik:latest` image is not pulled when a new major version is out or the running version is unknown |
| `--pin v3.8` | Keeps Traefik on a line (`v3`, `v3.8`) or an exact version (`v3.8.1`). `--unpin` removes it |
| `--hub` | Also runs `cscli hub update` and `cscli hub upgrade` |

Every download is HTTPS only, also after redirects, and has a size limit. A Traefik binary update verifies the release checksum, keeps the old binary as `traefik.prev` with its owner and file capabilities, swaps the binary atomically and restarts the unit. If `/ping` does not answer within 30 seconds (or the unit is not active, when Traefik has no ping endpoint), the previous binary is restored. For an adopted Traefik, tm reads the ping endpoint from its unit and static config again before each update, and checks the unit instead when the endpoint does not answer before the swap.

| Traefik binary update | Rule |
|---|---|
| Binary and every parent folder | Owned by root, not writable by group or others, no ACL, no symbolic link. Refused otherwise, before tm runs `traefik version` |
| `tm status`, `tm update --check` as root | Binary or a parent folder others can change: version shows `unknown (binary not root-owned)` |
| Binary from a package (`dpkg`, `rpm`, `pacman`) | Refused: update it with the package manager. `/bin` and `/usr/bin` (`/sbin`, `/usr/sbin`) are both checked |
| Health check | `/ping` only on `127.0.0.0/8`, `::1` or `localhost`. Any other address: the unit must stay active |
| Recorded unit, package, binary | Service unit names, a clean absolute path to a file named `traefik`, no `*`, `?`, `[`. Anything else: tm warns, ignores the record and treats the component as not managed. Run `tm update traefik --adopt` or `tm update crowdsec --adopt` to record it again |

`tm update` exits with an error when the app it just updated is not running, keeps restarting, or stopped answering on its own port. It waits up to 90 seconds, saves its state and prints the status first, and rolls nothing back: check `tm logs`. An app that runs but that tm cannot reach is not an error.

Ctrl-C or SIGTERM during `tm update` stops the build it started (only processes of the build user), saves the state and exits with 130. When the update stopped before its build finished, `tm status` and `tm update --check` say so and the next `tm update` finishes it.

A Linux service update builds as the user that owns the install directory and runs the service, never as root. When they differ, or belong to root, `tm update` stops and prints the steps in [Changing the service user](#changing-the-service-user).

| Path | Requirement |
|---|---|
| Directory tm gives to the service user | Does not exist yet, or already belongs to that user. No symbolic links in the path, parent directories owned by root and not writable by others |
| Existing install directory | Empty, or a checkout of the Traefik Manager repository |

Every `docker compose` call also reads the first of `compose.override.yml`, `compose.override.yaml`, `docker-compose.override.yml` or `docker-compose.override.yaml` in the install directory, like a plain `docker compose up -d` does. The file must be a regular file owned by root, you or the owner of `docker-compose.yml`, and not writable by other users, or tm stops.

An `agent-binary` app update installs the latest agent release only when it is newer than the version the running agent reports. When the agent does not answer, or with an older release, `tm update app --force` installs it anyway.

A CrowdSec update upgrades only the `crowdsec` package (apt, dnf, yum, zypper), restarts it when the version changed and waits for `cscli lapi status`. On Arch, run `pacman -Syu` instead. A Docker image pinned to a tag in `docker-compose.yml` is pulled at that tag, and `tm update` says so.

---

## Trusted proxies

`TRUSTED_PROXIES` lists the peers Traefik Manager accepts `X-Forwarded-*` headers from, so it sees the real client IP. It does not limit outbound connections (health checks, Traefik API, agents).

| Install | Value tm writes | Where |
|---|---|---|
| `full`, `tm-docker` | Subnets of the network `traefik-manager` joins (IPv4, then IPv6), read after `docker compose up --no-start`, before the first start | `.env`, passed as `TRUSTED_PROXIES=${TRUSTED_PROXIES:-}` |
| `tm-docker` with a native Traefik | `127.0.0.1,::1` | `.env` |
| `full-native`, `tm-native` | `127.0.0.1,::1` | `Environment=` in `traefik-manager.service` |
| Agent modes | Not set | - |

| Command | Value unset | Value set |
|---|---|---|
| `tm install` | Writes it as above | - |
| `tm update` | Leaves it unset, asks nothing | Keeps it. Only a subnet tm wrote itself is read again and rewritten if it changed |
| `tm reconfigure` | Asks (below) | Keeps it, same refresh as `tm update` |
| `tm reconfigure --yes`, no terminal | Writes nothing, prints the detected value and how to set it | Keeps it |

`tm reconfigure` asks once:

| Option | Writes |
|---|---|
| Use the detected value | The network subnet, or `127.0.0.1,::1` |
| Keep the current behaviour (default) | `127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7,fe80::/10,100.64.0.0/10` |
| Enter my own list | Comma separated IPs or CIDRs. `*`, `/0`, IPv4 wider than `/8` and IPv6 wider than `/16` are refused |
| Ignore | Nothing, and tm does not ask again |

| Case | tm |
|---|---|
| Set in `.env` (also `export`, `KEY: value`, a bare `KEY`), the compose file, an override, the env file or a drop-in | Keeps it |
| Compose file rendered again (`tm reconfigure`, channel switch) | An existing `TRUSTED_PROXIES` line in `.env` is passed through to Traefik Manager |
| Set in `traefik-manager.service` itself | `tm reconfigure` writes the same value back. A line tm cannot read stops it: move the value to `systemctl edit traefik-manager` |
| Exported in your shell | Ignored, tm runs docker compose without it |
| Subnet cannot be read, `traefik-manager` joins another or a second network, or an override changes its networks | Writes nothing and warns. The install still completes |
| `.env` is a symlink or a hard link | Refused |
| Traefik on another host, or Traefik in Docker in front of `tm-native` | Set it to that address yourself |

Change it later: edit `TRUSTED_PROXIES` in `.env` (or `systemctl edit traefik-manager` for a native install), then run `tm restart`. A value you edit is never changed by tm.

---

## Socket proxy

`restart.method: proxy` adds a `socket-proxy` service (`tecnativa/docker-socket-proxy`, pinned) to the modes that run their own proxy (`full`, `tm-docker`, `agent-docker-traefik`):

| Setting | Value |
|---|---|
| `ALLOW_RESTARTS` | `1` |
| `POST` | `1` |
| `CONTAINERS` | `0` |
| `EVENTS` | `0` |

It can stop, restart or kill any container. It cannot create one. `poison-pill` needs no Docker access at all.

| Install | What to do |
|---|---|
| Created by an earlier tm | Update Traefik Manager to 1.16.0 or newer, then run `tm reconfigure`. `tm doctor` and `tm status` show when this applies |
| Traefik Manager older than 1.16.0 | Keep the old settings until it is updated. `tm install` and `tm reconfigure` pull the newer image first and stop if it is still older |
| Your own proxy, shared with other services | Check what they need before changing it |

---

## Changing the service user

tm does not move an existing install to another user. Change the user by hand, in this order. Replace `traefik-manager` in `id`, `useradd`, `User=` and `chown` with the user it should run as, and the paths with yours. Check first that the directories hold nothing else.

```bash
sudo systemctl stop traefik-manager
id traefik-manager || sudo useradd --system --no-create-home --shell /usr/sbin/nologin traefik-manager
sudo sed -i -e '/^[[:space:]]*User[[:space:]]*=/d' -e 's/^\[Service\]/&\nUser=traefik-manager/' /etc/systemd/system/traefik-manager.service
sudo systemctl daemon-reload
systemctl show -p User traefik-manager | grep -qFx 'User=traefik-manager' && ! systemctl is-active --quiet traefik-manager && sudo chown -hR traefik-manager:$(id -g traefik-manager) /opt/traefik-manager /var/lib/traefik-manager && sudo systemctl start traefik-manager
```

| Check | How |
|---|---|
| The service uses the new user | The last command changes nothing until it does. Remove `User=` from the drop-in files in `systemctl cat traefik-manager`, then run the last two commands again |
| Full native | Use the steps `tm update` prints, they cover Traefik too |
| Traefik files | The user needs to read and write the Traefik files this install uses |
| `restart.method: socket` | Add the user to the `docker` group |
| `native.service_user` | Run `tm reconfigure --section user` and pick what the service now uses, as that user unless it is `traefik-manager` |

---

## Beta channel

Beta tracks the `dev` branch of Traefik Manager, ahead of the next release. It is not offered in the wizard, only as a flag:

```bash
tm install --channel beta        # a new install on beta
tm update --channel beta         # move an existing install
tm update --channel stable       # move it back
```

| Mode | stable | beta |
|---|---|---|
| Docker modes | `:latest` images | `:beta` images |
| Linux service | tracks `main` | tracks `dev` |
| Agent binary | releases only | not available, use the Docker agent |

`tm` stores the channel, so a plain `tm update` keeps an install where it is, and `tm status` shows which channel it is on. Switching rewrites the image tag in `docker-compose.yml`, or checks out the other branch for a Linux service, then updates and restarts. The channel is saved as soon as that is done, also when the update itself fails afterwards. `--channel` works with `tm update` and `tm update app`. Details and what to expect: [Beta](https://traefik-manager.xyzlab.dev/beta).

---

## Existing installs

Installs made by the old `setup.sh` are adopted automatically:

| Install | Adopted when |
|---|---|
| Docker modes | Any `tm` command run in the install directory (see [Commands](#commands)), or with `--dir` |
| Linux service, agent binary | Any `tm` command when no other install and no `tm-state.yml` is found, or `tm install` with the same mode, which then offers update or reconfigure |
| Docker modes, on a host with a Linux service or agent binary | Not adopted while its `tm-state.yml` cannot be used: fix or move that file first. When the service runs from the same directory, tm uses that install instead, from its `tm-state.yml` or, when there is none, from the systemd unit |

Secrets stay in the compose file or unit until the first `tm reconfigure`, which moves them to `.env` (or `/etc/traefik-manager-agent/env` for the binary agent).

---

## What gets created

`.env` holds the secrets and `TRUSTED_PROXIES` (mode 600). `.tm/state.yml` is tm's record of the install, without secrets. Configs, backups, `acme.json`, `traefik.yml` and logs are not tm-owned: `reconfigure` leaves them alone and `uninstall` keeps them unless you `--purge`. A file you edited by hand is never overwritten or removed without being offered first.

```
~/traefik-stack/                          full
- docker-compose.yml
- .env
- .tm/state.yml
- traefik/
  - traefik.yml
  - acme.json
  - logs/access.log
  - config/
    - dynamic.yml                         (single file layout)
    - *.yml                               (directory layout)
- traefik-manager/
  - config/
  - backups/
- crowdsec/acquis.yaml                    (CrowdSec install only)

~/traefik-manager/                        tm-docker
- docker-compose.yml
- .env
- .tm/state.yml
- config/dynamic.yml                      (or config directory)
- backups/

/opt/traefik-manager/                     tm-docker, native Traefik
- docker-compose.yml
- .env
- .tm/state.yml
- config/                                 (manager.yml)
- backups/
/etc/traefik/dynamic/traefik-manager.yml  (route, with hosts.manager)
/etc/systemd/system/traefik-restart.path  (when missing)
/etc/systemd/system/traefik-restart.service

/opt/traefik-manager-agent/               agent-docker
- docker-compose.yml
- .env
- .tm/state.yml
- backups/
- crowdsec/acquis.yaml                    (CrowdSec install only)

/opt/traefik-manager-agent/               agent-docker-traefik
- docker-compose.yml
- .env
- .tm/state.yml
- backups/
- traefik/
  - traefik.yml
  - acme.json                             (TLS enabled)
  - logs/access.log
  - config/dynamic.yml
- crowdsec/acquis.yaml                    (CrowdSec install only)
```

The Linux service keeps its record in `/etc/traefik-manager/tm-state.yml`, the binary agent in `/etc/traefik-manager-agent/tm-state.yml`.

---

## Requirements

| Mode | Needs |
|---|---|
| All | Linux, amd64, arm64 or armv7 |
| Docker modes | Docker and Compose. `tm` offers to install them with Docker's official script, and uses `pacman` on Arch, which that script does not support |
| Linux service | Python 3.11+, `git`, `systemd` |
| Agent binary | `systemd` |

**Docker group:** a shell that was open before Docker was installed is not in the `docker` group yet, so `tm` runs docker through `sudo` for the rest of the run and says so. Log out and back in to stop needing it. Every other command detects the same situation on its own.

---

## Documentation

Full setup guide and configuration reference: [traefik-manager.xyzlab.dev/tm-cli](https://traefik-manager.xyzlab.dev/tm-cli)

Questions, help and release news: [Discord](https://discord.gg/vRQCMrrjtz)

---

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). All pull requests target `dev`. For security issues, see [SECURITY.md](.github/SECURITY.md).

---

## Related

- [Traefik](https://github.com/traefik/traefik) - the reverse proxy
- [Traefik Manager](https://github.com/chr0nzz/traefik-manager) - web UI for managing Traefik
- [Traefik Manager Mobile](https://github.com/chr0nzz/traefik-manager-mobile) - Android companion app

---

## License

GPL-3.0
