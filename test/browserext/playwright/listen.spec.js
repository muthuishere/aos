import { expect, test } from "./harness.js";

// Counts itself in the page, so a test can see when it is cleaned up.
const script = `window.open_ = (window.open_ || 0) + 1
  document.addEventListener("order", (e) => emit(e.detail), { signal })
  return () => { window.open_-- }`;
const fire = (page, detail) => page.evaluate((d) => document.dispatchEvent(new CustomEvent("order", { detail: d })), detail);
const openIn = (page) => page.evaluate(() => window.open_);

test("custom events arrive in order, with their data, until --count", async ({ lab }) => {
  const { tab, page } = await lab.open("/app");
  const l = await lab.aos.listen(tab, script, "--count=3");
  await fire(page, { id: 1, items: ["tea"] });
  await fire(page, "text <b>");
  await fire(page, null);
  expect(await l.ended).toBe(0);
  expect(l.events()).toEqual([{ id: 1, items: ["tea"] }, "text <b>", null]);
  await expect.poll(() => openIn(page)).toBe(0);
});

test("a real click by the person", async ({ lab }) => {
  const { tab, page } = await lab.open("/app");
  const l = await lab.aos.listen(tab, "addEventListener('click', (e) => emit([e.target.id, e.isTrusted]), {signal})", "--count=1");
  await page.bringToFront();
  await page.locator("#add").click();
  expect(await l.ended).toBe(0);
  expect(l.events()).toEqual([["add", true]]);
  await expect(page.locator("#count")).toHaveText("1"); // the page's handler ran too
});

test("async emit, emit.error, and a script that fails", async ({ lab }) => {
  const { tab } = await lab.open("/app");
  const l = await lab.aos.listen(tab, "setTimeout(() => emit('later'), 100); setTimeout(() => emit.error(new Error('went wrong')), 200)", "--timeout=2s");
  expect(await l.ended).toBe(0);
  expect(l.events()).toEqual(["later"]);
  expect(JSON.stringify(l.lines.find((m) => m.type === "error"))).toContain("went wrong");
  const r = await lab.aos.try(["listen", "throw new Error('no start')", `--tab=${tab}`]);
  expect(r).toMatchObject({ code: 1, err: expect.stringContaining("no start") });
  expect(await lab.aos.try(["listen", "void 0", "--count=1", "--timeout=1s", `--tab=${tab}`])).toMatchObject({ code: 3 });
});

test("unlisten ends one and leaves the other; the page is cleaned up", async ({ lab }) => {
  const { tab, page } = await lab.open("/app");
  const [one, two] = [await lab.aos.listen(tab, script), await lab.aos.listen(tab, script)];
  expect(await openIn(page)).toBe(2);
  await fire(page, "both");
  await expect.poll(() => [one.events(), two.events()]).toEqual([["both"], ["both"]]);

  expect(await lab.aos.run("unlisten", one.id)).toBe(one.id);
  expect(await one.ended).toBe(0);
  await expect.poll(() => openIn(page)).toBe(1);
  await fire(page, "second");
  await expect.poll(() => two.events()).toEqual(["both", "second"]);
  expect(one.events()).toEqual(["both"]);

  await lab.aos.run("unlisten", "--all");
  expect(await two.ended).toBe(0);
  await expect.poll(() => openIn(page)).toBe(0);
  expect((await lab.aos.status()).listeners ?? []).toEqual([]);
});

test("listeners in two tabs hear only their own", async ({ lab }) => {
  const a = await lab.open("/app"), b = await lab.open("/app");
  const [la, lb] = [await lab.aos.listen(a.tab, script), await lab.aos.listen(b.tab, script)];
  await fire(a.page, "for a");
  await fire(b.page, "for b");
  await expect.poll(() => [la.events(), lb.events()]).toEqual([["for a"], ["for b"]]);
  await lab.aos.run("unlisten", "--all");
  await Promise.all([la.ended, lb.ended]);
});

test("ends with the command, the page or the tab; --follow goes along", async ({ lab }) => {
  const { tab, page } = await lab.open("/app");
  const killed = await lab.aos.listen(tab, script);
  killed.process.kill("SIGKILL");
  await expect.poll(() => openIn(page)).toBe(0);

  const left = await lab.aos.listen(tab, script);
  const follows = await lab.aos.listen(tab, script, "--follow");
  await page.goto(`${lab.site.url}/next`);
  await left.ended;
  expect(left.lines.at(-1)).toMatchObject({ type: "end", reason: "navigated" });
  await expect.poll(() => follows.lines.at(-1)).toMatchObject({ type: "listening", data: { url: expect.stringContaining("/next") } });
  await fire(page, "on the next page");
  await expect.poll(() => follows.events()).toEqual(["on the next page"]);

  await page.close();
  await follows.ended;
  expect(follows.lines.at(-1)).toMatchObject({ type: "end", reason: "tab_closed" });
});
