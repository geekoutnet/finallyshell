---
name: plugin-release
description: Pack, version and publish Finallyshell's plugins (the folders in plugins/, installed from the app's Plugin Center). Use when the owner asks to package a plugin locally, bump or raise a plugin's version, publish or push a plugin to GitHub, release a plugin update, or check which plugin versions are published.
---

# Plugin release

Plugins live in `plugins/<id>/` (`plugin.json`, `ui.json`, `main.js`,
`scripts/`). They are published as the assets of **one fixed GitHub
release of this repository, tagged `plugins`**: a full release that is never
marked the latest, so the app's own updates (`releases/latest`) and release-local's
`v2.0.N` numbering ignore it. Its assets:

- `<id>-<version>.zip`: one per published version, never replaced
  (users can be moved back to an older one).
- `index.json`: every plugin, its versions, sha256, size, permissions and
  the oldest app version it needs.
- `index.json.sig`: the Ed25519 signature of `index.json`, made with
  `tools/plugins/signing.key` (committed by the owner's choice; its public
  half is `pluginhost.PublicKey`).

The app's Plugin Center reads them from
`https://github.com/geekoutnet/finallyshell/releases/download/plugins/`
through the network chosen in it (direct, system proxy or a Mihomo node).

Everything goes through `go run ./tools/plugins`, run from the repository
root (Bash; Git Bash on Windows):

```bash
go run ./tools/plugins status                      # each plugin: version here, version published
go run ./tools/plugins bump <id>                   # 1.0.0 -> 1.0.1 (also: minor, major, or 1.4.0)
go run ./tools/plugins pack <id>                   # dist/plugins/<id>-<version>.zip
go run ./tools/plugins publish -dry-run <id>       # zip + new index + signature in dist/plugins, nothing uploaded
go run ./tools/plugins publish <id>                # upload to the "plugins" release
```

## Package locally

1. `go test ./plugins/ ./internal/pluginhost/` (the plugin's own tests run
   its scripts with sh and a fake OSS API, and check every folder loads).
2. `go run ./tools/plugins pack <id>` and report the zip's path and size.
3. To try it in the app without publishing: Plugin Center › Installed ›
   Developer mode › "Load a Plugin Folder…" and pick `plugins/<id>`; it
   reloads while the Plugin Center is open whenever its files change.

## Raise the version

A published version is never replaced, so any change to a published plugin
needs a new version. `status` says `published (bump to publish changes)`
then.

1. `go run ./tools/plugins bump <id>`, with `minor` for new features,
   `major` for breaking changes (settings renamed, files on servers moved),
   or an exact version. It edits only the version in `plugin.json`.
2. If the plugin now needs a newer app (a new `pluginhost` API), set
   `"app": "2.0.N"` in its `plugin.json`: older apps then say "needs app
   2.0.N" instead of installing it.
3. Commit as `chore(plugins): release <id> <version>` with the plugin's
   changes, on a branch merged into `dev` as usual.

## Publish to GitHub

Publishing is outward-facing: users' Plugin Centers see it at once. Run it
when the owner asks to publish or push a plugin.

1. `status` first: the version here must be newer than the published one.
2. `publish -dry-run <id>` and check the output.
3. `publish <id>`. It refuses when `plugins/<id>` has uncommitted changes
   (the release must match the repository), when the version is published
   already, or older than the published one. It creates the `plugins`
   release on its first use (a full release, not latest, at `dev`), uploads the
   zip first and only then the index and its signature (`--clobber`), so the
   index never names a missing file. `gh` must be signed in with write
   access to `geekoutnet/finallyshell` (see the github-accounts skill).
4. Check: `gh release view plugins -R geekoutnet/finallyshell` lists the
   new zip, and `go run ./tools/plugins status` says `published`.
5. Report the plugin, the version and the release URL.

Never delete or replace a published zip, and never mark the `plugins`
release as the latest. To withdraw a broken version, publish a fixed one
with a higher version.
