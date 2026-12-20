// The code that runs inside web pages, next to the script aos was given.
//
// These functions are turned into text and injected, so each must stand alone.
// Everything here runs in the page's own world (MAIN) except relay().

// prelude makes the place the caller's script is put in. The script is wrapped
// in a function and only compiled; finish() then calls it. Compile errors have
// no other way out than the page's "error" event, so it is caught here and
// hidden from the page's handlers that come later.
export function prelude(key) {
  const slot = {};
  slot.onerror = (e) => {
    slot.error = e.message;
    e.preventDefault();
    e.stopImmediatePropagation();
  };
  addEventListener("error", slot.onerror, true);
  Object.defineProperty(globalThis, key, { value: slot, configurable: true });
}

// finish calls the compiled script and returns JSON text: {value} or {error}.
// With a channel the script is a listener: it gets emit and an AbortSignal,
// and whatever it returns is called when the listening ends.
export async function finish(key, input, channel) {
  const slot = globalThis[key];
  delete globalThis[key];
  removeEventListener("error", slot.onerror, true);

  const describe = (e) => {
    if (e instanceof Error || (e && typeof e === "object" && "message" in e)) {
      return { code: "script", message: (e.name || "Error") + ": " + e.message, stack: String(e.stack || "") };
    }
    let text;
    try { text = typeof e === "string" ? e : JSON.stringify(e); } catch { /* below */ }
    return { code: "script", message: "thrown: " + (text === undefined ? String(e) : text) };
  };
  // plain turns a value into something JSON can hold, without failing on what
  // pages are full of: elements, cycles, getters that throw.
  const plain = (v, parents = []) => {
    switch (typeof v) {
      case "bigint": case "symbol": return String(v);
      case "function": return "[function " + (v.name || "anonymous") + "]";
      case "number": return Number.isFinite(v) ? v : String(v);
      case "object": break;
      default: return v;
    }
    if (v === null) return null;
    if (parents.includes(v)) return "[circular]";
    if (parents.length > 30) return "[too deep]";
    const deeper = parents.concat([v]);
    try {
      if (v instanceof Node) return v.nodeType === 1 ? v.outerHTML.slice(0, 2000) : String(v.nodeValue ?? v.nodeName);
      if (v === globalThis) return "[window]";
      if (v instanceof Date) return Number.isNaN(+v) ? null : v.toISOString();
      if (v instanceof Error) return { name: v.name, message: v.message };
      if (v instanceof RegExp || v instanceof URL) return String(v);
      if (v instanceof Map) return Array.from(v, (pair) => plain(pair, deeper));
      if (Array.isArray(v) || v instanceof Set || v instanceof NodeList || v instanceof HTMLCollection ||
          (ArrayBuffer.isView(v) && !(v instanceof DataView))) {
        return Array.from(v, (x) => { const p = plain(x, deeper); return p === undefined ? null : p; });
      }
      if (typeof v.toJSON === "function") return plain(v.toJSON(), deeper);
    } catch (e) {
      return "[unreadable: " + e + "]";
    }
    const out = {};
    for (const k of Object.keys(v)) {
      let x;
      try { x = plain(v[k], deeper); } catch (e) { x = "[unreadable: " + e + "]"; }
      if (x !== undefined) out[k] = x;
    }
    return out;
  };

  const run = slot.expr || slot.body;
  if (!run) {
    return JSON.stringify({ error: { code: "syntax", message: String(slot.error || "SyntaxError").replace(/^Uncaught /, "") } });
  }
  if (!channel) {
    try {
      const v = await run(input);
      return JSON.stringify(v === undefined ? { none: true } : { value: plain(v) });
    } catch (e) {
      return JSON.stringify({ error: describe(e) });
    }
  }

  let stopped = false;
  let cleanup;
  const post = (m) => document.dispatchEvent(new CustomEvent(channel + ":out", { detail: JSON.stringify(m) }));
  const emit = (v) => { if (!stopped) post({ value: v === undefined ? null : plain(v) }); };
  emit.error = (e) => { if (!stopped) post({ error: describe(e) }); };
  const end = new AbortController();
  const clean = () => {
    const f = cleanup;
    cleanup = undefined;
    try { if (typeof f === "function") f(); } catch (e) { post({ error: describe(e) }); }
  };
  document.addEventListener(channel + ":stop", () => { clean(); end.abort(); stopped = true; }, { once: true });
  try {
    cleanup = await run(emit, input, end.signal);
    if (stopped) clean();
    return JSON.stringify({ none: true });
  } catch (e) {
    end.abort();
    stopped = true;
    return JSON.stringify({ error: describe(e) });
  }
}

// relay runs in the extension's own world in the page. It is the only way out
// for a listener's events: DOM event from the page, extension port from here.
// The channel name is random and used once. Nothing the page sends is ever
// more than data.
export function relay(channel) {
  const port = chrome.runtime.connect({ name: channel });
  const out = (e) => {
    if (typeof e.detail !== "string") return;
    try { port.postMessage(e.detail); } catch { stop(); }
  };
  let stopped = false;
  const stop = () => {
    if (stopped) return;
    stopped = true;
    document.dispatchEvent(new CustomEvent(channel + ":stop")); // may still send
    document.removeEventListener(channel + ":out", out);
    removeEventListener("pagehide", stop);
    try { port.disconnect(); } catch { /* already gone */ }
  };
  document.addEventListener(channel + ":out", out);
  // pagehide, not unload: a page kept for the Back button must not go on.
  addEventListener("pagehide", stop);
  port.onDisconnect.addListener(stop);
  port.onMessage.addListener((m) => { if (m === "stop") stop(); });
}
