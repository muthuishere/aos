import { useState } from "react";
import { call } from "./bridge.js";

const ago = (ms) => (!ms ? "never" : Math.max(0, Math.round((Date.now() - ms) / 1000)) + " s ago");

export default function Relay({ relay, onRefresh, onMsg, onErr }) {
  const [manual, setManual] = useState("");
  const [busy, setBusy] = useState(false);

  const scanQr = () => {
    setBusy(true);
    call("relayScanQr")
      .then((r) => {
        onMsg(`Connected to Cloud Relay: ${r.url || r.name}`);
        onErr("");
        onRefresh();
      })
      .catch((e) => { if (e.message !== "cancelled") onErr(e.message); })
      .finally(() => setBusy(false));
  };

  const pairManual = () => {
    if (!manual.trim()) return;
    setBusy(true);
    call("relayPair", { raw: manual.trim() })
      .then((r) => {
        setManual("");
        onMsg(`Connected to Cloud Relay: ${r.url || r.name}`);
        onErr("");
        onRefresh();
      })
      .catch((e) => { if (e.message !== "cancelled") onErr(e.message); })
      .finally(() => setBusy(false));
  };

  const disconnect = () => {
    call("relayDisconnect")
      .then(() => {
        onMsg("Disconnected from Cloud Relay.");
        onErr("");
        onRefresh();
      })
      .catch((e) => { if (e.message !== "cancelled") onErr(e.message); });
  };

  const copyUrl = () => {
    if (!relay?.url) return;
    call("copyText", { text: relay.url })
      .then(() => onMsg("Copied MCP URL to clipboard."))
      .catch((e) => onErr(e.message));
  };

  const st = relay?.state || "disconnected";
  const pillClass = st === "online" ? "pill pill-ok" : st === "revoked" ? "pill pill-warn" : "pill pill-off";

  return (
    <>
      <section className="card">
        <h2>
          <span>Cloud Relay (MCP Store)</span>
          <span className={pillClass}>{st.toUpperCase()}</span>
        </h2>
        <div className="muted">
          Expose this phone at a dedicated OAuth-protected URL (<code>https://&lt;tenant&gt;--aos.deemwar.com/mcp</code>) over mobile data — no USB or VPN required.
        </div>

        {relay?.paired ? (
          <>
            <div className="code-box" style={{ textAlign: "left" }}>
              <div className="scope-sub">Public MCP URL</div>
              <div style={{ fontWeight: 700, wordBreak: "break-all", marginTop: 2 }}>{relay.url || `${relay.tenant}-${relay.name}`}</div>
              <div className="cap-meta" style={{ marginTop: 6 }}>
                Tenant: <b>{relay.tenant}</b> · Name: <b>{relay.name}</b> · {relay.calls_handled} calls · last seen {ago(relay.last_seen_ms)}
              </div>
              {relay.last_caller && <div className="cap-meta">Last caller: {relay.last_caller}</div>}
            </div>
            {relay.last_error && <div className="warn" style={{ marginTop: 8 }}>{relay.last_error}</div>}
            <div className="row">
              {relay.url && <button className="ghost sm" onClick={copyUrl}>Copy URL</button>}
              <button className="danger sm" onClick={disconnect}>Disconnect &amp; forget</button>
            </div>
          </>
        ) : (
          <>
            {relay?.last_error && <div className="warn" style={{ marginTop: 8 }}>{relay.last_error}</div>}
            <div className="row" style={{ marginTop: 14 }}>
              <button disabled={busy} onClick={scanQr}>Scan QR Code</button>
            </div>
            <div className="muted" style={{ marginTop: 8 }}>
              Run <code>dmcp aos connect</code> in your terminal or open <b>Relayed MCPs</b> in MCP Store Console, then scan the QR code.
            </div>
          </>
        )}
      </section>

      {!relay?.paired && (
        <section className="card">
          <h2>Manual code fallback</h2>
          <div className="muted">Paste a <code>deemwar-mcp://pair?...</code> link or bare pair code:</div>
          <input
            className="text-input"
            type="text"
            placeholder="deemwar-mcp://pair?api=...&code=..."
            value={manual}
            onChange={(e) => setManual(e.target.value)}
          />
          <div className="row">
            <button className="ghost" disabled={busy || !manual.trim()} onClick={pairManual}>Connect</button>
          </div>
        </section>
      )}
    </>
  );
}
