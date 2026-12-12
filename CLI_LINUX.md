# FlClash Linux CLI/TUI quick reference

This is the complete Linux CLI/TUI reference. The concise Chinese landing page is [README.md](README.md), with an English version in [README_EN.md](README_EN.md). Runtime help is available through `flclash --help`, `flclash COMMAND --help`, and `flc --help`.

## Build and install

```bash
git submodule update --init --recursive
make cli-linux
./dist/flclash
```

`dist/flclash` is the manager and `dist/flc` is the command-wrapper entry point. Keep `dist/data/` beside a portable build. Native packages install `/usr/bin/flclash`, `/usr/bin/flc`, documentation, and bundled Geo data. `make package-linux` builds deb, rpm, Arch, Alpine apk, OpenWrt ipk, and portable archives with nFPM; see [packaging/README.md](packaging/README.md) for dependencies and supported architectures.

Portable installs accept relative directory arguments but store absolute command-link targets. Reinstalling even the same version stages a complete fresh instance and switches command links atomically; old instances remain available to running processes. Failed staging or link switches preserve/restore the previous commands.

## TUI language

In **Settings → Language**, ↑↓ highlights a language; Enter saves and switches this frontend immediately; Esc cancels. English is the default and the first choice. The Settings row always includes the English word **Language**.

Choices: English (`en`), Simplified Chinese (`zh-Hans`), Traditional Chinese (`zh-Hant`), Russian (`ru`), Persian (`fa`), Burmese (`my`), Turkmen (`tk`), Urdu (`ur`), Hindi (`hi`), Spanish (`es`), Arabic (`ar`), French (`fr`), Bengali (`bn`), Portuguese (`pt`), Indonesian (`id`), German (`de`), Japanese (`ja`), Nigerian Pidgin (`pcm`). Translations are initial drafts, not native-speaker-certified.

The setting is stored separately in `.flclash-tui-preferences.json` under the data directory (`--home`), with atomic writes and mode `0600`. It does not change subscription YAML, restart Core/SSH, or trigger network probes. Other frontends keep their current language until restarted. Unknown/missing language settings fall back to English; malformed preferences generate a warning and are not silently overwritten.

Shortcuts, layout direction, commands/help, JSON, and stored names/paths/IPs/logs remain unchanged. Terminal displays remove untrusted control sequences; API identifiers retain their original bytes. Combining characters and emoji use grapheme-safe clipping/editing. Arabic, Persian, Urdu, and other complex scripts remain in logical Unicode order: correct bidirectional display and shaping depend on your terminal and font. If display is unreadable, choose **Language → English**.

## Process model

- **Backend** is the detached per-user coordinator and the only managed writer of shared YAML/state and System proxy settings.
- **Core** is Mihomo and its traffic listeners. It may be stopped while Backend stays running.
- **System proxy** changes supported Linux desktop HTTP/HTTPS settings; it is not the same as starting Core.
- **TUN** is a separately leased user- or system-scoped entry managed by the packaged root helper.
- **Proxy port** is Mihomo's `mixed-port`: one port accepts HTTP and SOCKS5 proxy clients.

CLI and TUI frontends submit revisioned transactions to Backend over a private Unix socket. Backend validates, writes atomically, reloads Core, and rolls back on failure. Multiple TUI frontends may attach to the same Backend, but only one Backend is allowed per user.

Managed proxy listeners accept only loopback sockets owned by the Backend UID. Each user therefore sees and closes only connections accepted by that user's Core. Port conflicts do not prevent a second user from starting: Backend keeps the configured port as the preference and selects a free runtime port.

Managed Core keeps rule execution enabled in every mode so the UID guard cannot be bypassed: `global` and `direct` are implemented as outbound policies; switching back to `rule` restores the subscription rules. TUN status reports the actual active lease. A stopped Core can retain a requested TUN setting for its next start (`tun_requested` in Backend IPC), without claiming that TUN is currently running.

Lifecycle keys and commands:

```text
q in TUI                 exit and clean up only this frontend process
close TUI terminal       exit and clean up only this frontend process
Ctrl+C in managed TUI    stop Backend + Core + SSH tunnels, disconnect all frontends, wait for cleanup
flclash core stop        stop Core, keep Backend
flclash backend stop     stop Backend + Core; SSH tunnels stay up
flclash shutdown         alias for backend stop (SSH stays)
flclash ssh disconnect   stop SSH tunnels only
flclash exit             stop TUI frontends, Backend, Core, and SSH tunnels; remove runtime state
```

## Core command map

```bash
flclash                          # open TUI
flclash core status
flclash core start
flclash core stop
flclash core restart
flclash core reload [--config PATH]

flclash backend status
flclash backend start
flclash backend restart
flclash backend stop
flclash backend logs
flclash backend clients
flclash exit

flclash status [--json] [--watch]
flclash logs [--lines N] [--follow]
flclash logs clear
flclash logs export
```

Dashboard-equivalent commands:

```bash
flclash sys status|on|off
flclash tun status|on|off
flclash mode                         # get
flclash mode rule|global|direct|silent
flclash port                         # get
flclash port PORT|off
flclash flc status
flclash flc select NAME            # optional override; Proxies selection also sets this
flclash flc test
flclash flc env
flclash net show|refresh|delay|speed
```

`net delay` warms the active route, takes five RTT samples, and reports
the median and mean successive-sample jitter. `net speed` measures aggregate
Cloudflare download throughput across four concurrent streams, stopping after
99,999,999 bytes or five seconds. Both commands use the Backend's active runtime
Proxy port, including an automatically selected fallback port. In `silent`
mode they use the authenticated private FLC listener, so the reported public IP,
latency, and throughput describe the selected flc group rather than the
machine's direct connection.

Profiles and configuration:

```bash
flclash profile list [--json]
flclash profile current [--json]
flclash profile import URL
flclash profile import-file /path/to/nodes.txt
flclash profile use NAME
flclash profile update [NAME]
flclash profile rename NAME NEW_NAME
flclash profile edit [NAME]
flclash profile delete NAME
flclash profile link --config PATH URL

flclash config path|show|validate|edit|backup|restore
flclash check --config PATH
```

Proxy state, History, and connections:

```bash
flclash proxy groups [--json]
flclash proxy nodes GROUP [--json]
flclash proxy select GROUP NODE [--json]
flclash proxy delay NODE [--test-url URL] [--json]
flclash proxy delay --group GROUP [--test-url URL] [--json]
flclash proxy speed NODE [--json]
flclash proxy speed --group GROUP [--json]
flclash proxy providers [--json]
flclash proxy provider update NAME [--json]

flclash history show [--follow] [--json] [--source mixed|proxy|ssh] [--state all|active|done] [--search TEXT] [--limit N]
flclash history clear [--source mixed|proxy|ssh]
flclash connections show [--json] [--source mixed|proxy|ssh]
flclash connections close ID
flclash connections close all [--source mixed|proxy|ssh]
```

Proxy options can precede or follow names (`proxy nodes GROUP --json`, `proxy select GROUP NODE --json`); `--` ends option parsing for names beginning with `-`. `proxy list` remains an alias for `groups`. Invalid commands, arguments, and options fail before contacting Backend. Use `flclash proxy COMMAND --help` for subcommand usage.

`--json` writes JSON only to stdout; failures go to stderr. Groups keeps the controller's `/proxies` response and nodes keeps `{group, now, nodes}`. Select returns `{group, node}` (managed selection also returns `revision` and `flc_outbound`); delay returns `node`, `median_millis`, `jitter_millis`, `min_millis`, `max_millis`, `samples`; speed returns `node`, `bytes`, `duration_millis`, `bytes_per_second`, `complete`. `--group` prints one result per node in that group's order and uses the same measurements; a missing group fails, a node error stays on that node's line. Group JSON is an array of those objects plus `error` when a node fails. Managed selection uses Backend's revision-checked transaction. `--controller URL --secret SECRET` targets only that explicit controller; external-controller speed tests are not supported. `proxy providers` lists Mihomo proxy providers and `proxy provider update NAME` refreshes one. Run applications through `flc COMMAND` or `flc ssh COMMAND`, not `flclash proxy curl`.

```bash
flclash settings show
flclash settings set allow-lan|ipv6|unified-delay|tcp-concurrent on|off
flclash settings set log-level silent|error|warning|info|debug
flclash settings set tun-scope user|system
flclash traffic reset
```

`settings set` changes one profile field through the same revision-checked Backend transaction as the TUI. It does not replace `tun`, `port`, `mode`, or `sys`. `tun-scope` is refused while TUN is on. `logs clear` truncates the managed log, `logs export` writes a copy under the data directory, and `traffic reset` clears Backend traffic counters.

History is Backend's shared, persistent, up-to-500-entry record. It contains active and recently completed **proxy** (Mihomo) and **ssh** (independent reverse-proxy) flows, not HTTP bodies. Filter with `--source mixed|proxy|ssh` (default mixed). Backend reloads it after restart; restored entries begin as completed until they are seen active again. `history clear` clears matching memory and disk entries without closing connections; `connections close all` closes matching live flows and does not erase History. Close an `ssh:` id through the SSH relay; other ids go to Mihomo. TUI Connections uses `f` for source; History keeps `f` for all/active/completed and uses `o` for source.

Authenticated loopback traffic from the private silent-mode FLC listener is included even when Mihomo cannot resolve its process UID; unknown UID traffic from any other inbound remains hidden outside system-scoped TUN. Connections and History show the complete route from the selected node through its proxy group. `flclash port` prints the configured port; `flclash status --json` exposes both `configured_proxy_port` and the possibly reallocated `active_proxy_port`.

`profile import` and `profile import-file` accept Mihomo/Clash YAML, raw URI lists, standard or URL-safe Base64-wrapped YAML/URI lists, SIP008 JSON, supported sing-box/Xray JSON outbounds, and common Surge/Quantumult X/Loon proxy lines. Local files may use any extension and are converted into a copied `.yaml` profile without modifying the source; duplicate file names gain `-2`, `-3`, and so on, while duplicate node names are renamed deterministically. Every converted node is validated by Mihomo, and an unsupported or malformed node rejects the whole import instead of being silently dropped. Internal `.flclash-silent-runtime-*` and `.flclash-managed-runtime-*` YAML files are never shown as Profiles.

For URL subscriptions, Profiles also stores the provider's `subscription-userinfo` response header when present. Selecting a linked profile shows upload/download usage, quota, remaining traffic, expiry, and when the metadata was last fetched; `flclash profile list --json` exposes the same data. Import and `U`/`profile update` refresh it, including clearing old values when the provider omits the header. Local YAML files do not carry account limits or expiry, so those values are never inferred from the rules.

Profile options can precede or follow names. `--json` returns structured output
for every profile command except interactive `edit`. Mutations require the
selected data directory to match the running Backend; an explicit `--directory`
never silently redirects an import into another directory.

TUN scope is explicit:

```bash
flclash tun on              # current UID; same as: tun user on
flclash tun user off
flclash tun system on       # Polkit authorization; exclusive for the machine
flclash tun status
```

Multiple user-scoped leases may coexist. A system-scoped lease conflicts with every other TUN lease and is released automatically when its owning Backend exits. User scope restores after Backend restart; system scope stays off until authorized again. Debian, RPM and Arch packages install `flclash-tun-helper.service`; Alpine installs an OpenRC helper. TUN requires a suitable kernel, cgroup v2 and routing tools. Portable and OpenWrt IPK installations retain non-TUN features and do not install a privileged helper.

Other commands:

```bash
flclash geo status|update
flclash env [--json]
flclash doctor [--json]
flclash completion bash|zsh|fish
flclash update --check
flclash update [--yes] [--download-only]
flclash run [--config PATH]            # advanced foreground mode
flclash version
```

Updates follow the package database owner of the running executable: Debian,
RPM (dnf/dnf5/yum/zypper), Arch, Alpine or OpenWrt opkg. Package name, version,
architecture and GitHub asset digest are verified before installation. Managed
portable installations update their recorded directories and switch both command
links atomically. Older portable installations need one installer rerun to record
their locations. Unmanaged executable copies are rejected instead of updating an
unrelated system package; inspect `type -a flclash flc` when versions differ.

Compatibility aliases include `service`, `system-proxy`, `outbound-mode`, `mixed-port`, `requests`, `connections close-all`, and `flclash exec -- COMMAND`. Prefer `backend`, `sys`, `mode`, `port`, `history`, `connections close all`, and `flc COMMAND` in new scripts.

## Silent mode and `flc`

`silent` is the default. It does not proactively take over user network connections: ordinary applications remain direct and only `flc`-prefixed commands use FlClash. Backend disables System proxy, TUN, LAN/DNS/controller/user listeners in a temporary runtime overlay. `flc` uses the same proxy group you select in Proxies: pick a node there, and silent traffic follows that group's current node. Starting Core, or the first `flc COMMAND`, auto-selects the first usable group when none has been chosen yet. After that it exposes one authenticated loopback listener on the same runtime Proxy port used by native modes; before listeners start it exposes no traffic entry, and Backend remains available with Core stopped. The shared YAML is not modified.

```bash
flclash core start
# In TUI Proxies, select a node; flc follows that group
flc curl https://example.com
```

Outside silent mode, `flc` uses the normal Proxy port. It sets `HTTP_PROXY`, `HTTPS_PROXY`, and `ALL_PROXY` only for the child process. It verifies the entry and fails closed instead of silently running direct. Applications must support proxy environment variables. Use an explicit shell for pipelines:

```bash
flc sh -c 'curl -s https://example.com | jq .'
```

### Independent SSH command proxy

SSH profiles and tunnels are independent of Mihomo, subscriptions, Core state,
and the normal `flc` proxy. The machine running FlClash is always the traffic
source and the configured SSH host is the network exit. For a persistent
tunnel, FlClash exposes one loopback-only proxy and connects it to a
hidden OpenSSH dynamic SOCKS5 forward. The public port accepts HTTP CONNECT,
absolute-form HTTP, and SOCKS5 (`socks5://` and `socks5h://`) on the same
address. `flc ssh` injects
`http://127.0.0.1:PORT` into the local child command's upper- and lower-case
proxy environment. For example, if FlClash runs only on B and the profile points
to A, B's selected traffic exits through A; A only needs an SSH server:

```bash
flclash ssh import
flclash ssh add home A --user user --port 2222 --local-port 1080 --password
flclash ssh default home
flc ssh curl https://example.com

# Strict direct: refuse when the SSH host reports a transparent FlClash TUN
flc ssh -d curl https://example.com

flc ssh -u home git ls-remote https://github.com/owner/repository.git

# Encrypted key plus SSH password (including publickey,password MFA servers)
flclash ssh add school A --user user --identity ~/.ssh/id_ed25519 --passphrase --password
flclash ssh list
flclash ssh test home
ALL_PROXY=http://127.0.0.1:1080 curl https://example.com
ALL_PROXY=socks5h://127.0.0.1:1080 curl https://example.com
flclash ssh disconnect home
```

### SSH reverse proxy

B is the machine running FlClash. On A, the machine that already has internet, open a SOCKS5 listener on B with remote dynamic forwarding. Do not use `-D` for this direction; `-D` listens on A.

```bash
ssh -f -N -o ExitOnForwardFailure=yes -R 127.0.0.1:10808 -p PORT USER@B
```

On B, open the TUI and choose **SSH → Capture**. To list the live forwards from
the shell, run:

```bash
flclash ssh attach --list
```

`--list` and the TUI Capture row should show `INBOUND` for `127.0.0.1:10808`. Traffic from B leaves through A. Capture only sees SOCKS already listening on this FlClash machine: `ssh -D` or ControlMaster here, or an inbound `ssh -R`. `ssh -D` on A is invisible to B.

`--local-port PORT` gives persistent connections a stable loopback proxy
address for other local applications. Use `--local-port auto` to return to
automatic allocation. Temporary `flc ssh -u` tunnels always use an automatic
port, so they cannot steal the persistent application endpoint. Fixed-port
conflicts fail closed instead of silently choosing another port.
The relay counts tunneled bytes and records each proxy flow, so the SSH Dashboard can
show 30-sample live speed and cumulative totals, and Connections / History
list the same flows beside Mihomo proxy traffic, without root, eBPF, packet
capture, or changes to the remote SSH server.

`flc ssh COMMAND` only hands traffic to the SSH host. The host decides whether
its Clash/TUN/routing policy handles the post-decryption connection. `flc ssh
-d COMMAND` is the explicit direct path: before executing, it invokes the
read-only `flclash ssh probe --json` capability on the headless SSH host and
refuses if FlClash is unavailable, incompatible, or reports a transparent TUN.
This fail-closed check prevents a TUN-captured flow from being labelled direct.
Both persistent and temporary (`flc ssh -u NAME`) commands support `-d`.

`flc ssh COMMAND` opens the default SSH profile, or the only configured
profile, as a persistent tunnel when none is connected. A new command can wait
briefly for the open tunnel to recover before starting.
`flclash ssh connect` without a name uses the same resolution. If that host
already has a live OpenSSH ControlMaster (for example
`ControlMaster auto` in `~/.ssh/config`), connect reuses it: FlClash only adds a
dynamic SOCKS forward and the local traffic relay. `flclash ssh attach [NAME]`
does the same capture and never starts a second login. Idle refresh and `ssh list` do not scan. Detach (`ssh disconnect` or `flclash exit`) cancels a ControlMaster
forward or stops only the local relay for a captured SOCKS (`-D` or `-R`), and leaves the
user's SSH or VS Code session running. A plain interactive `ssh user@host`
without ControlMaster, `-D`, or `-R` cannot be captured. Capture also recognizes live
ControlMaster sockets from process `ssh -S`/`-M`/`ControlPath`, from `ssh -G`
(including VS Code `-F` temp configs), and from `~/.ssh/sockets`, `~/.ssh/cm`,
and `/tmp/ssh-*` (not ssh-agent sockets or private keys). Default VS Code
Remote-SSH exposes a local SOCKS (`-D 0` on 127.0.0.1 or `::1`); Capture can
attach to that. On WSL2 with mirrored localhost, Capture also sees Windows
`ssh.exe -D` from VS Code Remote-SSH (the client is not a Linux `/proc` ssh).
It does not treat mihomo/Clash mixed-port as an SSH SOCKS. `ssh connect` and
`flc ssh` reuse that live ControlMaster or SOCKS instead of starting a second
login. If VS Code is connected with neither
multiplexing nor `-D`, add `ControlMaster auto` and `ControlPath ~/.ssh/cm-%C`
to `~/.ssh/config`, reconnect, then capture again. `-u NAME` creates a
separate temporary tunnel and HTTP/SOCKS proxy for that command and closes
them afterwards. With Backend running, its flows appear under SSH in Connections
and History. An existing persistent tunnel remains open. Commands must
support proxy environment variables and an HTTP proxy. Tunnel setup is fail-closed, so
a failed SSH connection never runs the command directly. `flclash ssh import`
copies concrete OpenSSH `Host` entries from `~/.ssh/config`. `--jump HOST`
sets ProxyJump without burying it in raw OpenSSH options. OpenSSH's TCP connection
timeout defaults to 15 seconds (`ConnectTimeout` can override it), while the whole
connect operation has a 30-second deadline, including authentication and forwarding.
Control helpers are bounded to 5 seconds; remote probes to 10 seconds. Managed
connections use OpenSSH keepalives every 10 seconds when idle, with three
unanswered probes before disconnecting. The SSH profile can override both settings.

An active persistent relay keeps the same loopback proxy address across SSH
disconnects, including when its local port was assigned automatically. For a
FlClash-managed tunnel, it retries in the background using the saved SSH
profile. Authentication errors pause retries for user attention. A captured
forward waits for the original SSH client. For `-D`, the relay can find a
single replacement listener for the same SSH host and jump host, even if the
SOCKS port changed. For `-R`, use a fixed reverse port
such as `10808` so the relay can resume automatically when that port returns.

On systems with Linux socket diagnostics, the relay checks the local listener
without opening extra SSH channels after the first SOCKS handshake. It repeats
the handshake if a connection attempt fails or socket diagnostics are unavailable.
A timeout during this check leaves existing transfers open.

If your SSH client runs a plain `ssh -R` command, start it again after it exits
or supervise it on the client side:

```bash
AUTOSSH_GATETIME=0 autossh -M 0 -N -o BatchMode=yes \
  -o ExitOnForwardFailure=yes -o ServerAliveInterval=10 -o ServerAliveCountMax=3 \
  -R 127.0.0.1:10808 -p PORT USER@B
```

This example assumes key authentication and a known host key. Apps that are
still running can send new requests through the original proxy as soon as the
tunnel returns. Connections on the lost transport are closed so the app can
retry interrupted requests.

When switching from a running or recovering relay, FlClash prepares the target
before committing the switch. A failed attempt leaves the old proxy address and
recovery in place, including when both profiles use the same local port.
Quitting a frontend cancels its unfinished connects and leaves committed
tunnels running. A full exit also cancels SSH connects from other FlClash
processes and cleans up owned relays, helpers, and askpass files. External SSH
clients and their forwards remain running.

`--user` is required for new profiles; the compatibility form `user@host` is
still accepted and split into Username and Host. Legacy bare-host profiles are
marked incomplete until a Username is added instead of silently inheriting the
current Linux user. `--passphrase` reads the private-key passphrase and
`--password` reads the SSH server login password; both are confirmed without
terminal echo and may coexist. Unencrypted keys need no passphrase. An encrypted
key without a saved passphrase prompts once in the TUI or CLI terminal and does
not save the answer. A specified key is tried before a saved login password,
which remains available for fallback or `publickey,password` MFA. Without a
saved login password, password authentication is disabled rather than allowing
OpenSSH to take over the terminal. Profiles are stored separately in mode-`0600` `.flclash-ssh.json`;
list/status/TUI/log output exposes only set flags or `********`. Key files,
ssh-agent, and safe `--option KEY=VALUE` OpenSSH settings are also supported.
New hosts default to `StrictHostKeyChecking=accept-new`: the first key is added
to `known_hosts`, while a later key change is rejected. Set an explicit
`StrictHostKeyChecking=...` profile option to override this policy.
OpenSSH stdout/stderr never writes directly over the TUI. Non-fatal diagnostics,
including post-quantum key-exchange warnings from newer OpenSSH releases, are
kept in Logs; connection failures show a short error with full sanitized output
available there.
WSL-mounted private keys commonly appear as mode `0777`, which OpenSSH refuses.
Copy such a key from `/mnt/c/...` into `~/.ssh/` and set mode `0600`; FlClash
detects open permissions before attempting authentication and reports this fix.

The SSH TUI keeps a compact profile list above one detail view. The detail is
empty on entry; Up/Down moves only the list highlight, and Enter opens the
highlighted profile. Once opened, the detail stays on that profile until
another profile is opened with Enter. It shows the
tunnel's local HTTP/SOCKS proxy, the SSH host's `Proxy Inet IP`, the public
`Proxy IP` seen through that proxy, live upload/download speed, cumulative
relay totals, and
an expanding relay-traffic graph. Disconnected profiles hide the network
metrics. Opening a profile refreshes only local relay statistics; pressing
`n` in the detail view explicitly checks the two proxy IPs. The remote inet
IP requires a FlClash probe on the SSH host; captured SOCKS5 tunnels do not
provide it. Tab cycles sidebar, list, and detail focus;
Shift+Tab reverses it. In the list, Enter connects a disconnected profile or
focuses the detail of a connected one without disconnecting. `n` adds, `e`
edits, `u` toggles default, and `x` deletes. A `*` marks the default profile.
With detail focused, Up/Down moves through the tunnel, proxy port, and metric rows. Enter on the tunnel connects or disconnects. Enter on the proxy port edits it in place, as a number or `auto`, and keeps the SSH session. Enter on Proxy IP checks the addresses, the same as `n`. Inet, speed, and traffic totals stay on screen without an action. Esc returns focus to the list,
then to the sidebar. Captured `-D` exits at the SSH server; captured `-R`
exits at the SSH client, and the TUI labels the direction. In the form, use
`Up/Down` or `Tab` to select a row and
`Enter` to edit or confirm it. Key-passphrase and SSH-password replacements are
entered twice and stay masked; `c` stages removal of the selected secret.
OpenSSH options are separate rows: use the
add row to create one and `x` to remove the selected option. Select Save to
commit or press `Esc` to discard the form. Deletion also stays in the TUI and
requires `Enter` confirmation; `Esc` cancels it.

A connected SSH profile opens as `CONNECTED · READ ONLY`; disconnect it before
editing. `flclash ssh edit` enforces the same rule. Selecting another profile
is an explicit tunnel switch: FlClash stops the previous tunnel before starting
the new one, which also permits profiles to share one fixed local SOCKS5 port.
If the new tunnel fails, FlClash attempts to restore the previous tunnel and
reports both errors if restoration also fails. Concurrent editors are rejected
instead of silently overwriting a newer profile.

Live `flclash port PORT` changes are Backend transactions: target TCP/UDP availability, the new listener, old-listener closure, and managed System proxy are checked, with rollback on failure. Listener recreation is not a zero-gap handoff.

## TUI pages and keys

```text
1 Dashboard     Core/System proxy/TUN/Mode/Proxy port/network/memory/30-sample traffic chart
2 SSH           profile list + tunnel, proxy IPs, live speed, and traffic graph
3 Proxies       groups/nodes/Providers, selection, delay and speed tests
4 Profiles      import URL/local profile, activate, update, rename, edit, delete non-active
5 Connections    active flows, summaries, search, details, confirmed close actions
6 History        shared persistent flows, summaries, search/filter, details
7 Logs           persistent Backend + TUI events, search/filter/details/export/clear
8 Settings       complete traffic/Core/System proxy settings
9 Maintenance    YAML edit, backup/restore, Geo, traffic reset, update check
```

```text
←/→, Tab       switch navigation/content      ↑↓ or w/s    move
Enter           open/apply selected row        Esc           back
r / R           refresh / reload config         ?             help
[/]             Proxies views                   PgUp/PgDn     Dashboard scroll
d / v           page-scoped delay / speed       n             network/import
/ / f           search / page-scoped filter
Ctrl+N          notification history/details
S / c / t / m   System proxy/Core/TUN/mode list p, +, -       Proxy port
U, F2/u, e      update/rename/edit Profile; SSH u sets default
x               delete Profile/SSH; clear page data
q               exit only this TUI               Ctrl+C        exit TUIs + Backend + Core + SSH
```

Reopening restores the last visited tab. The SSH page also restores its list
highlight, opened dashboard, list/detail focus, and selected detail row from
`.flclash-tui-preferences.json`. Profiles are matched by name; deleted profiles
fall back to Capture, and unavailable detail rows return to the tunnel row.
Restoring the view reads local status without connecting or discovering SSH
sessions. Other pages reopen at their initial row.
Failed view saves show a warning without discarding the current view; the next
idle refresh retries. Repeated failures do not reopen an acknowledged warning
until saving succeeds. A final failure on exit is reported after the terminal
has been restored.

The Dashboard overlays upload (blue), download (green), and overlap (cyan) as
line-only curves above a white dotted baseline on one shared-scale, 30-sample
chart. The colored `↑` and `↓` speed values above the chart act as its legend.
`Rule route`/`Silent route` and `Cloudflare DL` are selectable with ↑/↓ or
`w`/`s`; Enter runs the selected test, while `d` and `v` remain direct shortcuts.
Compact terminals expose the chart and selected rows through automatic
Dashboard scrolling, and the layout remains operable down to `40x10`.
Long-running tests run outside the input loop; group speed tests are serial and
each node uses four download streams for at most 100 MB or five seconds. Delay
tests use five samples and show median/jitter when space permits.

Operation progress, results, warnings, and errors appear as non-blocking,
color-coded summaries at the lower right. `Ctrl+N` opens the latest 50 entries
inside the existing TUI frame: ↑/↓ selects an entry, PgUp/PgDn scrolls its full
message, Enter confirms it, and Esc returns to the unchanged underlying page.
Notifications are also written to Logs; repeated progress for one operation
updates and moves its own history entry instead of creating duplicates.
Core, SSH, delay, and speed tasks keep separate progress notices; one task's
completion does not overwrite another task's failure.

Application events use timestamped INFO/WARN/ERROR records. The TUI reads the
persistent Backend log and its rotated backup through the private versioned IPC,
then merges current frontend events. The Backend log rotates at 5 MiB and keeps
one backup. `/` searches text, `f` filters levels, Enter opens the full record,
and clear removes both persistent files after confirmation. Subscription URLs,
YAML contents, and FLC credentials are not logged.

Selecting Mode, or pressing `m` on Dashboard/Settings, opens the `rule`, `silent`, `global`, and `direct` list before making any change. Use ↑/↓ or `w`/`s` and press Enter to confirm.

Settings and port drafts belong to the Backend instance, revision, and active
profile shown when editing started. If another frontend changes that state or
Backend restarts, saving is rejected and input is retained. Note any values you
want to keep, cancel input with Esc, and press uppercase `R` to reload the current
configuration before editing again. A successful reload discards old staged
settings. Lowercase `r` only refreshes the view; it does not rebase a draft.

## Data and advanced external mode

Default data lives in `~/.config/flclash/`. The Backend socket and single-user
ownership lock normally live in `/run/user/<UID>/flclash/`. If FlClash started
with the temporary runtime directory, it continues using it when the system
creates `/run/user/<UID>`. `--directory` and `--config` select managed data;
they do not create a second Backend.

To inspect a separately managed Mihomo instance:

```bash
flclash tui --no-start --controller 127.0.0.1:9090
flclash proxy groups --controller 127.0.0.1:9090
flclash proxy select --controller 127.0.0.1:9090 GROUP NODE
```

This external mode does not own FlClash's shared YAML, Backend, or System proxy. Keep external controllers bound securely and provide `--secret` where required.
