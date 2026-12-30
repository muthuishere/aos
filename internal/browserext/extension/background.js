// aos browser extension: the browser's end of `aos browser-ext` (ADR 0009).
//
// It keeps one WebSocket to the aos server on 127.0.0.1 and answers requests:
// tabs, open, exec, listen. Where the server is and the shared token are in
// config.json, next to this file, which aos writes. Scripts given to aos run
// in the page's own world through chrome.userScripts, which the person must
// allow once ("Allow user scripts" on this extension's page).

import { finish, prelude, relay } from "./page.js";

// Seconds until the next attempt to reach the server; the last one repeats. Few
// attempts let the browser stop this worker in between, which frees its memory.
const DELAYS = [3, 6, 12, 30, 60];
const ALARM = 30; // the browser stops an idle worker, and its timers, after this
const CLICKED = 10 * 60 * 1000; // how long "Connect now" goes on trying in manual mode
const LOAD_WAIT = 30000;

let socket = null; // open and authenticated
let connecting = false;
let timer = 0;
let lastTry = 0;
let config = null;
let allowed = false;
const requests = new Map(); // id -> reject, for cancel
const listeners = new Map(); // sub -> listener
const ports = new Map(); // channel -> function that takes its port
const guided = new Set(); // setup sessions that were shown the toggle

class Failure extends Error {
  constructor(code, message, stack) {
    super(message);
    this.code = code;
    if (stack) this.detail = stack;
  }
}

const random = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, "0")).join("");

async function proof(token, ...parts) {
  const enc = new TextEncoder();
  const key = await crypto.subtle.importKey("raw", enc.encode(token), { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
  const sig = await crypto.subtle.sign("HMAC", key, enc.encode(parts.join(":")));
  return Array.from(new Uint8Array(sig), (b) => b.toString(16).padStart(2, "0")).join("");
}

// The API is missing, or throws, until the person allows user scripts. It can
// change at any time, so it is asked every time.
function scriptsAllowed() {
  try {
    if (typeof chrome.userScripts.execute !== "function") return false;
    chrome.userScripts.getScripts().catch(() => {});
    return true;
  } catch {
    return false;
  }
}

function browserName() {
  const brands = (navigator.userAgentData?.brands || []).map((b) => b.brand);
  for (const [brand, name] of [["Brave", "brave"], ["Microsoft Edge", "edge"], ["Vivaldi", "vivaldi"], ["Opera", "opera"], ["Google Chrome", "chrome"]]) {
    if (brands.includes(brand)) return name;
  }
  return "chromium";
}

// slug makes the name of this browser and profile, such as chrome-work.
const slug = (s) => s.toLowerCase().replace(/[^\p{L}\p{N}]+/gu, "-").replace(/^-+|-+$/g, "").slice(0, 40);

async function identity() {
  let { id, labels, name, manual } = await chrome.storage.local.get(["id", "labels", "name", "manual"]);
  if (!id) {
    id = random();
    await chrome.storage.local.set({ id });
  }
  const version = (navigator.userAgentData?.brands || []).find((b) => b.brand === "Chromium")?.version || "";
  allowed = scriptsAllowed();
  return {
    id,
    app: "browser",
    build: chrome.runtime.getManifest().version_name || chrome.runtime.getManifest().version,
    capabilities: ["tabs", "open", "uninstall", ...(allowed ? ["exec", "listen"] : [])],
    labels: {
      browser: browserName(), browser_version: version, ...labels,
      name: name || slug(`${labels?.browser || browserName()} ${labels?.profile_name || labels?.profile || id.slice(0, 4)}`),
      connect: manual ? "manual" : "auto",
    },
  };
}

// ---- connection ----

async function connect() {
  if (socket || connecting) return;
  connecting = true;
  let ws;
  try {
    // Read every time: the server's port can change between its runs.
    config = await (await fetch(chrome.runtime.getURL("config.json"), { cache: "no-store" })).json();
    ws = new WebSocket(`ws://127.0.0.1:${config.port}/v1/connect`);
    const inbox = [];
    let wake = () => {};
    ws.onmessage = (e) => { inbox.push(JSON.parse(e.data)); wake(); };
    const closed = new Promise((_, reject) => {
      ws.onclose = ws.onerror = () => reject(new Error("closed"));
      setTimeout(() => reject(new Error("no answer")), 5000); // too late to matter once connected
    });
    closed.catch(() => {});
    const next = async () => {
      while (!inbox.length) await Promise.race([closed, new Promise((r) => { wake = r; })]);
      return inbox.shift();
    };
    // Both sides prove that they hold the token; it is never sent.
    const challenge = await next();
    const nonce = random();
    ws.send(JSON.stringify({ type: "auth", nonce, proof: await proof(config.token, "client", challenge.nonce, nonce) }));
    const welcome = await next();
    if (welcome.proof !== await proof(config.token, "server", nonce, challenge.nonce)) throw new Error("not the aos server");
    ws.send(JSON.stringify({ type: "hello", instance: await identity() }));
    socket = ws;
    ws.onmessage = (e) => receive(ws, JSON.parse(e.data));
    ws.onclose = ws.onerror = () => lost(ws);
    inbox.forEach((m) => receive(ws, m));
    if (ws.readyState !== WebSocket.OPEN) lost(ws);
    for (const tab of await chrome.tabs.query({})) pairFrom(tab);
  } catch {
    try { ws?.close(); } catch { /* not open */ }
  } finally {
    connecting = false;
  }
}

function lost(ws) {
  if (socket !== ws) return;
  socket = null;
  // Whoever asked is gone, so nothing may go on listening in pages.
  for (const sub of [...listeners.keys()]) unlisten({ sub });
  later(0);
}

function send(m) {
  if (socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify(m));
}

async function receive(ws, m) {
  switch (m.type) {
    case "ping":
      return send({ type: "pong" });
    case "reload":
      return chrome.runtime.reload();
    case "cancel":
      return requests.get(m.id)?.(new Failure("timeout", "cancelled"));
    case "paired":
      return paired(m);
    case "request": {
      const handler = { tabs, open, exec, listen, unlisten, uninstall }[m.method];
      const cancelled = new Promise((_, reject) => requests.set(m.id, reject));
      cancelled.catch(() => {});
      try {
        if (!handler) throw new Failure("unsupported", `unknown method ${m.method}`);
        const result = await Promise.race([handler(m.params || {}, cancelled), cancelled]);
        send({ type: "response", id: m.id, result: result ?? null });
      } catch (e) {
        send({ type: "response", id: m.id, error: { code: e.code || "failed", message: String(e.message || e), stack: e.detail } });
      } finally {
        requests.delete(m.id);
      }
    }
  }
}

// ---- setup ----

// aos opens its setup page in the profile that is being set up. Seeing it is
// how this copy of the extension learns which profile it lives in.
const SETUP = /^http:\/\/127\.0\.0\.1:\d+\/setup\?s=/;

function pairFrom(tab) {
  const prefix = `http://127.0.0.1:${config?.port}/setup?s=`;
  if (socket && tab.url?.startsWith(prefix)) send({ type: "pair", session: tab.url.slice(prefix.length) });
}

async function paired({ session, labels }) {
  await chrome.storage.local.set({ labels });
  send({ type: "update", instance: await identity() });
  if (!allowed && !guided.has(session)) {
    guided.add(session);
    await chrome.tabs.create({ url: `chrome://extensions/?id=${chrome.runtime.id}`, active: true });
  }
}

// ---- tabs ----

const brief = (t) => ({
  id: t.id, title: t.title || "", url: t.url || t.pendingUrl || "", active: t.active, window: t.windowId, status: t.status,
});

async function tabs() {
  return (await chrome.tabs.query({})).map(brief);
}

// findTab takes an id, a part of the URL or title, or nothing for the tab the
// person sees.
async function findTab(which) {
  if (which === undefined || which === null || which === "" || which === "active") {
    const [tab] = await chrome.tabs.query({ active: true, lastFocusedWindow: true });
    const found = tab || (await chrome.tabs.query({ active: true }))[0];
    if (!found) throw new Failure("no_tab", "this browser has no open tab");
    return found;
  }
  if (/^\d+$/.test(String(which))) {
    try {
      return await chrome.tabs.get(Number(which));
    } catch {
      throw new Failure("no_tab", `no tab has the id ${which}`);
    }
  }
  const all = await chrome.tabs.query({});
  const text = String(which).toLowerCase();
  let found = all.filter((t) => t.url?.toLowerCase() === text);
  if (!found.length) found = all.filter((t) => t.url?.toLowerCase().includes(text) || t.title?.toLowerCase().includes(text));
  if (!found.length) throw new Failure("no_tab", `no tab matches ${JSON.stringify(which)}`);
  if (found.length > 1) {
    throw new Failure("ambiguous_tab", `${found.length} tabs match ${JSON.stringify(which)}:\n` + found.map((t) => `  ${t.id}  ${t.url}`).join("\n"));
  }
  return found[0];
}

// loaded waits until the tab has finished loading. It resolves to false when
// that takes too long, and to a net:: error when the page did not load.
function loaded(tabId, ms) {
  return new Promise((resolve) => {
    let timer;
    const end = (v) => {
      clearTimeout(timer);
      chrome.tabs.onUpdated.removeListener(updated);
      chrome.tabs.onRemoved.removeListener(removed);
      chrome.webNavigation.onErrorOccurred.removeListener(failed);
      resolve(v);
    };
    const updated = (id, change) => { if (id === tabId && change.status === "complete") end(true); };
    const removed = (id) => { if (id === tabId) end(false); };
    const failed = (d) => { if (d.tabId === tabId && d.frameId === 0 && d.error !== "net::ERR_ABORTED") end(d.error); };
    timer = setTimeout(() => end(false), ms);
    chrome.tabs.onUpdated.addListener(updated);
    chrome.tabs.onRemoved.addListener(removed);
    chrome.webNavigation.onErrorOccurred.addListener(failed);
    chrome.tabs.get(tabId).then((t) => { if (t.status === "complete") end(true); }, () => end(false));
  });
}

async function open({ url, focus, wait }) {
  let win;
  try { win = await chrome.windows.getLastFocused({ windowTypes: ["normal"] }); } catch { /* no window is open */ }
  let tab;
  if (win && win.type === "normal") {
    tab = await chrome.tabs.create({ url, active: !!focus, windowId: win.id });
    if (focus) await chrome.windows.update(win.id, { focused: true });
  } else {
    tab = (await chrome.windows.create({ url, focused: !!focus })).tabs[0];
  }
  let complete = false;
  if (wait) {
    complete = await loaded(tab.id, LOAD_WAIT);
    if (typeof complete === "string") throw new Failure("load_failed", `${url} did not load: ${complete}`);
  }
  return { ...brief(await chrome.tabs.get(tab.id)), complete };
}

// ---- scripts in pages ----

// settle makes a tab ready for a script: a sleeping tab is loaded again, and
// one that is loading gets some time to finish.
async function settle(tab) {
  if (tab.discarded) {
    await chrome.tabs.reload(tab.id);
    await loaded(tab.id, LOAD_WAIT);
  } else if (tab.status !== "complete") {
    await loaded(tab.id, 10000);
  }
  return chrome.tabs.get(tab.id);
}

// leaving rejects soon after the tab goes to another page or is closed. The
// browser keeps the promise of a script whose page is gone open for ever.
function leaving(tabId) {
  let stop;
  const gone = new Promise((_, reject) => {
    const soon = (e) => setTimeout(() => reject(e), 250); // an answer may be on its way
    const committed = (d) => {
      if (d.tabId === tabId && d.frameId === 0) soon(new Failure("navigated", `the tab went to ${d.url} before the script finished`));
    };
    const removed = (id) => { if (id === tabId) soon(new Failure("tab_closed", "the tab was closed before the script finished")); };
    chrome.webNavigation.onCommitted.addListener(committed);
    chrome.tabs.onRemoved.addListener(removed);
    stop = () => {
      chrome.webNavigation.onCommitted.removeListener(committed);
      chrome.tabs.onRemoved.removeListener(removed);
    };
  });
  gone.catch(() => {});
  return { gone, stop };
}

// runInPage wraps the script in a function in each form aos asks for (a single
// expression, or a function body), compiles those and runs the one that
// compiled. form "body" means aos could tell, and spares the page an error.
async function runInPage(tabId, { code, form, input }, channel, cancelled) {
  if (!scriptsAllowed()) throw new Failure("scripts_not_allowed", "this browser does not let aos run scripts yet");
  const key = "__aos_" + random();
  const slot = `globalThis[${JSON.stringify(key)}]`;
  const params = channel ? "emit,input,signal" : "input";
  const js = [`(${prelude})(${JSON.stringify(key)})`];
  if (form !== "body") js.push(`${slot}.expr=async(${params})=>(${code}\n)`);
  js.push(`${slot}.body=async(${params})=>{${code}\n}`);
  js.push(`(${finish})(${JSON.stringify(key)},${JSON.stringify(input ?? null)},${JSON.stringify(channel || "")})`);

  const { gone, stop } = leaving(tabId);
  let results;
  try {
    results = await Promise.race([
      chrome.userScripts.execute({ target: { tabId }, world: "MAIN", injectImmediately: true, js: js.map((c) => ({ code: c })) }),
      gone,
      cancelled,
    ]);
  } catch (e) {
    if (e instanceof Failure) throw e;
    throw new Failure("forbidden", String(e.message || e));
  } finally {
    stop();
  }
  const answer = results?.[0]?.result;
  if (typeof answer !== "string") {
    throw new Failure("blocked", "the page did not run the script: it does not allow any (a sandboxed page), or it went away");
  }
  const out = JSON.parse(answer);
  if (out.error) throw new Failure(out.error.code, out.error.message, out.error.stack);
  return out;
}

async function exec(p, cancelled) {
  const tab = await settle(await findTab(p.tab));
  const out = await runInPage(tab.id, p, null, cancelled);
  return { ...out, tab: brief(tab) };
}

// ---- listeners ----

async function listen(p, cancelled) {
  const tab = await settle(await findTab(p.tab));
  const l = { sub: p.sub, tabId: tab.id, script: p, port: null };
  listeners.set(l.sub, l);
  try {
    await install(l, cancelled);
  } catch (e) {
    unlisten(l);
    throw e;
  }
  return { tab: brief(tab) };
}

// install puts the relay and then the script into the page the tab shows now.
async function install(l, cancelled = new Promise(() => {})) {
  const channel = "aos:" + random();
  const port = new Promise((resolve, reject) => {
    ports.set(channel, resolve);
    setTimeout(() => reject(new Failure("blocked", "the page did not answer")), 5000);
  });
  port.catch(() => {});
  try {
    await chrome.scripting.executeScript({ target: { tabId: l.tabId }, injectImmediately: true, func: relay, args: [channel] });
    l.port = await Promise.race([port, cancelled]);
  } catch (e) {
    throw e instanceof Failure ? e : new Failure("forbidden", String(e.message || e));
  } finally {
    ports.delete(channel);
  }
  const mine = l.port;
  mine.onMessage.addListener((text) => {
    let m;
    try { m = JSON.parse(text); } catch { return; }
    if (m.error) send({ type: "event", sub: l.sub, event: "error", error: { code: "script", message: String(m.error.message), stack: String(m.error.stack || "") } });
    else send({ type: "event", sub: l.sub, data: m.value ?? null });
  });
  mine.onDisconnect.addListener(() => {
    if (l.port !== mine) return;
    l.port = null;
    if (l.script.follow) return; // the next page gets its own
    chrome.tabs.get(l.tabId).then(() => finishListener(l, "navigated"), () => finishListener(l, "tab_closed"));
  });
  await runInPage(l.tabId, l.script, channel, cancelled);
  if (!listeners.has(l.sub)) stopPort(mine); // ended while it was starting
}

function finishListener(l, reason) {
  if (!listeners.delete(l.sub)) return;
  stopPort(l.port);
  l.port = null;
  send({ type: "end", sub: l.sub, reason });
}

function stopPort(port) {
  try { port?.postMessage("stop"); } catch { /* the page is gone */ }
}

function unlisten({ sub }) {
  const l = listeners.get(sub);
  if (!l) return;
  listeners.delete(sub);
  stopPort(l.port);
}

chrome.runtime.onConnect.addListener((port) => {
  const take = ports.get(port.name);
  if (take && port.sender?.id === chrome.runtime.id) take(port);
  else port.disconnect();
});

chrome.webNavigation.onDOMContentLoaded.addListener((d) => {
  if (d.frameId !== 0) return;
  for (const l of listeners.values()) {
    if (l.tabId !== d.tabId || !l.script.follow || l.port) continue;
    install(l).then(
      () => send({ type: "event", sub: l.sub, event: "listening", data: { url: d.url } }),
      (e) => send({ type: "event", sub: l.sub, event: "error", error: { code: e.code || "failed", message: `${d.url}: ${e.message}` } }),
    );
  }
});

chrome.tabs.onRemoved.addListener((id) => {
  for (const l of [...listeners.values()]) if (l.tabId === id) finishListener(l, "tab_closed");
});

// ---- life ----

function uninstall() {
  setTimeout(() => chrome.management.uninstallSelf(), 300); // after the answer
}

// May it look for the server? In manual mode only for a while after a click.
async function wanted() {
  const { manual } = await chrome.storage.local.get("manual");
  if (!manual) return true;
  const { until = 0 } = await chrome.storage.session.get("until");
  return Date.now() < until;
}

// later plans attempt number `step`. A timer is exact but ends with the worker;
// the alarm starts the worker again.
async function later(step) {
  clearTimeout(timer);
  const wait = DELAYS[Math.min(step, DELAYS.length - 1)];
  if (!(await wanted())) return rest();
  await chrome.storage.session.set({ step, next: Date.now() + wait * 1000 });
  await chrome.alarms.create("retry", { when: Date.now() + Math.max(wait, ALARM) * 1000 });
  if (wait < ALARM) timer = setTimeout(attempt, wait * 1000);
}

async function rest() {
  clearTimeout(timer);
  await chrome.alarms.clear("retry");
  await chrome.storage.session.set({ step: 0, next: 0, until: 0 });
}

async function attempt() {
  if (socket) return;
  if (connecting) return later((await chrome.storage.session.get("step")).step ?? 0);
  if (!(await wanted())) return rest();
  lastTry = Date.now();
  await connect();
  if (!socket) return later(((await chrome.storage.session.get("step")).step ?? -1) + 1);
  await rest();
  // Should the browser ever end this worker while it is connected.
  await chrome.alarms.create("retry", { periodInMinutes: 1 });
}

// search starts over with quick attempts.
async function search() {
  await chrome.storage.session.set({ step: -1 });
  return attempt();
}

// The person is using this browser, so the worker runs anyway: one attempt more,
// and aos rarely has to wait for the next planned one.
async function nudge() {
  if (socket || connecting || Date.now() - lastTry < 5000 || !(await wanted())) return;
  lastTry = Date.now();
  await connect();
  if (socket) await rest();
}

async function setUpHere() {
  if (socket) return;
  await chrome.storage.session.set({ until: Date.now() + CLICKED });
  return search();
}

chrome.tabs.onUpdated.addListener((_id, change, tab) => {
  if (!change.url && change.status !== "complete") return;
  if (!socket && SETUP.test(tab.url || "")) setUpHere();
  else if (socket) pairFrom(tab);
  else nudge();
});
chrome.tabs.onActivated.addListener(nudge);
chrome.windows.onFocusChanged.addListener((id) => { if (id !== chrome.windows.WINDOW_ID_NONE) nudge(); });
chrome.runtime.onInstalled.addListener(search);
chrome.runtime.onStartup.addListener(search);
chrome.alarms.onAlarm.addListener(attempt);
setInterval(async () => {
  if (socket && allowed !== scriptsAllowed()) send({ type: "update", instance: await identity() });
}, 3000);
// Switched on again in chrome://extensions: neither installed nor started.
chrome.alarms.get("retry").then((planned) => { if (!planned) attempt(); });

// ---- popup ----

const asked = {
  async state() {
    const { manual = false, labels } = await chrome.storage.local.get(["manual", "labels"]);
    const { next = 0 } = await chrome.storage.session.get("next");
    const me = await identity();
    return {
      connected: !!socket, connecting, next: (await wanted()) ? next : 0, manual, allowed: scriptsAllowed(),
      name: me.labels.name, profile: labels?.profile_name || labels?.profile || "", browser: me.labels.browser || browserName(),
    };
  },
  async connect() {
    await chrome.storage.session.set({ until: Date.now() + CLICKED });
    await search();
  },
  async disconnect() {
    const ws = socket;
    if (!ws) return rest();
    ws.close();
    lost(ws);
  },
  async manual(on) {
    await chrome.storage.local.set({ manual: !!on });
    if (socket) return send({ type: "update", instance: await identity() });
    return on ? rest() : search();
  },
  async name(text) {
    const name = slug(String(text));
    await (name ? chrome.storage.local.set({ name }) : chrome.storage.local.remove("name"));
    send({ type: "update", instance: await identity() });
  },
};

chrome.runtime.onMessage.addListener((m, sender, reply) => {
  if (sender.id !== chrome.runtime.id || sender.url !== chrome.runtime.getURL("popup.html") || !Object.hasOwn(asked, m?.do)) return;
  asked[m.do](m.value).then(() => asked.state()).then(reply);
  return true; // the reply comes later
});
