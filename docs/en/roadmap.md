# Roadmap

This document records what Finallyshell (the `dev` branch of finallyshell) has done, what is in progress and what comes next, with the scope and constraints of each feature. Add new ideas to the matching section; move an item to "In progress" when work starts, and to "Released" with its version once published.

How features behave is in [features.md](features.md), settings and files in [configuration.md](configuration.md), the code in [development.md](development.md). This document is only about plans.

## Positioning and principles

- **An SSH client first, a client-side server panel second.** The terminal and file experience of FinalShell, Xshell, MobaXterm, Termius and WindTerm, plus the most used server management features of BaoTa, 1Panel, DPanel and Portainer, brought into the client. Nothing is installed on the server; everything goes over SSH.
- **The common 80% of each feature.** No feature catalog: rarely used parts that cost a lot to maintain are left out or postponed.
- **Production safety first.** The users' servers are production:
  - Changes (remove, prune, recreate, restart a service, change the firewall or system settings) always ask first, saying what will change and what follows. What can be undone can be undone; what can be backed up is backed up first.
  - Tests use fakes only (injectable command runners, in-memory services), never a mutating command on a real server.
  - Commands single-quote every argument and validate names and IDs; user input never goes into a shell unquoted.
- **Everything that needs root goes through escalation.** The order is in [Escalation](#escalation): escalate automatically when possible, and only when it really fails, say so and tell the user how to grant access.
- **Passwords and keys stay off disk.** They go only over the encrypted SSH channel to sudo, su or `--password-stdin`, never into command lines, process lists, logs, output views or screenshots. Those to remember go to the system credential store.
- **Both languages together.** UI text goes into `locales/en.json` and `locales/zh-Hans.json`; docs change in `docs/en/` and `docs/zh-CN/` together, with the same headings in the same order.

## Released

Every push to `dev` builds and publishes `v2.0.N`; downloads are on GitHub Releases.

| Version | What |
|---|---|
| v2.0.0 | Own release workflow: `main` mirrors upstream, only `dev` builds; a platform that fails does not hold back the others |
| v2.0.1 | Process list on CentOS 7 no longer empty; wider grip areas and visible handles on the split dividers |
| v2.0.2 | Update checks look at this repository |
| v2.0.3 | The Windows installer version downloads updates in the app through several proxies, installs silently after quitting and restarts |
| v2.0.4 | A build to try the upgrade |
| v2.0.5 | A timestamp on the version check so proxies don't serve a cached version |
| v2.0.6 | The Overview tab; view and copy connection info; the connection manager button |
| v2.0.7 | Windows Remote Desktop through the system's client |
| v2.0.8 | Read-only Docker details in the Overview: containers, ports, mounts, environment, networks |
| v2.0.9 | Overview layout; distinct icons and a type filter for SSH and Remote Desktop; the Docker container context menu |
| v2.0.10 | Select several or all connections in the manager and delete them at once |
| v2.0.11 | Sync backups: versions kept on the server, local snapshots, preview, restore, mass-deletion guard |
| v2.0.12 | The Overview's Memory card: physical memory, swap, virtual memory; drop caches and compact memory |
| v2.0.13 | The Docker tab: containers (create, edit by recreating, batch actions, usage charts, files in a container), images (pull, build, push, prune), Compose (deploy, take down, edit compose files, new projects), networks, volumes, system (disk use, cleanup, events, registries, daemon config); shared escalation: root, passwordless sudo, sudo password, su, and a message only when all fail |
| v2.0.14 | Run on many hosts with results; the System tab: services, logs, scheduled jobs, disk usage, updates, security, firewall; SSH key manager, key deployment, turning off password login, agent and X11 forwarding; ZMODEM (rz/sz), terminal keyword highlighting, session recording; the Docker tab escalates when needed; hosts made in a row on Windows no longer share an ID and crash the UI |
| v2.0.15 | The System tab's websites and certificates (Nginx sites, a refused config put back at once, certificate expiry, certbot); server-to-server transfers; alerts; app lock; SSH verification codes filled in; the Database tab (MySQL / MariaDB, PostgreSQL, Redis); Telnet and serial connections |
| v2.0.16 | Professional tunnels: HTTP proxies, mixed SOCKS5/HTTP ports with authentication, reverse SOCKS5/HTTP proxies (the server uses this computer's network, optionally through its proxy), Unix sockets (remote Docker), access lists, connection and rate limits, connection logs; the tunnel manager (background connections, autostart, auto-reconnect); 21 recipes; system proxy with PAC; `ssh -L/-R/-D` import and export; public access helper (GatewayPorts, a server relay, firewall, outside test); LAN sharing; Remote Desktop through SSH |
| v2.0.17 | The Caddy tab: detection of every install (packages, static binary, Docker, custom units), one-click install (official repositories, SHA-512-checked binaries) and update (rolled back on failure), uninstall; start, stop, restart, reload, validate, autostart; site forms and 11 templates (static, reverse proxy, PHP, SPA, redirect, basic auth, IP allow lists, security headers, TLS…); global options and snippets; certificates, logs; config backups and restore; migration to one file per site, from a hand-installed binary to the official package, and from Nginx (switched back on failure). The code editor: file tree and tabs, Caddyfile/Nginx/systemd highlighting, directive completion, a diff before saving, validation before saving, root reads and writes |
| v2.0.18 | The Caddy tab's Sites section no longer crashes, and detection works on real servers; the Docker test machine (testbox) and the live testing guide |
| v2.0.19 | Desktop mode (after GMSSH): every SSH session can open a "Desktop" with wallpapers, icons and icon folders, windows (move, resize from eight directions, maximize, minimize, snap, keep on top), a dock and launcher, context menus, shortcuts and personalization; This PC and an Explorer-like file manager (views, favorites, recent, search, notes, properties and permissions, compress and extract, remote download, copy and paste between servers); a trash (freedesktop specification); a task manager (performance, processes and their details, releasing memory); settings (system info, operation log, DNS, time zone and time sync); terminal windows with a shell each; a local browser through the server; an app center and 17 built-in tools as apps; an AI assistant (the user's own OpenAI-compatible API, Ctrl+Shift+I for commands, confirmation before running) |
| v2.0.20 | The connection manager opens with every folder collapsed; every app center app is on the desktop by default |
| v2.0.21 | OpenWrt support and its own features: OpenWrt and derivatives (21.02–25.12, ImmortalWrt) are detected, and the System tab shows Status (backup, reboot), Interfaces, DHCP leases and static leases, Port forwards, procd services, Packages (opkg / apk) and Logs, with an OpenWrt desktop app; the Files tab installs the SFTP server in one click; process lists no longer empty where BusyBox ps has no -o, the disk scan works without realpath, and running a cron job works without su; an OpenWrt test machine for several releases; an archive transfer switch (tar+gzip) in the file panel, the options and the desktop Files app |
| v2.0.22 | Every table's columns resize by dragging; the AI assistant runs commands on the server itself (read-only ones at once, the others on approval, high-risk ones with RUN typed, or everything automatically per conversation), switches between several models, and has a new window (command cards, a conversation sidebar, Enter to send); desktop windows move partly past the desktop's edges |
| v2.0.23 | Session tabs over the main area (one per server, in step with the list, back to the panel or desktop last shown); closing a connected server asks first; the whole left column folds away; dashed lines join child rows to their server in the session list; the server's details on the right of the desktop, as part of the wallpaper, foldable; the connection manager keeps its folders open as left; the AI assistant deletes conversations and its input resizes by dragging; a card at the bottom right of the main window when a newer version is out (Update now, Later, the download's progress); the tray's Check for Updates checks this project's own mirrors and releases; Updates comes before the SSH agent in Options › General |
| v2.0.24 | The proxy manager: a library of SOCKS5, HTTP, HTTPS and SOCKS4/4a proxies by name, with users and passwords, each tested for its latency, exit address and place; SSH connections choose a proxy of the library, and editing it changes every host that uses it; the library and its passwords sync, compatible both ways with builds without it; Common tasks in the AI assistant (77 server prompts in 16 categories, searchable); session tabs fit the row, scroll with a menu when they cannot, and a clearer +; each session keeps its bottom panel tab; the Files window's reading shows on a card that does not move the list; connection errors on Windows read as on other systems |
| v2.0.25 | Proxies page in Options for the proxy library; a tab's context menu with the server's actions, renaming on the tab, splitting, and closing other tabs, those to the right or left, disconnected ones or all, asking once; the AI assistant copies questions and replies, edits and resends a question, regenerates the last reply and retries a failed request |
| v2.0.26 | Terminal and desktop modes: a server's tab, its row in the list, the desktop's own menu and the dock's host button switch to the mode it does not show, naming it; the shortcut (Ctrl+Shift+D, Cmd+Shift+B on macOS) switches both ways |
| v2.0.27 | Nginx settings on the Websites page, as a hosting panel has them: start, stop, restart, reload and test; the main nginx.conf and the error and access logs; performance settings (workers, connections, keep-alive, upload size, buffers, gzip, server tokens) saved with a backup, tested and reloaded; the app checks for updates at every launch; a server's tab shows whether it is on its terminal, its desktop or a panel page, with its status as a badge on the icon's upper corner |
| v2.0.28 | A session tab's status dot moves to its icon's upper corner, as a badge, covering none of the icon |
| v2.0.29 | The AI assistant answers in several conversations at once, the history open and old conversations deleting meanwhile; commands get the time limit the model gives them (up to 15 minutes, Wait 5 more min up to an hour), and one stopped at its limit is narrowed or run again with a longer one; read-only commands behind nice, ionice or timeout run at once |
| v2.0.30 | The AI assistant gets a profile of the server (system, package manager, init, firewall, services, ports) read once per connection, so its commands fit the server; the context is budgeted (32K to 200K tokens) and the earlier conversation summarized automatically past it; commands that may cut the SSH connection wait for RUN typed, and commands matching the user's own rules wait for their approval, even read-only or run automatically; up to 30 rounds of commands per question |
| v2.0.31 | AI commands run as jobs on the server: one still running after 20 seconds goes on in the background and the model gets its result when it ends (up to 30 minutes, an hour with Wait 5 more min), stopping it stops its process group, and long output is kept whole on the server for the model to read; works on BusyBox and OpenWrt; Caddy's service log shows as text instead of crowding the access-log columns |
| v2.0.32 | Account: sign in with GitHub through the device flow (the page and the code to open or copy, no token), from a bar at the bottom of the left panel and its card; the account syncs on its own to a secret gist apart from Options › Sync, with the GitHub email address as the default sync password (shown on request, changed by encrypting the gist again), default or custom sync settings, an activity log of every sync's steps, renewed sign-ins, computers following each other's password and a changed email address; a computer that may hold an old copy (first sync, a base that no longer opens, a month without syncing) asks to merge, take the cloud's or keep its own, on Options › Sync too, instead of keeping its old version; the README in Chinese by default, without the upstream's notes; a new project site, in Chinese by default; every address points at this repository |
| v2.0.38 | Nginx on the BaoTa panel reads: the parser reads files as Nginx does (`*_by_lua_block` included), the configuration the running master was started with (`-c`) is read, tested and reloaded, site files edit and `/www/wwwlogs` logs open, and a file it cannot read is named instead of emptying the list; a site's Open in browser reaches Nginx on the server by its names whatever DNS says, or its `proxy_pass` and `upstream` backends; a container opens in the desktop browser at its published ports and its own address; the sites desktop app is renamed Nginx sites |
| v2.0.39 | Browser kernels for the server browser: Chrome for Testing, Firefox and Camoufox downloaded on request from their official sources instead of bundled, checked against the published SHA-256 and resumed after a dropped connection, updated, downloaded again and deleted in the browser window; each server keeps its own browser on this computer, not synced, and sites and containers opened from their pages use it; reset a server's browser data; Firefox on Windows no longer stops the proxy at once (its launcher waits for the browser, and stopping ends the whole process tree); downloaded Chromium gets the permissions its sandbox needs |
| v2.0.40 | A new desktop app, SSL certificates: type a domain and get a Let's Encrypt certificate, the way to prove it chosen on its own — a DNS provider's API (Cloudflare, Alibaba Cloud, Tencent Cloud DNSPod, Huawei Cloud) for a wildcard or a domain whose provider has a key, else port 80 of the connected server: a file in a site's folder (Nginx, Caddy, Apache, the usual ones), a short-lived responder on a free port 80 (Python 3, BusyBox or Perl), a temporary route through Caddy's admin API, once agreed a transparent split of a port 80 another program holds (the checks answered, the rest passed on, undone in a minute), and once agreed port 80 opened in the firewall; a domain a Chinese cloud blocks for want of an ICP filing goes to DNS; else a TXT record added by hand, checked for on its own. Self-signed certificates in one click. Certificates stay on this computer, listed with their expiry and renewed in one click; a ZIP of Nginx/PEM, Apache, PFX and JKS files, the PFX and JKS password random and kept through renewals |
| v2.0.41 | Desktop organization: the desktop keeps the usual apps and puts the rest in folders (System tools, Network & security, Apps & sites, Transfers & commands); "Desktop layout" in its menu tidies apps into folders or shows them all, and picks the layout every server shares or one of this server's own, made shared or reset (kept by older versions' sync); "Move to folder" and "Move to desktop" on icons. "Open in" in the connection editor: the terminal (default), the desktop, or the mode used last. The dock gets a tray (CPU, memory, with their details), the date with a month calendar, and a power menu (reconnect, disconnect, restart or shut down the server with root's rights once confirmed). The desktop shows the server's `~/Desktop`: new folders, text files and shell scripts, opening with a double click (text in the editor), "Run in terminal", and the file manager's copy, cut, paste, rename and delete, with Ctrl+C/X/V, Delete and F2. Test fixtures are no longer checked out with CRLF on Windows, which failed the monitor's tests |
| v2.0.42 | The new tab's quick connect list gets the connection manager's right-click menu: connect, edit, duplicate, rename, move to a folder and the rest; a recent host has "Remove from recent" in place of Delete, which takes it off the recent list and keeps the host |
| v2.0.43 | Desktop folders' panels move by their header, and their icons follow the icon size (medium by default, five to a row, the panel sized to them); the dock's tray takes less room: CPU and memory as two thin gauges (numbers in the tooltip), the host as an icon, the date as month and day |
| v2.0.44 | Desktop folders' panels are at least as tall as a window and resize by their edges and corners (their icons wrap); tidying up after showing all apps no longer puts folders first; a card in the desktop's bottom-right corner shows the connection: a spinner while connecting, Connected once back, the reason with Reconnect and Switch to terminal mode when it fails or is lost, and Trust new key when the host key changed; the dock's host icon carries a status dot; 14 UI tests that failed on Linux fixed |
| v2.0.45 | Desktop folders' panels are frosted glass over the blurred wallpaper, unlike the apps' windows, six icons a row; renaming one turns the pencil into a check that keeps the name, as Enter and going on to anything else do, Escape keeps the old one, and only the open panel's header edits it; renaming a preset folder of the default layout works; the server browser no longer shows Chromium's unsupported-flag bar on each launch; a relative path in the file panel no longer freezes the app |
| v2.0.46 | The whole test suite passes on Windows (it hung for 10 minutes in the file panel's tests before), and a tunnel test no longer waits on DNS under load |
| v2.0.47 | Remote Desktop on a par with FinalShell: FinalShell's Remote Desktop connections imported (with full screen, resolution and local drives); the usual resolutions, 1280x720 to 3840x2160, offered for a window of a set size, Custom typing the width and height; Remote Desktop through a SOCKS5, HTTP, HTTPS or SOCKS4 proxy, or one of the library (a port of this computer forwarding through it for the system's client, the proxy's password asked again when refused, not with an SSH tunnel or a gateway). Desktop folders in a dense white frost (a dark acrylic in the dark theme) |
| v2.0.48 | Opening an app from a desktop folder no longer closes the folder: the window comes over it and it stays open under the window; pressing the folder brings it back up, pressing a window sends it under; its ×, Escape, the desktop's background or an app opened from the desktop close it |
| v2.0.49 | A desktop folder no longer shows a blank tile for an app the host lacks (OpenWrt's in "Apps & Websites" on a non-OpenWrt server): such an app takes no place in the folder or its icon, as on the desktop |
| v2.0.50 | The AI assistant's local command-line mode: Options › AI Assistant › Connect through picks Claude Code, Codex CLI, agy, OpenCode, Gemini CLI, Qwen Code or any ACP tool installed and logged in on this computer in place of an API, found with its version, its models listed and switched; each through its own machine interface (stream-json, codex app-server, ACP) with the app's own MCP server and bridge, nothing else installed; the tool works the server only through run_command, its commands cards with the API's approvals and results, its own local tools off, in an empty folder of its own; the terminal's command generator uses it too; the choice stays on this computer |
| v2.0.51 | The AI assistant's API models: Fetch models lists all the provider's, filtered and ticked (up to 200) as the models a conversation switches among, any row made the default, others added by their ID; the CLI tool chosen now syncs, its program and model staying on each computer; each conversation has its own tool and MCP connection, and a question stopped or failed closes its tool, the next starting a new one with the conversation so far, so nothing crosses over; the test machine copies itself when busy or its port is reserved (`testbox.sh clone`, `up` does it by itself), for features built at once |
| v2.0.52 | AI assistant: the Magpie API preset starts at `http://127.0.0.1:3425/v1` and uses the configured HTTPS address and its own credentials when changed. A status above the composer shows command execution, approval, waiting for the model to continue, and streaming replies in both API and CLI modes. |
| v2.0.53 | AI assistant: the API key is optional on every endpoint (requests go without one when none is saved, **Clear saved key** removes a saved one, and an endpoint refusing a keyless request says one may be needed); HTTP works at private network IP addresses; and whether a device uses the API or a command-line tool stays on that device: sync carries the API settings without switching other devices. |

## In progress

- AI assistant: the context length defaults to 200K and offers 256K, 400K and 1M.
- AI assistant: several named providers, each speaking OpenAI Chat Completions, OpenAI Responses or Anthropic Claude; a conversation switches provider (or the local CLI) and model from two menus in its top bar; which one a device uses by default stays on it.

### Built-in Remote Desktop client (`feature/builtin-rdp`)

Goal: connect to Windows Remote Desktop on macOS without Windows App, and
offer the same client on Windows and Linux.

- Approach: IronRDP (Rust, MIT/Apache-2.0) behind a C API of a dozen
  functions, `native/rdpcore` (`libfinallyrdp`), which Go loads at run time
  with purego: the app stays without cgo. cargo-zigbuild builds it for the
  five platforms without an Apple SDK; CI builds it every time and ships it
  as a platform resource, signed with the app.
- Product decisions: a window of its own; the app chooses the client, with
  nothing to set: mstsc on Windows, the built-in client on macOS and Linux,
  Windows App or FreeRDP when the connection uses what only they have and
  they are installed, else the built-in client with a notice (but for a
  gateway); the first
  version is the core: picture, keyboard and pointer, NLA, the certificate
  trusted on first use (no credentials before), the desktop following the
  window's size, text clipboard both ways, Ctrl+Alt+Del, full screen,
  through an SSH host or a proxy.
- Not in the first version: sound, drives, printers, smart cards, multiple
  monitors, Remote Desktop Gateway (the system's client has them); no
  installing FreeRDP on its own (root, and every distribution differs).
- In this batch: guide Linux users through installing FreeRDP manually,
  with a copyable command for known distributions and general guidance for
  others. Enable EGFX in the built-in client: use the Windows decoder, or
  offer a verified Cisco OpenH264 download in settings on macOS and Linux.
  Connecting without a decoder must work; proving AVC decoding requires
  decoding actual frames, not just negotiating capabilities.
- Verified: Windows Server (NLA, picture, resizing); xrdp (input, clipboard
  both ways, a wrong password refused). The current RDP library decodes
  AVC420 and repaints after a resolution change on Windows x64, Linux x64,
  and an Apple Silicon Mac. Linux and macOS also repaint with EGFX and no
  H.264 decoder; classic bitmaps work on the Mac against an older server.
  The RDP library is built by CI and included in local Docker packages.
- AVC444v2: Windows x64, Linux x64, and an Apple Silicon Mac decoded
  actual frames from an isolated FreeRDP server. This was not just capability
  negotiation. The original AVC444 variant was not tested separately.
- Package acceptance: local verification passed for all five targets. The
  mounted `2.0.99-rdp-qa` Apple Silicon Mac image was exercised in a native
  window: enabling OpenH264, trusting a matched fingerprint, AVC420, pointer
  and keyboard input, text clipboard both ways, disconnect, and reconnect.
  Both full-screen cycles changed the remote desktop from 1100×684 to
  1440×866 and back. No screenshots were captured on the Mac.
- Tests: after fixing cross-platform test fixtures, the full Go race suite
  passed on a real Mac and on Linux. The full regular suite and static checks
  passed on Windows.

## Next

Nothing yet. Every feature the roadmap listed is built; add new ideas to Candidates.

## Candidates

The first batch and the next one hold every candidate listed before. Add new ideas here.

| Feature | Notes |
|---|---|
| Global TUN / VPN mode | Every program's traffic through the tunnel. `ssh -w` needs `PermitTunnel` on the server, root on both ends, and carries TCP over TCP; a global mode on Windows needs the wintun driver, administrator rights and a gVisor network stack. v2.0.16 covers browsers and most programs with the system proxy and PAC instead |
| Device pairing for the account | A random sync key instead of the email address, handed from a signed-in computer to a new one through the gist after the user confirms a short code on both, as Signal and 1Password link devices: nothing to type or remember, and nothing guessable. |
| OpenWrt, further | Wireless (Wi-Fi: iwinfo, SSIDs, channels, connected stations), general firewall rules and zone editing, editing interfaces, browsing files over the shell without SFTP. v2.0.21 does the parts of a router used most |
| Features as plugins | Every feature apart from the core (SSH sessions, terminal, connection list and manager, options window, file panel) as a built-in plugin the user switches on and off at runtime, all on by default; new features are built as plugins from then on. Not Go's `plugin` package (no Windows) nor out-of-process plugins (they cannot draw MyGo UI): one registry that desktop apps, bottom tabs, options pages, menus and background work go through, gated by the plugin's switch. Switching a plugin off hides its UI and stops its background work but keeps its data in sync, or the other computers would delete it. Estimated 6–8 PRs over 60–90 files: the registry and a Plugins options page; the features already behind tables (desktop apps, bottom tabs, options pages: Docker, Caddy, databases, processes, network, System tab, OpenWrt, certificates, AI); the ones woven into the terminal and connection paths (tunnels, highlighting, quick commands, recording, ZMODEM, TOTP, Remote Desktop/Telnet/serial, bulk run, relay, alerts, import, sync and account); desktop mode as one plugin. Open: whether the switches sync between computers |

## Not planned

- Users and permissions: the client is for one person.
- An app store, one-click websites: costly to maintain and far from an SSH client.
- Anything resident on the server: every feature works over SSH alone.
- Mosh: there is no Mosh client library for Go; its UDP state synchronization protocol and crypto would have to be written from scratch, a high risk for little gain. SSH keepalives and reconnecting cover poor networks instead.

## How it is built

- **In parallel**: the main session researches, splits the work, reviews, merges and releases; each section goes to a Codex CLI agent (GPT-6.2 Sol) in its own Git worktree and branch. Task briefs live outside the repository.
- **Without conflicts**: the main session first commits a skeleton (the tab, the entry points, a placeholder file per section); each agent changes only its own files; locale keys use the agent's own prefix, inserted after an anchor key given to it in both language files.
- **Review**: before merging, the code, command boundaries, confirmations, tests and screenshots (light, dark, English, Chinese, wide and narrow) are checked one by one; for changing commands only tests with fakes count.
- **Release**: after merging into `dev` and pushing, GitHub runs the full tests (`go test -race ./...`), then builds every platform and publishes `v2.0.N`; when the macOS runners can't be had, the other platforms are published anyway.
