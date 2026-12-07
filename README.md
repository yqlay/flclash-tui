# FlClash TUI

[English](README_EN.md) · [完整文档](CLI_LINUX.md) · [下载版本](https://github.com/yqlay/flclash-tui/releases)

[![Release](https://img.shields.io/github/v/release/yqlay/flclash-tui?style=flat-square)](https://github.com/yqlay/flclash-tui/releases)
[![Downloads](https://img.shields.io/github/downloads/yqlay/flclash-tui/total?style=flat-square)](https://github.com/yqlay/flclash-tui/releases)
[![License](https://img.shields.io/github/license/yqlay/flclash-tui?style=flat-square)](LICENSE)

Linux / SSH / 无头机上的 Mihomo 终端管理器。运行 `flclash` 打开全屏 TUI；默认 **silent**，只有 `flc COMMAND` 走代理。

界面默认英文。在 **Settings → Language** 选择语言：↑↓ 只高亮，Enter 保存并立即切换，Esc 取消。支持英文、简繁中文、俄语、波斯语、缅甸语、土库曼语、乌尔都语、印地语、西班牙语、阿拉伯语、法语、孟加拉语、葡萄牙语、印尼语、德语、日语及尼日利亚皮钦语。翻译为初稿；复杂文字需要终端和字体支持。**Language / English 始终可找到**，命令与日志仍为英文。

## 国内环境 无头 Linux 用不了 Codex / Claude？一条 `flc` 就够了

在国内的网络环境里，我们基本上是无法直接安装 Codex，也很难直接使用 `codex` 的。

连接不上服务器 belike：

<p align="center">
  <img src="readme-assets/photo-1.png" alt="连接不上服务器" width="920">
</p>

手动敲代理命令扯东扯西很麻烦。FlClash TUI 给无头 Linux 的方案很直接：正常导入订阅、选择节点，然后用 `flc` 启动。

## 适合什么场景

- 远程 Linux、云服务器、实验室主机或 WSL 上已经有订阅；
- 只希望 Codex、Claude、Git、npm 等指定命令走代理；
- 不希望机器上的其他服务、容器、SSH 会话被全局代理影响；
- 希望代理入口未就绪时明确失败，而不是静默直连。

## 第一步：先解决“安装前还没有代理”的问题

执行下面命令可以安装 `flclash-tui`：

```bash
curl -fsSL https://raw.githubusercontent.com/yqlay/flclash-tui/main/install.sh | bash
```

强制便携安装：

```bash
curl -fsSL https://raw.githubusercontent.com/yqlay/flclash-tui/main/install.sh | bash -s -- --method portable
```

安装脚本自动选择包管理器，提供 **AMD64 / ARM64**：

| 系统 | 安装包 |
| --- | --- |
| Debian / Ubuntu | `.deb` |
| Fedora / RHEL / Rocky / AlmaLinux / openSUSE | `.rpm` |
| Arch / Manjaro / Arch Linux ARM | `.pkg.tar.zst` |
| Alpine | `.apk` |
| OpenWrt（opkg） | `.ipk`，需匹配固件架构 |
| 其它 Linux（如 Gentoo、Void、Slackware、NixOS） | 便携 `.tar.gz` |

如果 GitHub 连接不稳定，从 [Releases](https://github.com/yqlay/flclash-tui/releases) 下载对应架构的包，scp 过去，再用系统包管理器安装。Alpine / OpenWrt 使用安装脚本前需备好 Bash、curl 和证书。OpenWrt 的 apk 系统使用便携包，不能安装 Alpine APK；目前不提供其它 CPU 架构。详见[安装包说明](packaging/README.md)。

检查更新用 `flclash update --check`；`flclash update` 按当前程序的安装方式选择包并确认升级。旧便携安装先重新运行一次便携安装命令。升级保留订阅、SSH 配置和语言偏好；完成后重新打开 TUI。出现版本不一致时用 `type -a flclash flc` 检查旧入口。

## 第二步：导入订阅并选择节点

命令行敲 `flclash` 回车打开 TUI。在 **Profiles** 导入订阅 URL 或本地文件，选中该 profile 按 Enter 激活，随后在 **Proxies** 选择代理组和节点（选中节点后可按 `d` 测延迟）。Dashboard 推荐 `silent` 模式（不会干扰其他程序），然后选中 **Core** 按 Enter 启动（其他模式还需要启动 **System proxy**）。

<p align="center">
  <img src="readme-assets/photo-3.png" alt="选中 Core，按 Enter 在 silent 模式启动" width="920">
</p>

<p align="center">
  <img src="readme-assets/photo-2.png" alt="Dashboard silent，Core 已运行" width="920">
</p>

无头机器默认使用 `silent` 模式：系统代理和 TUN 都保持关闭，只有显式在命令前面加上 `flc` 的命令会走代理。

订阅服务提供流量信息时，**Profiles** 会显示已用量、总额度和到期时间；本地文件或未返回这些信息的订阅显示未知，不会估算额度。

```bash
flc example_command
```

如果要加 sudo：

```bash
flc sudo -E example_command
```

这里的 `-E` 是让 sudo 继承环境变量，以便走代理。

silent 模式下 FlClash 使用认证后的私有 loopback listener；不需要把端口暴露给公网或局域网。若入口、Core 或节点不可用，`flc` 会报错并拒绝执行，不会把命令交给直连网络。

## 第三步：直接运行 Codex 或 Claude

```bash
flc codex
flc claude
```

`flc codex` 连上服务器之后是这样：

<p align="center">
  <img src="readme-assets/photo-4.png" alt="flc codex 启动成功" width="920">
</p>

可以在 Dashboard 上看流量图，也可以在 **Connections** 里看到走代理和 SSH 反代的具体连接（`f` 可过滤 proxy / ssh）：

<p align="center">
  <img src="readme-assets/photo-5.png" alt="Connections 里走代理的连接" width="920">
</p>

`flc COMMAND` 会仅为这条命令（以及 `flc bash` 里的子进程）设置大写和小写的 `HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY`。同样适用于常见开发工具：

```bash
flc git clone https://github.com/owner/repository.git
flc npm install
flc curl https://example.com
flc sh -c 'git fetch --all && npm ci'
```

如果要连续运行多个命令，不必重复输入 `flc`，可以开一个代理 shell：

```bash
flc bash

# 这个 shell 内的子命令继承代理环境
codex
claude
git push
```

退出该 shell 后环境变量立刻消失；当前用户的其他 shell、系统服务、Docker 容器和已有连接不会受影响。

## 用完后关闭

```bash
flclash exit    # 停止当前用户的前端、Backend、Core 和 SSH
```

或者 `flclash` 进入 TUI 后按 `Ctrl+C`，也可以结束程序。

不会残留 shell 代理环境。下次启动后，重新运行 `flclash`，再用 `flc codex` 或 `flc claude` 即可。

TUI 里按 `q` 或关掉那个终端，只退出当前界面，Backend 还在，`flc` 仍可用。

## 桌面 / 全局代理

要让浏览器等普通程序也走代理：在 Dashboard 把模式改成 `rule` 或 `global`，再启用 **System proxy** 或 TUN。无头机优先用上面的 `flc`。

## SSH 代理

只在**需要被代理的那台机器**上运行 FlClash，把另一台已能上网的机器当作 SSH host。之后 `flc ssh COMMAND` 会把这条命令从 host 的网络出口送出去。本机不开放公网代理端口，SSH host 只需提供 SSH 服务。若该 host 已有 OpenSSH ControlMaster 或 `ssh -D` / VS Code SOCKS，`connect` / `attach` 会复用它，而不是再登一次。普通交互式 `ssh` 没有 ControlMaster、`-D` 或 `-R` 时无法捕捉。

## SSH 反代

B 是需要走代理的那台机器。A 开好 TUN（`rule` 或 `global`）后：

```bash
ssh -f -N -R 10808 -p PORT USER@B
```

不用 `LD_PRELOAD`。流量从 A 出去，按 A 的规则分流。直连网段（如 `172.16.0.0/12`）不进代理。

然后在 B 上用 SSH 页的 Capture，或：

```bash
flclash ssh attach --list
flclash ssh attach
```

列表应出现 `INBOUND`，代理是 attach 打印的 `http://127.0.0.1:端口`。`ssh -D` 开在 A 自己的 `127.0.0.1`，要在 A 上 attach，B 看不到。

```bash
flclash ssh import                 # 从 ~/.ssh/config 导入 Host
flclash ssh add home host --user user --password --local-port 1080
flclash ssh default home
flclash ssh attach                 # 捕捉已有 ControlMaster、ssh -D / VS Code SOCKS 或 ssh -R 反向代理，不新建登录
flc ssh curl https://example.com   # 自动连接默认配置，断线后在原本地端口恢复

# 默认交给 host 的网络策略；-d 只在 host 的 FlClash TUN 关闭时允许直连
flc ssh -d curl https://example.com

flclash ssh add school host --user user --jump bastion --identity ~/.ssh/id_ed25519 --passphrase --password
flclash ssh test                   # 打开隧道并做 SOCKS5 握手
flclash ssh disconnect home        # 只关 SSH；flclash backend stop 不停隧道
```

没有已打开的隧道时，`flc ssh` 会打开默认（或唯一）配置并保持连接。断线后，自建隧道在后台重连，已捕获的 `ssh -R` 等待发起端恢复原转发端口。两种情况都会保留本地代理端口，方便还在运行的程序继续发送新请求。TUI 的 **SSH** 页按 `u` 可将选中项设为默认。`flc ssh -d` 在远端透明 TUN 开启、状态未知或版本不兼容时会拒绝执行。WSL 中可把权限显示为 `0777` 的 `/mnt/c/...` 私钥复制到 `~/.ssh/` 后运行 `chmod 600`。详见 [SSH 用法](CLI_LINUX.md#ssh-reverse-proxy)。

在 SSH 详情区按 `Esc` 回到列表，选中目标配置后按 `Enter` 直接切换。目标隧道就绪后才接管。两份配置使用相同的固定本地代理端口时，应用可以继续通过原地址发新请求。SSH 页统计该隧道的转发流量，Dashboard 统计 Mihomo Core 的流量。连接中的配置可以查看，断开后可保存修改。

完整 SSH 字段、密钥口令、Jump 和 Dashboard 测速见 [CLI_LINUX.md](CLI_LINUX.md)。

## 常用命令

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
flclash ssh disconnect             # 只关 SSH 隧道
flclash backend stop               # 停代理 Backend+Core，SSH 还在
flclash exit                       # 完全退出前端、Backend、Core 和 SSH
```

`proxy groups/list、nodes、select、delay、speed、providers` 支持参数前后放置选项及 `--json`；`delay --group` 和 `speed --group` 按组内节点逐个测量，测速 `speed` 需要本机 Backend。`settings` 修改 allow-lan、ipv6、unified-delay、tcp-concurrent、log-level 和 tun-scope。运行应用仍用 `flc COMMAND`，SSH 用 `flc ssh COMMAND`。

TUI：`q` 只退当前界面，并取消尚未完成的 SSH 连接；已连接的持久隧道保留。`Ctrl+C` 全停；Dashboard 管 Core、模式、flc、端口、TUN 和 System proxy；`?` 查看快捷键；`Ctrl+N` 查看通知。

重新打开会恢复上次的标签；SSH 还会记住列表高亮、已打开的仪表盘、列表/详情焦点及选中行。↑↓ 选择，Enter 执行；恢复界面不会自动重连 SSH。其它页面不保存行号、滚动位置或详情页。

## 连接、历史和日志

- **Connections**：`/` 搜索，`f` 切换 mixed / proxy / ssh 来源，Enter 查看详情，`d` 关闭选中连接，`x` 关闭当前来源的全部连接（需确认）。关闭连接不会删除历史。
- **History**：`/` 搜索，`f` 切换全部 / 活跃 / 已结束，`o` 切换来源，Enter 查看详情，`x` 清除当前来源的历史（需确认），不关闭连接。记录持久保存，最多 500 条。
- **Logs**：合并后端日志和当前前端事件；`/` 搜索，`f` 筛选级别，Enter 查看完整内容，`e` 导出，`x` 确认清空。自动刷新保留搜索条件和详情状态。

上述详情支持 PgUp/PgDn 滚动；调整终端大小时自动适配。公网 IP 在启动、出口变化或手动刷新时检查；延迟和测速由手动操作触发，切换出口后旧结果失效，不会后台周期性测速。

多窗口操作时，如果提示设置草稿冲突，输入会保留，过期修改不会覆盖新配置。先记下需要保留的值，Esc 取消输入，再按大写 `R` 重载当前配置并重新编辑；重载会丢弃旧草稿。

订阅导入兼容 Mihomo/Clash YAML、节点 URI 列表及其 Base64、SIP008、sing-box/Xray JSON，以及常见 Surge/Quantumult X/Loon 节点行。不支持或损坏的节点会中止整次导入，不会静默漏掉。

完整命令、TUN、Profiles、History、日志、配置目录和故障排查见 [CLI_LINUX.md](CLI_LINUX.md)。程序内可使用 `flclash --help`、`flclash COMMAND --help` 和 `flc --help`。

本项目是 [FlClash](https://github.com/chen08209/FlClash) 的非官方终端衍生版本，许可证与版权信息见 [NOTICE](NOTICE) 和 [LICENSE](LICENSE)。
