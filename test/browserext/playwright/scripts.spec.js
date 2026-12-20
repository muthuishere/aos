import { expect, test } from "./harness.js";

test("values: sync, async, none, elements, input", async ({ lab }) => {
  const { tab } = await lab.open("/app");
  expect(await lab.aos.exec(tab, "document.title")).toBe("app");
  expect(await lab.aos.exec(tab, "({a: [1, null], b: 'x'})")).toEqual({ a: [1, null], b: "x" });
  expect(await lab.aos.exec(tab, "const r = await fetch('/api/me'); return r.status")).toBe(401);
  expect(await lab.aos.exec(tab, "new Promise((r) => setTimeout(() => r('later'), 200))")).toBe("later");
  expect(await lab.aos.exec(tab, "document.querySelector('#count')")).toContain('<p id="count">');
  expect(await lab.aos.exec(tab, "input.n * 2", '--input={"n": 21}')).toBe(42);
  expect(await lab.aos.try(["exec", "-", `--tab=${tab}`], "return 1 + 1")).toMatchObject({ code: 0, out: "2" });
  expect(await lab.aos.run("exec", "undefined", `--tab=${tab}`)).toBe("");
});

test("errors: thrown, rejected, syntax, later; each is exit 1 with its message", async ({ lab }) => {
  const { tab, page } = await lab.open("/app");
  const seen = [];
  page.on("pageerror", (e) => seen.push(e.message));
  for (const [script, message] of [
    ["throw new TypeError('sync no')", "TypeError: sync no"],
    ["null.x", "Cannot read properties of null"],
    ["await 0; throw new Error('async no')", "Error: async no"],
    ["Promise.reject(new Error('rejected'))", "Error: rejected"],
    ["const = 3", "SyntaxError"],
  ]) {
    const r = await lab.aos.try(["exec", script, `--tab=${tab}`]);
    expect.soft(r.code, script).toBe(1);
    expect.soft(r.err, script).toContain(message);
    expect.soft(r.out, script).toBe("");
  }
  const json = JSON.parse((await lab.aos.try(["exec", "throw new Error('told')", `--tab=${tab}`, "--json"])).out);
  expect(json).toMatchObject({ ok: false, error: { code: "script", message: expect.stringContaining("told") } });
  expect(await lab.aos.exec(tab, "'still works'")).toBe("still works");
  expect(seen, "errors the page itself saw").toEqual([]);
});

test("runs in the page's own world (MAIN), both ways", async ({ lab }) => {
  const { tab, page } = await lab.open("/app");
  // The script sees what the page's scripts made, a global const included...
  expect(await lab.aos.exec(tab, "[app.version, app.total(4), secret]")).toEqual([7, 8, "a const of the page"]);
  // ...the page sees what the script made...
  await lab.aos.exec(tab, "window.fromAOS = { n: 5 }; app.total = () => 'changed'; return 1");
  expect(await page.evaluate(() => [window.fromAOS.n, window.app.total(4)])).toEqual([5, "changed"]);
  // ...and there are no extension rights in it, nor anything left behind.
  expect(await lab.aos.exec(tab, "typeof chrome === 'undefined' || !chrome.runtime?.id && !chrome.tabs")).toBe(true);
  expect(await page.evaluate(() => Object.getOwnPropertyNames(window).filter((k) => /aos_/.test(k)))).toEqual([]);
});

test("reads and updates the DOM", async ({ lab }) => {
  const { tab, page } = await lab.open("/app");
  expect(await lab.aos.exec(tab, "[...document.querySelectorAll('#list li')].map((e) => e.textContent.trim())")).toEqual(["tea", "milk"]);
  await lab.aos.exec(tab, "document.querySelector('#head').textContent = 'Changed'; document.querySelector('#list').append(Object.assign(document.createElement('li'), {textContent: 'bread'})); return 1");
  await expect(page.locator("#head")).toHaveText("Changed");
  await expect(page.locator("#list li")).toHaveText(["tea", "milk", "bread"]);
  // The page's own handlers answer to it.
  await lab.aos.exec(tab, "document.querySelector('#add').click(); document.querySelector('#add').click(); return 1");
  await expect(page.locator("#count")).toHaveText("2");
});

test("several tabs: each script in its own, at once, answers not mixed up", async ({ lab }) => {
  const tabs = await Promise.all([1, 2, 3, 4].map(() => lab.open("/app")));
  expect(new Set(tabs.map((t) => t.tab)).size).toBe(4);
  // The first asked answers last.
  const got = await Promise.all(tabs.map(({ tab }, i) => lab.aos.exec(tab,
    `window.mine = ${i}; await new Promise((r) => setTimeout(r, ${(4 - i) * 150})); return [mine, location.href]`)));
  expect(got).toEqual(tabs.map((t, i) => [i, t.url]));
  for (const [i, { page }] of tabs.entries()) expect(await page.evaluate(() => window.mine)).toBe(i);

  const listed = JSON.parse(await lab.aos.run("tabs", "--json"));
  expect(JSON.stringify(listed)).toContain(tabs[3].url);
  expect(await lab.aos.try(["exec", "1", "--tab=/app"])).toMatchObject({ code: 4 }); // which one?
  expect(await lab.aos.try(["exec", "1", "--tab=no-such-page"])).toMatchObject({ code: 3 });
  await tabs[0].page.close();
  expect(await lab.aos.try(["exec", "1", `--tab=${tabs[0].tab}`])).toMatchObject({ code: 3 });
});

test("strict security policy: the script runs, the policy still holds", async ({ lab }) => {
  const { tab, page } = await lab.open("/strict");
  expect(await lab.aos.exec(tab, "document.querySelector('#x').textContent = 'changed'; return document.title")).toBe("strict");
  await expect(page.locator("#x")).toHaveText("changed");
  for (const script of ["eval('1')", "fetch('/api/me')", "document.querySelector('#x').innerHTML = '<b>x</b>'"]) {
    expect.soft(await lab.aos.try(["exec", script, `--tab=${tab}`]), script).toMatchObject({ code: 1 });
  }
});

test("pretend login: signs in through a script, then uses the session", async ({ lab }) => {
  const { tab, page } = await lab.open("/login");
  await lab.aos.run("exec", "--recipe=fill", '--input={"#user": "dummy", "#password": "not-a-real-password"}', `--tab=${tab}`);
  await lab.aos.exec(tab, "setTimeout(() => document.querySelector('button').click(), 50); return 1");
  await expect(page.locator("#who")).toHaveText("dummy");
  expect(await lab.aos.exec(tab, "(await fetch('/api/me')).json()")).toEqual({ user: "dummy" });
  // HttpOnly stays HttpOnly.
  expect(await lab.aos.exec(tab, "document.cookie")).toBe("");
});
