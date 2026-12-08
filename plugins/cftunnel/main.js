// Cloudflare 隧道 (Cloudflare Tunnel): a console for cloudflared on the
// server. Each tunnel keeps its token and options in
// /etc/cftunnel/<name>.env and runs as a service of whatever the system
// has (systemd, OpenWrt's procd, OpenRC, or a loop in the background: see
// scripts/lib.sh), so that any number run side by side. Services made by
// `cloudflared service install`, or OpenWrt's cloudflared package, show
// too, and can be taken over.
//
// cloudflared comes from the project's download mirrors of GitHub's
// releases, GitHub last, checked against the release's SHA256. Tunnels
// are made, and their public hostnames set, in the Cloudflare dashboard;
// the plugin runs them from their tokens.

var MIRRORS = [
  "https://gh-raw.966788.xyz/cloudflared-releases",
  "https://gh-raw.988669.xyz/cloudflared-releases",
  "https://mirrors.966788.xyz/cloudflared-releases",
  "https://mirrors.988669.xyz/cloudflared-releases",
  "https://gh-raw.s03.qzz.io/cloudflared-releases",
  "https://gh-raw.s04.qzz.io/cloudflared-releases",
  "https://gh-raw.s05.qzz.io/cloudflared-releases",
  "https://gh-raw.s06.qzz.io/cloudflared-releases",
  "https://gh-raw.s07.qzz.io/cloudflared-releases"
];
var GITHUB_API = "https://api.github.com/repos/cloudflare/cloudflared/releases";
var GITHUB_DOWNLOAD = "https://github.com/cloudflare/cloudflared/releases/download/";
var FIRST_PORT = 20300;

// The machine names of uname -m, as cloudflared's assets name them.
// cloudflared has no build for MIPS, RISC-V or others.
var ARCH = {
  x86_64: "amd64", amd64: "amd64", aarch64: "arm64", arm64: "arm64", armv8l: "armhf",
  armv7l: "armhf", armv7: "armhf", armv6l: "arm", armv5tel: "arm", i386: "386", i486: "386", i586: "386", i686: "386"
};
var INITS = {systemd: "systemd", procd: "procd (OpenWrt)", openrc: "OpenRC", none: ""};

function zh() {
  return app.lang.indexOf("zh") === 0;
}

function T(chinese, english) {
  return zh() ? chinese : english;
}

// ---- checks ----

var NAME = /^[a-z0-9][a-z0-9_-]{0,31}$/;
var VERSION = /^[0-9]{4}\.[0-9]{1,2}\.[0-9]{1,3}$/;
var UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
var ACCOUNT = /^[0-9a-f]{32}$/;
// systemd units (cloudflared.service) or OpenWrt init scripts (cloudflared).
var SYS_UNIT = /^cloudflared[A-Za-z0-9@._-]{0,64}$/;
// The local service of a quick tunnel goes into its env file: no shell
// characters, no spaces.
var QUICK_URL = /^(https?|tcp|ssh|rdp):\/\/[A-Za-z0-9.\-_:\[\]\/%~]+$/;
var OPTIONS = {
  proto: ["", "quic", "http2"],
  edge: ["", "auto", "4", "6"],
  level: ["", "debug", "info", "warn", "error", "fatal"],
  region: ["", "us"]
};

function checkName(name) {
  if (!NAME.test(name || "")) {
    throw new Error(T("隧道名称只能包含小写字母、数字、- 和 _，以字母或数字开头，最多 32 个字符：" + (name || ""),
      "Use up to 32 lowercase letters, digits, - and _, starting with a letter or digit: " + (name || "")));
  }
}

function checkOption(kind, value) {
  if (OPTIONS[kind].indexOf(value || "") < 0) throw new Error(T("无效的选项：", "Not a valid option: ") + value);
  return value || "";
}

// parseToken reads a tunnel token, or a `cloudflared service install`
// command holding one: {token, account, tunnel}, or null.
function parseToken(text) {
  var m = /eyJ[A-Za-z0-9+\/=_-]{20,4096}/.exec(String(text || ""));
  if (!m) return null;
  var token = m[0];
  var s = token.replace(/-/g, "+").replace(/_/g, "/").replace(/=+$/, "");
  while (s.length % 4) s += "=";
  try {
    var j = JSON.parse(base64.decode(s));
    if (j && ACCOUNT.test(j.a || "") && UUID.test(j.t || "") && j.s) return {token: token, account: j.a, tunnel: j.t};
  } catch (ignored) {}
  return null;
}

function tokenOf(text) {
  var t = parseToken(text);
  if (!t) {
    throw new Error(T("令牌无效：请粘贴 Cloudflare 控制台里隧道的令牌（eyJ 开头），或整条 cloudflared service install 命令",
      "The token is not valid: paste the tunnel's token from the Cloudflare dashboard (it starts with eyJ), or the whole cloudflared service install command"));
  }
  return t;
}

// ---- running the scripts ----

function run(name, vars, log) {
  var head = "L=" + (zh() ? "zh" : "en") + "\n";
  for (var k in vars) {
    if (Object.prototype.hasOwnProperty.call(vars, k)) head += k + "=" + sh.quote(String(vars[k])) + "\n";
  }
  var r = ssh.run(head + plugin.file("scripts/lib.sh") + "\n" + plugin.file("scripts/" + name + ".sh"), {root: true, log: log});
  if (r.error) throw new Error(r.error);
  return r;
}

function failed(r) {
  var text = (r.stderr || r.stdout || "").trim().split("\n").slice(-3).join("\n");
  return new Error(text || T("命令失败，退出码 ", "The command failed with status ") + r.code);
}

function change(name, vars, log) {
  var r = run(name, vars, log);
  if (r.code !== 0) throw failed(r);
  return r;
}

// status reads scripts/status.sh: the system, cloudflared, the tunnels.
function status() {
  var r = run("status", {}, false);
  if (r.code !== 0) throw failed(r);
  var st = {os: {}, bin: "", version: "", local: false, localVersion: "", tunnels: [], system: []};
  var lines = r.stdout.split("\n");
  for (var i = 0; i < lines.length; i++) {
    var f = lines[i].replace(/\r$/, "").split("\t");
    switch (f[0]) {
      case "os":
        st.os = {id: f[1] || "", versionID: f[2] || "", arch: f[3] || "", init: f[4] || "none"};
        break;
      case "bin":
        st.bin = f[1] || "";
        st.version = f[2] || "";
        break;
      case "local":
        st.local = true;
        st.localVersion = f[1] || "";
        break;
      case "t":
        st.tunnels.push({
          name: f[1], mode: f[2] || "token", active: f[3], enabled: f[4], since: f[5] || "", tid: f[6] || "",
          account: f[7] || "", url: f[8] || "", proto: f[9] || "", edge: f[10] || "", level: f[11] || "",
          metrics: f[12] || "", ready: f[13] || "", quick: f[14] || "", region: f[15] || "", created: f[16] || ""
        });
        break;
      case "sys":
        var t = parseToken(f[4]);
        st.system.push({
          unit: f[1], active: f[2], enabled: f[3], description: f[5] || "",
          tid: t ? t.tunnel : "", account: t ? t.account : ""
        });
        break;
    }
  }
  return st;
}

function tunnelOf(st, name) {
  for (var i = 0; i < st.tunnels.length; i++) if (st.tunnels[i].name === name) return st.tunnels[i];
  return null;
}

function needBin(st) {
  if (!st.bin) throw new Error(T("请先安装 cloudflared", "Install cloudflared first"));
}

// freePort is a metrics port no tunnel of the plugin uses.
function freePort(st) {
  var used = {};
  for (var i = 0; i < st.tunnels.length; i++) used[st.tunnels[i].metrics.split(":").pop()] = true;
  for (var p = FIRST_PORT; p < FIRST_PORT + 1000; p++) if (!used[String(p)]) return p;
  throw new Error(T("没有可用的指标端口", "No metrics port is free"));
}

// ---- the download mirrors ----

function json(r) {
  try {
    return JSON.parse(r.body);
  } catch (e) {
    return null;
  }
}

// fromMirrors returns the first mirror's JSON answer to path, else null.
function fromMirrors(path) {
  for (var i = 0; i < MIRRORS.length; i++) {
    try {
      var r = http.fetch(MIRRORS[i] + path, {headers: {"Accept": "application/json"}});
      var j = r.ok ? json(r) : null;
      if (j) return j;
    } catch (ignored) {}
  }
  return null;
}

// releases lists cloudflared's releases, newest first: [{tag, date, prerelease}].
function releases() {
  var out = [];
  var j = fromMirrors("/");
  if (j && j.releases) {
    for (var i = 0; i < j.releases.length; i++) {
      var r = j.releases[i];
      if (!r.draft && VERSION.test(r.tag || "")) out.push({tag: r.tag, date: r.published_at || "", prerelease: !!r.prerelease});
    }
    return out;
  }
  var g = http.fetch(GITHUB_API + "?per_page=30", {headers: {"Accept": "application/vnd.github+json", "User-Agent": "finallyshell-cftunnel"}});
  var list = g.ok ? json(g) : null;
  if (!list || !list.length) {
    throw new Error(T("无法获取 cloudflared 版本列表：所有镜像和 GitHub 都不可用", "Cannot list cloudflared's versions: every mirror and GitHub failed"));
  }
  for (var k = 0; k < list.length; k++) {
    if (!list[k].draft && VERSION.test(list[k].tag_name || "")) {
      out.push({tag: list[k].tag_name, date: list[k].published_at || "", prerelease: !!list[k].prerelease});
    }
  }
  return out;
}

// checksum is asset's SHA256 in the notes of release tag, or "".
function checksum(tag, asset) {
  var body = "";
  var j = fromMirrors("/" + tag + "/");
  if (j && j.body) {
    body = j.body;
  } else {
    try {
      var g = http.fetch(GITHUB_API + "/tags/" + tag, {headers: {"Accept": "application/vnd.github+json", "User-Agent": "finallyshell-cftunnel"}});
      var gj = g.ok ? json(g) : null;
      body = (gj && gj.body) || "";
    } catch (ignored) {}
  }
  var m = new RegExp("(^|\\n)" + asset.replace(/[.]/g, "\\.") + ":\\s*([0-9a-f]{64})").exec(body);
  return m ? m[2] : "";
}

function assetFor(os) {
  var a = ARCH[os.arch];
  if (!a) {
    throw new Error(T("cloudflared 官方没有 " + os.arch + " 架构的版本（只支持 x86_64、i386、arm64 和 arm）",
      "cloudflared has no build for " + os.arch + " (only x86_64, i386, arm64 and arm)"));
  }
  return "cloudflared-linux-" + a;
}

function day(iso) {
  return String(iso || "").slice(0, 10);
}

// ---- rows ----

function since(text) {
  return String(text || "").replace(/^[A-Za-z]{3} /, "").replace(/ [A-Z]{2,5}$/, "");
}

function localRow(t) {
  var running = t.active === "active";
  var status, color;
  if (running) {
    var conns = parseInt(t.ready, 10) || 0;
    if (conns > 0) {
      status = T("运行中 · " + conns + " 个连接", "Running · " + conns + (conns === 1 ? " connection" : " connections"));
      color = "success";
    } else {
      status = T("运行中 · 正在连接", "Running · connecting");
      color = "warning";
    }
  } else if (t.active === "failed") {
    status = T("启动失败", "Failed");
    color = "danger";
  } else if (t.active === "activating") {
    status = T("正在启动", "Starting");
    color = "warning";
  } else {
    status = T("已停止", "Stopped");
    color = "muted";
  }
  var boot = t.enabled === "enabled";
  if (boot) status += T(" · 自启", " · at boot");
  var detail = [];
  if (t.mode === "quick") {
    detail.push((t.quick ? "https://" + t.quick : T("（启动后生成临时域名）", "(a temporary name once it runs)")) + " → " + t.url);
  } else {
    detail.push("ID " + t.tid.slice(0, 8));
  }
  if (t.proto) detail.push(t.proto);
  if (t.edge && t.edge !== "auto") detail.push("IPv" + t.edge);
  if (running && t.since) detail.push(T("启动于 ", "up since ") + since(t.since));
  return {
    id: "t:" + t.name, name: t.name, unit: t.name,
    status: status, color: color,
    kind: t.mode === "quick" ? T("快速隧道", "Quick") : T("令牌隧道", "Token"),
    detail: detail.join(" · "),
    ours: true, running: running, stopped: !running, boot: boot, noBoot: !boot,
    isToken: t.mode !== "quick", isQuick: t.mode === "quick", tid: t.tid,
    quickUrl: t.quick ? "https://" + t.quick : ""
  };
}

function systemRow(s) {
  var running = s.active === "active";
  var boot = s.enabled === "enabled";
  return {
    id: "s:" + s.unit, name: s.unit, unit: s.unit,
    status: (running ? T("运行中", "Running") : s.active === "failed" ? T("启动失败", "Failed") : T("已停止", "Stopped")) + (boot ? T(" · 自启", " · at boot") : ""),
    color: running ? "success" : s.active === "failed" ? "danger" : "muted",
    kind: T("系统服务", "System service"),
    detail: (s.tid ? "ID " + s.tid.slice(0, 8) + " · " : "") + (s.description || ""),
    sys: true, running: running, stopped: !running, sysBoot: boot, sysNoBoot: !boot,
    adoptable: !!s.tid, tid: s.tid
  };
}

function installBanner(st) {
  if (!st.bin && !ARCH[st.os.arch]) {
    return {
      text: T("cloudflared 官方没有 " + st.os.arch + " 架构的版本（如 MIPS 路由器），这台服务器无法运行隧道；只支持 x86_64、i386、arm64 和 arm",
        "cloudflared has no build for " + st.os.arch + " (a MIPS router, say): tunnels cannot run on this server; only x86_64, i386, arm64 and arm"),
      kind: "danger"
    };
  }
  if (!st.bin) {
    return {
      text: T("服务器未安装 cloudflared，安装后即可创建隧道（经多个镜像下载，校验 SHA256）",
        "cloudflared is not installed: install it to make tunnels (downloaded through mirrors, checked by SHA256)"),
      kind: "warning", button: {label: T("安装 cloudflared", "Install cloudflared"), form: "install"}
    };
  }
  return null;
}

function listTunnels() {
  var st = status();
  var banner = installBanner(st);
  var rows = [];
  for (var j = 0; j < st.tunnels.length; j++) rows.push(localRow(st.tunnels[j]));
  for (var k = 0; k < st.system.length; k++) rows.push(systemRow(st.system[k]));
  if (!banner && st.bin) {
    var init = INITS[st.os.init] || T("后台进程（开机自启经 rc.local 或 cron）", "background processes (at boot through rc.local or cron)");
    banner = {
      text: T("cloudflared " + st.version + "（" + st.bin + "）· " + st.tunnels.length + " 条隧道 · 服务管理：" + init,
        "cloudflared " + st.version + " (" + st.bin + ") · " + st.tunnels.length + (st.tunnels.length === 1 ? " tunnel" : " tunnels") + " · services: " + init),
      kind: "info"
    };
  }
  return {rows: rows, banner: banner};
}

function listVersions() {
  var st = status();
  var banner = installBanner(st);
  if (!banner && st.bin) {
    banner = {
      text: st.local ? T("已安装 cloudflared " + st.version + "（" + st.bin + "）", "cloudflared " + st.version + " is installed (" + st.bin + ")")
        : T("正在使用系统包的 cloudflared " + st.version + "（" + st.bin + "）；安装任一版本会放到 /usr/local/bin 并优先使用",
          "The system package's cloudflared " + st.version + " is in use (" + st.bin + "); a version installed here goes to /usr/local/bin and is used instead"),
      kind: "info"
    };
  }
  var list = releases();
  var rows = [];
  for (var i = 0; i < list.length; i++) {
    var r = list[i];
    var current = st.local && r.tag === st.localVersion;
    rows.push({
      id: "v:" + r.tag, name: r.tag + (i === 0 ? T("（最新）", " (latest)") : ""),
      status: current ? T("当前版本", "Installed") : "", color: current ? "success" : "",
      kind: r.prerelease ? T("预发布", "Prerelease") : T("正式版", "Release"),
      detail: T("发布于 ", "Released ") + day(r.date),
      tag: r.tag, current: current, canInstall: !current
    });
  }
  return {rows: rows, banner: banner};
}

// ---- actions: the table ----

exports.list = function (args) {
  return args.menu === "versions" ? listVersions() : listTunnels();
};

// ---- actions: cloudflared ----

exports.versionOptions = function () {
  var list = releases();
  return list.map(function (r, i) {
    return {value: r.tag, label: r.tag + (i === 0 ? T("（最新）", " (latest)") : "") + (r.prerelease ? T("（预发布）", " (prerelease)") : "") + "  " + day(r.date)};
  });
};

exports.installForm = function () {
  var list = releases();
  return {values: {version: list.length ? list[0].tag : "", restart: true}};
};

function install(version, restart) {
  if (!VERSION.test(version || "")) throw new Error(T("请选择版本", "Choose a version"));
  var st = status();
  var asset = assetFor(st.os);
  log(T("服务器：", "Server: ") + [st.os.id, st.os.versionID, st.os.arch].join(" ") + T("，安装包：", ", package: ") + asset);
  var sha = checksum(version, asset);
  log(sha ? "SHA256 " + sha : T("没有找到该版本的 SHA256，只检查版本号", "No SHA256 for this version: only its version is checked"));
  var urls = MIRRORS.map(function (m) { return m + "/" + version + "/" + asset; });
  urls.push(GITHUB_DOWNLOAD + version + "/" + asset);
  change("install", {
    VERSION: version, SHA: sha, URLS: urls.join(" "), RESTART: restart ? "1" : "0"
  }, true);
  return {msg: T("已安装 cloudflared ", "Installed cloudflared ") + version};
}

exports.install = function (args) {
  return install(args.version, args.restart !== false && args.restart !== "false");
};

exports.installVersion = function (row) {
  return install(row.tag, true);
};

exports.uninstall = function () {
  change("uninstall", {}, true);
  return {msg: T("已卸载 cloudflared", "Removed cloudflared")};
};

exports.diagnose = function () {
  change("diag", {MIRRORS: MIRRORS.join(" ")}, true);
  return {msg: T("诊断完成", "Done")};
};

// ---- actions: tunnels ----

function startArgs(args) {
  return args.start !== false && args.start !== "false";
}

function save(st, vars, args) {
  vars.PROTO = checkOption("proto", args.proto);
  vars.EDGE = checkOption("edge", args.edge);
  vars.LEVEL = checkOption("level", args.level);
  vars.REGION = checkOption("region", args.region);
  vars.AUTOSTART = args.autostart === false || args.autostart === "false" ? "0" : "1";
  var defaults = {NEW: "0", KEEP: "0", ADOPT: "", TOKEN: "", URL: "", TID: "", ACC: "", START: "0"};
  for (var k in defaults) if (vars[k] === undefined) vars[k] = defaults[k];
  if (!vars.PORT) {
    var t = tunnelOf(st, vars.NAME);
    vars.PORT = t && t.metrics ? t.metrics.split(":").pop() : String(freePort(st));
  }
  return change("save", vars, true);
}

exports.addToken = function (args) {
  checkName(args.name);
  var t = tokenOf(args.token);
  var st = status();
  needBin(st);
  save(st, {NAME: args.name, MODE: "token", TOKEN: t.token, TID: t.tunnel, ACC: t.account, NEW: "1", START: startArgs(args) ? "1" : "0"}, args);
  return {msg: T("已添加隧道 ", "Added the tunnel ") + args.name};
};

exports.addQuick = function (args) {
  checkName(args.name);
  if (!QUICK_URL.test(args.url || "")) {
    throw new Error(T("本地服务地址须如 http://localhost:8080，不能含空格和特殊字符", "Use a local service such as http://localhost:8080, with no spaces or special characters"));
  }
  var st = status();
  needBin(st);
  save(st, {NAME: args.name, MODE: "quick", URL: args.url, NEW: "1", START: startArgs(args) ? "1" : "0"}, args);
  var msg = T("已添加快速隧道 ", "Added the quick tunnel ") + args.name;
  if (startArgs(args)) {
    var host = waitQuickHost(args.name);
    if (host) msg += T("：", ": ") + "https://" + host;
  }
  return {msg: msg};
};

// waitQuickHost waits a little for a quick tunnel's trycloudflare name.
function waitQuickHost(name) {
  for (var i = 0; i < 4; i++) {
    var t = tunnelOf(status(), name);
    if (!t || t.quick) return t ? t.quick : "";
    ssh.run("sleep 2", {});
  }
  return "";
}

exports.editForm = function (row) {
  var t = tunnelOf(status(), row.name);
  if (!t) throw new Error(T("隧道已不存在：", "The tunnel is gone: ") + row.name);
  return {values: {proto: t.proto, edge: t.edge, level: t.level, region: t.region, url: t.url, autostart: t.enabled === "enabled", token: ""}};
};

exports.editTunnel = function (args) {
  checkName(args.name);
  var st = status();
  needBin(st);
  var t = tunnelOf(st, args.name);
  if (!t) throw new Error(T("隧道已不存在：", "The tunnel is gone: ") + args.name);
  var boot = !(args.autostart === false || args.autostart === "false");
  var same = String(args.token || "").trim() === "" && (args.proto || "") === t.proto && (args.edge || "") === t.edge &&
    (args.level || "") === t.level && (args.region || "") === t.region && (t.mode !== "quick" || args.url === t.url);
  if (same) {
    // Only whether it runs at boot: no restart.
    if (boot !== (t.enabled === "enabled")) change("ctl", {NAME: t.name, UNIT: "", OP: boot ? "enable" : "disable"}, false);
    return {msg: T("已保存隧道 ", "Saved the tunnel ") + t.name};
  }
  var vars = {NAME: t.name, MODE: t.mode, START: t.active === "active" ? "1" : "0"};
  if (t.mode === "quick") {
    if (!QUICK_URL.test(args.url || "")) {
      throw new Error(T("本地服务地址须如 http://localhost:8080，不能含空格和特殊字符", "Use a local service such as http://localhost:8080, with no spaces or special characters"));
    }
    vars.URL = args.url;
  } else if (String(args.token || "").trim()) {
    var tok = tokenOf(args.token);
    vars.TOKEN = tok.token;
    vars.TID = tok.tunnel;
    vars.ACC = tok.account;
  } else {
    vars.KEEP = "1";
    vars.TID = t.tid;
    vars.ACC = t.account;
  }
  save(st, vars, args);
  return {msg: T("已保存隧道 ", "Saved the tunnel ") + t.name + (vars.START === "1" ? T("，并已重启", ", restarted") : "")};
};

// target is what a row's action goes to: a tunnel of the plugin by its
// name ({NAME}), or a service of the system ({UNIT}).
function target(row) {
  if (row.ours) {
    checkName(row.name);
    return {NAME: row.name, UNIT: ""};
  }
  var unit = String(row.unit || "");
  if (!SYS_UNIT.test(unit)) throw new Error(T("无效的服务名：", "Not a valid service: ") + unit);
  return {NAME: "", UNIT: unit};
}

function ctl(row, op, done) {
  var vars = target(row);
  vars.OP = op;
  change("ctl", vars, false);
  return {msg: done + "：" + row.name};
}

exports.start = function (row) { return ctl(row, "start", T("已启动", "Started")); };
exports.stop = function (row) { return ctl(row, "stop", T("已停止", "Stopped")); };
exports.restart = function (row) { return ctl(row, "restart", T("已重启", "Restarted")); };
exports.enable = function (row) { return ctl(row, "enable", T("已设为开机自启", "Runs at boot")); };
exports.disable = function (row) { return ctl(row, "disable", T("已取消开机自启", "No longer runs at boot")); };

exports.logs = function (args) {
  var vars = target(args);
  var lines = parseInt(args.lines, 10);
  var follow = parseInt(args.follow, 10) || 0;
  if ([100, 300, 1000, 3000].indexOf(lines) < 0) lines = 300;
  if ([0, 30, 60, 120, 300].indexOf(follow) < 0) follow = 0;
  vars.LINES = lines;
  vars.ONLY = args.only === true || args.only === "true" ? "1" : "0";
  vars.SECS = follow;
  change("logs", vars, true);
  return {msg: T("日志读取完成", "Done")};
};

exports.adoptForm = function () {
  return {values: {name: "main", autostart: true}};
};

exports.adopt = function (args) {
  checkName(args.name);
  if (!SYS_UNIT.test(args.unit || "")) throw new Error(T("无效的服务名：", "Not a valid service: ") + args.unit);
  var st = status();
  needBin(st);
  var s = null;
  for (var i = 0; i < st.system.length; i++) if (st.system[i].unit === args.unit) s = st.system[i];
  if (!s || !s.tid) throw new Error(T(args.unit + " 没有可用的令牌，无法接管", args.unit + " runs with no token to take"));
  save(st, {NAME: args.name, MODE: "token", ADOPT: args.unit, TID: s.tid, ACC: s.account, NEW: "1", START: "1"}, args);
  return {msg: T("已接管 " + args.unit + "，现在是隧道 " + args.name, "Took over " + args.unit + ": it is now the tunnel " + args.name)};
};

// deleteTunnel stops and deletes a tunnel here, with its token. The
// tunnel stays on Cloudflare, for the dashboard to delete.
exports.deleteTunnel = function (row) {
  checkName(row.name);
  change("delete", {NAME: row.name}, false);
  return {msg: T("已删除隧道 ", "Deleted the tunnel ") + row.name};
};

