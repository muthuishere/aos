import { call } from "./bridge.js";

const ago = (ms) => (!ms ? "never" : Math.max(0, Math.round((Date.now() - ms) / 1000)) + " s ago");

function Toggle({ checked, onChange }) {
  return (
    <label className="switch">
      <input type="checkbox" checked={checked} onChange={onChange} />
      <span className="slider" />
    </label>
  );
}

export default function Capabilities({ caps, onRefresh, onMsg, onErr }) {
  if (!caps) return <section className="card"><div className="muted">Loading capabilities…</div></section>;

  const setMode = (item, mode) => {
    if (item.mode === mode) return;
    call("setCapability", { id: item.id, mode })
      .then(() => {
        onMsg(`${item.title}: ${mode.toUpperCase()}.`);
        onErr("");
        onRefresh();
      })
      .catch((e) => onErr(e.message === "cancelled" ? "Cancelled on the phone." : e.message));
  };

  const grant = (id) => {
    call("requestCapabilityPermission", { id })
      .then(() => { onErr(""); onRefresh(); })
      .catch((e) => onErr(e.message));
  };

  const toggleAlwaysOn = () => {
    call("setAlwaysOn", { enabled: !caps.always_on, network: false })
      .then(() => {
        onMsg(!caps.always_on ? "Always-On enabled (survives kills & reboot)." : "Always-On turned off.");
        onErr("");
        onRefresh();
      })
      .catch((e) => onErr(e.message === "cancelled" ? "Cancelled on the phone." : e.message));
  };

  const activeCount = caps.items.filter((i) => i.active).length;

  return (
    <>
      <section className="card">
        <h2>Always-On &amp; Background</h2>
        <div className="between" style={{ marginTop: 8 }}>
          <div>
            <div className="scope-title">Keep running if closed or rebooted</div>
            <div className="scope-sub">{caps.always_on ? "ON · auto-restarts on kill & boot" : "OFF · stops if app is killed"}</div>
          </div>
          <Toggle checked={!!caps.always_on} onChange={toggleAlwaysOn} />
        </div>
        <div className="row">
          <button className={caps.battery_unrestricted ? "ghost sm" : "sm"} onClick={() => grant("battery")}>
            {caps.battery_unrestricted ? "Battery Unrestricted ✓" : "Unrestrict Battery"}
          </button>
          <button className={caps.background_location ? "ghost sm" : "sm"} onClick={() => grant("background_location")}>
            {caps.background_location ? "Background Location ✓" : "Allow Background Location"}
          </button>
        </div>
      </section>

      <section className="card">
        <h2>
          <span>Phone Capabilities</span>
          <span className="pill pill-ok">{activeCount} / {caps.items.length} active</span>
        </h2>
        <div className="muted">
          <b>OFF</b> blocks immediately · <b>Ask</b> sends an Approve/Deny notification per write · <b>Auto</b> runs without prompt.
        </div>
        {caps.items.map((item) => {
          const mode = item.mode || (item.enabled ? "auto" : "off");
          const stateLabel = caps.paused_all
            ? "PAUSED"
            : item.active
              ? (mode === "ask" ? "ASK" : "ACTIVE")
              : mode === "off"
                ? "OFF"
                : "NEEDS PERMISSION";
          const stateClass = caps.paused_all
            ? "pill pill-warn"
            : item.active
              ? (mode === "ask" ? "pill pill-warn" : "pill pill-ok")
              : mode === "off"
                ? "pill pill-off"
                : "pill pill-warn";
          return (
            <div className="cap-card" key={item.id}>
              <div>
                <div>
                  <span className="scope-title">{item.title}</span>{" "}
                  <span className={stateClass}>{stateLabel}</span>
                </div>
                <div className="scope-sub">{item.description}</div>
                <div className="cap-meta">
                  OS: {item.os_reason || (item.os_granted ? "granted" : "not granted")} · <code>{item.scope}</code> · {item.calls} calls ({ago(item.last_used_ms)})
                </div>
              </div>
              <div className="row" style={{ justifyContent: "space-between" }}>
                {item.supports_ask ? (
                  <div className="seg">
                    <button className={mode === "off" ? "seg-btn active-off" : "seg-btn"} onClick={() => setMode(item, "off")}>OFF</button>
                    <button className={mode === "ask" ? "seg-btn active-ask" : "seg-btn"} onClick={() => setMode(item, "ask")}>Ask</button>
                    <button className={mode === "auto" ? "seg-btn active-auto" : "seg-btn"} onClick={() => setMode(item, "auto")}>Auto</button>
                  </div>
                ) : (
                  <Toggle checked={mode !== "off"} onChange={() => setMode(item, mode === "off" ? "auto" : "off")} />
                )}
                {!item.os_granted && (
                  <button className="ghost sm" onClick={() => grant(item.id)}>
                    {item.needs_settings ? "Open Settings →" : "Grant"}
                  </button>
                )}
              </div>
            </div>
          );
        })}
      </section>
    </>
  );
}
