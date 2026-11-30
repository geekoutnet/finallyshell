// Finallyshell's site: the visitor's system, the latest release and the
// star count, the download dialog, the product previews, the server
// panels' tabs, the mobile menu and the copy buttons. Everything works
// without it: #download opens the dialog as a CSS target, the links go to
// the releases page, the previews scroll and the panels all show.
(() => {
  const zh = document.documentElement.lang.startsWith("zh");
  const t = (en, cn) => (zh ? cn : en);
  const repo = "geekoutnet/finallyshell";
  const $ = (s, root = document) => root.querySelector(s);
  const $$ = (s, root = document) => [...root.querySelectorAll(s)];

  // The visitor's system: the download button says it, and its group in
  // the dialog opens with a tag.
  const ua = navigator.userAgent;
  const os = /Windows/i.test(ua) ? "windows" : /Mac OS X|Macintosh/i.test(ua) ? "macos" : /Linux|X11/i.test(ua) && !/Android/i.test(ua) ? "linux" : "";
  const osName = { windows: "Windows", macos: "macOS", linux: "Linux" }[os];
  const get = $("[data-get] span");
  if (get && os) get.textContent = t(`Download for ${osName}`, `下载 ${osName} 版`);
  const groups = $$(".dialog-packages details");
  const mine = groups.find((d) => d.dataset.os === os) || groups[0];
  if (mine) {
    mine.open = true;
    if (os) {
      const tag = document.createElement("small");
      tag.textContent = t("Your system", "你的系统");
      $("summary", mine).append(tag);
    }
  }

  // The latest release: its version, and each file's own link and size.
  const patterns = {
    "mac-arm": /-arm64\.dmg$/, "mac-intel": /-amd64\.dmg$/,
    "win-setup": /^finallyshell-setup-.*\.exe$/, "win-zip": /-windows-amd64\.zip$/,
    "deb-amd64": /_amd64\.deb$/, "deb-arm64": /_arm64\.deb$/,
    "tar-amd64": /-linux-amd64\.tar\.gz$/, "tar-arm64": /-linux-arm64\.tar\.gz$/,
  };
  const size = (n) => (n > 1 << 20 ? (n / (1 << 20)).toFixed(0) + " MB" : Math.max(1, n >> 10) + " KB");
  const api = (path) =>
    fetch(`https://api.github.com/repos/${repo}${path}`, { headers: { Accept: "application/vnd.github+json" } })
      .then((r) => (r.ok ? r.json() : Promise.reject(r.status)));
  if ($("[data-asset], [data-release]")) {
    api("/releases/latest").then((rel) => {
      for (const el of $$("[data-release]")) el.textContent = rel.tag_name || "--";
      const version = $("[data-version]");
      if (version && rel.tag_name) {
        const date = rel.published_at ? new Date(rel.published_at).toLocaleDateString(zh ? "zh-CN" : "en") : "";
        const strong = document.createElement("strong");
        strong.textContent = rel.tag_name;
        version.replaceChildren(t("Latest release ", "最新版本 "), strong, date ? t(`, published ${date}.`, `，发布于 ${date}。`) : "");
      }
      for (const a of rel.assets || []) {
        for (const [key, re] of Object.entries(patterns)) {
          const link = re.test(a.name) && $(`[data-asset="${key}"]`);
          if (!link) continue;
          link.href = a.browser_download_url;
          $("span", link).textContent = size(a.size);
        }
      }
    }).catch(() => {});
  }
  if ($("[data-stars]")) {
    api("").then((r) => {
      const n = r.stargazers_count;
      if (typeof n !== "number" || n < 1) return;
      const text = n >= 1000 ? (n / 1000).toFixed(1).replace(/\.0$/, "") + "k" : String(n);
      for (const el of $$("[data-stars]")) el.textContent = text;
    }).catch(() => {});
  }

  // The download dialog. A page without it lets the link go to the home
  // page's #download, which opens it there.
  const dialog = $("#download.download-dialog");
  if (dialog && dialog.showModal) {
    const clearHash = () => {
      if (location.hash === "#download") history.replaceState(null, "", location.pathname + location.search);
    };
    const open = () => { if (!dialog.open) dialog.showModal(); clearHash(); };
    for (const a of $$("[data-open-download]")) {
      a.addEventListener("click", (e) => { e.preventDefault(); closeMenu(); open(); });
    }
    $(".dialog-close", dialog).addEventListener("click", (e) => { e.preventDefault(); dialog.close(); });
    dialog.addEventListener("click", (e) => { if (e.target === dialog) dialog.close(); });
    if (location.hash === "#download") open();
    addEventListener("hashchange", () => { if (location.hash === "#download") open(); });
  }

  // The mobile menu.
  const toggle = $("#menu-toggle");
  const menu = $("#mobile-menu");
  function closeMenu() {
    if (!menu || menu.hidden) return;
    menu.hidden = true;
    toggle.setAttribute("aria-expanded", "false");
  }
  if (toggle && menu) {
    toggle.addEventListener("click", () => {
      menu.hidden = !menu.hidden;
      toggle.setAttribute("aria-expanded", String(!menu.hidden));
    });
    for (const a of $$("a", menu)) a.addEventListener("click", closeMenu);
    addEventListener("keydown", (e) => { if (e.key === "Escape") closeMenu(); });
  }

  // The product previews: the tabs scroll the track, and the track's
  // position picks the tab.
  const track = $(".preview-track");
  if (track) {
    const tabs = $$(".preview-tabs button");
    const dots = $(".preview-dots");
    const slides = $$(".preview-slide", track);
    const marks = slides.map(() => dots.appendChild(document.createElement("span")));
    let current = -1;
    const mark = (i) => {
      if (i === current) return;
      current = i;
      tabs.forEach((b, j) => b.setAttribute("aria-pressed", String(i === j)));
      marks.forEach((m, j) => m.classList.toggle("on", i === j));
      const strip = tabs[i] && tabs[i].parentElement;
      if (strip && strip.scrollWidth > strip.clientWidth) {
        strip.scrollTo({ left: tabs[i].offsetLeft - 24, behavior: "smooth" });
      }
    };
    tabs.forEach((b, i) => b.addEventListener("click", () => {
      track.scrollTo({ left: i * track.clientWidth });
      mark(i);
    }));
    let frame = 0;
    track.addEventListener("scroll", () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => mark(Math.round(track.scrollLeft / track.clientWidth)));
    }, { passive: true });
    mark(0);
  }

  // The server panels' tabs, with the arrow keys as tabs have them.
  for (const list of $$('[role="tablist"]')) {
    const tabs = $$('[role="tab"]', list);
    const show = (tab, focus) => {
      for (const t2 of tabs) {
        const on = t2 === tab;
        t2.setAttribute("aria-selected", String(on));
        t2.tabIndex = on ? 0 : -1;
        document.getElementById(t2.getAttribute("aria-controls")).hidden = !on;
      }
      if (focus) tab.focus();
    };
    tabs.forEach((tab, i) => {
      tab.addEventListener("click", () => show(tab));
      tab.addEventListener("keydown", (e) => {
        const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key];
        if (step) { e.preventDefault(); show(tabs[(i + step + tabs.length) % tabs.length], true); }
        if (e.key === "Home") { e.preventDefault(); show(tabs[0], true); }
        if (e.key === "End") { e.preventDefault(); show(tabs[tabs.length - 1], true); }
      });
    });
    show(tabs[0]);
  }

  // The copy buttons of the commands.
  for (const b of $$(".cmd button")) {
    b.addEventListener("click", async () => {
      const text = $("code", b.parentElement).textContent;
      try {
        await navigator.clipboard.writeText(text);
        b.textContent = t("Copied", "已复制");
      } catch {
        b.textContent = t("Select it", "请手动复制");
      }
      setTimeout(() => (b.textContent = t("Copy", "复制")), 1600);
    });
  }
})();
