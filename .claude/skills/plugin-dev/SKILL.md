---
name: plugin-dev
description: The rules for building Finallyshell features as plugins (plugins/<id>/, run by internal/pluginhost). Use it first whenever the owner asks for a new plugin, to port or integrate a BaoTa (宝塔) store plugin or any panel/app-store feature, to add a cloud provider or server tool that is a table with forms, or to change an existing plugin — before writing any code, even when they do not say "plugin". 开发插件、集成宝塔插件、新增插件功能时先用它。
---

# Plugin development

New features of the "BaoTa store" kind — a window with a menu, a table,
forms and confirmations, scripts run on the server, a cloud API — are
**plugins**, not Go in `internal/app`. A plugin ships without an app
release, installs and uninstalls at run time, and keeps its own settings.
`plugins/ossfs` (Object Storage Mount, a port of BaoTa's ossfs plugin) is
the reference: copy its shape.

Write Go only to give every plugin a new capability (a host API in
`internal/pluginhost/runtime.go`, a UI element in `ui.go` and
`internal/app/plugins_window.go`), then use it from the plugin. Build a
feature into the app only when it needs UI the declarative window cannot
draw (charts, editors, terminals) — say so to the owner first.

Read before starting: `docs/en/development.md#writing-a-plugin` (the
format and the JavaScript API), `plugins/ossfs/` and
`plugins/ossfs_test.go`. Release with the **plugin-release** skill.

## 1. Research (porting a BaoTa plugin)

- The owner's BaoTa server is **production: read only**. Never write,
  install, mount, restart or run a plugin action that changes anything
  there. Ask for the address and password if the owner has not given them;
  keep them out of the repository and of commits.
- BaoTa plugin backends (`*_main.py`) are **encrypted: never try to
  decrypt them**. Rebuild the behavior from what is open:
  - `/www/server/panel/plugin/<name>/index.html`: the plain front end —
    its actions (`/plugin?action=a&name=<name>&s=<method>`), forms,
    fields, validation, wording, tables;
  - `info.json`, `install.sh` (what it installs and how);
  - runtime traces: files it writes (`/etc/...`, `/www/...`), init
    scripts, cron, mounts, processes, its `data/*.conf` (print **shapes**,
    mask keys);
  - its **read-only** methods, called through BaoTa's own loader
    (`PluginLoader.plugin_run(name, method, args)` in the panel's python),
    for exact data such as region lists. Never call a method that writes.
- Helpers from the ossfs port: `%TEMP%/fs_scripts/btssh.py` (run a
  command), `btpy.py` (run a python file with the panel's python); keep
  extracted sources in `C:/Users/Administrator/codex-briefs/bt-<name>/`,
  never in the repository.
- Write down, before coding: every action and its server effect, the files
  and their formats, what the UI shows, and what differs on purpose.

## 2. Design rules

- **Same files as BaoTa.** Write the server state in BaoTa's files and
  formats, so a server managed by both shows the same state in both (ossfs:
  `/etc/passwd-alioss_ossfs`, `/etc/init.d/ossfs` after `#MOUNT#`,
  `/www/ossfs/alioss/<bucket>`).
- **The server is the truth.** Read server state live on every refresh;
  never cache it on this computer. Import what the server already has
  (ossfs imports the keys of BaoTa's mounts) instead of making the user
  type it again.
- **Settings live on this computer**, per server (`scope: host`) unless
  they are truly global; secrets are `type: password` (credential store).
  They sync on their own (`pluginSettings`); never store them on the server
  unless the feature itself needs them there.
- **Least permission**: `ssh: ["exec"]` unless root is needed; `http`
  lists exact hosts or `*.provider.com`, nothing wider.
- **Prerequisites as banners**: a missing tool (ossfs) offers its install,
  missing keys offer the settings or an import — from the table action's
  `banner`.
- **Destructive actions confirm** (`confirm`, naming the target); long
  ones run with `log: true`.
- **Messages in both languages** with `T(chinese, english)` on `app.lang`;
  the manifest and ui.json use `{"zh-Hans": …, "en": …}`.
- Installing software: prefer the vendor's official packages per system
  (`/etc/os-release`, `uname -m`) over building from source; refuse
  systems with no package with a clear message.

## 3. Server scripts (`scripts/*.sh`)

- POSIX `sh` (no bash), LF line endings (`.gitattributes` keeps
  `plugins/**` LF; `TestEveryPluginLoads` refuses CR).
- Inputs arrive as variables prepended by `main.js` with `sh.quote`;
  **validate them in JS first** with whitelist regexes (names, absolute
  paths, no system folders, no `..`), and keep values that go into an
  unquoted config line free of shell characters.
- **Never print a secret**: the output shows in the log dialog. Read
  secrets on stdout only in scripts run without `log`.
- Write files atomically (`> f.tmp && mv`), keep modes (`600` for keys),
  edit only your own lines of shared files, and **undo partial changes on
  failure** (a failed mount takes back the key it added).
- Make paths overridable by environment variables for tests (`OSSFS_MOUNTS`,
  `OSSFS_PASSWD`, `OSSFS_INIT`, `OSSFS_ROOT`), defaulting to the real ones.
- Exit codes: 0 done, distinct non-zero per failure, a one-line reason on
  stderr (main.js shows the last lines).

## 4. Tests (all of them, before calling it done)

1. **Unit, in `plugins/<id>_test.go`**: load with `pluginhost.Load`, run
   with `pluginhost.Start` and a fake host whose `Run` executes the real
   scripts with `sh -s` in a temporary folder, with stubs on `PATH` for the
   tools (ossfs, fusermount, ps, chkconfig) and a fake HTTP API that checks
   the real signature. Cover: the whole flow, files written byte for byte,
   refusal of bad input, failure cleanup, secrets never in output.
2. **UI, in `internal/app`** when the plugin uses new UI: `ui.NewTester`
   (see `plugins_test.go`); place windows clear of the desktop's info card,
   and remember the tester clicks the first element with a label.
3. **Real data, read only**: run the plugin against the owner's real
   server and account behind an allow-list of read-only scripts
   (`TestOSSFSLiveBaoTaServer`), gated by environment variables. A
   third-party format must pass against the full real dataset, not only
   fixtures.
4. **Mutations on the testbox only** (testbox skill, `clone` your own):
   installs, real tools, failure paths. Remove the clone afterwards.
5. `go test ./plugins/ ./internal/pluginhost/`, then `go vet ./...`,
   `go tool mygo vet` and the full `go test ./...` before merging.

## 5. Finish

- Docs, both languages, same headings: a `### Desktop mode › <Plugin>`
  section in `docs/*/features.md` after `### Desktop mode › Plugins`, and
  the roadmap (`docs/*/roadmap.md`, edited as bytes).
- Try it in the app: Plugin Center › Installed › Developer mode › the
  plugin's folder (reloads as files change).
- Commit (`feat(plugins): …`), merge into `dev` from your own worktree.
- A changed plugin that was published needs a new version:
  `go run ./tools/plugins bump <id>`. Publish only when the owner asks,
  with the **plugin-release** skill.

## Windows shell pitfalls (this machine)

Bash here collapses `\\` and turns `\n`/`\r` escapes in heredocs and
`python -c` into real bytes: write any edit script containing backslashes
with the Write tool and run it with `python -I file.py`. Files checked out
on Windows may be CRLF: match `\r\n` when editing them as bytes.
