import { useCallback, useEffect, useState } from "react";
import { call } from "./bridge.js";
import Tools from "./Tools.jsx";
import Capabilities from "./Capabilities.jsx";
import Relay from "./Relay.jsx";
import ActivityLog from "./ActivityLog.jsx";

const ago = (ms) => (!ms ? "never" : Math.max(0, Math.round((Date.now() - ms) / 1000)) + " s ago");

function Toggle({ checked, onChange }) {
  return (
    <label className="switch">
      <input type="checkbox" checked={checked} onChange={onChange} />
      <span className="slider" />
    </label>
  );
}

const SCOPE_ROWS = [
  ["aos", "AOS CLI tools", "124 tools: files, exec, system, network, ocr"],
  ["automation", "Phone automation", "Screen/UI control, apps, browser, clipboard"],
  ["notifications", "Notifications", "Read active & recent notifications, dismiss"],
  ["sms", "SMS messages", "Read inbox & send SMS"],
  ["calls", "Call log & dialer", "Read recent calls & dial (Ask-gated)"],
  ["contacts", "Contacts", "Search & list contacts"],
  ["stream", "Location updates", "Configure outbound location webhook"],
  ["logic", "Updatable logic", "Signed WASM logic tools"],
];

const PAGE_TITLES = {
  home: "Home",
  capabilities: "Capabilities",
  cloud: "Cloud Relay",
  pairing: "Local Pairing",
  log: "Activity Log",
  updates: "Updates",
};

export default function App() {
  const [page, setPage] = useState("home");
  const [menuOpen, setMenuOpen] = useState(false);
  const [st, setSt] = useState(null);
  const [err, setErr] = useState("");
  const [msg, setMsg] = useState("");
  const [fix, setFix] = useState(null);
  const [code, setCode] = useState(null);
  const [scopes, setScopes] = useState({ aos: false, stream: false, logic: false, automation: false, notifications: false, sms: false, calls: false, contacts: false });
  const [upd, setUpd] = useState(null);

  const refresh = useCallback(() => call("status").then(setSt).catch((e) => setErr(e.message)), []);
  useEffect(() => { refresh(); call("ready").catch(() => {}); const t = setInterval(refresh, 3000); return () => clearInterval(t); }, [refresh]);
  const act = (cmd, args, ok) => call(cmd, args).then((r) => { setMsg(ok || ""); setErr(""); refresh(); return r; }).catch((e) => { setErr(e.message === "cancelled" ? "Cancelled on the phone." : e.message); });

  const go = (p) => { setPage(p); setMenuOpen(false); };

  const allSelected = SCOPE_ROWS.every(([k]) => scopes[k]);
  const toggleAllScopes = () => {
    const next = !allSelected;
    const obj = {};
    for (const [k] of SCOPE_ROWS) obj[k] = next;
    setScopes(obj);
  };

  if (!st) return <header><div className="head-top"><h1>Agentic Mobile OS</h1></div><div className="ver">{err || "Starting…"}</div></header>;
  const h = st.host, perm = st.permission, sh = st.sharing, sm = st.stream, caps = st.capabilities, relay = st.relay;
  const activeCapCount = caps?.items ? caps.items.filter((i) => i.active).length : 0;

  return (
    <>
      <header>
        <div className="head-top">
          <div className="head-left">
            <button className="burger" aria-label="Menu" onClick={() => setMenuOpen(true)}>
              <span /><span /><span />
            </button>
            <div>
              <h1>Agentic Mobile OS</h1>
              <div className="ver">{PAGE_TITLES[page]} · v{h.apk.version_name}</div>
            </div>
          </div>
          <span className={sh.running ? "status-badge live" : "status-badge"}>
            <span className="dot" />
            {sh.running ? "Live" : "Offline"}
          </span>
        </div>
      </header>

      {menuOpen && <div className="drawer-backdrop" onClick={() => setMenuOpen(false)} />}
      <aside className={menuOpen ? "drawer open" : "drawer"}>
        <div className="drawer-head">
          <div>
            <div className="drawer-title">Agentic Mobile OS</div>
            <div className="drawer-sub">v{h.apk.version_name} ({h.apk.version_code}) · UI {__UI_VERSION__}</div>
          </div>
          <button className="drawer-close" aria-label="Close" onClick={() => setMenuOpen(false)}>✕</button>
        </div>
        <nav className="drawer-nav">
          <button className={page === "home" ? "nav-item active" : "nav-item"} onClick={() => go("home")}>
            <span>Home</span>
          </button>
          <button className={page === "capabilities" ? "nav-item active" : "nav-item"} onClick={() => go("capabilities")}>
            <span>Capabilities</span>
            <span className="nav-badge">{activeCapCount}</span>
          </button>
          <button className={page === "cloud" ? "nav-item active" : "nav-item"} onClick={() => go("cloud")}>
            <span>Cloud Relay</span>
            <span className={relay?.state === "online" ? "nav-badge ok-badge" : "nav-badge"}>{relay?.state === "online" ? "ON" : "OFF"}</span>
          </button>
          <button className={page === "pairing" ? "nav-item active" : "nav-item"} onClick={() => go("pairing")}>
            <span>Local Pairing</span>
            <span className="nav-badge">{st.clients.length}</span>
          </button>
          <button className={page === "log" ? "nav-item active" : "nav-item"} onClick={() => go("log")}>
            <span>Activity Log</span>
            <span className="nav-badge">{st.audit_count || 0}</span>
          </button>
          <button className={page === "updates" ? "nav-item active" : "nav-item"} onClick={() => go("updates")}>
            <span>Updates &amp; Logic</span>
          </button>
        </nav>
      </aside>

      <main>
        {caps?.paused_all && (
          <div className="banner warn-banner between">
            <span><b>All capabilities paused.</b> No agent calls can run.</span>
            <button className="sm" onClick={() => act("setPausedAll", { paused: false }, "Resumed capabilities.")}>Resume</button>
          </div>
        )}
        {err && <div className="banner bad">{err}</div>}
        {msg && <div className="banner ok">{msg}</div>}

        {page === "capabilities" ? (
          <Capabilities caps={caps} onRefresh={refresh} onMsg={setMsg} onErr={setErr} />
        ) : page === "cloud" ? (
          <Relay relay={relay} onRefresh={refresh} onMsg={setMsg} onErr={setErr} />
        ) : page === "log" ? (
          <ActivityLog onMsg={setMsg} onErr={setErr} />
        ) : page === "pairing" ? (
          <section className="card">
            <h2>
              <span>Pair a local client</span>
              <button className="ghost sm" onClick={toggleAllScopes}>{allSelected ? "Clear all" : "Select all"}</button>
            </h2>
            <div className="muted">Location is always included. Choose extra scopes for this pairing (still gated by Capabilities):</div>
            <div className="scope-list">
              {SCOPE_ROWS.map(([key, title, sub]) => (
                <div className="scope-item" key={key}>
                  <div>
                    <div className="scope-title">{title}</div>
                    <div className="scope-sub">{sub}</div>
                  </div>
                  <Toggle checked={!!scopes[key]} onChange={(e) => setScopes({ ...scopes, [key]: e.target.checked })} />
                </div>
              ))}
            </div>
            <div className="row">
              <button onClick={() => act("newPairingCode", scopes).then((r) => r && setCode(r))}>Generate pairing code</button>
            </div>
            {code && (
              <div className="code-box">
                <div className="code">{code.code}</div>
                <div className="muted" style={{ marginTop: 4 }}>One-time use · {code.valid_minutes} min · {code.scopes.join(", ")}</div>
              </div>
            )}
            {st.clients.length > 0 && (
              <div style={{ marginTop: 14 }}>
                <h2>Paired clients ({st.clients.length})</h2>
                {st.clients.map((c) => (
                  <div className="client-row" key={c.id}>
                    <div>
                      <div className="scope-title">{c.name}</div>
                      <div className="scope-sub">{c.uses} calls · {ago(c.last_used_ms)}</div>
                      <div style={{ marginTop: 4 }}>{c.scopes.map((s) => <span className="pill" key={s}>{s}</span>)}</div>
                    </div>
                    <button className="danger sm" onClick={() => act("revokeClient", { id: c.id }, "Revoked " + c.name)}>Revoke</button>
                  </div>
                ))}
              </div>
            )}
          </section>
        ) : page === "updates" ? (
          <>
            <section className="card">
              <h2>OTA Updates</h2>
              <div className="muted">
                UI: <b>{h.ui.source}</b> (code {h.ui.code}) · Logic: <b>{h.logic.source}</b> (code {h.logic.code}, v{h.logic.version || "?"}) · channel seq {h.updater.sequence}
              </div>
              {h.updater.last_error && <div className="warn" style={{ marginTop: 6 }}>{h.updater.last_error}</div>}
              {upd && <div style={{ marginTop: 8 }}>{upd.status}: {upd.reason} {upd.offers.map((o) => <span className="pill" key={o.kind}>{o.kind} {o.version}</span>)}</div>}
              <div className="row">
                <button onClick={() => call("checkUpdates").then(setUpd).catch((e) => setErr(e.message))}>Check for updates</button>
                <button className="ghost" disabled={!upd || upd.status !== "available"} onClick={() => act("applyUpdates", {}).then((r) => r && setMsg("Applied: " + (r.applied || []).join(", ")))}>Install update</button>
              </div>
              <div className="row">
                <button className="ghost sm" onClick={() => act("resetBuiltIn", {}, "Reset to built-in.")}>Use built-in</button>
                <button className="ghost sm" onClick={() => call("openSafeMode")}>Open safe mode</button>
              </div>
              <div className="muted" style={{ marginTop: 8 }}>The app APK itself is not changed by UI or WASM logic updates.</div>
            </section>
            {__UI_LEVEL__ >= 2 && <Tools host={h} />}
          </>
        ) : (
          <>
            <section className="card">
              <h2>
                <span>MCP Server</span>
                {caps?.always_on && <span className="pill pill-ok">Always-On</span>}
              </h2>
              <div className="muted">
                {sh.running
                  ? <>Serving on <b>{sh.address}</b> ({sh.network ? "network" : "USB / loopback"})</>
                  : "Stopped. Start sharing to let paired clients or Cloud Relay connect."}
              </div>
              <div className="row">
                {!sh.running ? (
                  <>
                    <button onClick={() => act("startSharing", { minutes: 60 }, "Sharing started (1 hour).")}>Start 1h</button>
                    <button className="ghost" onClick={() => act("startSharing", { minutes: 240 }, "Sharing started (4 hours).")}>4h</button>
                    <button className="ghost" onClick={() => act("startSharing", { minutes: 0 }, "Sharing started.")}>Until I stop</button>
                  </>
                ) : (
                  <>
                    <button className="ghost" onClick={() => act("setPausedAll", { paused: !caps?.paused_all }, caps?.paused_all ? "Resumed capabilities." : "Paused all capabilities.")}>
                      {caps?.paused_all ? "Resume All" : "Pause All"}
                    </button>
                    <button className="danger" onClick={() => act("stopSharing", {}, "Sharing stopped.")}>Stop sharing</button>
                  </>
                )}
              </div>
            </section>

            <section className="card">
              <h2>Quick Access</h2>
              <div className="scope-list">
                <div className="scope-item" onClick={() => go("capabilities")} style={{ cursor: "pointer" }}>
                  <div>
                    <div className="scope-title">Capabilities</div>
                    <div className="scope-sub">{activeCapCount} of {caps?.items?.length ?? 0} active · permissions &amp; kill-switches</div>
                  </div>
                  <span className="muted">→</span>
                </div>
                <div className="scope-item" onClick={() => go("cloud")} style={{ cursor: "pointer" }}>
                  <div>
                    <div className="scope-title">Cloud Relay (MCP Store)</div>
                    <div className="scope-sub">{relay?.paired ? `${relay.state} · ${relay.url || relay.name}` : "Scan QR from dmcp aos connect"}</div>
                  </div>
                  <span className="muted">→</span>
                </div>
                <div className="scope-item" onClick={() => go("pairing")} style={{ cursor: "pointer" }}>
                  <div>
                    <div className="scope-title">Local Pairing</div>
                    <div className="scope-sub">{st.clients.length} paired {st.clients.length === 1 ? "client" : "clients"}</div>
                  </div>
                  <span className="muted">→</span>
                </div>
                <div className="scope-item" onClick={() => go("log")} style={{ cursor: "pointer" }}>
                  <div>
                    <div className="scope-title">Activity Log</div>
                    <div className="scope-sub">{st.audit_count || 0} recent calls recorded on this phone</div>
                  </div>
                  <span className="muted">→</span>
                </div>
              </div>
            </section>

            <section className="card">
              <h2>Location</h2>
              <div className="muted">
                Permission: <b className={perm === "precise" ? "ok" : "warn"}>{perm}</b> · GPS services {st.location_enabled ? <b className="ok">on</b> : <b className="bad">off</b>}
              </div>
              <div className="row">
                <button onClick={() => act("requestLocationPermission", {}, "")}>Allow location</button>
                <button className="ghost" onClick={() => call("getLocation", { max_age_seconds: 0 }).then(setFix).catch((e) => setErr(e.message))}>Test GPS now</button>
              </div>
              {fix && <pre>{JSON.stringify({ status: fix.status, accuracy_m: fix.accuracy_m, age_s: fix.age_s, latitude: fix.latitude, longitude: fix.longitude }, null, 2)}</pre>}
            </section>

            <section className="card">
              <h2>Location webhook</h2>
              <div className="muted">
                {sm.configured
                  ? <>To <b>{sm.destination}</b> every {sm.interval_seconds}s · <b>{sm.state}</b> · delivered {sm.delivered}, queued {sm.queued}</>
                  : "Not configured. A paired client can configure a webhook; nothing sends until you start it here."}
              </div>
              {sm.last_error && <div className="warn" style={{ marginTop: 4 }}>{sm.last_error}</div>}
              <div className="row">
                <button disabled={!sm.configured || sm.state === "running"} onClick={() => act("streamStart", {})}>Start webhook</button>
                <button disabled={sm.state !== "running"} className="danger" onClick={() => act("streamStop", {}, "Webhook stopped.")}>Stop</button>
              </div>
            </section>
          </>
        )}
      </main>
    </>
  );
}
