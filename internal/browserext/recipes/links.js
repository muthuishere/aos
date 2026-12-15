// aos:summary=Links of the page, or of one part of it: text and address
// aos:kind=exec
// aos:input={"selector": "main"}
const root = input?.selector ? document.querySelector(input.selector) : document;
if (!root) throw new Error("nothing matches " + input.selector);
return [...root.querySelectorAll("a[href]")].map((a) => ({ text: a.innerText.trim(), href: a.href }));
