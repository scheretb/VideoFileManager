"use strict";
const $ = (id) => document.getElementById(id);
const KEEP = { week: "1 week", month: "1 month", "6months": "6 months", year: "1 year" };

let state = { channels: [] };
let current = null; // name of the selected channel
let episodes = [];

// --- helpers ---

function el(tag, props = {}, ...children) {
  const n = Object.assign(document.createElement(tag), props);
  n.append(...children);
  return n;
}

async function api(method, url, body) {
  let res;
  try {
    res = await fetch(url, {
      method, body: body && JSON.stringify(body),
      headers: body ? { "Content-Type": "application/json" } : {},
    });
  } catch {
    throw new Error("Can't reach the app. Check that its container is running.");
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || "The app answered with an error.");
  return data;
}

let toastTimer;
function toast(text) {
  const t = $("toast");
  t.textContent = text;
  // Reopening puts it above any dialog that opened since.
  t.hidePopover();
  t.showPopover();
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.hidePopover(), 6000);
}

const guard = (fn) => async (e) => {
  try { await fn(e); } catch (err) { toast(err.message); }
};

const plural = (n, word) => `${n.toLocaleString()} ${word}${n === 1 ? "" : "s"}`;

function bytes(n) {
  const units = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1000 && i < units.length - 1) { n /= 1000; i++; }
  return `${n.toFixed(n < 10 && i > 2 ? 1 : 0)} ${units[i]}`;
}

function day(value) {
  const d = new Date(value);
  const opts = { month: "short", day: "numeric" };
  if (d.getFullYear() !== new Date().getFullYear()) opts.year = "numeric";
  return d.toLocaleDateString(undefined, opts);
}

function when(value) {
  const d = new Date(value), t = new Date();
  const time = d.toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" });
  if (d.toDateString() === t.toDateString()) return `today at ${time}`;
  t.setDate(t.getDate() + 1);
  if (d.toDateString() === t.toDateString()) return `tomorrow at ${time}`;
  return `${day(d)} at ${time}`;
}

// --- drawing ---

const saved = () => state.channels.find((c) => c.name === current);
const draft = () => ({ delete: $("delete").checked, keep: $("keep").value });
const isDirty = () => {
  const c = saved(), d = draft();
  return !!c && (c.delete !== d.delete || c.keep !== d.keep);
};
const dueNext = (e, keep) => !e.never && new Date(e.deleteOn[keep]) <= new Date(state.nextRun);

function setState(s) {
  state = s;
  $("next").textContent = `Next cleanup ${when(s.nextRun)}`;
  $("problem").hidden = !s.error;
  $("problem").textContent = s.error ? `${s.error}. Check the Videos path in the container's settings. Nothing is deleted until this is fixed.` : "";
  const none = !s.error && !s.channels.length;
  $("empty").hidden = !none;
  $("empty").textContent = none ? "No channel folders found. Point the container's Videos path at the folder that holds one subfolder per channel." : "";
  document.body.classList.toggle("stuck", !!s.error || none);
  drawChannels();
}

function drawChannels() {
  $("channels").replaceChildren(...state.channels.map((c) => {
    const b = el("button", { type: "button", className: c.delete ? "on" : "" },
      el("b", { textContent: c.name }),
      el("small", { textContent: `${plural(c.episodes, "episode")}, ${bytes(c.bytes)}` }),
      el("small", { textContent: c.delete ? `Keeps ${KEEP[c.keep]}` : "Keeps everything" }));
    if (c.due) b.append(el("small", { className: "due", textContent: `${c.due.toLocaleString()} to delete at next cleanup` }));
    if (c.name === current) b.setAttribute("aria-current", "true");
    b.addEventListener("click", guard(() => select(c.name)));
    return el("li", {}, b);
  }));
}

function drawRule() {
  const d = draft(), dirty = isDirty();
  document.querySelector(".keep").classList.toggle("off", !d.delete);
  $("keep").disabled = !d.delete;
  $("save").disabled = !dirty;
  const due = d.delete ? episodes.filter((e) => dueNext(e, d.keep)) : [];
  const size = bytes(due.reduce((n, e) => n + e.size, 0));
  let text = "Nothing in this channel is deleted.";
  if (d.delete && due.length) {
    text = `${dirty ? "If you save this, " : ""}${plural(due.length, "episode")} (${size}) will be deleted at the next cleanup, ${when(state.nextRun)}.`;
  } else if (d.delete) {
    text = `Episodes are deleted once they are older than ${KEEP[d.keep]}. None are due at the next cleanup.`;
  }
  $("effect").textContent = text;
  $("effect").className = due.length ? "due" : "";
}

function fate(e, d) {
  if (e.never) return el("div", { className: "fate safe", textContent: "Never deleted" });
  if (!d.delete) return el("div", { className: "fate" });
  const end = new Date(e.deleteOn[d.keep]), start = new Date(e.downloaded);
  if (dueNext(e, d.keep)) return el("div", { className: "fate due", textContent: "Deletes at next cleanup" });
  const left = Math.max(0, Math.min(1, (end - Date.now()) / (end - start)));
  const bar = el("i");
  bar.style.width = `${left * 100}%`;
  return el("div", { className: "fate" }, `Deletes ${day(end)}`, el("div", { className: "reel" }, bar));
}

function drawEpisodes() {
  const d = draft();
  $("count").textContent = episodes.length ? `${plural(episodes.length, "episode")}, newest first` : "No episodes in this folder";
  $("episodes").replaceChildren(...episodes.map((e) => {
    const box = el("input", { type: "checkbox", checked: e.never });
    box.setAttribute("aria-label", `Never delete ${e.title}`);
    box.addEventListener("change", guard(async () => {
      const never = box.checked;
      box.disabled = true;
      try {
        setState(await api("PUT", "api/episode", { path: e.path, never }));
        e.never = never;
      } catch (err) {
        box.checked = !never;
        throw err;
      } finally {
        box.disabled = false;
      }
      li.querySelector(".fate").replaceWith(fate(e, draft()));
      drawRule();
    }));
    const meta = `Downloaded ${day(e.downloaded)}, ${bytes(e.size)}${e.folder ? `, in folder ${e.folder}` : ""}`;
    const li = el("li", {},
      el("div", {}, el("p", { className: "title", textContent: e.title }), el("p", { className: "meta", textContent: meta })),
      fate(e, d), el("label", { className: "never" }, box));
    return li;
  }));
}

function redraw() { drawRule(); drawEpisodes(); }

// --- actions ---

async function select(name) {
  if (isDirty() && name !== current) toast(`Changes to ${current} weren't saved.`);
  const list = await api("GET", `api/episodes?channel=${encodeURIComponent(name)}`);
  const moved = name !== current;
  current = name;
  episodes = list;
  const c = saved();
  $("name").textContent = name;
  $("delete").checked = c.delete;
  $("keep").value = c.keep;
  $("detail").hidden = false;
  drawChannels();
  redraw();
  if (moved) document.querySelector("main").scrollTop = 0;
  document.body.classList.add("open");
}

// refresh reloads from the server, keeping the selected channel if it still exists.
async function refresh() {
  const wasOpen = document.body.classList.contains("open");
  setState(await api("GET", "api/state"));
  if (!saved()) {
    current = null;
    $("detail").hidden = true;
    document.body.classList.remove("open");
  }
  const name = current ?? state.channels[0]?.name;
  if (name) await select(name);
  document.body.classList.toggle("open", wasOpen && !!current);
}

$("delete").addEventListener("change", redraw);
$("keep").addEventListener("change", redraw);
$("back").addEventListener("click", () => document.body.classList.remove("open"));

$("rule").addEventListener("submit", guard(async (e) => {
  e.preventDefault();
  setState(await api("PUT", "api/channel", { name: current, ...draft() }));
  redraw();
  toast("Changes saved.");
}));

$("open-settings").addEventListener("click", () => {
  $("time").value = state.cleanupTime;
  document.querySelector(`[name=basis][value=${state.dateBasis}]`).checked = true;
  $("settings").showModal();
});
$("settings-form").addEventListener("submit", guard(async (e) => {
  e.preventDefault();
  setState(await api("PUT", "api/settings", {
    cleanupTime: $("time").value,
    dateBasis: document.querySelector("[name=basis]:checked").value,
  }));
  $("settings").close();
  const due = state.channels.reduce((n, c) => n + c.due, 0);
  toast(`Changes saved. ${due ? plural(due, "episode") : "Nothing"} to delete at the next cleanup.`);
  await refresh();
}));

$("run").addEventListener("click", guard(async () => {
  setState(await api("GET", "api/state"));
  const n = state.channels.reduce((sum, c) => sum + c.dueNow, 0);
  $("settings").close();
  $("confirm-title").textContent = n ? `Delete ${plural(n, "episode")} now?` : "Nothing to delete";
  $("confirm-text").textContent = n
    ? "These are past their channel's keep time. Their subtitles and thumbnails go too. This can't be undone."
    : "No episode is past its channel's keep time.";
  $("confirm-run").hidden = !n;
  $("confirm-run").textContent = `Delete ${plural(n, "episode")}`;
  $("confirm").showModal();
}));
$("confirm-run").addEventListener("click", guard(async () => {
  $("confirm-run").disabled = true;
  try {
    const { result: r } = await api("POST", "api/cleanup");
    toast(`Deleted ${plural(r.deleted, "episode")}, ${bytes(r.bytes)} freed.${r.failed ? ` ${plural(r.failed, "file")} couldn't be deleted; see Deleted files.` : ""}`);
  } finally {
    $("confirm-run").disabled = false;
    $("confirm").close();
  }
  await refresh();
}));

$("open-history").addEventListener("click", guard(async () => {
  const list = await api("GET", "api/history");
  $("deletions").replaceChildren(...(list.length ? list : [null]).map((d) => d
    ? el("li", {},
      el("p", { className: "title", textContent: d.path }),
      el("p", { className: d.error ? "fate due" : "meta", textContent: d.error ? `Couldn't delete: ${d.error}` : `Deleted ${when(d.time)}, ${bytes(d.size)}` }))
    : el("li", { textContent: "Nothing has been deleted yet." })));
  $("history").showModal();
}));

document.querySelectorAll("[data-close]").forEach((b) =>
  b.addEventListener("click", () => b.closest("dialog").close()));
document.addEventListener("visibilitychange", guard(async () => {
  if (!document.hidden && !isDirty() && !document.querySelector("dialog[open]")) await refresh();
}));

guard(refresh)();
