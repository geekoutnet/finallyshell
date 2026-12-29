# Configuration files

English · [简体中文](../zh-CN/configuration.md)

Finallyshell keeps its hosts and settings in plain JSON files. Passwords
are never written to them; they go to the system's credential store, or on
macOS to an encrypted file of the app's own. This
page describes the files. [features.md](features.md) describes the options
behind each setting.

- [Config directory](#config-directory)
- [hosts.json](#hostsjson)
  - [Tunnels](#tunnels)
  - [Proxy](#proxy)
  - [Folders, deleted hosts and other fields](#folders-deleted-hosts-and-other-fields)
  - [Safety](#safety)
- [settings.json](#settingsjson)
- [db.json](#dbjson)
- [Sync](#sync)
- [Command history](#command-history)
- [quickcommands.json](#quickcommandsjson)
- [commandeditor.txt](#commandeditortxt)
- [update-check.json](#update-checkjson)
- [Updates in mygo.json](#updates-in-mygojson)
- [Where passwords are stored](#where-passwords-are-stored)
- [Where SSH keys are stored](#where-ssh-keys-are-stored)

## Config directory

All files live in `<user config dir>/finallyshell/`, where the user config
dir is Go's `os.UserConfigDir()`: `~/Library/Application Support` on macOS,
`%APPDATA%` on Windows, and `$XDG_CONFIG_HOME` or `~/.config` on Linux. If
the environment variable `FINALLYSHELL_DIR` is set, that directory is used
instead.

| File | Contents |
|---|---|
| `hosts.json` | Saved hosts and folders (see below). |
| `hosts.v1.json` | The original file, kept when a version 1 `hosts.json` is migrated. |
| `hosts.json.broken-<date-time>` | A copy of a `hosts.json` that could not be read. |
| `settings.json` | The options (see below). |
| `chats.json` | Local AI conversations by host ID, with the commands the assistant ran and their exit codes; no command output, context attachments, replies based on attachments, or API keys. A question's attached files and images keep their names, places (`path`, `server`, `uploaded`) and sizes, not their contents. Does not sync. |
| `sysproxy-backup.json` | Local recovery snapshot of this computer’s system proxy before a tunnel replaces it. |
| `db.json` | Local database connection profiles by SSH host ID; no credentials or query history. |
| `browser-kernels/` | Browsers the Server Browser downloaded: `chrome/`, `firefox/` and `camoufox/`, each with `kernel.json` (version, executable, size) and the unpacked browser in `app/`. Installing unpacks into a `.tmp-*` folder and swaps it in whole; deleting moves the folder to `.trash-*` first. Leftovers of an interrupted run are removed when the window first opens after the app starts (`.tmp-*` once a day old). Not synced. |
| `browser-profiles/` | Local Server Browser profiles, isolated by SSH host ID. Chromium-family browsers retain their ordinary browser data in that profile; Firefox uses a temporary profile removed after it stops. Profiles are not synced. |
| `log-paths/<host-hash>.json` | Up to 12 recently entered remote log paths per connection; local only. No log contents are stored here. Previous versions use the `.bak-YYYYMMDDHHMMSS` suffix. |
| `known_hosts` | Host keys you have trusted. |
| `nginx-docker-operations.ledger`, `nginx-docker-operations.lock` | Local managed Nginx operation IDs, request digests, authenticated SSH targets and results. Not synced. Keep both files; they are required to recognize a deployment and reconcile an interrupted operation. They contain no log, configuration, or credential content. |
| `background-<time>.<extension>` | The copy of the terminal background image. |
| `icon-themes/` | File icon themes installed from VSIX files, as `<publisher>.<name>.vsix`. |
| `sync-state.json` | What the last sync synced (see [Sync](#sync)). |
| `hosts.before-sync.json` | `hosts.json` as it was before the last sync that changed it. |
| `account-sync-state.json` | What the account's last sync synced (see [Account](#account)). |
| `account-log.json` | The account's activity log (see [Account](#account)). |
| `history/<host ID>.txt` | The command bar's history of each host, and `history/local.txt` of local terminals (see [Command history](#command-history)). |
| `quickcommands.json` | The Commands tab's quick commands (see [quickcommands.json](#quickcommandsjson)). |
| `quickcommands.json.broken-<date-time>` | A copy of a `quickcommands.json` that could not be read. |
| `compose-templates.json` | The device's Compose template library, including YAML and optional `.env` text. Cloud sync includes `.env` only with saved password sync. |
| `compose-templates.json.broken-<date-time>` | A preserved copy of a template library with invalid JSON. |
| `compose-projects/<hash>.json` | Local project registrations by SSH host and account, including Compose file paths, notes, and source template IDs. |
| `commandeditor.txt` | The text of the Commands tab's command editor (see [commandeditor.txt](#commandeditortxt)). |
| `bulk-runs/` | Local metadata for the last 20 [bulk runs](features.md#run-on-many-hosts), one JSON file per run. Includes a script only when opted in, and never output. Not synced. |
| `geo/` | IP location data, downloaded only when you agree: `ip2region_v4.xdb`, `ip2region_v6.xdb`, and `cache.json`, the online lookups' answers (see [IP locations](features.md#ip-locations)). |
| `certs/` | The SSL certificates app's certificates and private keys, and its Let's Encrypt accounts (see [SSL certificates](#ssl-certificates)). Not synced. |
| `mihomo.json` | The Mihomo node library: subscriptions and their nodes (see [mihomo.json](#mihomojson)). Not synced. |
| `plugins/` | Plugins: `installed.json` (which plugins, their versions, on or off, developer folders, the Plugin Center's network), each plugin's files in `<id>/<version>/`, and `data/<id>/settings.json`, its settings but passwords (see [Plugins](#plugins)). |
| `mihomo/` | The Mihomo kernel: `kernel/v1.19.34/` with the executable and `kernel.json`, and `run/config.yaml` (mode 600) while it runs, deleted when it stops. Not synced. |

`mygo dev`, `go run` and the installed app all use the same directory, so
they share hosts and settings.

Files the editor downloads to open with the default app go to the cache
directory instead: `<cache dir>/finallyshell/opened/<time>/`. Folders older
than a day are deleted the next time a file is opened this way.

## hosts.json

Since version 2, `hosts.json` is an object. Version 1 was an array of
hosts. A version 1 file is migrated automatically the first time it is
read: the original is kept as `hosts.v1.json`, and the next save writes
version 2.

```json
{
  "version": 2,
  "folders": [{"id": "f1", "name": "Production"}, {"id": "f2", "name": "Databases", "parent": "f1"}],
  "hosts": [{
    "id": "h1", "name": "web", "addr": "203.0.113.10", "port": 2222, "user": "root",
    "auth": "key", "keyPath": "~/.ssh/id_ed25519",
    "folder": "f2", "notes": "notes", "noMonitor": true,
    "termType": "vt220", "backspace": "ctrl-h", "noRememberPassword": true,
    "monitorIfaces": ["eth0", "wg0"],
    "proxy": {"kind": "jump", "jumpHost": "h2"},
    "tunnels": [
      {"kind": "local", "listenPort": 15432, "targetHost": "db.internal", "targetPort": 5432},
      {"kind": "remote", "listenHost": "0.0.0.0", "listenPort": 8080, "targetHost": "127.0.0.1", "targetPort": 3000, "disabled": true},
      {"kind": "dynamic", "listenPort": 1080}
    ],
    "lastConnectedAt": "2026-11-07T10:00:00+08:00",
    "createdAt": "2026-10-01T09:00:00+08:00"
  }, {
    "id": "h2", "name": "bastion", "addr": "198.51.100.1", "user": "jump", "auth": "password",
    "proxy": {"kind": "socks5", "addr": "127.0.0.1", "port": 1080, "user": "alice"}
  }]
}
```

### Remote Desktop through SSH

On a host with `kind: "rdp"`, the optional `rdp.sshHostId` is the ID of a
saved SSH host. Without it, the Remote Desktop client connects directly as
before. `rdp.sshTarget` is the optional `host[:port]` as the SSH host sees
it; an omitted port defaults to 3389. With no target override, the app uses
the RDP host's `addr` and `port`. These fields contain no credentials. The
normal SSH and RDP credentials remain in the system credential store.

### Remote Desktop through a proxy

A host with `kind: "rdp"` can have a `proxy`, as an SSH host has: of kind
`socks5`, `socks4`, `http` or `https`, with its `proxyId` when it is a copy
of one of the proxy library. Its password is in the system credential
store, as an SSH host's proxy password is. A proxy of kind `jump` on such a
host is ignored (use `rdp.sshHostId`), and the editor refuses a proxy with
`rdp.sshHostId` or a gateway (`rdp.gatewayUsage`).

### Remote Desktop client

The app chooses the client of a host with `kind: "rdp"` (see the
features); nothing chooses it. `rdp.certAddr` and `rdp.certSha256` are the
address (`host:port`) and the SHA-256, in hex, of the certificate the
built-in client was told to trust for it, as `known_hosts` for SSH; they
sync with the host.

### Telnet and serial fields

- `kind` is absent for SSH, `telnet` for Telnet, or `serial` for a serial port.
- Telnet uses `addr`, `port` (23 if unset), `user`, `termType`, `encoding`,
  `backspace` and `delete`. The `telnet` object has `autoLogin`,
  `loginPrompt`, `passwordPrompt` and `keepAlive`. Passwords are never
  written to `hosts.json`; if remembered, the credential store uses
  `host/<id>/telnet-password`, separate from SSH and excluded from sync.
- Serial uses `addr` for the local device and has no network port. The
  `serial` object has `baud`, `dataBits`, `parity` (`none`, `odd`, `even`),
  `stopBits` (1 or 2, and 1.5 for 5 data bits on Windows), `flow`
  (`none`, `rtscts`, `xonxoff`), `localEcho` and `lineEnding` (`cr`, `lf`,
  `crlf`). `encoding`, `backspace` and `delete` are shared terminal fields.

`dockerRegistries` stores each saved host’s registry `address`, optional `name`, `namespace` and `note`. `dockerDefaultRegistry` stores the address preselected for pull and push. These keys sync with the host. Docker itself stores login credentials in the server’s Docker CLI `config.json` (normally `~/.docker/config.json`, or the configured `DOCKER_CONFIG` directory) or configured credential helper.

### Tunnels

`hosts.json` stores each host's `tunnels`. Each entry has a stable `id`
(assigned when saving old entries), optional `name` and `description`, and
a `kind`: `local`, `remote`, `dynamic`, `http`, `remoteDynamic`, or `remoteHTTP`.
Unknown properties are preserved.

- `listenHost` defaults to `127.0.0.1`; `listenPort` of `0` means automatic.
  Remote listeners require an IP address or `localhost`.
- Fixed forwards use `targetHost` and `targetPort`; a local forward can instead
  use `targetSocket`. Proxy clients specify their own targets. `mixed` enables
  both protocols on a local SOCKS5 or HTTP listener.
- `proxyUser` enables incoming authentication. `upstream` on a remote tunnel
  is `socks5://host:port` or `http://host:port`, with optional `user@` and no
  password. An empty `upstream` means direct.
- `allowFrom` holds IP addresses or CIDRs; `maxConns`, `rateKBps` (KiB/s per
  direction) and `idleSeconds` default to unlimited. `disabled: true` skips
  automatic start with the session.
- `background: true` makes a tunnel eligible for autostart on a dedicated
  SSH connection instead of with a terminal. `settings.json` can opt out
  on this device with `"tunnelManager": {"noAutostart": true}`; this setting
  is not synced. Background SSH uses the same `known_hosts`, existing
  host credential keys and `keepAliveSeconds` as interactive SSH. The
  manager stores no additional SSH credentials.
- `systemProxy` and `pac` (a list of rules) make a running local proxy
  tunnel this computer's system proxy. The previous system settings are kept
  in the local `sysproxy-backup.json`, which is not synced and is removed
  only after restoring successfully; do not copy it to a different machine.
  On macOS, formerly empty proxy addresses can retain inactive values after
  restore; the corresponding proxies are disabled.

Tunnel credentials are not stored in `hosts.json` or synced. The system
credential store uses `host/<host-id>/tunnel/<tunnel-id>/password` and
`host/<host-id>/tunnel/<tunnel-id>/upstream/password`. A configured username
without a corresponding stored password prevents the listener from starting.
See [Tunnels](features.md#tunnels) for behavior and exposure warnings.

`serverRelay` selects a server relay for a remote tunnel. The local-only
`tunnel-firewall.json` records rules the public access assistant added:
the SSH host and endpoint, tunnel ID, port, backend, and rule tag or zone.
It contains no credentials and is not synced. Deleting this file does
not remove the server's rules.

### Proxy

`proxy` says how the host is reached:

- `kind` is `socks5`, `http`, `https` or `socks4`, which have `addr` and
  `port`, and `user` when the proxy needs authentication (a SOCKS4 user
  ID); with `proxyId`, it is a copy of the proxy of the library with that
  ID, which editing the library's updates;
- or `kind` is `jump`, and `jumpHost` is the ID of the jump host.
- or `kind` is `mihomo`, and `nodeId` is the ID of a node of
  [mihomo.json](#mihomojson). Builds without it refuse to connect.

`proxies`, beside `hosts`, is the proxy library: each has `id`, `name`,
`kind`, `addr`, `port`, `user` and `note`. Its passwords are in the
credential store as `proxy/<id>/password`, which sync with the other
passwords. Builds without the library keep the key as it is, and connect
through each host's copy; `https` and `socks4` need a build that has
them.

Without `proxy`, the host is connected directly. Proxy passwords are not
written to the file either; like host passwords, they are kept in the
credential store (see [Where passwords are stored](#where-passwords-are-stored)).

### Folders, deleted hosts and other fields

- `auth` is how the host logs in: `password`, `key` (with the private key
  file in `keyPath`) or `agent`, the keys of the SSH agent at `sshAgent`
  in [settings.json](#settingsjson), with no password or passphrase
  stored. Versions before SSH agent support read `agent` as `password`:
  a host synced to such a version asks for a password there, and saving it
  there makes it a password host.
- `folder` is the ID of the folder the host is in; empty means the top
  level. Folders nest through `parent`.
- A host with `deletedAt` (the time it was deleted) is deleted. It is
  listed only when "Show deleted" is checked in the connection manager.
- `createdAt` is when the host was added. Quick connect sorts the hosts that
  were never connected by it. Hosts saved by older versions do not have it.
- `lastConnectedAt` is when the host last connected, used for the "Recent"
  list of quick connect.

Fields with empty values are not written. Missing fields mean:

| Field | Missing means | Set means |
|---|---|---|
| `noMonitor` | The server monitor is on. | `true`: no monitor, and no extra exec channel. |
| `monitorIfaces` | The network graph shows the busiest interface. | A list of interface names, such as `["eth0", "wg0"]`: the graph shows their sum. Names the server does not have are skipped, and with none left the graph shows the busiest. |
| `dockerNotes` | No container notes. | Container names mapped to notes for this host. Syncs with the host. |
| `dockerPinned` | No pinned containers. | Container names in pin order for this host. Syncs with the host. |
| `dockerGroups` | No container start groups. | A synced list of groups with `name`, `interval` (seconds), and `order` (container names), for example `[{"name":"web","interval":30,"order":["db","proxy"]}]`. |
| `termType` | `xterm-256color` | The `TERM` sent to the server. |
| `backspace` | The global setting (`termBackspace`). | `del`: Backspace sends `^?`; `ctrl-h`: it sends `^H`. |
| `delete` | The global setting (`termDelete`). | `vt220`: Delete sends `ESC [3~`; `del`: `^?`; `ctrl-h`: `^H`. |
| `encoding` | The global setting (`termEncoding`). | `utf-8`, `gbk`, `gb18030`, `big5`, `shift_jis`, `euc-jp`, `euc-kr`, `iso-8859-1` or `windows-1252`; unknown values mean UTF-8. |
| `noRememberPassword` | Passwords are remembered. | `true`: "Remember password" was turned off. |
| `forwardAgent` | SSH agent forwarding is off. | `true`: request forwarding for interactive shells. |
| `x11Forward` | X11 forwarding is off. | `untrusted` or `trusted`: request that mode for interactive shells. |
| `entryMode` | A session opens in the terminal. | `desktop`: it opens in the desktop; `last`: in the mode its session was left in (`desktop.hosts[id].lastMode`). |

### Safety

- Unknown fields (written by a newer version) are kept as they are, and are
  not lost on save.
- Writes go to a temporary file first, which is then renamed, so a half
  written file is never left behind.
- If `hosts.json` cannot be read (for example after a bad hand edit), the
  app first copies it as is to `hosts.json.broken-<YYYYMMDD-HHMMSS>` in the
  same folder, then starts with an empty list. The next save therefore
  cannot destroy the original content.

## settings.json

Every option is saved here as soon as it changes. Keys are written only
when they differ from the default, so a missing key always means the
default.

| Key | Meaning | Default (when missing) |
|---|---|---|
| `language` | UI language: `en` or `zh-Hans`. | Follow the system. |
| `appearance` | `light` or `dark` forces the app's appearance; `system` follows the system's. | Follow the system (also for unknown values). |
| `noAutoSelectTab` | `true` opens new sessions in the background. | New sessions are selected. |
| `minimizeToTray` | `true` hides the main window to the tray when it is closed. | Closing quits. |
| `noConfirmClose` | `true` closes and quits without asking while sessions are open. | Ask first. |
| `keepAliveSeconds` | Seconds between the SSH keepalives of each connection, 1 to 3600 (higher reads as 3600); `-1` (any negative number) turns them off, which the options show as 0. Applies to new connections. | 30 (also for `0`) |
| `tunnelManager.noAutostart` | When `true`, skips background tunnel autostart on this device. Manual starts still work. Not synced. | `false` |
| `sshAgent` | The SSH agent of the hosts with `"auth": "agent"`: a Unix socket's path (`~` for the home folder), such as `~/.bitwarden-ssh-agent.sock`, or on Windows a named pipe, `\\.\pipe\<name>`. This computer's own: not synced. Applies to new connections. | `SSH_AUTH_SOCK`; `\\.\pipe\openssh-ssh-agent` on Windows. |
| `x11Display` | Override the local X display for X11 forwarding (for example `localhost:1`). This computer's own: not synced. | `$DISPLAY`, or `localhost:0` on Windows when unset. |
| `downloadDir` | Folder downloads go into. | The system's Downloads folder. |
| `askDownloadDir` | `true` asks where to save each download. | Use `downloadDir`. |
| `archiveTransfers` | `true` sends plain uploads and downloads, single files too, compressed with tar and gzip ("Archive transfer"), on connections that may run commands; a symbolic link on its own still goes over SFTP. | Over SFTP. |
| `copyOnSelect` | `true` copies the mouse selection to the clipboard. | Off. |
| `rightClick` | `paste`, `copy`, `copy-or-paste` or `ignore`. | The context menu (also for unknown values). |
| `noLinkClick` | `true` keeps Ctrl+click (Cmd+click) from opening links. | Links open. |
| `wheelLines` | Lines per mouse wheel notch, 1 to 20 (higher reads as 20). | 3 |
| `shortcuts` | Changed shortcuts only, such as `{"find": "Ctrl+Alt+F", "closeTab": "none"}`. | Platform defaults. |
| `termEncoding` | The server's character encoding for hosts set to "Default": `gbk`, `gb18030`, `big5`, `shift_jis`, `euc-jp`, `euc-kr`, `iso-8859-1` or `windows-1252`. | `utf-8`, no conversion (also for unknown values). |
| `termBackspace` | `ctrl-h`: Backspace sends `^H`, for hosts set to "Default". | `^?` |
| `termDelete` | `del` or `ctrl-h`: what Delete sends, for hosts set to "Default". | `ESC [3~` |
| `localShell` | The program a local terminal runs, with its arguments, as a command line split into words as a shell would (quotes allowed), such as `pwsh -NoLogo` or `/opt/homebrew/bin/fish -l`. This computer's own: not synced. | The login shell; PowerShell on Windows. |
| `optionAsAlt` | `true` makes Option the Alt (Meta) key on macOS. | Off. |
| `termFontFamily` | Terminal font, a comma-separated list. | JetBrains Mono, Cascadia Mono, Consolas, Menlo, DejaVu Sans Mono, monospace |
| `termFontSize` | Font size, 6 to 48. | 13.5 |
| `codeEditorFontSize` | Code editor font size, 9 to 36 DIPs. Stays on this computer. | 13 |
| `termLineHeight` | Line height as a multiple of the font's, 0.8 to 2. | 1 |
| `termFontWeight` | Font weight: 300, 400, 500, 600 or 700. | 400 |
| `termNoLigatures` | `true` turns ligatures off. | Ligatures on. |
| `termTheme` | Ghostty color scheme name. | Tomorrow Night |
| `termBackground` | File name of the background image copy. | No image. |
| `termBackgroundFit` | `contain` or `tile`. | Cover. |
| `termBackgroundOpacity` | Image opacity in percent, 5 to 100. | 30 |
| `keepManagerOpen` | `true` keeps the connection manager open after connecting. | It closes. |
| `fileIconTheme` | `minimal`, `bundled:seti`, or `<publisher>.<name>/<theme ID>`. | Material Icon Theme |
| `noFollowTerminalDir` | `true` keeps the file panel where it is when the shell's folder changes. | It follows. |
| `noAgentIcons` | `true` hides the logo of the coding agent running in a session tab, and stops reading the program in the shell's foreground for it. | Shown. |
| `noCommandBar` | `true` hides the command bar under the terminal, and all it does. | Shown. |
| `noCommandBarPaths` | `true` turns the command bar's path picker off. | On. |
| `noCommandBarHistory` | `true` turns the history picker off, and keeping the commands sent. | On. |
| `noCommandBarCommands` | `true` turns command completion off. | On. |
| `noServerHistory` | `true` keeps the server's `~/.bash_history` and `~/.zsh_history` out of the history picker. | Read. |
| `geoLocations` | `on` shows where IP addresses are, from the downloaded ip2region data; `off` hides it (also "Don't Ask Again"). | Not asked yet: the Network tab asks. |
| `geoLocationsV6` | The same for the IPv6 data. | Asked the first time an IPv6 peer shows. |
| `geoOnline` | `true` looks up online (ip-api.com) the addresses the data has no city or ISP for. | Off. |
| `dockerHubSearch` | Allows this computer to send public repository searches and tag filters to Docker Hub. | Off. |
| `rdpUseOpenH264` | Allows the built-in Remote Desktop client to use the verified Cisco OpenH264 decoder cached locally on macOS and Linux. This preference stays on the device and does not trigger background downloads. | Off. |
| `sidebarWidth`, `treeWidth` | Widths of the sidebar and the file panel's folder tree, as last dragged. | The app's defaults. |
| `monitorPercent`, `terminalPercent` | The server monitor's share of the sidebar and the terminal's share of the main area, in percent. | The app's defaults. |
| `monitorHidden` | The parts of the server monitor hidden from its context menu, for every host: any of `uptime`, `cpu`, `processes`, `network`, `latency`, `disks`, such as `["processes", "disks"]`. A part added in a later version shows until hidden. | Every part shows. |
| `dockerCtrHidden` | Optional columns hidden in the Docker Containers list on this device. Values are `id`, `image`, `status`, `ports`, `ip`, `cpu`, `mem`, `created`, and `notes`. | Show all columns that fit. |
| `tunnelLayout` | How the Tunnels page shows them on this device: `table`, or `detail` for a list beside the chosen tunnel. | Cards. |
| `procListPercent`, `procFieldsPercent` | In the Processes tab, the process list's share above the details, and the details' fields' share beside the environment variables, in percent. | The app's defaults. |
| `netListPercent` | In the Network tab, the table's share above the connections and trace tabs, in percent. | The app's defaults. |
| `bottomPanelHidden` | `true` collapses the bottom panel under the terminal to its row of tabs, or, on the right, hides its column. | Open. |
| `sidebarHidden` | `true` folds the left column (the monitor and the session list) away. | Shown. |
| `bottomPanelSide` | `right` puts the bottom panel in a column on the terminal's right. | `""`, under the terminal. |
| `rightPanelWidth` | Width of the column on the terminal's right, in DIPs, as last dragged. | The app's default (460). |
| `monitorSide` | `right` puts the server monitor at the top of the column on the terminal's right; the session list then fills the left column. | `""`, at the top left. |
| `rightMonitorPercent` | The server monitor's share of the right column's height, above the bottom panel, when both are there, in percent. | The app's default (45). |
| `commandEditorShown` | `true` shows the command editor in the Commands tab. | Hidden. |
| `commandEditorWidth` | The command editor's width beside the command buttons, in DIPs, as last dragged. | The app's default (460). |
| `commandEditorPercent` | The command buttons' share of the Commands tab's height above the command editor, where the tab is too narrow to have it beside them, in percent. | The app's default (40). |
| `commandEditorNoEnter` | `true` turns off the command editor's "Press Enter after each line": the last line it sends goes without a carriage return. | Every line runs. |
| `commandEditorClear` | `true` turns on the command editor's "Clear after sending". | Off. |
| `leftPanelPage` | `connections` shows the Connections page in the bottom-left panel. | The session tabs. |
| `connectionTreeExpanded` | IDs of the folders open on the Connections page, such as `["f1730000000000000000"]`; `[]` for none. By ID, so a renamed or moved folder stays open. | Every folder open. |
| `managerTreeExpanded` | IDs of the folders open in the connection manager as it was last left, as `connectionTreeExpanded`. | Every folder collapsed. |
| `sync` | The Sync page's settings (see [Sync](#sync)). | Sync is off. |

Details of each option are in [features.md](features.md): see
[General](features.md#general), [Transfers](features.md#transfers),
[Terminal](features.md#terminal-defaults),
[Terminal › Mouse](features.md#terminal--mouse),
[Terminal › Shortcuts](features.md#terminal--shortcuts),
[Terminal › Command bar](features.md#terminal--command-bar),
[Network monitor](features.md#network-monitor),
[Appearance](features.md#appearance-font-color-scheme-background-image),
[File icon themes](features.md#file-icon-themes),
[Connection manager](features.md#connection-manager),
[Connections page](features.md#connections-page),
[Command editor](features.md#command-editor) and
[Layout and split dividers](features.md#layout-and-split-dividers).

### Terminal stream settings

- `terminalHighlight`: an optional object, synced, with `disabled`, `useCustom` and `rules`. Without `useCustom`, built-in rules apply. A custom rule has `pattern`, `regex`, `caseSensitive`, `color`, `bold`, `underline` and an optional `host` ID; an empty host applies to all hosts.
- `terminalRecording`: this device's optional object with `automatic`, `text`, `folder` and `limitMiB`. Automatic recording and text logs default to off. The default folder is `recordings/` under the config directory, and the default rotation limit is 64 MiB per file (range 1–512 MiB).
- `.cast` files and optional `.txt` companions are created in a host-specific subfolder. Their names start with the local date and time (`yyyy-mm-dd_HH-MM-SS`); extra parts get a numbered suffix. New parts never replace existing files. Terminal stream settings save a `settings.json.bak-<yyyymmddHHMMSS>` copy before replacing existing settings.

### App lock settings

- `lockEnabled`: enables the password gate on startup; absent means off.
- `lockIdleMinutes`: `1`, `5`, `15`, `30`, or `60`; absent or `0` disables idle locking.
- `lockOnMinimize`: locks when minimizing or hiding to the tray; absent means off.

These settings stay on this device. Before changing them the app backs up
an existing `settings.json` as `settings.json.bak-<yyyymmddHHMMSS>`.

### Alert rules

- `alertRules`: optional object keyed by SSH host ID. The empty key `""` holds defaults for all SSH hosts. A host's object replaces the defaults; `{}` disables all alerts for that host. In a rule object `unreachable` and `services` are booleans, `cpu`, `memory` and `disk` are percentage thresholds (0 disables the threshold), `cpuMinutes` is 1–60 (defaults to 1), and `loadPerCore` is a multiplier of the online CPU core count (0 disables it). This setting syncs; alert history is not written to disk.

### Website and certificate files

The Sites page previews supported Nginx configuration and reads public certificates configured by Nginx and `/etc/letsencrypt/live/*/fullchain.pem`. It does not download private keys or cache the configuration locally.

For signed startup evidence, provision `nginx-startup-trust.tsv` in this device's configuration directory. Put `FINALLYSHELL_NGINX_STARTUP_TRUST_V1` on the first line. Each subsequent line has exactly three tab-separated fields: the SSH destination `host:port` (bracket IPv6), its `SHA256:` SSH host-key fingerprint, and the independently obtained 32-byte Ed25519 signing public key in standard padded Base64. Use one row per endpoint. The file is local-only and is not part of host export or sync. Remove its row to stop accepting new imports for that binding. Accepting a changed SSH host key does not update this file. Never put a signing private key in it.

The Docker website wizard uses the web server's own configuration and matches sites to containers by upstream port. Certificates deployed from the SSL certificates app are stored on the remote host in `/etc/ssl/finallyshell/<domain>/fullchain.pem` and `privkey.pem`. The root-owned deployment directory, domain directories and `backup-*` directories use mode `0700`. Both PEM files and their backups use `0600`. Deploying again keeps a backup in the same domain directory.

### Desktop mode

`desktop` syncs, except a `wallpaper` image copied into this device's
config folder, which stays here. `wallpaper` is empty for the default,
`builtin:<id>` for a built-in, `color:#rrggbb` for a solid color, or the
basename of a `desktop-wallpaper-*` image copied into the config directory.
`singleClick`, `stackWindows`, `coverDock`, `hideServerInfo` (folds the
server details on the right of the desktop), `iconSize` (`small`, empty for
medium, or `large`), and `pinned` control desktop behavior. Omitted `pinned`
uses the default apps; an empty array keeps no optional pins.

`desktop.hosts` uses host IDs as keys, and `*` for the shared layout,
which every host without a layout of its own uses: an entry like a host's,
so that older versions keep it. A host has its own layout when it has
`iconsConfigured`, `icons` or `folders`. `iconsConfigured` records whether
the icon list is customized, including an intentionally empty list; with
neither, the default layout groups apps into the preset folders
`preset-system`, `preset-network`, `preset-apps` and `preset-transfer`.
`icons` stores app, folder, and path shortcuts with their grid cells
(`folder:<id>`, `path:<absolute path>`, and the folder an icon is in);
`folders` stores the IDs and names of icon folders. `autoArrange` packs
icons into the grid instead of using saved cells. No window placement is
written. `lastMode` is `desktop` when the host's session was last left on
its desktop, for `entryMode` `last`. The desktop's files are not written:
they are the server's `~/Desktop`.
`browser` is the host's Server Browser: `kernel:chrome`, `kernel:firefox` or
`kernel:camoufox` for a downloaded kernel, the absolute path of a browser on
this computer, or omitted for the first one found. It stays on this device:
sync neither sends nor replaces it.

Desktop key bindings in `shortcuts`: `openDesktop`, `desktopClose`,
`desktopMinimize`, `desktopMaximize`, `desktopSnapLeft`, `desktopSnapRight`,
`desktopCycle`, `desktopShow`, and `desktopLauncher`.

### Desktop Settings: server DNS files

The DNS page does not add local settings keys. On the server, a regular
`/etc/resolv.conf` is backed up to `/etc/resolv.conf.finallyshell.bak`.
For systemd-resolved the page writes
`/etc/systemd/resolved.conf.d/finallyshell.conf`; its original state is
recorded in the adjacent `.bak` or `.bak.absent` file. For NetworkManager,
`/etc/NetworkManager/finallyshell-dns-<profile-uuid>.bak` stores the six
DNS properties the page changes. Restoring leaves the first backup in
place. These files are not copied to this computer or synced.

### AI assistant settings

The `magpie` preset fills `endpoint` with `http://127.0.0.1:3425/v1`. The app uses the saved `endpoint`, including a remote HTTPS URL if configured, and looks up the key for that address.

`aiCli` has the assistant use a command-line tool installed here in place of `ai`'s API. It stays on this device: each device chooses the API or a tool for itself, and sync never changes that choice. `agent` is the tool (`claude`, `codex`, `agy`, `opencode`, `gemini`, `qwen`, or `custom` for `command`, a command line speaking the Agent Client Protocol), `path` its program where it is not found by itself, and `model` the model new conversations use (missing for the tool's default). `ai`'s `systemPrompt`, `sendContext`, `noServerProfile`, `contextTokens` and `denyCommands` still apply. Each conversation's tool runs in a new empty folder in the system's temporary folder, removed when it stops.

`ai` stores `providers`, each with `id`, `name`, `preset`, `protocol` (missing for OpenAI Chat Completions, `responses` for OpenAI Responses, `anthropic` for Anthropic Claude), `endpoint`, `model` (its default model) and `models` (its other models ticked on the AI page, up to 199, which a conversation can switch to); the single `provider`, `endpoint`, `model` and `models` of 2.0.53 and earlier become the provider `default` when read. `aiCurrent` stays on this device: the provider it uses by default, `cli` for `aiCli`'s tool, `systemPrompt`, `sendContext`, `noServerProfile` (true keeps the server profile from going with the questions), `contextTokens` (the context budget in tokens; missing for 200000) and `denyCommands` (regular expressions of commands that always wait for your approval). These preferences can sync; the per-endpoint API key, which is optional, lives in the system credential store. `shortcuts.generateAI` overrides the default Ctrl+Shift+I (Cmd+I on macOS), or disables it with `none`. `chats.json` keeps up to 24 recent conversations and 160 messages (questions, replies and commands) per conversation on this device; a conversation summarized past its budget also keeps `summary`, its summarized messages marked `compacted`; each conversation keeps the server `profile` it sends.

### Docker Overview and GPU detection

The dashboard keeps its readings in the SSH session and adds no host or application settings. It reads the NVIDIA CDI specification at `/etc/cdi/nvidia.yaml`. The Toolkit guide’s commands, when submitted in the terminal, add a package repository under `/etc/apt/sources.list.d/` or `/etc/yum.repos.d/` and use `nvidia-ctk` to update `/etc/docker/daemon.json` for a system Docker installation.

### Caddy files

The Caddy tab adds no host or application settings. It uses the detected configuration, environment file and data directory on the remote server. Typical defaults are `/etc/caddy/Caddyfile`, a `sites/` directory for the managed layout, backups under `/etc/caddy/.backups/`, and `/var/lib/caddy/.local/share/caddy` for service data. Docker paths and service overrides can differ. The local CA export contains only its public certificate.

## db.json

This optional file maps SSH host IDs to arrays of Database tab connection
profiles. Each profile stores `id`, `name`, `engine` (`mysql`, `postgres`
or `redis`), `host`, `port`, `user`, `database` (or Redis index), `tls`
(`disable`, `require` or `verify-full`), `remember` and `readOnly`. Missing
boolean fields are false. Profiles are not synced and do not change
`hosts.json` or `settings.json`. Unreadable data is not overwritten.
Updates back up the previous file as `db.json.bak-<YYYYMMDDHHMMSS>` (UTC).
Remembered passwords are system credentials under
`database/<SSH host ID>/<profile ID>/password`.

## Sync

The Sync page of the options (see [Sync](features.md#sync)) is the `sync`
object of `settings.json`, missing while sync has never been set up:

| Key | Meaning | Default (when missing) |
|---|---|---|
| `provider` | `gist`, `webdav` or `s3`. | Sync is off. |
| `gistId` | The gist holding the file, found or created by the first sync. | Find or create one. |
| `webdavUrl`, `webdavUser` | The WebDAV folder and user. | None. |
| `s3Endpoint`, `s3Region`, `s3Bucket`, `s3Key`, `s3AccessKeyId` | The S3-compatible bucket, the file's key in it and the access key's ID. | Region `us-east-1`, key `finallyshell-sync.json`. |
| `passwords` | `true` includes saved passwords. | Not included. |
| `auto` | `true` syncs automatically. | Off. |
| `interval` | Minutes between automatic syncs: 5, 15, 30 or 60. | 15 |
| `historyAllDays`, `historyDailyDays`, `historyWeeklyWeeks`, `historyMax` | WebDAV and S3 version retention windows and target limit. | 7 days, 30 days, 26 weeks, 200 versions. |
| `localBackupCount`, `localBackupDays` | Count and age limits for local backups. | 50 versions, 90 days. |

Each settings key is either synced or kept on each computer; the lists are
`syncedSettings` and `localSettings` in `internal/config/sync.go`. Kept
local: `sidebarWidth`, `monitorPercent`, `terminalPercent`, `treeWidth`,
`procListPercent`, `procFieldsPercent`, `netListPercent`,
`monitorHidden`, `dockerCtrHidden`, `tunnelLayout`, `bottomPanelHidden`, `sidebarHidden`, `bottomPanelSide`, `rightPanelWidth`,
`monitorSide`, `rightMonitorPercent`, `commandEditorShown`,
`commandEditorWidth`, `commandEditorPercent`, `commandEditorNoEnter`,
`commandEditorClear`, `codeEditorFontSize`, `termBackground`, `localShell`, `sshAgent`, `x11Display`, `downloadDir`,
`askDownloadDir`, `terminalRecording`, `tunnelManager`, `lockEnabled`, `lockIdleMinutes`, `lockOnMinimize`, `sync`, `account`,
`geoLocations`, `geoLocationsV6`, `geoOnline`, `dockerHubSearch`, `leftPanelPage`,
`connectionTreeExpanded` and `managerTreeExpanded` (the left panel's page and the folders open are
where this computer's window was left, as the pane sizes are), and a
`fileIconTheme` installed from a VSIX or found in an editor's extensions.

Sync and backup data next to `hosts.json`:

- `sync-state.json`: where the last sync synced (`remote`), when (`at`),
  the computer that wrote the file it read (`device`), and the file as it
  was after that sync (`base`), still encrypted with the sync password: the
  next sync compares both sides with it; and whether that sync included
  this computer's saved passwords (`secrets`): when it did not, the next
  sync does not compare passwords with the base, so turning "Include
  saved passwords" on later receives the passwords rather than deleting
  them. `keyFiles` are the private key files this computer had then (by
  name and content hash): the next sync takes one it no longer has for
  deleted here, and one it still has that the sync no longer has for
  deleted elsewhere, not new. Deleting the file makes the next sync keep
  what either side has, as a first sync does. `restorePaused` blocks
  automatic sync after an incomplete restore.
- `hosts.before-sync.json`: `hosts.json` as it was before the last sync
  that changed it.
- `backups/`: timestamped directories with `hosts.json`, `settings.json`,
  and when present `quickcommands.json` and `commandeditor.txt`. A
  `backup.json` describes each version; a `pinned` marker exempts it from
  retention. These are local plaintext files, not credential-store exports.
- `sync-log.json`: the last 100 sync results, without passwords or item names.
- `backup-deleted.json`: IDs of known permanent deletions, which a backup
  merge must not add back.

The file on the service, `finallyshell-sync.json`, is JSON:
`{"app": "finallyshell", "format": 1, "kdf": "argon2id", "salt": ..., "t": 3, "m": 65536, "p": 4, "cipher": "aes-256-gcm", "nonce": ..., "data": ...}`,
the binary fields in base64. New writes have an optional plaintext
`snapshot` header; older clients can still open the main file. Decrypted,
`data` is `{"schema": 1, "device": ..., "updatedAt": ..., "folders": [...], "hosts": [...], "quickCommands": {...}, "settings": {...}, "secrets": {...}}`,
where folders and hosts are those of `hosts.json`, settings the synced
keys of `settings.json`, and secrets the saved passwords by their key in
the credential store.

WebDAV stores snapshots in `finallyshell-sync-history/`, beside the main
file. S3 uses the same prefix and isolates custom main keys in their own
subprefix. Names are `<UTC time>-<device>-<sha8>.json`; pin markers add
`.pin` to that name. Gist uses native revisions of the same file.

## Account

The signed-in account (see [Account](features.md#account)) and its own
sync are the `account` object of `settings.json`, missing while no one
has signed in. It stays on this computer.

| Key | Meaning | Default (when missing) |
|---|---|---|
| `provider` | The service signed in with: `github`. | Signed out. |
| `userId`, `login`, `name`, `email`, `url` | GitHub's ID of the user, the user name, the display name, the primary email address and the user's page, read again every 6 hours. | None. |
| `emails` | The account's verified addresses, one a line, tried as the sync password when the one in use no longer opens the gist. | None. |
| `customPassword` | `true` when the sync password is one the user set, not an email address. | The email address. |
| `customSync` | `true` uses `passwords`, `auto` and `interval`; otherwise the default sync: automatic, every 15 minutes, saved passwords included. | The default. |
| `expired` | `true` when GitHub no longer accepts the sign-in. | Working. |
| `gistId` | The account's gist, found or created by its first sync. | Find or create one. |
| `passwords`, `auto`, `interval` | As those of the Sync page, with `customSync`. | The default's. |

- `account-sync-state.json`: the account's `sync-state.json`, the same
  fields; its `remote` names the account (`account github:<user ID> <gist
  ID>`), so another account's sync never uses it as a base.
- `account-log.json`: the last 200 account events: `at`, `provider`,
  `login`, `device`, `action` (`sign-in`, `sign-out`, `refresh`,
  `expired`, `sync`, `replace`, `password`, `choice`), `reason` (`auto`,
  `manual`, `restore`; of a password change `auto` or `email-changed`; of
  a choice `merge`, `remote` or `local`),
  `result` (`ok`, `failed`, `paused`, `history-warning`), `error`, `steps`
  (`refresh`, `read`, `create`, `merge`, `upload`, `backup`, `apply`,
  `uptodate`, `reseal`, `autopassword`), `local` and `server` (added,
  removed, changed), `repeat` and `since` (automatic syncs with nothing
  to do after the first, and when the first was) and
  `conflicts`. No passwords and no item names.

The account's gist holds `finallyshell-account.json`, in the format of
`finallyshell-sync.json` (see [Sync](#sync)), encrypted with the account's
sync password. Its versions are the gist's revisions. Its plaintext
`snapshot` header has `keyHint`, the kind of password it is sealed with
(`email` or `custom`), never the password. The app signs in
through the OAuth app whose client ID is `account.GitHubClientID`
(`internal/account/github.go`), with the device flow and no client
secret, asking for the `gist` and `user:email` scopes.

## Command history

The [command bar](features.md#command-bar) keeps the commands sent from
it in `history/<host ID>.txt`, a file per host named by the host's `id`
in `hosts.json`: plain UTF-8 text, one command per line, the oldest first,
each command once (one sent again moves to the end). There is no limit on
the number of commands; once a file passes 10 MB, the oldest are dropped.
Blank commands, and those with a control character other than tab (a
second line, an escape sequence), are not kept, nor read from a file.
A host's file is deleted with the host (when it is deleted for good, not when it goes to
"Show deleted"), and Options › Terminal › Command bar › "Clear history of
all hosts…" deletes the folder. You can edit or delete the files while
the app is closed; one is read the first time the history picker needs
it in a run. [Local terminals](features.md#local-terminal) share one
history, `history/local.txt`, which no host's ID can name.

Sync does not carry the history yet; the format is kept this simple so
that it could.

## quickcommands.json

The [Commands tab](features.md#commands-tab)'s quick commands, the same
for every host:

```json
{
  "version": 1,
  "groups": [{"id": "g1", "name": "Common"}],
  "commands": [
    {"id": "c1", "group": "g1", "name": "Update system", "text": "apt update\napt -y upgrade", "enter": true},
    {"id": "c2", "name": "", "text": "tail -f /var/log/syslog", "enter": false}
  ]
}
```

- `groups` and `commands` are in the order the tab shows them. A
  command's `group` is a group's `id`; a command without one, or whose
  group is gone, is in no group and shows under "All" only.
- `name` is the button's text; an empty one shows the first line of
  `text`. `text` is the command, its lines separated by `\n`; empty
  lines at its end are not sent.
- `enter` sends a carriage return after each line; `false` leaves it off
  after the last line. A command without the key has it on.
- Keys the app does not know are kept as they are when it saves, and a
  newer `version` too.

The file is written as it changes, through a temporary file renamed over
it. If it cannot be parsed, the app copies it as is to
`quickcommands.json.broken-<YYYYMMDD-HHMMSS>` first, shows the tab empty
with a note naming the copy, and the next change replaces the file. If it
cannot be read at all (or the copy fails), the tab says so and nothing
is saved to it until the app starts again.

## commandeditor.txt

The text of the Commands tab's
[command editor](features.md#command-editor), as typed, in UTF-8 with
`\n` line ends: the same for every session, and not synced. It is
written a second after typing stops, and as the app quits, through a
temporary file renamed over it; missing, the editor starts empty. If it
cannot be read, the editor says so and nothing is saved to it until the
app starts again.

## mihomo.json

The Mihomo node library (see [Mihomo nodes](features.md#mihomo-nodes)), on
this computer only: it holds the nodes' credentials, so it is not synced.

- `sources`: each subscription, file or pasted text, with `id`, `name`,
  `kind` (`url`, `file` or `paste`), `mode` (`all` follows the whole
  subscription, `picked` only the nodes picked), `autoRefresh` and
  `interval` (minutes), `via` (`""` direct, `system`, or `node` with
  `viaNode`), `excluded` (fingerprints of nodes deleted by hand), and
  `updatedAt`, `triedAt`, `error` and `usage` of the last refresh.
- `nodes`: each node, with `id` (what hosts keep), `source`, `name`,
  `type`, `fingerprint` and `proxy` (the node as a mihomo proxy), and
  `gone` when its subscription no longer has it.
- `settings`: `testURL` and `testTimeout` (milliseconds) of delay tests,
  and `localKernel`, a mihomo of your own used instead of the download.

A subscription's URL holds its token: it is in the credential store as
`mihomo/source/<id>`, with the providers you allowed as
`mihomo/providers/<id>`, never in the file.

## update-check.json

The state of the update checks (see [Updates](features.md#updates)) is
kept in `update-check.json` in the config directory, on this device only:
it does not sync.

| Key | Meaning | Default (when missing) |
|---|---|---|
| `automatic` | `false` turns the checks in the background off ("Check for updates automatically"). | On. |
| `lastCheck` | When the last check succeeded. | Never. |

A damaged file is ignored, as if it were missing.

## Updates in mygo.json

`updates` in `mygo.json` is built into the app: where it reads updates and
the key they must be signed with.

```json
"updates": {
  "publicKey": "fwcqse2POLiSdWytl0BHeURrztxcDObwmos+4IlTqHQ=",
  "github": "geekoutnet/finallyshell"
}
```

- `publicKey` is the public half of the key that signs updates. Installed
  copies accept only updates signed with its secret half, which is the
  repository secret `MYGO_UPDATER_PRIVATE_KEY` and never in the
  repository (see [Signing updates](development.md#signing-updates)).
- `github` is the repository whose latest release the app reads the
  update manifests from.

This project's builds are not signed and do not use MyGo's signed
updates, so this block does nothing in them; see
[Updates](features.md#updates) for how they update.

## Where passwords are stored

On Windows and Linux, passwords and private key passphrases are stored
with MyGo's `mygo.Secrets` in the system's credential store, which the
system encrypts for the current user. On macOS they are in an encrypted
file of the config folder instead (see below the table). The service name is `finallyshell`, not the app's
identifier, so that `mygo dev`, `go run` and the installed app share the
same entries, as they share `hosts.json`. The keys are:

- `host/<host ID>/password`: the password;
- `host/<host ID>/passphrase`: the private key passphrase;
- `host/<host ID>/proxy-password`: the password of this host's SOCKS5 or
  HTTP proxy;
- `host/<host ID>/totp`: the SSH two-factor secret and its algorithm,
  digits and period. Nothing is stored in `hosts.json` or plaintext
  backups. It only travels in encrypted sync when **Include passwords**
  is enabled. Duplicating a host does not duplicate its TOTP secret;
- `host/<host ID>/privilege/<endpoint hash>`: the method (`sudo` or `su`)
  and password selected in the privilege dialog. The endpoint hash scopes
  the entry to the SSH user, address and port as well as the saved host.
  It is independent of **Remember password**, is not synced or backed up,
  and can be removed in the system's credential store, including after
  deleting the saved connection.
- `sync/password`: the sync password (see [Sync](features.md#sync));
- `sync/<service>/credential`: the token, password or secret access key of
  the sync service (`gist`, `webdav` or `s3`);
- `account/<provider>/token`: the signed-in account's token, as JSON: the
  access token, the refresh token and when each expires (see
  [Account](features.md#account));
- `account/<provider>/<user ID>/sync-password`: the account's sync
  password, of each account signed in on this computer;
- `certs/dns/<provider ID>`: the keys of a DNS provider of the SSL
  certificates app, as JSON of its fields (see
  [SSL certificates](#ssl-certificates));
- `app/lock/verifier`: a randomly salted Argon2id verifier (3 passes,
  64 MiB, 4 lanes). The lock password itself is never stored, and the
  verifier never syncs. Reset can delete indexed privilege entries and
  entries for current hosts; legacy privilege entries for removed hosts
  or old endpoints may need to be removed from the system store manually.

"Remember password" is a per-host setting for the login and proxy
credentials. The privilege dialog has its own **Remember** checkbox.

| System | Where | How to look at it |
|---|---|---|
| macOS | `secrets.enc` in the config folder, encrypted with AES-256-GCM with the key in `secrets.key` next to it, both readable by the user alone (0600); the keys inside are the same | Only in the app |
| Windows | A generic credential in Credential Manager, with the target `finallyshell/<key>` | Control Panel → Credential Manager → Windows Credentials |
| Linux | Secret Service (GNOME Keyring, KWallet, KeePassXC and others, through libsecret), with the attribute `service` set to `finallyshell` and `account` set to the key | "Passwords and Keys" (Seahorse), or `secret-tool lookup service finallyshell account host/<host ID>/password` |

Why not the keychain on macOS: the app is signed ad hoc, not with an
Apple Developer ID, so each build has a signature of its own, and the
login keychain asks for the keychain's password the first time a new build
reads each entry an earlier one saved: once for every password, after
every update. The file is as safe as its permissions make it, as `~/.ssh`
keeps private keys: the data file alone reveals nothing without the key,
but a program that runs as the same user can read both.

When the file is missing or does not open (damaged, kept aside as
`secrets.enc.unreadable-<time>`, or its key lost), the app starts with an
empty one, and first marks both syncs' states (`sync-state.json` and
`account-sync-state.json`) as not holding this device's passwords. The
next sync then brings the remote's passwords back, where it would take
each one missing for one deleted here and delete it everywhere. This is
how a Mac moves from the keychain of v2.0.55 and before: the keychain is
never read, as each read would ask. With **Include passwords** on, the
passwords come back with the next sync. Secrets that do not sync are asked for
again: the account signs in again once (its sync password is the
account's email address unless one of your own was set, which is asked
for), the Sync page's service its credential, and privileges as they are
used. With the app lock on, unlocking says its verifier is unavailable:
**Reset app lock…** removes it, and it is set again in Options. The old entries, service `finallyshell`, can be
deleted in Keychain Access.

How passwords are used:

- When connecting, the app first uses a password already known in this run.
  If there is none, it reads the credential store once, and only if the
  store has none either does it show a password prompt. The same goes for
  every password along the way: the host's, its proxy's, each jump host's,
  and each jump host's proxy's. The password prompt also has "Remember
  password". The host's own private key passphrase is read when
  connecting; if it cannot be read, the key is used as if it had no
  passphrase.
- When the server rejects a saved password, the session shows
  "Authentication failed" and a password prompt opens. When a private key
  is missing its passphrase or the passphrase is wrong, a passphrase prompt
  opens the same way (with "Remember passphrase"). When a jump host rejects
  its password, or a proxy rejects authentication, that hop's password
  prompt opens. After you enter it, the same session reconnects.
- Clicking OK in the connection editor saves to the credential store at
  once, since the user explicitly saved. A password typed into a prompt is
  kept only in memory at first, and saved after a successful login,
  replacing the old one. A wrong password is never saved, and the
  previously saved one stays until one that logs in replaces it.
- Other errors from the credential store (for example the user denying
  access or cancelling an unlock) are treated as "nothing saved". Each
  distinct error is logged only once.
- Turning off "Remember password" deletes the password from the credential
  store and keeps it only in memory, so it must be entered again after the
  app restarts. The choice is saved per host (`noRememberPassword` in
  `hosts.json`), and later password prompts are unchecked by default too.
- When the system has no credential store (on Linux without libsecret,
  without a session D-Bus, or with no Secret Service on D-Bus, which is
  common on servers and minimal desktops), passwords are kept in memory
  only. "Remember password" in the editor and the prompts is disabled, with
  the reason shown below it.
- Reading or writing the credential store may make the system ask the user
  something, such as to unlock the keyring. These
  calls can take a long time, so the app never makes them on the UI thread
  (see the comment at the top of `internal/app/secrets.go`). They run in
  order on a background goroutine, and the results go back to the UI thread
  through `App.post`.

## Caddy site and global files

The Sites and Global options sections read the detected main Caddyfile (normally `/etc/caddy/Caddyfile`) and its imports. Existing sites are written back to their original file. In a managed layout, creating or duplicating a site writes `<sites directory>/<sanitized first address>.caddy`, with a numeric suffix if needed. An unexpected file at the chosen path is never overwritten. Other layouts append to the main file; new snippets and global options also go there. A disabled site remains in its original file as a marked comment block. Config transactions keep timestamped backups in `.backups` next to the main file; native uninstall recovery copies are stored under `/var/backups/finallyshell-caddy.*`. These sections do not write plaintext site passwords to local configuration or sync data and have no app settings of their own.

## SSL certificates

The [SSL certificates](features.md#desktop-mode--ssl-certificates) app
keeps everything in `<config dir>/certs/`, a folder only the current user
can open (mode 700), its files readable by them alone (mode 600). Nothing
there is synced, backed up with the hosts or uploaded.

| File | Contents |
|---|---|
| `certs/<ID>/meta.json` | What the certificate is: its domains, how they were proved (`self-signed`, `http`, `dns`, `dns-manual`), the DNS provider or server used, the key type (`ec256` or `rsa2048`), the issuer, whether it came from Let's Encrypt's test CA, its dates, and the password of its PFX and JKS downloads. |
| `certs/<ID>/fullchain.pem` | The certificate, then the intermediates that vouch for it. |
| `certs/<ID>/privkey.pem` | Its private key, as PKCS#8 PEM. |
| `certs/accounts/<CA>.json` | The ACME account at a CA, one for each (Let's Encrypt and its test CA): the account's private key and its registration. No email address is given. |

A certificate's ID is its first domain, with `*.` written `wildcard.` and
`-self-signed` added to a self-signed one: `example.com`,
`wildcard.example.com`, `lan.example-self-signed`. Renewing a certificate
replaces the files of its folder and keeps its password; deleting it removes
the folder. Copying a folder to another computer's `certs/` moves the
certificate; deleting `certs/accounts/` makes a new account at the next
issuance.

The keys of the DNS providers are in the system's credential store under
`certs/dns/<provider ID>` (`cloudflare`, `alidns`, `tencentcloud`,
`huaweicloud`), as JSON of the provider's fields: Cloudflare's `token`;
`id` and `secret` for the others, with Huawei Cloud's `region`.

On the server, issuing over HTTP changes no configuration file and leaves
nothing behind: challenge files go in
`<document root>/.well-known/acme-challenge/` and are removed with the
folders the app made; the app's own responder, and the small program of a
transparent split of port 80, serve `/tmp/finallyshell-acme.<random>/`
and remove it when they stop; the split's iptables or nftables rules and a
temporary Caddy route are removed afterwards, and a firewall opened for
port 80 is closed again.

## Where SSH keys are stored

The key manager writes generated and imported OpenSSH key pairs to the user's `~/.ssh` directory, outside the app's configuration and sync storage. Only the path is saved in `hosts.json`. Private files and their backups are mode `0600` on Unix; on Windows their ACL grants access only to the current user. Backups end in `.bak-<yyyymmddHHMMSS>` and may still be valid private keys, so keep them protected. A saved private-key passphrase goes to the system credential store, never alongside the key.

## Docker settings

The Docker Settings page stores daemon settings on the SSH server in `/etc/docker/daemon.json`. Existing files are backed up as `/etc/docker/daemon.json.bak-<yyyymmddHHMMSS>` (UTC). The common editor updates `registry-mirrors`, `insecure-registries`, `log-driver`, `log-opts`, `data-root`, `ipv6`, `fixed-cidr-v6`, `live-restore`, `iptables`, `default-address-pools`, `exec-opts` and `proxies`. Other keys are preserved.

The official Compose upgrade installs the verified binary at `/usr/local/lib/docker/cli-plugins/docker-compose`. Trivy keeps its database in the remote Docker volume `finallyshell-trivy-cache`. The app keeps mirror checks and scan results in memory.

## Docker App Store

The remote project's `.finallyshell-app.json` records the app ID, source ID,
project name, version, creation time, non-secret parameters, and any dedicated
SQL database dependencies. Passwords stay in the project's `.env`. Both files
have mode `0600`. The default project directory is `/opt/compose/<name>/`.
The App Store also records the project locally for the Compose section.
Existing manifests without a source remain discoverable. Catalog lookup
requires the same source and app ID. Removing a local catalog leaves remote
project files, databases and backups in place.

Applications from general catalogs use the server's `finallyshell-apps` network. Backups are
written to `/opt/compose-backups/<name>/`; directory archives contain the
remote `.env` and must be treated as sensitive. Directory restore requires
Python 3 and `flock` on the server and a project parent directory controlled
by root or the account running the restore. It needs space beside the project
for a private copy of the compressed archive and the extracted files. It
accepts regular files and directories and discards archived user and group
ownership and special permissions. Projects that run as a custom user or
group may need their data directory ownership or permissions corrected
manually. A directory restore leaves the previous project alongside the
current one with a `.restore-<id>` suffix. Keep that directory until you
verify that the application works and can access its data.

Online directory settings and the latest successful metadata snapshots live
under `<config directory>/appstore-online/` on this device. The HTTPS base
address contains `apps.json`, optional `apptags.json` and
`templates/<appname>.zip`. Addresses must not contain credentials, query
parameters or fragments. Editing a URL changes the source identity; editing
only the display name does not. Template ZIPs are fetched for installation
only and are not saved in the metadata cache.

Catalogs imported from a local folder or ZIP archive are copied into
`<config directory>/appstore/<source>/` on this device.
The selected folder or outer ZIP root must contain exactly one `index.json`
(general catalog) or `apps.json` (BaoTa catalog). A BaoTa catalog may also
contain `apptags.json` and `templates/<appname>.zip`. The ordinary ZIP and
its application directory must match the original `appname` exactly. A BaoTa
project registration adds the optional `baotaAppName` field and keeps the
exact source ID. A BaoTa project directory holds `compose.yaml` (the
template's `docker-compose.yml`), `.env` with mode `0600` and the template's
other files with mode `0755`; its data directories have mode `0777`, as the
BaoTa panel sets them. `.env` contains the chosen values, passwords included,
with `APP_PATH='.'`; the project registration leaves passwords out.

## Plugins

`plugins/` in the config directory holds the installed plugins:

- `installed.json`: `plugins`, by ID, with `version`, `disabled` and, for a plugin loaded in developer mode, `dev`, its folder; `via` and `viaNode`, the network Plugin Center downloads through (`""` direct, `"system"`, `"node"` with a node of `mihomo.json`).
- `<id>/<version>/`: a plugin's files, as published (`plugin.json`, `ui.json`, `main.js`, `scripts/`). Updating replaces the folder; uninstalling deletes it. A developer mode plugin runs from its own folder, which uninstalling leaves.
- `data/<id>/settings.json`: its settings but passwords, `global` and `hosts` by host ID, and `secrets`, the keys of its passwords in the system's credential store: `plugin/<id>/host/<host ID>/<key>`, or `plugin/<id>/global/<key>`.

The settings sync as the list `pluginSettings` of the sync file, and the passwords with the other passwords when sync includes them. A build without plugins leaves both as they are.
