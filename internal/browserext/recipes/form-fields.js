// aos:summary=Fields of the page's forms: selector, type, label and value (never passwords)
// aos:kind=exec
const selector = (el) => {
  if (el.id) return "#" + CSS.escape(el.id);
  if (el.name) return el.tagName.toLowerCase() + '[name="' + CSS.escape(el.name) + '"]';
  return null;
};
return [...document.querySelectorAll("input, select, textarea")]
  .filter((el) => el.type !== "hidden")
  .map((el) => ({
    selector: selector(el),
    type: el.type,
    label: (el.labels?.[0]?.innerText || el.getAttribute("aria-label") || el.placeholder || "").trim(),
    value: el.type === "password" ? undefined : el.type === "checkbox" || el.type === "radio" ? el.checked : el.value,
    options: el.tagName === "SELECT" ? [...el.options].map((o) => o.value) : undefined,
  }));
