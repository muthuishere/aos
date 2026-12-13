// usage: node cdp_eval.mjs <port> <expression>   prints the JSON value of the expression in the WebView page (debug builds only)
try {
  const [port, expr] = [process.argv[2], process.argv[3]];
  const list = await (await fetch('http://127.0.0.1:' + port + '/json')).json();
  const page = list.find(p => p.type === 'page') || list[0];
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((r, j) => { ws.onopen = r; ws.onerror = j; });
  let id = 0;
  const send = (m, p = {}) => new Promise(res => { const i = ++id; const h = e => { const d = JSON.parse(e.data); if (d.id === i) { ws.removeEventListener('message', h); res(d); } }; ws.addEventListener('message', h); ws.send(JSON.stringify({ id: i, method: m, params: p })); });
  const r = await send('Runtime.evaluate', { expression: expr, returnByValue: true, awaitPromise: true });
  ws.close();
  if (r.result?.exceptionDetails) { console.log('ERR ' + JSON.stringify(r.result.exceptionDetails.text)); process.exit(0); }
  console.log(JSON.stringify(r.result?.result?.value ?? null));
} catch (e) { console.log('ERR ' + e.message); }
process.exit(0);
