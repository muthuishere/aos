// aos browser bridge.
//
// Connects to the aos native messaging host (com.muthuishere.aos), which the
// browser starts as `aos chrome-extension://<id>/`. That aos process listens
// on a local socket; `aos browser ...` commands send requests through it and
// this worker runs them with the extension APIs. Nothing else talks to it.
//
// Request:  {type: "request", id, op, params}
// Response: {type: "response", id, ok, result | error}
// Sent once on connect: {type: "hello", browser, version, ua}

const HOST = "com.muthuishere.aos";
let port = null;

function browserName() {
  const brands = (navigator.userAgentData && navigator.userAgentData.brands) || [];
  const names = brands.map((b) => b.brand);
  for (const [brand, name] of [["Microsoft Edge", "edge"], ["Brave", "brave"], ["Opera", "opera"], ["Vivaldi", "vivaldi"], ["Google Chrome", "chrome"]]) {
    if (names.includes(brand)) return name;
  }
  if (/Edg\//.test(navigator.userAgent)) return "edge";
  return "chromium";
}

function connect() {
  if (port) return;
  try {
    port = chrome.runtime.connectNative(HOST);
  } catch (e) {
    port = null;
    return;
  }
  port.onMessage.addListener(onMessage);
  port.onDisconnect.addListener(() => {
    void chrome.runtime.lastError; // host not installed, or aos exited
    port = null;
  });
  port.postMessage({ type: "hello", browser: browserName(), version: chrome.runtime.getManifest().version, ua: navigator.userAgent });
}

// An open native port keeps the worker alive. When aos is not installed yet,
// or exited, try again on an alarm: timers do not survive a sleeping worker.
chrome.alarms.create("aos-reconnect", { periodInMinutes: 0.5 });
chrome.alarms.onAlarm.addListener((a) => { if (a.name === "aos-reconnect") connect(); });
chrome.runtime.onStartup.addListener(connect);
chrome.runtime.onInstalled.addListener(connect);
connect();

async function onMessage(msg) {
  if (!msg || msg.type !== "request") return;
  let reply;
  try {
    reply = { type: "response", id: msg.id, ok: true, result: await run(msg.op, msg.params || {}) };
  } catch (e) {
    reply = { type: "response", id: msg.id, ok: false, error: String((e && e.message) || e) };
  }
  if (port) port.postMessage(reply);
}

// ---- tabs -------------------------------------------------------------

function tabInfo(t) {
  return { id: t.id, window: t.windowId, index: t.index, active: t.active, title: t.title || "", url: t.url || t.pendingUrl || "", status: t.status || "", pinned: t.pinned, audible: !!t.audible, incognito: t.incognito };
}

// The tab a request is about: params.tab (an id), params.match (text in the
// title or URL), else the active tab of the last focused window.
async function targetTab(p) {
  if (p.tab !== undefined && p.tab !== null && p.tab !== "") {
    try {
      return await chrome.tabs.get(Number(p.tab));
    } catch (e) {
      throw new Error(`no tab ${p.tab} (list them with \`aos browser tabs\`)`);
    }
  }
  if (p.match) {
    const m = String(p.match).toLowerCase();
    const all = await chrome.tabs.query({});
    const hit = all.find((t) => (t.title || "").toLowerCase().includes(m) || (t.url || "").toLowerCase().includes(m));
    if (!hit) throw new Error(`no tab's title or URL contains "${p.match}"`);
    return hit;
  }
  let [t] = await chrome.tabs.query({ active: true, lastFocusedWindow: true });
  if (!t) [t] = await chrome.tabs.query({ active: true });
  if (!t) throw new Error("the browser has no open tab");
  return t;
}

function waitLoad(tabId, ms) {
  return new Promise((resolve, reject) => {
    let done = false;
    const finish = (fn, v) => { if (done) return; done = true; chrome.tabs.onUpdated.removeListener(onUpd); clearTimeout(timer); fn(v); };
    const onUpd = (id, info, tab) => { if (id === tabId && info.status === "complete") finish(resolve, tab); };
    const timer = setTimeout(() => finish(reject, new Error(`tab ${tabId} did not finish loading in ${ms / 1000}s`)), ms);
    chrome.tabs.onUpdated.addListener(onUpd);
    chrome.tabs.get(tabId).then((t) => { if (t.status === "complete" && t.url && t.url !== "about:blank") finish(resolve, t); }, (e) => finish(reject, e));
  });
}

async function afterLoad(tab, p) {
  if (p.wait) tab = await waitLoad(tab.id, p.waitMs || 30000);
  return tabInfo(await chrome.tabs.get(tab.id));
}

// ---- running code in the page ------------------------------------------

// pageRun is injected into the page (scripting.executeScript serialises it
// with toString), so it must not use anything from this file. The same source
// serialises debugger results: called with this = the value and kind "ser".
function pageRun(kind, a, b, c) {
  function ser(v, depth, seen) {
    depth = depth || 0;
    seen = seen || new WeakSet();
    if (v === undefined || v === null) return null;
    const t = typeof v;
    if (t === "string" || t === "boolean") return v;
    if (t === "number") return Number.isFinite(v) ? v : String(v);
    if (t === "bigint" || t === "symbol" || t === "function") return String(v);
    if (typeof Node !== "undefined" && v instanceof Node) {
      return v.nodeType === 1 ? v.outerHTML.slice(0, 200000) : v.textContent;
    }
    if (v instanceof Date) return v.toISOString();
    if (v instanceof Error) return { name: v.name, message: v.message };
    if (seen.has(v)) return "[circular]";
    if (depth > 8) return "[too deep]";
    seen.add(v);
    if (Array.isArray(v) || (typeof NodeList !== "undefined" && v instanceof NodeList) || (typeof HTMLCollection !== "undefined" && v instanceof HTMLCollection)) {
      return Array.from(v, (x) => ser(x, depth + 1, seen));
    }
    if (v instanceof Map) return ser(Object.fromEntries(v), depth + 1, seen);
    if (v instanceof Set) return Array.from(v, (x) => ser(x, depth + 1, seen));
    const out = {};
    for (const k of Object.keys(v)) {
      try { out[k] = ser(v[k], depth + 1, seen); } catch (e) { out[k] = "[unreadable]"; }
    }
    return out;
  }
  function one(sel) {
    const el = document.querySelector(sel);
    if (!el) throw new Error(`no element matches ${JSON.stringify(sel)}`);
    return el;
  }
  function describe(el) {
    const label = (el.innerText || el.value || el.getAttribute("aria-label") || el.getAttribute("placeholder") || "").trim().slice(0, 80);
    return `<${el.tagName.toLowerCase()}${el.id ? "#" + el.id : ""}>${label ? " " + label : ""}`;
  }
  try {
    switch (kind) {
      case "ser":
        return ser(this);
      case "eval": {
        let v;
        try {
          v = (0, eval)(a); // indirect: global scope, the last statement's value
        } catch (e) {
          const blocked = e instanceof EvalError || /Content Security Policy|unsafe-eval|TrustedScript/i.test(String(e && e.message));
          const needsAsync = e instanceof SyntaxError && /await/.test(String(a));
          return { ok: false, error: String((e && e.stack) || e), fallback: blocked || needsAsync };
        }
        return Promise.resolve(v).then((x) => ({ ok: true, value: ser(x) }), (e) => ({ ok: false, error: String((e && e.stack) || e) }));
      }
      case "get": {
        const el = b ? one(b) : null;
        switch (a) {
          case "html": return { ok: true, value: (el || document.documentElement).outerHTML };
          case "text": return { ok: true, value: (el || document.body || document.documentElement).innerText };
          case "value": return { ok: true, value: el ? el.value ?? null : null };
          case "selection": return { ok: true, value: String(getSelection()) };
          case "links": return { ok: true, value: Array.from((el || document).querySelectorAll("a[href]"), (x) => ({ text: (x.innerText || "").trim(), href: x.href })) };
          case "count": return { ok: true, value: document.querySelectorAll(b || "*").length };
        }
        return { ok: false, error: `unknown get ${a}` };
      }
      case "click": {
        const el = one(a);
        el.scrollIntoView({ block: "center", inline: "center" });
        el.click();
        return { ok: true, value: describe(el) };
      }
      case "type": {
        const el = one(a);
        const opts = c || {};
        el.scrollIntoView({ block: "center" });
        el.focus();
        if (el.isContentEditable) {
          if (opts.clear) { document.execCommand("selectAll", false); document.execCommand("delete", false); }
          document.execCommand("insertText", false, b);
        } else if ("value" in el) {
          const proto = Object.getPrototypeOf(el);
          const desc = Object.getOwnPropertyDescriptor(proto, "value");
          const next = (opts.clear ? "" : el.value) + b;
          if (desc && desc.set) desc.set.call(el, next); else el.value = next;
          el.dispatchEvent(new Event("input", { bubbles: true }));
          el.dispatchEvent(new Event("change", { bubbles: true }));
        } else {
          throw new Error(`${describe(el)} does not take text`);
        }
        if (opts.enter) {
          const init = { key: "Enter", code: "Enter", keyCode: 13, which: 13, bubbles: true, cancelable: true };
          const go = el.dispatchEvent(new KeyboardEvent("keydown", init));
          el.dispatchEvent(new KeyboardEvent("keypress", init));
          el.dispatchEvent(new KeyboardEvent("keyup", init));
          if (go && el.form) { if (el.form.requestSubmit) el.form.requestSubmit(); else el.form.submit(); }
        }
        return { ok: true, value: describe(el) };
      }
      case "wait": {
        const ms = b || 10000;
        return new Promise((resolve) => {
          const start = Date.now();
          const tick = () => {
            const el = document.querySelector(a);
            if (el && (!c || el.getClientRects().length > 0)) return resolve({ ok: true, value: describe(el) });
            if (Date.now() - start > ms) return resolve({ ok: false, error: `nothing matched ${JSON.stringify(a)} in ${ms / 1000}s` });
            setTimeout(tick, 100);
          };
          tick();
        });
      }
    }
    return { ok: false, error: `unknown page action ${kind}` };
  } catch (e) {
    return { ok: false, error: String((e && e.message) || e) };
  }
}

async function inPage(tab, world, ...args) {
  let results;
  try {
    results = await chrome.scripting.executeScript({ target: { tabId: tab.id }, world, func: pageRun, args });
  } catch (e) {
    throw new Error(`cannot run in ${tab.url || "tab " + tab.id}: ${(e && e.message) || e}`);
  }
  const r = results && results[0] && results[0].result;
  if (!r) throw new Error("the page returned nothing (it may have navigated away)");
  return r;
}

async function pageValue(tab, world, ...args) {
  const r = await inPage(tab, world, ...args);
  if (!r.ok) throw new Error(r.error);
  return r.value;
}

// ---- debugger (Chrome DevTools Protocol) ---------------------------------

// One debugger session at a time: attach, run, detach. The browser shows a
// "started debugging this browser" bar while it is attached.
let dbgChain = Promise.resolve();
function withDebugger(tabId, fn) {
  const run = async () => {
    const target = { tabId };
    await chrome.debugger.attach(target, "1.3");
    try {
      return await fn((method, params) => chrome.debugger.sendCommand(target, method, params || {}));
    } finally {
      try { await chrome.debugger.detach(target); } catch (e) { /* tab closed */ }
    }
  };
  const p = dbgChain.then(run, run);
  dbgChain = p.catch(() => {});
  return p;
}

function exceptionText(d) {
  return (d.exception && (d.exception.description || d.exception.value)) || d.text || "exception";
}

async function debuggerEval(tab, code) {
  return withDebugger(tab.id, async (send) => {
    const r = await send("Runtime.evaluate", { expression: code, awaitPromise: true, replMode: true, userGesture: true });
    if (r.exceptionDetails) throw new Error(exceptionText(r.exceptionDetails));
    const o = r.result;
    if (!o.objectId) {
      if (o.unserializableValue !== undefined) return o.unserializableValue;
      return o.value === undefined ? null : o.value;
    }
    const s = await send("Runtime.callFunctionOn", {
      objectId: o.objectId,
      functionDeclaration: `function () { return (${pageRun.toString()}).call(this, "ser"); }`,
      returnByValue: true,
    });
    if (s.exceptionDetails) throw new Error(exceptionText(s.exceptionDetails));
    return s.result.value === undefined ? null : s.result.value;
  });
}

// ---- ops --------------------------------------------------------------

const ops = {
  async ping() { return { browser: browserName(), version: chrome.runtime.getManifest().version }; },

  async tabs() { return (await chrome.tabs.query({})).map(tabInfo); },

  async open(p) {
    let tab;
    if (p.newWindow) {
      const w = await chrome.windows.create({ url: p.url, focused: !p.background });
      tab = w.tabs[0];
    } else {
      tab = await chrome.tabs.create({ url: p.url, active: !p.background });
    }
    return afterLoad(tab, p);
  },

  async navigate(p) {
    const tab = await targetTab(p);
    await chrome.tabs.update(tab.id, { url: p.url });
    return afterLoad(tab, { ...p, wait: p.wait });
  },

  async reload(p) { const tab = await targetTab(p); await chrome.tabs.reload(tab.id, { bypassCache: !!p.hard }); return afterLoad(tab, p); },
  async back(p) { const tab = await targetTab(p); await chrome.tabs.goBack(tab.id); return afterLoad(tab, p); },
  async forward(p) { const tab = await targetTab(p); await chrome.tabs.goForward(tab.id); return afterLoad(tab, p); },

  async close(p) { const tab = await targetTab(p); await chrome.tabs.remove(tab.id); return tabInfo(tab); },

  async activate(p) {
    const tab = await targetTab(p);
    await chrome.tabs.update(tab.id, { active: true });
    await chrome.windows.update(tab.windowId, { focused: true });
    return tabInfo(await chrome.tabs.get(tab.id));
  },

  async eval(p) {
    const tab = await targetTab(p);
    if (p.debugger) return { value: await debuggerEval(tab, p.code), via: "debugger", tab: tabInfo(tab) };
    const r = await inPage(tab, p.world === "isolated" ? "ISOLATED" : "MAIN", "eval", p.code);
    if (r.ok) return { value: r.value, via: "scripting", tab: tabInfo(tab) };
    if (r.fallback && p.world !== "isolated") {
      // The page's Content Security Policy forbids eval, or the code uses
      // top-level await: the debugger evaluates regardless.
      return { value: await debuggerEval(tab, p.code), via: "debugger", tab: tabInfo(tab) };
    }
    throw new Error(r.error);
  },

  async get(p) {
    const tab = await targetTab(p);
    switch (p.what) {
      case "url": return tab.url || "";
      case "title": return tab.title || "";
      case "tab": return tabInfo(tab);
      case "cookies": return chrome.cookies.getAll({ url: tab.url });
    }
    return pageValue(tab, "ISOLATED", "get", p.what, p.selector || "");
  },

  async click(p) { return pageValue(await targetTab(p), "ISOLATED", "click", p.selector); },

  async type(p) {
    return pageValue(await targetTab(p), "ISOLATED", "type", p.selector, p.text, { enter: !!p.enter, clear: !!p.clear });
  },

  async wait(p) { return pageValue(await targetTab(p), "ISOLATED", "wait", p.selector, p.timeoutMs || 10000, !!p.visible); },

  async screenshot(p) {
    const tab = await targetTab(p);
    if (!p.full && tab.active) {
      const url = await chrome.tabs.captureVisibleTab(tab.windowId, { format: "png" });
      return { png: url.slice(url.indexOf(",") + 1), via: "capture" };
    }
    return withDebugger(tab.id, async (send) => {
      const args = { format: "png", captureBeyondViewport: !!p.full };
      if (p.full) {
        const m = await send("Page.getLayoutMetrics");
        const size = m.cssContentSize || m.contentSize;
        args.clip = { x: 0, y: 0, width: size.width, height: size.height, scale: 1 };
      }
      const r = await send("Page.captureScreenshot", args);
      return { png: r.data, via: "debugger" };
    });
  },

  async cdp(p) {
    const tab = await targetTab(p);
    return withDebugger(tab.id, (send) => send(p.method, p.params || {}));
  },

  // `aos browser install` rewrites the extension's files, then asks running
  // copies to load them.
  async "reload-extension"() { setTimeout(() => chrome.runtime.reload(), 100); return true; },

  // `aos browser uninstall` removes the extension from the browser too.
  async "uninstall-self"() { setTimeout(() => chrome.management.uninstallSelf({ showConfirmDialog: false }).catch(() => {}), 100); return true; },
};

async function run(op, params) {
  const fn = ops[op];
  if (!fn) throw new Error(`this extension does not know "${op}": update it with \`aos browser install\``);
  return fn(params);
}
