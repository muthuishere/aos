// aos:summary=Visible text of the page's main part, or of one element
// aos:kind=exec
// aos:input={"selector": "article"}
const el = input?.selector
  ? document.querySelector(input.selector)
  : document.querySelector("article, main, [role=main]") || document.body;
if (!el) throw new Error("nothing matches " + input.selector);
return el.innerText.trim();
