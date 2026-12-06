// Linux 工具箱 (Linux Toolbox): the settings every server needs now and
// then, after BaoTa's and 1Panel's toolboxes: host name, time zone and
// time sync, the open-file limit, DNS, /etc/hosts, BBR, swap, and
// cleaning up. The server is read live each time; what the toolbox sets
// goes in files of its own (99-finallyshell*), marked, so that it never
// edits lines of the system's or of other tools.

function zh() {
  return app.lang.indexOf("zh") === 0;
}

function T(chinese, english) {
  return zh() ? chinese : english;
}

// ---- running the scripts ----

function run(name, vars, root, log) {
  var head = "";
  for (var k in vars) {
    if (Object.prototype.hasOwnProperty.call(vars, k)) head += k + "=" + sh.quote(String(vars[k])) + "\n";
  }
  var r = ssh.run(head + plugin.file("scripts/lib.sh") + "\n" + plugin.file("scripts/" + name + ".sh"), {root: root, log: log});
  if (r.error) throw new Error(r.error);
  return r;
}

function failed(r) {
  var text = (r.stderr || r.stdout || "").trim().split("\n").slice(-3).join("\n");
  return new Error(text || T("命令失败，退出码 ", "The command failed with status ") + r.code);
}

// change runs a script that changes the server, as root.
function change(name, vars, log) {
  var r = run(name, vars, true, log);
  if (r.code !== 0) throw failed(r);
  return r;
}

// records reads a script's lines as {key: [[fields], ...]}.
function records(text) {
  var out = {};
  var lines = (text || "").split("\n");
  for (var i = 0; i < lines.length; i++) {
    var line = lines[i].replace(/\r$/, "");
    if (line === "") continue;
    var f = line.split("\t");
    (out[f[0]] = out[f[0]] || []).push(f.slice(1));
  }
  return out;
}

function first(rec, key, i) {
  var r = rec[key];
  return r && r[0] && r[0][i || 0] !== undefined ? r[0][i || 0] : "";
}

function all(rec, key, i) {
  var out = [];
  var r = rec[key] || [];
  for (var j = 0; j < r.length; j++) out.push(r[j][i || 0]);
  return out;
}

function read(section, root) {
  var r = run("read", {S: section}, root, false);
  if (r.code !== 0) throw failed(r);
  return records(r.stdout);
}

function size(bytes) {
  var n = Number(bytes) || 0;
  var units = ["B", "KB", "MB", "GB", "TB"];
  var i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return (i === 0 ? String(Math.round(n)) : n.toFixed(n < 10 ? 1 : 0)) + " " + units[i];
}

// ---- checks ----

var IPV4 = /^(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])(\.(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])){3}$/;
var IPV6 = /^[0-9A-Fa-f:.]{2,45}$/;
var LABEL = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
var ZONE = /^[A-Za-z0-9_+-]+(\/[A-Za-z0-9_+-]+){0,2}$/;
var SWAP_PATH = /^\/[A-Za-z0-9._\/-]+$/;
var NOT_FOR_SWAP = ["/proc", "/sys", "/dev", "/run", "/tmp", "/boot", "/etc", "/bin", "/sbin", "/lib", "/lib64", "/usr"];

// isIP takes an IPv4 or IPv6 address; a link-local IPv6 one may name its
// interface (fe80::5%ens224), which a DNS server on the LAN needs.
function isIP(s) {
  s = String(s || "");
  var zone = s.indexOf("%");
  if (zone >= 0) {
    if (!/^fe80:/i.test(s) || !/^%[A-Za-z0-9_.-]{1,15}$/.test(s.slice(zone))) return false;
    s = s.slice(0, zone);
  }
  return IPV4.test(s) || (IPV6.test(s) && s.indexOf(":") >= 0);
}

function checkHostname(name) {
  var labels = name.split(".");
  var ok = name.length >= 1 && name.length <= 253;
  for (var i = 0; i < labels.length; i++) {
    if (!LABEL.test(labels[i])) ok = false;
  }
  if (!ok) {
    throw new Error(T("主机名只能包含字母、数字和短横线，每段 1–63 个字符、不以短横线开头或结尾，段之间用点分隔：" + name,
      "Use letters, digits and hyphens, 1 to 63 a part, not starting or ending with a hyphen, parts joined by dots: " + name));
  }
}

function checkInt(value, low, high, what) {
  var s = String(value === undefined ? "" : value).trim();
  var n = Number(s);
  if (!/^[0-9]+$/.test(s) || n < low || n > high) {
    throw new Error(T(what[0] + "须为 " + low + "–" + high + " 之间的整数", what[1] + " must be a whole number from " + low + " to " + high));
  }
  return n;
}

function checkSwapPath(p) {
  var bad = !SWAP_PATH.test(p || "") || p.indexOf("//") >= 0 || p.charAt(p.length - 1) === "/";
  var parts = (p || "").split("/");
  for (var i = 0; i < parts.length; i++) {
    if (parts[i] === "." || parts[i] === "..") bad = true;
  }
  for (var j = 0; j < NOT_FOR_SWAP.length; j++) {
    if (p === NOT_FOR_SWAP[j] || p.indexOf(NOT_FOR_SWAP[j] + "/") === 0) bad = true;
  }
  if (bad || parts.length < 2) {
    throw new Error(T("Swap 文件须为绝对路径，只能包含字母、数字和 . _ -，且不能放在系统目录或内存目录（如 /tmp）中：" + p,
      "Use an absolute path of letters, digits and . _ -, outside the system's folders and those in memory (/tmp): " + p));
  }
}

// checkHosts refuses a hosts file that is not one, or would lose localhost.
function checkHosts(content) {
  if (content.length > 65536) throw new Error(T("内容过长（上限 64 KB）", "It is too long (64 KB at most)"));
  if (/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/.test(content)) {
    throw new Error(T("内容包含控制字符", "It holds control characters"));
  }
  var lines = content.split("\n");
  var localhost = false;
  for (var i = 0; i < lines.length; i++) {
    var line = lines[i].replace(/\r$/, "").replace(/#.*/, "").trim();
    if (line === "") continue;
    var f = line.split(/\s+/);
    if (f.length < 2 || !isIP(f[0].replace(/%[A-Za-z0-9_.-]+$/, ""))) {
      throw new Error(T("第 " + (i + 1) + " 行格式不对，应为「IP 地址 主机名」：" + lines[i], "Line " + (i + 1) + " is not \"address name\": " + lines[i]));
    }
    if ((f[0] === "127.0.0.1" || f[0] === "::1") && f.indexOf("localhost") > 0) localhost = true;
  }
  if (!localhost) {
    throw new Error(T("缺少 localhost 记录（127.0.0.1 localhost），去掉它会让很多程序出错", "The localhost line (127.0.0.1 localhost) is missing: many programs fail without it"));
  }
}

// ---- the table ----

function systemRows() {
  var rec = read("system", false);
  var rows = [];
  rows.push({
    id: "hostname", name: T("主机名", "Host name"), value: first(rec, "hostname"),
    note: T("同时更新 /etc/hosts 中本机的记录", "With this server's lines of /etc/hosts"),
    editHostname: true
  });

  var drift = 0;
  var serverTime = first(rec, "now", 1);
  if (first(rec, "now") !== "") drift = Math.round(Date.now() / 1000 - Number(first(rec, "now")));
  var tzNote = T("服务器时间 ", "Server time ") + serverTime;
  var tzColor = "";
  if (Math.abs(drift) >= 3) {
    tzNote += T("，比本机" + (drift > 0 ? "慢 " : "快 ") + Math.abs(drift) + " 秒", ", " + Math.abs(drift) + " s " + (drift > 0 ? "behind" : "ahead of") + " this computer");
    tzColor = "warning";
  }
  rows.push({id: "timezone", name: T("时区", "Time zone"), value: first(rec, "timezone") || "—", note: tzNote, color: tzColor, editTimezone: true});

  var services = all(rec, "timesvc");
  var synced = first(rec, "ntp", 1) === "yes";
  var on = services.length > 0 || first(rec, "ntp") === "yes";
  var servers = all(rec, "ntpserver");
  rows.push({
    id: "ntp", name: T("时间同步", "Time sync"),
    value: on ? T("已开启", "On") + (services.length ? "（" + services.join(", ") + "）" : "") + (first(rec, "ntp", 1) !== "" ? (synced ? T("，已同步", ", in sync") : T("，未同步", ", not in sync")) : "")
      : T("未开启", "Off"),
    color: on && first(rec, "ntp", 1) !== "no" ? "success" : "warning",
    note: servers.length ? T("NTP 服务器：", "NTP server: ") + servers.join(", ") : T("使用系统默认的 NTP 服务器", "The system's own NTP servers"),
    server: servers[0] || "",
    editNtp: true
  });

  var conf = rec.nofileconf || [];
  var configured = "";
  for (var i = 0; i < conf.length; i++) {
    if (conf[i][1] === "hard" || conf[i][1] === "-") configured = conf[i][2];
  }
  rows.push({
    id: "nofile", name: T("文件句柄上限", "Open-file limit"),
    value: T("当前登录 ", "This login ") + first(rec, "nofile") + " / " + first(rec, "nofile", 1),
    note: (configured ? T("已配置 ", "Set to ") + configured + T("，新登录生效", ", for new logins") : T("未配置，使用系统默认值", "Not set: the system's default")) +
      (Number(first(rec, "filemax")) > 0 && Number(first(rec, "filemax")) < 1048576 ? T("；系统总上限 ", "; system-wide ") + first(rec, "filemax") : ""),
    color: Number(first(rec, "nofile")) < 65535 ? "warning" : "",
    configured: configured,
    editNofile: true
  });
  return {rows: rows};
}

function networkRows() {
  var rec = read("network", false);
  var rows = [];
  rows.push({
    id: "hosts", name: "hosts", value: T(first(rec, "hosts") + " 条记录", first(rec, "hosts") + " entries"),
    note: T("本机自己解析的域名，优先于 DNS", "Names this server resolves itself, before DNS"),
    editHosts: true, hostsRestorable: first(rec, "hostsbackup") === "1"
  });

  var cc = first(rec, "cc"), avail = first(rec, "cc", 1), qdisc = first(rec, "cc", 2);
  var bbrOn = cc === "bbr";
  var can = /(^|\s)bbr(\s|$)/.test(avail) || first(rec, "bbrmodule") === "1";
  var kernel = first(rec, "kernel");
  rows.push({
    id: "bbr", name: T("BBR 加速", "BBR"),
    value: bbrOn ? T("已开启（bbr + ", "On (bbr + ") + qdisc + T("）", ")") : T("未开启（", "Off (") + (cc || "?") + T("）", ")"),
    color: bbrOn ? "success" : "muted",
    note: can || bbrOn ? T("提升高延迟、丢包线路的 TCP 速度", "Faster TCP on long or lossy links")
      : T("内核不支持（需 4.9 以上且带 tcp_bbr 模块）：" + kernel, "The kernel has none (4.9 or later with tcp_bbr is needed): " + kernel),
    bbrOn: bbrOn, bbrCanOn: !bbrOn && can
  });
  return {rows: rows};
}

function swapRows() {
  var rec = read("swap", false);
  var rows = [];
  var fstab = all(rec, "fstab");
  var active = rec.swap || [];
  var seen = {};
  var total = 0;
  for (var i = 0; i < active.length; i++) {
    var s = active[i];
    var path = s[0], type = s[1];
    seen[path] = true;
    total += Number(s[2]) * 1024;
    var zram = /^\/dev\/zram/.test(path);
    var note = type === "file" ? T("Swap 文件", "Swap file") : zram ? T("zram 内存压缩", "zram") : T("Swap 分区", "Swap partition");
    if (!zram) {
      note += fstab.indexOf(path) >= 0 ? T("，开机自动启用", ", on at boot") : T("，重启后失效（不在 fstab 中）", ", off after a reboot (not in fstab)");
    }
    rows.push({
      id: "swap:" + path, name: path, path: path,
      value: size(Number(s[2]) * 1024) + T("，已用 ", ", used ") + size(Number(s[3]) * 1024),
      note: note, deletable: type === "file"
    });
  }
  for (var j = 0; j < fstab.length; j++) {
    var p = fstab[j];
    if (seen[p] || p.charAt(0) !== "/" || /^\/dev\//.test(p)) continue;
    rows.push({id: "swap:" + p, name: p, path: p, value: T("未启用", "Off"), color: "muted",
      note: T("写在 /etc/fstab 中但未启用", "In /etc/fstab, but off"), deletable: true});
  }

  var mem = 0;
  var m = rec.mem || [];
  for (var k = 0; k < m.length; k++) {
    if (m[k][0] === "MemTotal:") mem = Number(m[k][1]) * 1024;
  }
  var gib = 1024 * 1024 * 1024;
  var suggested = mem <= 2 * gib ? mem * 2 : mem <= 8 * gib ? mem : 8 * gib;
  var suggestedMB = Math.max(512, Math.round(suggested / (1024 * 1024) / 512) * 512);
  var defaultPath = first(rec, "baota") === "1" ? "/www/swap" : "/swapfile";
  for (var n = 2; seen[defaultPath] || fstab.indexOf(defaultPath) >= 0; n++) {
    defaultPath = (first(rec, "baota") === "1" ? "/www/swap" : "/swapfile") + n;
  }
  rows.push({
    id: "swapadd", name: T("添加 Swap 文件", "Add a swap file"),
    value: T("内存 ", "Memory ") + size(mem) + T("，Swap ", ", swap ") + size(total),
    color: total === 0 && mem <= 4 * gib ? "warning" : "",
    note: T("建议 ", "Suggested: ") + size(suggestedMB * 1024 * 1024) + T("；磁盘可用 ", "; free on / ") + size(Number(first(rec, "rootfree")) * 1024),
    addSwap: true, suggested: suggestedMB, defaultPath: defaultPath
  });
  rows.push({
    id: "swappiness", name: "swappiness", value: first(rec, "swappiness"),
    note: T("越小越晚使用 Swap（0–100，默认 60）", "Lower uses swap later (0 to 100, 60 by default)") +
      (first(rec, "swappinessconf") === "1" ? T("；已由工具箱设置", "; set by the toolbox") : ""),
    editSwappiness: true
  });
  return {rows: rows};
}

function cleanRows() {
  var rec;
  try {
    rec = read("clean", true);
  } catch (e) {
    return {rows: [], banner: {text: T("需要 root 权限才能统计可清理的空间：", "Root is needed to measure what can be cleaned: ") + e.message, kind: "danger"}};
  }
  var rows = [];
  var sum = 0;
  var pkg = rec.pkg && rec.pkg[0] || ["", "0"];
  if (pkg[0]) {
    sum += Number(pkg[1]);
    rows.push({id: "pkg", name: T("软件包缓存", "Package cache"), value: size(pkg[1]),
      note: T(pkg[0] + " 下载过的安装包，需要时会重新下载", "Packages " + pkg[0] + " downloaded, fetched again when needed"),
      cleanable: Number(pkg[1]) > 0});
  }
  if (rec.journal) {
    var j = Number(first(rec, "journal"));
    var over = Math.max(0, j - 200 * 1024 * 1024);
    sum += over;
    rows.push({id: "journal", name: T("systemd 日志", "systemd journal"), value: size(j),
      note: T("只保留最近的 200 MB", "Keeps its newest 200 MB"), cleanable: over > 0});
  }
  var logs = rec.logs && rec.logs[0] || ["0", "0"];
  sum += Number(logs[1]);
  rows.push({id: "logs", name: T("旧日志", "Rotated logs"), value: size(logs[1]) + T("（" + logs[0] + " 个文件）", " (" + logs[0] + " files)"),
    note: T("/var/log 中轮转下来的 .gz、.1 等旧日志", "Old logs logrotate set aside in /var/log (.gz, .1)"),
    cleanable: Number(logs[0]) > 0});
  var tmp = rec.tmp && rec.tmp[0] || ["0", "0"];
  sum += Number(tmp[1]);
  rows.push({id: "tmp", name: T("临时文件", "Temporary files"), value: size(tmp[1]) + T("（" + tmp[0] + " 个文件）", " (" + tmp[0] + " files)"),
    note: T("/tmp、/var/tmp 中 10 天未用的文件", "Files of /tmp and /var/tmp unused for ten days"),
    cleanable: Number(tmp[0]) > 0});
  if (rec.docker) {
    var d = rec.docker[0];
    rows.push({id: "docker", name: T("Docker 无用数据", "Docker leftovers"),
      value: T("悬空镜像 " + d[0] + " 个，构建缓存 " + (d[1] || "0B"), d[0] + " dangling images, build cache " + (d[1] || "0B")),
      note: T("只删悬空镜像和构建缓存，不动容器和数据卷", "Dangling images and the build cache only: no containers or volumes"),
      cleanable: Number(d[0]) > 0 || !/^0(\.0+)?\s*B/.test(d[1] || "0B")});
  }
  rows.unshift({id: "all", name: T("一键清理", "Clean all"), value: T("约可释放 ", "About ") + size(sum) + T("", " to free"),
    color: sum > 0 ? "success" : "muted",
    note: T("软件包缓存、日志和临时文件，不含 Docker", "Package cache, logs and temporary files, Docker aside"),
    cleanable: sum > 0});
  return {rows: rows};
}

exports.list = function (args) {
  switch (args.menu) {
  case "dns":
    return dnsRows();
  case "network":
    return networkRows();
  case "swap":
    return swapRows();
  case "clean":
    return cleanRows();
  default:
    return systemRows();
  }
};

// ---- system ----

exports.hostnameForm = function (row) {
  return {values: {hostname: row.value || ""}};
};

exports.setHostname = function (args) {
  var name = String(args.hostname || "").trim().toLowerCase();
  checkHostname(name);
  change("hostname", {N: name}, false);
  return {msg: T("主机名已改为 ", "The host name is now ") + name + T("（新打开的终端才会显示）", " (new terminals show it)")};
};

var COMMON_ZONES = [
  ["Asia/Shanghai", "中国标准时间（北京）"], ["Asia/Hong_Kong", "香港"], ["Asia/Taipei", "台北"], ["Asia/Tokyo", "东京"],
  ["Asia/Seoul", "首尔"], ["Asia/Singapore", "新加坡"], ["UTC", "协调世界时"], ["Europe/London", "伦敦"],
  ["Europe/Berlin", "柏林"], ["America/New_York", "纽约"], ["America/Los_Angeles", "洛杉矶"]
];

exports.timezones = function () {
  var r = run("timezones", {}, false, false);
  var have = {};
  var zones = (r.stdout || "").split("\n");
  for (var i = 0; i < zones.length; i++) {
    var z = zones[i].trim();
    if (ZONE.test(z)) have[z] = true;
  }
  var out = [];
  for (var j = 0; j < COMMON_ZONES.length; j++) {
    var c = COMMON_ZONES[j];
    if (have[c[0]]) {
      out.push({value: c[0], label: zh() ? c[0] + "（" + c[1] + "）" : c[0]});
      delete have[c[0]];
    }
  }
  var rest = Object.keys(have).sort();
  for (var k = 0; k < rest.length; k++) out.push({value: rest[k], label: rest[k]});
  if (out.length === 0) throw new Error(T("服务器上没有时区数据（tzdata）", "The server has no time zone data (tzdata)"));
  return out;
};

exports.timezoneForm = function (row) {
  return {values: {zone: row.value === "—" ? "" : row.value}};
};

exports.setTimezone = function (args) {
  var z = String(args.zone || "");
  if (!ZONE.test(z)) throw new Error(T("请选择时区", "Choose a time zone"));
  change("timezone", {Z: z}, false);
  return {msg: T("时区已改为 ", "The time zone is now ") + z};
};

exports.ntpForm = function (row) {
  return {values: {server: row.server || ""}};
};

exports.setNtp = function (args) {
  var server = String(args.server || "").trim();
  if (server !== "" && !(isIP(server) || /^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$/.test(server))) {
    throw new Error(T("NTP 服务器须为域名或 IP 地址：", "The NTP server must be a host name or an IP address: ") + server);
  }
  change("ntp", {V: server}, true);
  return {msg: T("时间同步已开启", "Time sync is on")};
};

exports.nofileForm = function (row) {
  return {values: {limit: row.configured || "65535"}};
};

exports.setNofile = function (args) {
  var n = checkInt(args.limit, 1024, 1048576, ["上限", "The limit"]);
  change("nofile", {N: n}, false);
  return {msg: T("文件句柄上限已设为 " + n + "，重新登录后生效", "The open-file limit is " + n + " for new logins")};
};

// ---- DNS ----

// The public DNS servers the speed test tries, and the add form offers.
var DNS_PRESETS = [
  ["223.5.5.5", "阿里 DNS", "Alibaba DNS"],
  ["223.6.6.6", "阿里 DNS（备）", "Alibaba DNS (2)"],
  ["119.29.29.29", "腾讯 DNSPod", "Tencent DNSPod"],
  ["180.76.76.76", "百度 DNS", "Baidu DNS"],
  ["180.184.1.1", "火山引擎 DNS", "Volcano Engine DNS"],
  ["114.114.114.114", "114 DNS", "114 DNS"],
  ["1.1.1.1", "Cloudflare", "Cloudflare"],
  ["8.8.8.8", "Google", "Google"],
  ["9.9.9.9", "Quad9", "Quad9"],
  ["208.67.222.222", "OpenDNS", "OpenDNS"]
];

// What the window's tests found, by server ("" for the system's
// resolver), kept while the window is open; presetTested once the speed
// test ran; testDomain the name the tests look up.
var tests = {};
var presetTested = false;
var testDomain = "www.baidu.com";

// CANARY is an address no DNS server has (RFC 5737's TEST-NET-1): when
// it answers, something on the way answers for every server (a
// transparent DNS proxy, or an operator hijacking DNS), and the tests
// say nothing of the servers. hijacked is set once the canary answered.
var CANARY = "192.0.2.1";
var hijacked = false;

function hijackText() {
  return T("检测到 DNS 劫持或透明代理：连不存在的 " + CANARY + " 也有应答，所有 53 端口的查询都被中途代答，测试结果不代表 DNS 真实可用。",
    "DNS is intercepted: even " + CANARY + ", which is no server, answers, so something on the way answers every query on port 53 and the tests say nothing of the servers.");
}

function presetName(ip) {
  for (var i = 0; i < DNS_PRESETS.length; i++) {
    if (DNS_PRESETS[i][0] === ip) return zh() ? DNS_PRESETS[i][1] : DNS_PRESETS[i][2];
  }
  return "";
}

// dnsState is the server's DNS: its servers in order, how it keeps them,
// and how many it may have (glibc reads three of resolv.conf).
function dnsState() {
  var rec = read("network", false);
  var resolved = first(rec, "resolved") === "1" && /systemd\/resolve/.test(first(rec, "resolvlink"));
  var list = [];
  var manager;
  if (resolved) {
    var conf = first(rec, "dnsconf");
    var words = conf ? conf.split(/\s+/) : [];
    if (!conf) {
      var up = all(rec, "upstream");
      for (var i = 0; i < up.length; i++) words = words.concat(up[i].replace(/^[^:]*\):|^Global:/, "").trim().split(/\s+/));
    }
    for (var j = 0; j < words.length; j++) {
      var w = words[j].replace(/#.*$/, "");
      if (w && list.indexOf(w) < 0) list.push(w);
    }
    manager = T("由 systemd-resolved 管理", "Kept by systemd-resolved");
  } else {
    list = all(rec, "ns");
    if (first(rec, "resolvlink")) {
      manager = T("/etc/resolv.conf 链接到 ", "/etc/resolv.conf links to ") + first(rec, "resolvlink");
    } else if (first(rec, "nm") === "1") {
      manager = T("/etc/resolv.conf（NetworkManager 运行中，保存后不再覆盖它）", "/etc/resolv.conf (NetworkManager runs: it leaves the file after a change)");
    } else {
      manager = "/etc/resolv.conf";
    }
  }
  return {
    list: list, resolved: resolved, manager: manager, max: resolved ? 6 : 3,
    restorable: first(rec, "dnsbackup") === "1" || first(rec, "dnsconf") !== ""
  };
}

function checkDomain(d) {
  if (!/^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$/.test(d || "") || d.indexOf(".") < 0) {
    throw new Error(T("测试域名不正确：", "Not a domain name: ") + d);
  }
}

// runTests asks each of servers for testDomain from the server, and the
// system's resolver when system says, keeping what they answered.
function runTests(servers, system, canary) {
  var r = run("dnstest", {SERVERS: servers.concat(canary ? [CANARY] : []).join(" "), Q: testDomain, SYSTEM: system ? "1" : "0"}, false, false);
  if (r.code !== 0) throw failed(r);
  var rec = records(r.stdout);
  var out = {};
  var lines = rec.r || [];
  for (var i = 0; i < lines.length; i++) {
    var f = lines[i];
    out[f[0]] = {ms: /^[0-9]+$/.test(f[1] || "") ? f[1] : "", answer: f[2] || "", error: f[3] || "", domain: testDomain};
    tests[f[0]] = out[f[0]];
  }
  if (rec.s) {
    var s = rec.s[0];
    tests[""] = out[""] = {ms: /^[0-9]+$/.test(s[1] || "") ? s[1] : "", answer: s[2] || "", error: s[3] || "", domain: testDomain};
  }
  if (canary) {
    hijacked = !!(out[CANARY] && out[CANARY].answer);
    delete tests[CANARY];
  }
  return out;
}

function testNote(t) {
  if (!t) return {note: T("未测试", "Not tested"), color: "muted"};
  if (t.answer) {
    var slow = t.ms !== "" && Number(t.ms) >= 200;
    return {
      note: (t.ms !== "" ? t.ms + " ms · " : T("可用 · ", "Works · ")) + t.domain + " → " + t.answer,
      color: slow ? "warning" : "success"
    };
  }
  return {note: T("不可用：", "Fails: ") + (t.error || T("无应答", "no answer")), color: "danger"};
}

function failures(list, results) {
  var bad = [];
  for (var i = 0; i < list.length; i++) {
    var t = results[list[i]];
    if (!t || !t.answer) bad.push(list[i] + T("（", " (") + ((t && t.error) || T("无应答", "no answer")) + T("）", ")"));
  }
  return bad;
}

// saveDns writes list as the server's DNS, after testing it when test
// says: then a server that does not answer keeps everything as it was.
function saveDns(list, test) {
  var st = dnsState();
  if (list.length === 0) throw new Error(T("至少要保留一个 DNS 服务器", "Keep at least one DNS server"));
  if (list.length > st.max) {
    throw new Error(st.resolved ? T("最多 " + st.max + " 个 DNS 服务器", st.max + " DNS servers at most")
      : T("最多 3 个 DNS 服务器（/etc/resolv.conf 只有前 3 个生效）", "Three DNS servers at most: /etc/resolv.conf uses no more"));
  }
  for (var i = 0; i < list.length; i++) {
    if (!isIP(list[i])) throw new Error(T("不是 IP 地址：", "Not an IP address: ") + list[i]);
  }
  if (test) {
    var bad = failures(list, runTests(list, false));
    if (bad.length) {
      throw new Error(T("以下 DNS 测试不通，没有保存：", "These DNS servers do not answer, so nothing was saved: ") + bad.join(T("、", ", ")) +
        T("。确认要用它们，请取消勾选「保存前先测试」。", ". To use them anyway, untick Test before saving."));
    }
  }
  change("dns", {D: list.join(" ")}, true);
  return list;
}

function dnsSaved(list) {
  return {msg: T("DNS 已保存：", "DNS saved: ") + list.join(", ")};
}

function dnsRows() {
  var st = dnsState();
  var rows = [];
  for (var i = 0; i < st.list.length; i++) {
    var s = st.list[i];
    var t = testNote(tests[s]);
    var label = presetName(s);
    rows.push({
      id: "ns:" + s, name: i === 0 ? T("主要 DNS", "Primary DNS") : T("备用 DNS ", "Backup DNS ") + i,
      value: s + (label ? T("（" + label + "）", " (" + label + ")") : ""), server: s,
      note: t.note, color: t.color, nsServer: true, canUp: i > 0, canDelete: st.list.length > 1
    });
  }
  if (st.list.length === 0) {
    rows.push({id: "none", name: "DNS", value: T("未设置", "None"), color: "danger",
      note: T("服务器无法解析域名，请添加 DNS", "The server cannot resolve names: add a DNS server")});
  }
  rows.push({
    id: "add", name: T("添加 DNS", "Add DNS"), value: st.list.length + " / " + st.max,
    note: st.list.length < st.max ? T("可选常用 DNS 或手动填写，默认先测试再保存", "A common one or your own, tested before it is saved")
      : T("已达上限，可先删除再添加", "As many as it may have: delete one first"),
    addDns: st.list.length < st.max, editAllDns: true
  });
  var sys = testNote(tests[""]);
  rows.push({
    id: "system", name: T("系统解析", "System resolver"),
    value: tests[""] ? (tests[""].answer ? T("正常", "Works") : T("失败", "Fails")) : T("未测试", "Not tested"),
    color: tests[""] ? sys.color : "muted",
    note: (tests[""] ? sys.note + "；" : "") + st.manager,
    testAllDns: true, dnsRestorable: st.restorable
  });
  rows.push({
    id: "speed", name: T("公共 DNS 测速", "Public DNS speed"),
    value: presetTested ? T("已测 " + DNS_PRESETS.length + " 个", DNS_PRESETS.length + " tested") : "",
    note: T("从这台服务器测常用公共 DNS 的速度，结果按快慢排在下面", "Times the common public DNS servers from this server, fastest first below"),
    speedTest: true
  });
  if (presetTested) {
    var presets = DNS_PRESETS.slice().sort(function (a, b) {
      var x = tests[a[0]], y = tests[b[0]];
      var mx = x && x.answer ? (x.ms === "" ? 9998 : Number(x.ms)) : 99999;
      var my = y && y.answer ? (y.ms === "" ? 9998 : Number(y.ms)) : 99999;
      return mx - my;
    });
    for (var k = 0; k < presets.length; k++) {
      var p = presets[k];
      var pt = testNote(tests[p[0]]);
      var works = !!(tests[p[0]] && tests[p[0]].answer);
      rows.push({
        id: "preset:" + p[0], name: "  " + (zh() ? p[1] : p[2]), value: p[0], server: p[0], label: zh() ? p[1] : p[2],
        note: pt.note, color: pt.color,
        canAddPreset: works && st.list.indexOf(p[0]) < 0 && st.list.length < st.max,
        canPrimary: works && st.list[0] !== p[0]
      });
    }
  }
  return {rows: rows, banner: hijacked ? {text: hijackText(), kind: "warning"} : null};
}

exports.testDns = function (row) {
  var t = runTests([row.server], false)[row.server];
  var n = testNote(t);
  if (!t || !t.answer) throw new Error(row.server + " " + n.note);
  return {msg: row.server + "：" + n.note};
};

exports.testAllDns = function () {
  var st = dnsState();
  var results = runTests(st.list, true, true);
  var bad = failures(st.list, results);
  var sys = results[""] && results[""].answer;
  var msg = T((st.list.length - bad.length) + " 个 DNS 可用", (st.list.length - bad.length) + " DNS servers work") +
    (bad.length ? T("，" + bad.length + " 个不可用", ", " + bad.length + " fail") : "") +
    T("；系统解析" + (sys ? "正常" : "失败"), "; the system resolver " + (sys ? "works" : "fails"));
  if (hijacked) msg += T("。", ". ") + hijackText();
  if (!sys || bad.length) throw new Error(msg);
  return {msg: msg};
};

exports.dnsUp = function (row) {
  var list = dnsState().list;
  var i = list.indexOf(row.server);
  if (i <= 0) throw new Error(T("它已经在最前面", "It is first already"));
  list.splice(i, 1);
  list.splice(i - 1, 0, row.server);
  return dnsSaved(saveDns(list, false));
};

exports.dnsDelete = function (row) {
  var list = dnsState().list;
  var i = list.indexOf(row.server);
  if (i < 0) throw new Error(T("服务器上已没有这个 DNS：", "The server has no such DNS server: ") + row.server);
  list.splice(i, 1);
  delete tests[row.server];
  return dnsSaved(saveDns(list, false));
};

exports.addDnsForm = function () {
  return {values: {preset: "custom", server: "", position: "backup", test: true}};
};

exports.addDns = function (args) {
  var server = args.preset && args.preset !== "custom" ? args.preset : String(args.server || "").trim();
  if (!isIP(server)) throw new Error(T("请填写 DNS 服务器的 IP 地址：", "Enter the DNS server's IP address: ") + server);
  var list = dnsState().list;
  if (list.indexOf(server) >= 0) throw new Error(T("已经在 DNS 列表中：", "It is in the list already: ") + server);
  if (args.position === "primary") list.unshift(server);
  else list.push(server);
  return dnsSaved(saveDns(list, args.test !== false));
};

exports.dnsForm = function () {
  return {values: {preset: "custom", servers: dnsState().list.join(" "), test: true}};
};

exports.setDns = function (args) {
  var text = args.preset && args.preset !== "custom" ? args.preset : String(args.servers || "");
  var list = text.trim() === "" ? [] : text.trim().split(/[\s,;]+/);
  if (list.length === 0) throw new Error(T("请填写至少一个 DNS 服务器", "Enter at least one DNS server"));
  return dnsSaved(saveDns(list, args.test !== false));
};

exports.speedForm = function () {
  return {values: {domain: testDomain}};
};

exports.speedTest = function (args) {
  var d = String(args.domain || "").trim() || "www.baidu.com";
  checkDomain(d);
  testDomain = d;
  var ips = [];
  for (var i = 0; i < DNS_PRESETS.length; i++) ips.push(DNS_PRESETS[i][0]);
  var results = runTests(ips, false, true);
  presetTested = true;
  var best = null;
  for (var j = 0; j < ips.length; j++) {
    var t = results[ips[j]];
    if (t && t.answer && t.ms !== "" && (!best || Number(t.ms) < Number(results[best].ms))) best = ips[j];
  }
  if (hijacked) return {msg: T("测速完成，但", "Done, but ") + hijackText()};
  if (!best) return {msg: T("测速完成：没有可用的公共 DNS，服务器可能封锁了外部 DNS", "Done: no public DNS answers; the server may block outside DNS")};
  return {msg: T("测速完成，最快的是 ", "Done: the fastest is ") + presetName(best) + " " + best + "（" + results[best].ms + " ms）"};
};

exports.addPreset = function (row) {
  var list = dnsState().list;
  if (list.indexOf(row.server) < 0) list.push(row.server);
  return dnsSaved(saveDns(list, false));
};

exports.primaryPreset = function (row) {
  var st = dnsState();
  var list = [row.server];
  for (var i = 0; i < st.list.length && list.length < st.max; i++) {
    if (st.list[i] !== row.server) list.push(st.list[i]);
  }
  return dnsSaved(saveDns(list, false));
};

exports.restoreDns = function () {
  change("restore", {W: "dns"}, false);
  tests = {};
  return {msg: T("已恢复原来的 DNS 设置", "The DNS settings are as they were")};
};

// ---- network ----

exports.hostsForm = function () {
  var c = ssh.run(plugin.file("scripts/lib.sh") + "\ncat \"$R/etc/hosts\"", {root: false});
  if (c.error) throw new Error(c.error);
  if (c.code !== 0) throw failed(c);
  return {values: {content: c.stdout}};
};

exports.setHosts = function (args) {
  var content = String(args.content || "").replace(/\r\n/g, "\n").replace(/\s+$/, "");
  checkHosts(content);
  change("hosts", {H: content}, false);
  return {msg: T("/etc/hosts 已保存", "/etc/hosts is saved")};
};

exports.restoreHosts = function () {
  change("restore", {W: "hosts"}, false);
  return {msg: T("/etc/hosts 已恢复", "/etc/hosts is as it was")};
};

exports.bbrOn = function () {
  change("bbr", {E: "1"}, true);
  return {msg: T("BBR 已开启", "BBR is on")};
};

exports.bbrOff = function () {
  change("bbr", {E: "0"}, true);
  return {msg: T("BBR 已关闭", "BBR is off")};
};

// ---- swap ----

exports.swapForm = function (row) {
  return {values: {size: String(row.suggested || 1024), path: row.defaultPath || "/swapfile"}};
};

exports.swapAdd = function (args) {
  var mb = checkInt(args.size, 128, 65536, ["大小", "The size"]);
  var path = String(args.path || "").trim();
  checkSwapPath(path);
  change("swapadd", {P: path, M: mb}, true);
  return {msg: T("已添加并启用 Swap：", "Swap is on: ") + path};
};

exports.swapDelete = function (row) {
  checkSwapPath(row.path);
  change("swapdel", {P: row.path}, true);
  return {msg: T("已删除 Swap：", "Swap removed: ") + row.path};
};

exports.swappinessForm = function (row) {
  return {values: {value: row.value || "60"}};
};

exports.setSwappiness = function (args) {
  var n = checkInt(args.value, 0, 100, ["swappiness ", "swappiness"]);
  change("swappiness", {N: n}, false);
  return {msg: "vm.swappiness = " + n};
};

// ---- cleanup ----

var CLEAN = ["all", "pkg", "journal", "logs", "tmp", "docker"];

exports.clean = function (row) {
  if (CLEAN.indexOf(row.id) < 0) throw new Error(T("未知的清理项：", "Unknown item: ") + row.id);
  var r = change("clean", {C: row.id}, true);
  var m = /freed (\d+)\s*$/.exec(r.stdout || "");
  if (row.id === "docker" || !m) return {msg: T("清理完成", "Cleaned")};
  return {msg: T("清理完成，释放了 ", "Cleaned: freed ") + size(m[1])};
};

// For the tests.
exports._isIP = isIP;
exports._checkHosts = checkHosts;
exports._checkSwapPath = checkSwapPath;
