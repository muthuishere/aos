import { useCallback, useEffect, useState } from "react";
import { call } from "./bridge.js";

const ago = (ms) => (!ms ? "never" : Math.max(0, Math.round((Date.now() - ms) / 1000)) + " s ago");

export default function ActivityLog({ onMsg, onErr }) {
  const [entries, setEntries] = useState([]);

  const load = useCallback(() => {
    call("auditLog").then((r) => setEntries(r.entries || [])).catch((e) => onErr(e.message));
  }, [onErr]);

  useEffect(() => {
    load();
    const t = setInterval(load, 3000);
    return () => clearInterval(t);
  }, [load]);

  const clear = () => {
    call("clearAuditLog")
      .then(() => { setEntries([]); onMsg("Activity log cleared."); })
      .catch((e) => onErr(e.message));
  };

  const pillFor = (outcome) => {
    if (outcome === "ok") return "pill pill-ok";
    if (outcome === "paused" || outcome === "voice_blocked") return "pill pill-warn";
    return "pill pill-bad";
  };

  return (
    <section className="card">
      <h2>
        <span>Activity Log ({entries.length})</span>
        <div style={{ display: "flex", gap: 6 }}>
          <button className="ghost sm" onClick={load}>Refresh</button>
          {entries.length > 0 && <button className="ghost sm" onClick={clear}>Clear</button>}
        </div>
      </h2>
      <div className="muted">Last 100 MCP tool calls handled on this phone (local, Cloud Relay, and voice).</div>
      {entries.length === 0 ? (
        <div className="muted" style={{ marginTop: 12 }}>No calls recorded yet.</div>
      ) : (
        <div className="scope-list">
          {entries.map((e, idx) => (
            <div className="cap-card" key={`${e.ts_ms}-${idx}`}>
              <div className="between">
                <div>
                  <b>{e.tool}</b>{" "}
                  <span className={pillFor(e.outcome)}>{e.outcome}</span>
                  <span className="pill">{e.channel}</span>
                </div>
                <span className="muted">{ago(e.ts_ms)}</span>
              </div>
              <div className="cap-meta">
                Caller: <b>{e.caller}</b> · cap: <code>{e.capability}</code> · {e.ms} ms
                {e.detail ? ` · ${e.detail}` : ""}
              </div>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
