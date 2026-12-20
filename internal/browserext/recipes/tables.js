// aos:summary=Tables as rows; with a header row, as objects
// aos:kind=exec
// aos:input={"selector": "table.prices"}
return [...document.querySelectorAll(input?.selector || "table")].map((table) => {
  const rows = [...table.rows].map((r) => [...r.cells]);
  const cells = (r) => r.map((c) => c.innerText.trim());
  if (!rows.length || !rows[0].every((c) => c.tagName === "TH")) return rows.map(cells);
  const head = cells(rows[0]);
  return rows.slice(1).map((r) => Object.fromEntries(cells(r).map((v, i) => [head[i] || "column " + (i + 1), v])));
});
