// 对象存储自动挂载 (Object Storage Mount): mounts Alibaba Cloud OSS buckets
// on the server with ossfs, as BaoTa's ossfs plugin (1.8) does, with its
// files: /etc/passwd-alioss_ossfs, /etc/init.d/ossfs and
// /www/ossfs/alioss/<bucket>.
//
// The bucket list and new buckets go through the OSS API from this
// computer, signed with signature version 1; mounting, unmounting and
// installing ossfs are the scripts in scripts/, run as root.

var PASSWD = "/etc/passwd-alioss_ossfs";
var MOUNT_ROOT = "/www/ossfs/alioss";
var SERVICE = "https://oss-cn-hangzhou.aliyuncs.com";
var PACKAGE_VERSION = "1.91.12";
var PACKAGE_BASE = "https://gosspublic.alicdn.com/ossfs/";

// The regions of BaoTa's plugin, in its order (its get_region).
var REGIONS = [
  ["oss-ap-south-1", "印度（孟买）", "India (Mumbai)"],
  ["oss-ap-southeast-7", "泰国（曼谷）", "Thailand (Bangkok)"],
  ["oss-ap-southeast-6", "菲律宾（马尼拉）", "Philippines (Manila)"],
  ["oss-me-east-1", "阿联酋（迪拜）", "UAE (Dubai)"],
  ["oss-us-east-1", "美国（弗吉尼亚）", "US (Virginia)"],
  ["oss-us-west-1", "美国（硅谷）", "US (Silicon Valley)"],
  ["oss-eu-west-1", "英国（伦敦）", "UK (London)"],
  ["oss-eu-central-1", "德国（法兰克福）", "Germany (Frankfurt)"],
  ["oss-ap-northeast-1", "日本（东京）", "Japan (Tokyo)"],
  ["oss-ap-southeast-5", "印度尼西亚（雅加达）", "Indonesia (Jakarta)"],
  ["oss-ap-southeast-3", "马来西亚（吉隆坡）", "Malaysia (Kuala Lumpur)"],
  ["oss-ap-northeast-2", "韩国（首尔）", "South Korea (Seoul)"],
  ["oss-ap-southeast-1", "新加坡", "Singapore"],
  ["oss-ap-southeast-2", "澳大利亚（悉尼）", "Australia (Sydney)"],
  ["oss-cn-hongkong", "中国香港", "China (Hong Kong)"],
  ["oss-cn-chengdu", "西南1（成都）", "China (Chengdu)"],
  ["oss-cn-guangzhou", "华南3（广州）", "China (Guangzhou)"],
  ["oss-cn-heyuan", "华南（2）（河源）", "China (Heyuan)"],
  ["oss-cn-shenzhen", "华南1（深圳）", "China (Shenzhen)"],
  ["oss-cn-wulanchabu", "华北6（乌兰察布）", "China (Ulanqab)"],
  ["oss-cn-huhehaote", "华北5（呼和浩特）", "China (Hohhot)"],
  ["oss-cn-zhangjiakou", "华北3（张家口）", "China (Zhangjiakou)"],
  ["oss-cn-beijing", "华北2（北京）", "China (Beijing)"],
  ["oss-cn-qingdao", "华北1（青岛）", "China (Qingdao)"],
  ["oss-cn-nanjing", "华东5（南京）", "China (Nanjing)"],
  ["oss-cn-shanghai", "华东2（上海）", "China (Shanghai)"],
  ["oss-cn-hangzhou", "华东1（杭州）", "China (Hangzhou)"]
];

function zh() {
  return app.lang.indexOf("zh") === 0;
}

function T(chinese, english) {
  return zh() ? chinese : english;
}

function regionTitle(id) {
  for (var i = 0; i < REGIONS.length; i++) {
    if (REGIONS[i][0] === id) return zh() ? REGIONS[i][1] : REGIONS[i][2];
  }
  return id || "";
}

// ---- checks ----

var BUCKET = /^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$/;
var PATH = /^\/[A-Za-z0-9._@+\/-]+$/;
var SYSTEM_DIRS = ["/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/root", "/run", "/sbin", "/sys", "/usr", "/var",
  "/www", "/www/server", "/www/wwwroot", "/home", "/opt", "/tmp", "/srv", "/mnt", "/media"];

function checkBucket(name) {
  if (!BUCKET.test(name || "")) {
    throw new Error(T("存储桶名只能包含小写字母、数字和短横线（-），以小写字母或数字开头和结尾，长度为 3–63 个字符",
      "Use 3 to 63 lowercase letters, digits and hyphens, starting and ending with a letter or digit"));
  }
}

function checkPath(path) {
  var bad = !PATH.test(path || "") || path.indexOf("//") >= 0 || path.charAt(path.length - 1) === "/" ||
    SYSTEM_DIRS.indexOf(path) >= 0;
  var parts = (path || "").split("/");
  for (var i = 0; i < parts.length; i++) {
    if (parts[i] === "." || parts[i] === "..") bad = true;
  }
  if (bad) {
    throw new Error(T("目录须为绝对路径，只能包含字母、数字和 . _ - @ +，且不能是系统目录：" + path,
      "Use an absolute path of letters, digits and . _ - @ +, not a system folder: " + path));
  }
}

function keys() {
  var id = settings.get("accessKeyId") || "";
  var secret = settings.get("accessKeySecret") || "";
  return {id: id, secret: secret, ready: id !== "" && secret !== ""};
}

function checkKeyChars(k) {
  if (/[:\s'"\\]/.test(k.id + k.secret)) {
    throw new Error(T("AccessKey 不能包含冒号、空白或引号", "The AccessKey cannot contain colons, spaces or quotes"));
  }
}

// ---- the OSS API ----

var ERRORS = {
  InvalidAccessKeyId: ["AccessKey ID 不存在或已禁用", "The AccessKey ID does not exist or is disabled"],
  SignatureDoesNotMatch: ["AccessKey Secret 不正确", "The AccessKey secret is wrong"],
  AccessDenied: ["该 AccessKey 没有权限执行此操作", "The AccessKey has no permission for this"],
  BucketAlreadyExists: ["存储桶名已被占用（存储桶名在阿里云全局唯一）", "The bucket name is taken (names are unique across Alibaba Cloud)"],
  TooManyBuckets: ["存储桶数量已达上限", "The account has as many buckets as it may"],
  InvalidBucketName: ["存储桶名不合法", "The bucket name is not valid"],
  BucketNotEmpty: ["存储桶不为空：请先在阿里云控制台清空其中的文件和碎片，再删除", "The bucket is not empty: empty it in the Alibaba Cloud console first"],
  NoSuchBucket: ["存储桶不存在", "The bucket does not exist"]
};

function apiError(r) {
  var code = "", message = "";
  try {
    var e = xml.parse(r.body).Error || {};
    code = e.Code || "";
    message = e.Message || "";
  } catch (ignored) {}
  var known = ERRORS[code];
  var text = known ? (zh() ? known[0] : known[1]) : (message || ("HTTP " + r.status));
  return new Error(T("阿里云接口错误：", "Alibaba Cloud: ") + text + (code ? " (" + code + ")" : ""));
}

function oss(k, method, url, resource, contentType, body) {
  var date = clock.httpDate();
  var toSign = method + "\n\n" + (contentType || "") + "\n" + date + "\n" + resource;
  var headers = {
    "Date": date,
    "Authorization": "OSS " + k.id + ":" + crypto.hmac("sha1", k.secret, toSign, "base64")
  };
  if (contentType) headers["Content-Type"] = contentType;
  var r = http.fetch(url, {method: method, headers: headers, body: body});
  if (!r.ok) throw apiError(r);
  return r.body;
}

function list(value) {
  if (value === undefined || value === null || value === "") return [];
  return Array.isArray(value) ? value : [value];
}

// listBuckets lists every bucket of the account: [{name, region}].
function listBuckets(k) {
  var buckets = [], marker = "";
  for (var page = 0; page < 100; page++) {
    var url = SERVICE + "/?max-keys=1000" + (marker ? "&marker=" + encodeURIComponent(marker) : "");
    var result = xml.parse(oss(k, "GET", url, "/")).ListAllMyBucketsResult || {};
    var items = list((result.Buckets || {}).Bucket);
    for (var i = 0; i < items.length; i++) {
      buckets.push({name: items[i].Name, region: items[i].Location});
    }
    if (result.IsTruncated !== "true" || !result.NextMarker) break;
    marker = result.NextMarker;
  }
  return buckets;
}

// ---- the server ----

function run(script, root, log) {
  var r = ssh.run(script, {root: root, log: log});
  if (r.error) throw new Error(r.error);
  return r;
}

function failed(r) {
  var text = (r.stderr || r.stdout || "").trim().split("\n").slice(-3).join("\n");
  return new Error(text || T("命令失败，退出码 ", "The command failed with status ") + r.code);
}

function parseCommand(line) {
  var f = line.trim().split(/\s+/);
  if (f.length < 3 || (f[0] !== "ossfs" && !/\/ossfs$/.test(f[0])) || f[1].charAt(0) === "-" || f[2].charAt(0) !== "/") return null;
  var m = {bucket: f[1], path: f[2], region: "", intranet: false};
  for (var i = 3; i < f.length; i++) {
    var value = f[i] === "-o" ? (f[i + 1] || "") : (f[i].indexOf("-o") === 0 ? f[i].slice(2) : "");
    var opts = value.split(",");
    for (var j = 0; j < opts.length; j++) {
      var url = /^url=(?:https?:\/\/)?([^\/]+?)\.aliyuncs\.com/.exec(opts[j]);
      if (url) {
        m.intranet = /-internal$/.test(url[1]);
        m.region = url[1].replace(/-internal$/, "");
      }
    }
  }
  return m;
}

function unescapeMount(path) {
  return path.replace(/\\([0-7]{3})/g, function (_, octal) { return String.fromCharCode(parseInt(octal, 8)); });
}

// status reads scripts/status.sh's records.
function status() {
  var r = run(plugin.file("scripts/status.sh"), false, false);
  var st = {os: {}, installed: false, version: "", mounts: [], boot: []};
  var mounted = [], procs = [];
  var lines = r.stdout.split("\n");
  for (var i = 0; i < lines.length; i++) {
    var line = lines[i].replace(/\r$/, "");
    var tab = line.indexOf("\t");
    if (tab < 0) continue;
    var kind = line.slice(0, tab), rest = line.slice(tab + 1);
    if (kind === "os") {
      var f = rest.split("\t");
      st.os = {id: f[0] || "", versionID: f[1] || "", idLike: f[2] || "", arch: f[3] || ""};
    } else if (kind === "ossfs") {
      st.installed = true;
      st.version = rest.trim();
    } else if (kind === "mounted") {
      mounted.push(unescapeMount(rest));
    } else if (kind === "proc" || kind === "boot") {
      var m = parseCommand(rest);
      if (m) (kind === "proc" ? procs : st.boot).push(m);
    }
  }
  for (var j = 0; j < mounted.length; j++) {
    var mount = {bucket: "", path: mounted[j], region: "", intranet: false, mounted: true};
    var sources = procs.concat(st.boot);
    for (var s = 0; s < sources.length; s++) {
      if (sources[s].path === mount.path) {
        mount.bucket = sources[s].bucket;
        mount.region = sources[s].region;
        mount.intranet = sources[s].intranet;
        break;
      }
    }
    st.mounts.push(mount);
  }
  for (var b = 0; b < st.boot.length; b++) {
    st.boot[b].mounted = mounted.indexOf(st.boot[b].path) >= 0;
  }
  return st;
}

function mountOf(st, bucket) {
  for (var i = 0; i < st.mounts.length; i++) if (st.mounts[i].bucket === bucket) return st.mounts[i];
  for (var j = 0; j < st.boot.length; j++) if (st.boot[j].bucket === bucket) return st.boot[j];
  return null;
}

// packageFor is the URL of Alibaba Cloud's ossfs package for os, and
// whether it is a .deb; null for a system it builds none for.
function packageFor(os) {
  var major = parseInt((os.versionID || "").split(".")[0], 10) || 0;
  var like = " " + (os.idLike || "") + " ";
  var name = function (tail) { return PACKAGE_BASE + "ossfs_" + PACKAGE_VERSION + "_" + tail; };
  if (os.id === "ubuntu" || os.id === "debian" || like.indexOf(" debian ") >= 0 || like.indexOf(" ubuntu ") >= 0) {
    if (os.arch !== "x86_64") return null;
    var release = "24.04";
    if ((os.id === "ubuntu" && major > 0 && major < 22) || (os.id === "debian" && major > 0 && major < 12)) release = "20.04";
    else if ((os.id === "ubuntu" && major > 0 && major < 24) || (os.id === "debian" && major === 12)) release = "22.04";
    return {url: name("ubuntu" + release + "_amd64.deb"), deb: true};
  }
  if (os.id === "alinux") {
    if (major < 2 || major > 4 || (os.arch === "aarch64" && major !== 3) || (os.arch !== "x86_64" && os.arch !== "aarch64")) return null;
    return {url: name("alinux" + major + "_" + os.arch + ".rpm"), deb: false};
  }
  var rhel = ["centos", "rhel", "rocky", "almalinux", "ol", "anolis", "opencloudos", "tencentos"];
  if (rhel.indexOf(os.id) >= 0 || like.indexOf(" rhel ") >= 0 || like.indexOf(" centos ") >= 0) {
    if (os.arch !== "x86_64") return null;
    if (major === 7) return {url: name("centos7.0_x86_64.rpm"), deb: false};
    if (major === 8) return {url: name("centos8.0_x86_64.rpm"), deb: false};
    if (major >= 9) return {url: name("rockylinux9_x86_64.rpm"), deb: false};
  }
  return null;
}

function osName(os) {
  return [os.id, os.versionID, os.arch].filter(function (x) { return x; }).join(" ");
}

// ---- actions ----

exports.regions = function () {
  return REGIONS.map(function (r) { return {value: r[0], label: zh() ? r[1] : r[2]}; });
};

// list is the table: every bucket of the account, its mount if any, and
// mounts of buckets the account does not list (so they can be unmounted).
exports.list = function () {
  var st = status();
  var k = keys();
  var rows = [], banner = null, seen = {};
  if (k.ready) {
    var buckets = [];
    try {
      buckets = listBuckets(k);
    } catch (e) {
      banner = {text: e.message, kind: "danger", button: {label: T("密钥配置", "Access Keys"), settings: true}};
    }
    for (var i = 0; i < buckets.length; i++) {
      var b = buckets[i];
      var m = mountOf(st, b.name);
      seen[b.name] = true;
      rows.push({
        bucket: b.name, region: b.region, regionTitle: regionTitle(b.region), owned: true,
        mounted: !!(m && m.mounted), path: m && m.mounted ? m.path : "",
        defaultPath: m ? m.path : MOUNT_ROOT + "/" + b.name, intranet: !!(m && m.intranet)
      });
    }
  } else if (st.mounts.length > 0 || st.boot.length > 0) {
    // Mounts made by BaoTa (or by hand): their keys are on the server.
    banner = {
      text: T("服务器上已有对象存储挂载（如宝塔所挂），可直接从服务器导入它们使用的 AccessKey，无需重新填写",
        "The server has buckets mounted already (by BaoTa, say): import the AccessKey they use from the server instead of typing it"),
      kind: "info",
      button: {
        label: T("从服务器导入密钥", "Import Keys from the Server"), action: "importKeys",
        confirm: T("以 root 读取服务器上的 " + PASSWD + "，验证密钥可用后保存到本机？",
          "Read " + PASSWD + " on the server as root, and keep its key on this computer once it works?")
      }
    };
  } else {
    banner = {
      text: T("请先在「密钥配置」中填写阿里云 AccessKey，才能列出账号下的存储桶", "Add the Alibaba Cloud AccessKey under Access Keys to list the account's buckets"),
      kind: "info", button: {label: T("密钥配置", "Access Keys"), settings: true}
    };
  }
  for (var j = 0; j < st.mounts.length; j++) {
    var mount = st.mounts[j];
    if (mount.bucket && seen[mount.bucket]) continue;
    rows.push({
      bucket: mount.bucket || "—", region: mount.region, regionTitle: regionTitle(mount.region),
      mounted: true, path: mount.path, defaultPath: mount.path, intranet: mount.intranet
    });
  }
  if (!st.installed) {
    var pkg = packageFor(st.os);
    banner = pkg ? {
      text: T("服务器未安装 ossfs，挂载前需要先安装", "ossfs is not installed on the server: install it to mount buckets"),
      kind: "warning",
      button: {
        label: T("安装 ossfs", "Install ossfs"), action: "install", log: true,
        confirm: T("从阿里云官方下载 ossfs " + PACKAGE_VERSION + " 安装包并用系统包管理器安装？\n" + pkg.url,
          "Download Alibaba Cloud's ossfs " + PACKAGE_VERSION + " package and install it with the system's package manager?\n" + pkg.url)
      }
    } : {
      text: T("服务器未安装 ossfs，且阿里云没有为该系统（" + osName(st.os) + "）提供安装包，请手动安装 ossfs 1.x",
        "ossfs is not installed, and Alibaba Cloud builds no package for this system (" + osName(st.os) + "): install ossfs 1.x by hand"),
      kind: "warning"
    };
  }
  return {rows: rows, banner: banner};
};

// checkKeys refuses keys the OSS API does not take: BaoTa's
// set_oss_config.
exports.checkKeys = function (values) {
  var k = {id: values.accessKeyId, secret: values.accessKeySecret};
  checkKeyChars(k);
  listBuckets(k);
};

// importKeys takes the AccessKey of the server's mounts, which BaoTa keeps
// in its passwd file: of the pairs there, the one most buckets use that
// the OSS API takes.
exports.importKeys = function () {
  var r = run(plugin.file("scripts/readkeys.sh"), true, false);
  if (r.code === 3) {
    throw new Error(T("服务器上没有找到已保存的 OSS 密钥（" + PASSWD + "）", "No OSS key is kept on the server (" + PASSWD + ")"));
  }
  if (r.code !== 0) throw failed(r);
  var pairs = [], index = {};
  var lines = r.stdout.split("\n");
  for (var i = 0; i < lines.length; i++) {
    var f = lines[i].replace(/\r$/, "").trim().split(":");
    if (f.length !== 2 && f.length !== 3) continue;
    var bucket = f.length === 3 ? f[0] : "";
    var k = {id: f[f.length - 2], secret: f[f.length - 1]};
    if (!k.id || !k.secret || /[:\s'"\\]/.test(k.id + k.secret)) continue;
    var at = index[k.id + ":" + k.secret];
    if (at === undefined) {
      at = index[k.id + ":" + k.secret] = pairs.length;
      pairs.push({keys: k, buckets: []});
    }
    if (bucket) pairs[at].buckets.push(bucket);
  }
  if (pairs.length === 0) {
    throw new Error(T("服务器上没有找到已保存的 OSS 密钥（" + PASSWD + "）", "No OSS key is kept on the server (" + PASSWD + ")"));
  }
  pairs.sort(function (a, b) { return b.buckets.length - a.buckets.length; });
  var last = null;
  for (var j = 0; j < pairs.length; j++) {
    try {
      listBuckets(pairs[j].keys);
    } catch (e) {
      last = e;
      continue;
    }
    settings.set("accessKeyId", pairs[j].keys.id);
    settings.set("accessKeySecret", pairs[j].keys.secret);
    var used = pairs[j].buckets.length ? pairs[j].buckets.join("、") : T("全部", "all");
    return {msg: T("已从服务器导入密钥（存储桶：" + used + "）", "Imported the key of the server's buckets: " + used)};
  }
  throw new Error(T("服务器上保存的密钥都无法使用：", "None of the server's keys works: ") + (last ? last.message : ""));
};

exports.createBucket = function (args) {
  var k = keys();
  if (!k.ready) throw new Error(T("请先配置密钥", "Add the access keys first"));
  checkBucket(args.bucket);
  var region = args.region || "oss-cn-hangzhou";
  var body = '<?xml version="1.0" encoding="UTF-8"?>\n<CreateBucketConfiguration><StorageClass>Standard</StorageClass></CreateBucketConfiguration>';
  oss(k, "PUT", "https://" + args.bucket + "." + region + ".aliyuncs.com/", "/" + args.bucket + "/", "application/xml", body);
  return {msg: T("创建存储桶成功：", "Bucket created: ") + args.bucket};
};

// deleteBucket deletes an empty bucket of the account, unmounting it from
// this server first: every mount and boot line of it, with its keys.
exports.deleteBucket = function (row) {
  var k = keys();
  if (!k.ready) throw new Error(T("请先配置密钥", "Add the access keys first"));
  checkBucket(row.bucket);
  if (!row.region) throw new Error(T("未知的存储桶地区", "The bucket's region is unknown"));
  var base = "https://" + row.bucket + "." + row.region + ".aliyuncs.com/";
  var resource = "/" + row.bucket + "/";
  var objects = xml.parse(oss(k, "GET", base + "?max-keys=1", resource)).ListBucketResult || {};
  if (list(objects.Contents).length > 0) {
    throw new Error(T("存储桶【" + row.bucket + "】不为空，没有删除：请先在阿里云控制台清空其中的文件，再删除",
      "The bucket " + row.bucket + " is not empty and was not deleted: empty it in the Alibaba Cloud console first"));
  }
  var st = status();
  var paths = [];
  var mounts = st.mounts.concat(st.boot);
  for (var i = 0; i < mounts.length; i++) {
    if (mounts[i].bucket === row.bucket && paths.indexOf(mounts[i].path) < 0) paths.push(mounts[i].path);
  }
  for (var j = 0; j < paths.length; j++) {
    checkPath(paths[j]);
    log(T("卸载 ", "Unmounting ") + paths[j]);
    var r = run("B=" + sh.quote(row.bucket) + "\nP=" + sh.quote(paths[j]) + "\n" + plugin.file("scripts/unmount.sh"), true, true);
    if (r.code !== 0) throw failed(r);
  }
  oss(k, "DELETE", base, resource);
  log(T("已删除存储桶 ", "Deleted the bucket ") + row.bucket);
  return {msg: T("已删除存储桶：", "Deleted the bucket: ") + row.bucket};
};

exports.mountForm = function (row) {
  return {values: {path: row.defaultPath || (MOUNT_ROOT + "/" + row.bucket), intranet: !!row.intranet}};
};

exports.mount = function (args) {
  var k = keys();
  if (!k.ready) throw new Error(T("请先配置密钥", "Add the access keys first"));
  checkKeyChars(k);
  checkBucket(args.bucket);
  checkPath(args.path);
  if (!args.region) throw new Error(T("未知的存储桶地区", "The bucket's region is unknown"));
  var url = "https://" + args.region + (args.intranet ? "-internal" : "") + ".aliyuncs.com";
  var script = "B=" + sh.quote(args.bucket) + "\nP=" + sh.quote(args.path) + "\nU=" + sh.quote(url) +
    "\nK=" + sh.quote(k.id) + "\nZ=" + sh.quote(k.secret) + "\n" + plugin.file("scripts/mount.sh");
  var r = run(script, true, true);
  if (r.code !== 0) throw failed(r);
  return {msg: T("挂载成功：", "Mounted: ") + args.path};
};

exports.unmount = function (row) {
  checkPath(row.path);
  var bucket = BUCKET.test(row.bucket || "") ? row.bucket : "";
  var r = run("B=" + sh.quote(bucket) + "\nP=" + sh.quote(row.path) + "\n" + plugin.file("scripts/unmount.sh"), true, true);
  if (r.code !== 0) throw failed(r);
  return {msg: T("卸载成功：", "Unmounted: ") + row.path};
};

exports.install = function () {
  var st = status();
  if (st.installed) return {msg: T("ossfs 已安装：", "ossfs is installed: ") + st.version};
  var pkg = packageFor(st.os);
  if (!pkg) throw new Error(T("阿里云没有为该系统提供 ossfs 安装包：", "Alibaba Cloud builds no ossfs package for ") + osName(st.os));
  var r = run("U=" + sh.quote(pkg.url) + "\nD=" + (pkg.deb ? "1" : "0") + "\n" + plugin.file("scripts/install.sh"), true, true);
  if (r.code !== 0) throw failed(r);
  return {msg: T("ossfs 安装完成", "ossfs is installed")};
};

// For the tests.
exports._packageFor = packageFor;
exports._parseCommand = parseCommand;
