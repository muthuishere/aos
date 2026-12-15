// aos:summary=Wait until an element is there (or, with gone, is not)
// aos:kind=exec
// aos:input={"selector": ".result", "gone": false}
if (!input?.selector) throw new Error('give a selector: --input=\'{"selector": ".result"}\'');
const met = () => !!document.querySelector(input.selector) !== !!input.gone;
if (!met()) {
  await new Promise((resolve) => {
    const seen = new MutationObserver(() => { if (met()) { seen.disconnect(); resolve(); } });
    seen.observe(document, { childList: true, subtree: true, attributes: true });
  });
}
return document.querySelector(input.selector)?.innerText.trim() ?? null;
