import { useState } from "react";
import { call } from "./bridge.js";

// Level 2 only: the panel for tools that come from the updatable logic module.
export default function Tools({ host }) {
  const [tools, setTools] = useState(null);
  const [out, setOut] = useState("");
  const load = () => call("logicTools").then((r) => setTools(r.tools || [])).catch((e) => setOut(e.message));
  const run = (name, args) => call("logicCall", { name, args }).then((r) => setOut(r.error ? "Error: " + r.error : r.text + "\n\n" + JSON.stringify(r.data, null, 2))).catch((e) => setOut(e.message));
  return (
    <section className="card">
      <h2>Logic tools</h2>
      <div className="muted">Logic {host?.logic?.version || "?"} (code {host?.logic?.code ?? "?"}, {host?.logic?.source}). Runs as signed WebAssembly; updates without a new app.</div>
      <div className="row"><button className="ghost" onClick={load}>List tools</button>
        <button onClick={() => run("logic_location_digest", { max_age_seconds: 30 })}>Try location digest</button></div>
      {tools && <div className="row">{tools.map((t) => <span className="pill" key={t.name} title={t.description}>{t.name}</span>)}</div>}
      {out && <pre>{out}</pre>}
    </section>
  );
}
