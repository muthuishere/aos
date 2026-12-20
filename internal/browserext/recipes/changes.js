// aos:summary=Text of one element each time it changes
// aos:kind=listen
// aos:input={"selector": "#status"}
const el = document.querySelector(input?.selector || "body");
if (!el) throw new Error("nothing matches " + input.selector);
let last = el.innerText;
const seen = new MutationObserver(() => {
  if (el.innerText !== last) emit((last = el.innerText));
});
seen.observe(el, { childList: true, subtree: true, characterData: true });
return () => seen.disconnect();
