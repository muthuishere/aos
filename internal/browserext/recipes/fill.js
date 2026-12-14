// aos:summary=Fill form fields by selector; does not submit
// aos:kind=exec
// aos:input={"#email": "a@example.com", "select[name=size]": "L", "#agree": true}
const done = [];
for (const [selector, value] of Object.entries(input || {})) {
  const el = document.querySelector(selector);
  if (!el) throw new Error("nothing matches " + selector + (done.length ? " (already filled: " + done.join(", ") + ")" : ""));
  el.focus();
  if (el.type === "checkbox" || el.type === "radio") {
    if (el.checked !== !!value) el.click();
  } else {
    // The prototype's setter, because frameworks such as React replace the
    // element's own and would miss the change.
    const proto = { SELECT: HTMLSelectElement, TEXTAREA: HTMLTextAreaElement }[el.tagName] || HTMLInputElement;
    Object.getOwnPropertyDescriptor(proto.prototype, "value").set.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.dispatchEvent(new Event("change", { bubbles: true }));
  }
  done.push(selector);
}
return done;
