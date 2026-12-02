import { useCallback, useEffect, useState } from "react";
import { call } from "./bridge.js";
import Tools from "./Tools.jsx";

const ago = (ms) => (!ms ? "never" : Math.max(0, Math.round((Date.now() - ms) / 1000)) + " s ago");

export default function App() {
  const [st, setSt] = useState(null);
  const [err, setErr] = useState("");
  const [msg, setMsg] = useState("");
  const [fix, setFix] = useState(null);
  const [code, setCode] = useState(null);
  const [scopes, setScopes] = useState({ aos: false, stream: false, logic: false });
  const [upd, setUpd] = useState(null);

  const refresh = useCallback(() => call("status").then(setSt).catch((e) => setErr(e.message)), []);
  useEffect(() => { refresh(); call("ready").catch(() => {}); const t = setInterval(refresh, 3000); return () => clearInterval(t); }, [refresh]);
  const act = (cmd, args, ok) => call(cmd, args).then((r) => { setMsg(ok || ""); setErr(""); refresh(); return r; }).catch((e) => { setErr(e.message === "cancelled" ? "Cancelled on the phone." : e.message); });

  if (!st) return <header><h1>Deemwar Location</h1><div className="muted">{err || "Starting\u2026"}</div></header>;
  const h = st.host, perm = st.permission, sh = st.sharing, sm = st.stream;
  return (
    <>
      <header>
        <h1>Deemwar Location</h1>
        <div className="ver">UI {__UI_VERSION__} · logic {h.logic.version || "?"} · app {h.apk.version_name} ({h.apk.version_code}) · bridge {h.host_api}</div>
      </header>
      <main>
        {err && <section className="card bad">{err}</section>}
        {msg && <section className="card ok">{msg}</section>}

        <section className="card">
          <h2>Location</h2>
          <div>Permission: <b className={perm === "precise" ? "ok" : "warn"}>{perm}</b> · services {st.location_enabled ? "on" : <b className="bad">off</b>}</div>
          <div className="row">
            <button onClick={() => act("requestLocationPermission", {}, "")}>Allow location</button>
            <button className="ghost" onClick={() => call("getLocation", { max_age_seconds: 0 }).then(setFix).catch((e) => setErr(e.message))}>Get location now</button>
          </div>
          {fix && <pre>{JSON.stringify({ status: fix.status, accuracy_m: fix.accuracy_m, age_s: fix.age_s, latitude: fix.latitude, longitude: fix.longitude, simulated: fix.simulated_device }, null, 1)}</pre>}
        </section>

        <section className="card">
          <h2>Sharing</h2>
          <div>{sh.running ? <b className="ok">ON</b> : "off"}{sh.running && " · " + (sh.network ? "network" : "this phone only") + " · " + sh.address}</div>
          <div className="row">
            <button disabled={sh.running} onClick={() => act("startSharing", { minutes: 60 })}>Share 1 hour</button>
            <button disabled={sh.running} onClick={() => act("startSharing", { minutes: 240 })}>4 hours</button>
            <button disabled={sh.running} className="ghost" onClick={() => act("startSharing", { minutes: 0 })}>Until I stop</button>
            <button disabled={!sh.running} className="danger" onClick={() => act("stopSharing", {}, "Sharing stopped.")}>Stop sharing</button>
          </div>
        </section>

        <section className="card">
          <h2>Pair a device</h2>
          <div className="muted">Location is always included. Tick what else this device may do:</div>
          <label><input type="checkbox" checked={scopes.aos} onChange={(e) => setScopes({ ...scopes, aos: e.target.checked })} /> AOS tools (files, processes, run commands)</label>
          <label><input type="checkbox" checked={scopes.stream} onChange={(e) => setScopes({ ...scopes, stream: e.target.checked })} /> Set up location updates to a web address</label>
          <label><input type="checkbox" checked={scopes.logic} onChange={(e) => setScopes({ ...scopes, logic: e.target.checked })} /> Updatable logic tools</label>
          <div className="row"><button onClick={() => act("newPairingCode", scopes).then((r) => r && setCode(r))}>New pairing code</button></div>
          {code && <div><div className="code">{code.code}</div><div className="muted">one use, {code.valid_minutes} min · {code.scopes.join(", ")}</div></div>}
          {st.clients.map((c) => (
            <div className="row" key={c.id}><span><b>{c.name}</b> <span className="muted">{c.uses} requests, {ago(c.last_used_ms)}</span><br />{c.scopes.map((s) => <span className="pill" key={s}>{s}</span>)}</span>
              <button className="danger" onClick={() => act("revokeClient", { id: c.id }, "Revoked " + c.name)}>Revoke</button></div>
          ))}
        </section>

        <section className="card">
          <h2>Location updates</h2>
          <div>{sm.configured ? <>To <b>{sm.destination}</b> every {sm.interval_seconds}s · <b className={sm.state === "running" ? "ok" : sm.state === "auth_failed" ? "bad" : ""}>{sm.state}</b> · delivered {sm.delivered}, queued {sm.queued}</> : "Not set up. A paired device can set a destination; nothing is sent until you start it here."}</div>
          {sm.last_error && <div className="warn">{sm.last_error}</div>}
          <div className="row">
            <button disabled={!sm.configured || sm.state === "running"} onClick={() => act("streamStart", {})}>Start location updates</button>
            <button disabled={sm.state !== "running"} className="danger" onClick={() => act("streamStop", {}, "Updates stopped.")}>Stop</button>
          </div>
        </section>

        {__UI_LEVEL__ >= 2 && <Tools host={h} />}

        <section className="card">
          <h2>Updates</h2>
          <div className="muted">Screens {h.ui.source} (code {h.ui.code}) · logic {h.logic.source} (code {h.logic.code}) · channel sequence {h.updater.sequence}</div>
          {h.updater.last_error && <div className="warn">{h.updater.last_error}</div>}
          {upd && <div>{upd.status}: {upd.reason}{upd.offers.map((o) => <span className="pill" key={o.kind}>{o.kind} {o.version}</span>)}</div>}
          <div className="row">
            <button className="ghost" onClick={() => call("checkUpdates").then(setUpd).catch((e) => setErr(e.message))}>Check for updates</button>
            <button disabled={!upd || upd.status !== "available"} onClick={() => act("applyUpdates", {}).then((r) => r && setMsg("Applied: " + (r.applied || []).join(", ") + (r.rolled_back?.length ? " · rolled back: " + r.rolled_back.join(", ") : "") + (r.failed?.length ? " · failed: " + r.failed.join("; ") : "")))}>Install update</button>
            <button className="danger" onClick={() => act("resetBuiltIn", {}, "Back on the built-in screens and logic.")}>Use built-in</button>
          </div>
          <div className="muted">The app (APK) is not changed by these updates.</div>
        </section>

        <section className="card"><button className="ghost" onClick={() => call("openSafeMode")}>Open safe mode screen</button></section>
      </main>
    </>
  );
}
