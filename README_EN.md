# FlClash TUI

[中文首页](README.md) · [Full documentation](CLI_LINUX.md) · [Releases](https://github.com/yqlay/flclash-tui/releases)

[![Release](https://img.shields.io/github/v/release/yqlay/flclash-tui?style=flat-square)](https://github.com/yqlay/flclash-tui/releases)
[![Downloads](https://img.shields.io/github/downloads/yqlay/flclash-tui/total?style=flat-square)](https://github.com/yqlay/flclash-tui/releases)
[![License](https://img.shields.io/github/license/yqlay/flclash-tui?style=flat-square)](LICENSE)

A Mihomo terminal manager for Linux, SSH, and headless hosts. Run `flclash` for the full-screen TUI. The default mode is **silent**: only `flc COMMAND` uses the proxy.

The TUI defaults to English. In **Settings → Language**, use ↑↓ to highlight, Enter to save and switch immediately, or Esc to cancel. There are 18 language choices, including Simplified/Traditional Chinese and Nigerian Pidgin. Translations are drafts; complex scripts require terminal/font support. **Language / English stays accessible**. Commands and logs remain in English.

## Can't run Codex / Claude on headless Linux? One `flc` is enough

On many networks, installing Codex or even running `codex` directly just fails.

That looks like this:

<p align="center">
  <img src="readme-assets/photo-1.png" alt="Codex failing to connect without a proxy" width="920">
</p>

Hand-writing proxy env vars is messy. FlClash TUI's path for headless Linux is direct: import a subscription, pick a node, then start the command with `flc`.

## Who it is for

- Remote Linux, cloud VMs, lab machines, or WSL, with a subscription already in hand;
- Proxying only chosen commands such as Codex, Claude, git, or npm;
- Leaving other services, containers, and SSH sessions on the machine alone;
- Failing closed when the listener, Core, or node is down, instead of silently going direct.

## Step 1: Install before you have a proxy

```bash
curl -fsSL https://raw.githubusercontent.com/yqlay/flclash-tui/main/install.sh | bash
```

Force a portable installation:

```bash
curl -fsSL https://raw.githubusercontent.com/yqlay/flclash-tui/main/install.sh | bash -s -- --method portable
```

The installer selects the package manager automatically. AMD64 and ARM64 builds include:

| System | Package |
| --- | --- |
| Debian / Ubuntu | `.deb` |
| Fedora / RHEL / Rocky / AlmaLinux / openSUSE | `.rpm` |
| Arch / Manjaro / Arch Linux ARM | `.pkg.tar.zst` |
| Alpine | `.apk` |
| OpenWrt with opkg | `.ipk`, matching the firmware architecture |
| Other Linux, including Gentoo / Void / Slackware / NixOS | Portable `.tar.gz` |

If GitHub is unstable, download a matching package from [Releases](https://github.com/yqlay/flclash-tui/releases), copy it over, and install with the system package manager. Alpine/OpenWrt need Bash, curl and CA certificates to run the installer. OpenWrt systems using apk need the portable archive, not the Alpine APK. Other CPU architectures are not release targets; see [package notes](packaging/README.md).

Use `flclash update --check` to check for updates. `flclash update` selects the package format of the running installation and asks for confirmation. Older portable installations need one reinstall using the portable command above. Upgrades preserve profiles, SSH settings, and the language preference. Reopen the TUI afterwards. If the version is unexpected, inspect old command entries with `type -a flclash flc`.

## Step 2: Import a subscription and pick a node

Run `flclash` to open the TUI. In **Profiles**, import a subscription URL or local file, select it, and press Enter to activate. Then in **Proxies** pick a group and node (press `d` to test delay). Dashboard should stay on `silent` so other programs are left alone. Focus **Core** and press Enter to start it. Other modes also need **System proxy**.

<p align="center">
  <img src="readme-assets/photo-3.png" alt="Start Core in silent mode" width="920">
</p>

<p align="center">
  <img src="readme-assets/photo-2.png" alt="Dashboard in silent mode with Core running" width="920">
</p>

Headless hosts default to `silent`: system proxy and TUN stay off, and only commands you prefix with `flc` use the proxy.

When the subscription provider supplies usage metadata, **Profiles** shows used traffic, quota, and expiry. Local files or subscriptions without that metadata remain unknown; the app does not guess quotas.

```bash
flc example_command
```

If the command needs sudo:

```bash
flc sudo -E example_command
```

`-E` keeps the proxy environment variables under sudo.

Silent mode uses an authenticated private loopback listener. You do not need to expose a port on the LAN or the public internet. If the listener, Core, or node is down, `flc` errors and refuses to run instead of sending the command out direct.

## Step 3: Run Codex or Claude

```bash
flc codex
flc claude
```

After `flc codex` connects:

<p align="center">
  <img src="readme-assets/photo-4.png" alt="flc codex connected successfully" width="920">
</p>

The Dashboard traffic graph updates, and **Connections** lists both proxied and SSH reverse-proxy sessions (`f` filters proxy / ssh):

<p align="center">
  <img src="readme-assets/photo-5.png" alt="Connections page showing proxied sessions" width="920">
</p>

`flc COMMAND` sets uppercase and lowercase `HTTP_PROXY`, `HTTPS_PROXY`, and `ALL_PROXY` for that command only (and for children of `flc bash`). The same wrapper works for ordinary tools:

```bash
flc git clone https://github.com/owner/repository.git
flc npm install
flc curl https://example.com
flc sh -c 'git fetch --all && npm ci'
```

To run several commands in a row without repeating `flc`, open a proxied shell:

```bash
flc bash

# child commands inside this shell inherit the proxy
codex
claude
git push
```

Leave the shell and the environment variables disappear. Other shells, system services, Docker containers, and existing connections for this user are untouched.

## When you are done

```bash
flclash exit    # stop this user's frontends, Backend, Core, and SSH
```

Or open the TUI with `flclash` and press `Ctrl+C`.

No proxied shell environment is left behind. Next time, start `flclash` again, then run `flc codex` or `flc claude`.

Press `q` in the TUI, or close that terminal, to leave only the current frontend. Backend stays up, so `flc` still works.

## Desktop / system-wide proxy

To send ordinary apps such as a browser through the proxy, switch Dashboard mode to `rule` or `global`, then enable **System proxy** or TUN. On headless hosts, prefer `flc` above.

## SSH proxy

Run FlClash only on the machine whose traffic needs proxying, and use another already-online host as the SSH peer. `flc ssh COMMAND` then leaves through that host's network. The local machine does not open a public proxy port; the peer only needs SSH. If that host already has an OpenSSH ControlMaster or an `ssh -D` / VS Code SOCKS listener, `connect` / `attach` reuse it instead of opening a second login. A plain interactive `ssh` without ControlMaster, `-D`, or `-R` cannot be captured.

## SSH reverse proxy

B is the machine that needs a proxy. On A, turn TUN on (`rule` or `global`), then:

```bash
ssh -f -N -R 10808 -p PORT USER@B
```

No `LD_PRELOAD`. Traffic leaves through A and follows A's rules. Direct ranges such as `172.16.0.0/12` stay direct.

On B, use Capture on the SSH page, or:

```bash
flclash ssh attach --list
flclash ssh attach
```

The list should show `INBOUND`. The proxy is the `http://127.0.0.1:PORT` that attach prints. `ssh -D` listens on A's own `127.0.0.1`; attach on A. B cannot see it.

```bash
flclash ssh import                 # import Host entries from ~/.ssh/config
flclash ssh add home host --user user --password --local-port 1080
flclash ssh default home
flclash ssh attach                 # capture a live ControlMaster, ssh -D / VS Code SOCKS, or ssh -R reverse proxy; never start a new login
flc ssh curl https://example.com   # opens the default profile; recovers on the same local port

# Follow host policy by default; -d allows direct only when the host FlClash TUN is off
flc ssh -d curl https://example.com

flclash ssh add school host --user user --jump bastion --identity ~/.ssh/id_ed25519 --passphrase --password
flclash ssh test                   # open the tunnel and run a SOCKS5 handshake
flclash ssh disconnect home        # SSH only; flclash backend stop leaves tunnels up
```

With no tunnel up, `flc ssh` connects the default (or only) profile and keeps it persistent. A managed tunnel reconnects in the background. A captured `ssh -R` waits for the client to restore its reverse port. Both keep the local proxy port available to running apps. Press `u` on the TUI **SSH** page to set the default. `flc ssh -d` requires the remote host to confirm that its transparent TUN is off. Under WSL, copy `/mnt/c/...` keys that show mode `0777` to `~/.ssh/` and run `chmod 600` first. See [SSH usage](CLI_LINUX.md#ssh-reverse-proxy).

Press `Esc` in the SSH detail pane to return to the list, then select the target profile and press `Enter` to switch. FlClash prepares the target tunnel before switching. With the same fixed local proxy port on both profiles, apps can send new requests through the original address. The SSH page shows tunnel traffic, and Dashboard shows Mihomo Core traffic. You can view a connected profile and save edits once it is disconnected.

SSH fields, key passphrases, Jump, and Dashboard probes are documented in [CLI_LINUX.md](CLI_LINUX.md).

## Common commands

```bash
flclash status
flclash mode rule|global|direct|silent
flclash port [PORT|off]
flclash sys status|on|off
flclash tun status|user on|system on|off
flclash profile import URL
flclash profile import-file /path/to/nodes.txt
flclash proxy nodes GROUP --json
flclash proxy select GROUP NODE --json
flclash proxy delay NODE --json
flclash proxy delay --group GROUP --json
flclash settings show
flclash logs --lines 100 --follow
flclash logs clear
flclash history show --limit 20
flclash ssh disconnect             # SSH tunnels only
flclash backend stop               # stop proxy Backend+Core; SSH stays
flclash exit                       # stop frontends, Backend, Core, and SSH
```

Proxy groups/list, nodes, select, delay, speed, and providers accept options before or after names and support `--json`. `delay --group` and `speed --group` measure each node in the group; speed requires the local Backend. `settings` changes allow-lan, ipv6, unified-delay, tcp-concurrent, log-level, and tun-scope. Run applications using `flc COMMAND`, or `flc ssh COMMAND` for SSH.

In the TUI, `q` exits the current frontend and cancels its unfinished SSH connects, but preserves committed persistent tunnels; `Ctrl+C` is a full exit. Dashboard owns Core, mode, flc, proxy port, TUN, and System proxy. `?` lists keys; `Ctrl+N` opens notifications.

Reopening restores the last visited tab. SSH also remembers the highlighted profile, opened dashboard, list/detail focus, and selected detail row. Use ↑↓ to select and Enter to act; restoring a view does not reconnect SSH. Other pages do not save their row, scroll position, or detail view.

## Connections, history, and logs

- **Connections**: `/` searches, `f` selects mixed / proxy / ssh, Enter opens details, `d` closes the selected flow, and `x` closes all flows in the selected source after confirmation. Closing flows does not erase history.
- **History**: `/` searches, `f` selects all / active / completed, `o` selects the source, Enter opens details, and `x` clears that source's history after confirmation without closing flows. Up to 500 entries persist across restarts.
- **Logs**: Backend logs and current frontend events are merged. `/` searches, `f` filters levels, Enter opens the complete record, `e` exports, and `x` clears after confirmation. Refreshes preserve filters and detail state.

These detail views support PgUp/PgDn and adapt to terminal resizing. Public IP checks run at startup, after route changes, or on manual refresh; latency and speed checks run on demand. Changing the route invalidates old results without starting periodic background speed tests.

If another frontend changes the configuration, a conflicting settings draft keeps your input and refuses to overwrite the newer state. Note any values you want to keep, cancel input with Esc, then press uppercase `R` to reload and edit again. Reload discards the old draft.

Profile import accepts Mihomo/Clash YAML, URI lists and Base64 wrappers, SIP008, sing-box/Xray JSON, and common Surge/Quantumult X/Loon proxy lines. An unsupported or malformed node rejects the whole import instead of being dropped silently.

See [CLI_LINUX.md](CLI_LINUX.md) for all commands, TUN, Profiles, History, logs, data paths, and troubleshooting. Runtime help is available through `flclash --help`, `flclash COMMAND --help`, and `flc --help`.

This is an unofficial terminal derivative of [FlClash](https://github.com/chen08209/FlClash). See [NOTICE](NOTICE) and [LICENSE](LICENSE).
