// aos:summary=Every click: what was clicked
// aos:kind=listen
document.addEventListener("click", (e) => {
  const el = e.target.closest("a, button, input, select, [role]") || e.target;
  emit({ tag: el.tagName.toLowerCase(), text: (el.innerText || el.value || "").trim().slice(0, 200), href: el.href });
}, { capture: true, signal });
