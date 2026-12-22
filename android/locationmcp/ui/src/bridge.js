// The only way this page talks to the phone. Every command is answered by native code; anything that grants access shows a
// native dialog the page cannot see or click.
const pending = new Map();
let seq = 1;
if (window.deemwarHost) {
  window.deemwarHost.onmessage = (ev) => {
    const m = JSON.parse(ev.data), p = pending.get(m.id);
    if (!p) return;
    pending.delete(m.id);
    m.ok ? p.res(m.result) : p.rej(new Error(m.error || "failed"));
  };
}
export function call(cmd, args = {}, timeoutMs = 120000) {
  return new Promise((res, rej) => {
    if (!window.deemwarHost) return rej(new Error("not running inside the app"));
    const id = seq++;
    pending.set(id, { res, rej });
    window.deemwarHost.postMessage(JSON.stringify({ id, cmd, args }));
    setTimeout(() => { if (pending.delete(id)) rej(new Error("timed out")); }, timeoutMs);
  });
}
