import { expect, test } from "./harness.js";

const IDLE = 5;
test.use({ idle: IDLE, ready: false });
test.describe.configure({ mode: "serial" }); // one story, in this order

test("registers by itself; scripts wait for the person's switch", async ({ lab }) => {
  await lab.pair();
  const [instance, ...others] = (await lab.aos.status()).instances;
  expect(others).toEqual([]);
  expect(instance).toMatchObject({ app: "browser", connected: true, labels: { browser: "test", profile: "Default", data_dir: lab.profile } });
  expect(instance.capabilities).toContain("tabs");
  expect(instance.capabilities).not.toContain("exec");

  const { tab } = await lab.open("/app"); // needs no switch
  const r = await lab.aos.try(["exec", "1", `--tab=${tab}`]);
  expect(r).toMatchObject({ code: 6, err: expect.stringContaining("Allow user scripts") });

  await lab.allowUserScripts();
  await expect.poll(async () => (await lab.aos.status()).instances[0].capabilities).toEqual(expect.arrayContaining(["exec", "listen"]));
  expect(await lab.aos.exec(tab, "document.title")).toBe("app");
});

test("the server stops when idle; the next command starts it and the tab is as it was", async ({ lab }) => {
  const { tab, page } = await lab.open("/app");
  await lab.aos.exec(tab, "window.kept = 'kept'; return 1");
  const first = (await lab.aos.status()).server.pid;
  const since = Date.now();
  // Connected browser and status calls all the while: neither is work.
  await expect.poll(async () => (await lab.aos.status()).running, { timeout: 15_000 }).toBe(false);
  expect(Date.now() - since).toBeGreaterThan((IDLE - 2) * 1000);

  expect(await lab.aos.exec(tab, "window.kept")).toBe("kept");
  expect(await page.evaluate(() => window.kept)).toBe("kept");
  const st = await lab.aos.status();
  expect(st.running).toBe(true);
  expect(st.server.pid).not.toBe(first);
  expect(st.instances).toHaveLength(1);
});

test("a long script and an open listener keep it up", async ({ lab }) => {
  const { tab, page } = await lab.open("/app");
  const pid = (await lab.aos.status()).server.pid;
  expect(await lab.aos.exec(tab, `new Promise((r) => setTimeout(() => r("slow"), ${(IDLE + 2) * 1000}))`)).toBe("slow");
  const l = await lab.aos.listen(tab, "document.addEventListener('late', () => emit('heard'), {signal})");
  await page.waitForTimeout((IDLE + 2) * 1000);
  await page.evaluate(() => document.dispatchEvent(new Event("late")));
  await expect.poll(() => l.events()).toEqual(["heard"]);
  expect((await lab.aos.status()).server.pid).toBe(pid);
  await lab.aos.run("unlisten", "--all");
  await l.ended;
});

test("the server is killed: the listener ends, its page is cleaned up, the next command works", async ({ lab }) => {
  const { tab, page } = await lab.open("/app");
  const l = await lab.aos.listen(tab, "window.on = true; return () => { window.on = false }");
  const { pid } = (await lab.aos.status()).server;
  process.kill(pid, "SIGKILL");
  expect(await l.ended).not.toBe(0);
  await expect.poll(() => page.evaluate(() => window.on)).toBe(false);
  expect(await lab.aos.exec(tab, "document.title")).toBe("app");
  expect((await lab.aos.status()).server.pid).not.toBe(pid);
});

test("the browser restarts: same profile, switch and login; it comes back by itself", async ({ lab }) => {
  const { tab, page } = await lab.open("/login");
  await lab.aos.exec(tab, "document.querySelector('#user').value = 'dummy'; document.querySelector('#password').value = 'not-a-real-password'; setTimeout(() => document.querySelector('button').click(), 50); return 1");
  await expect(page.locator("#who")).toHaveText("dummy");
  const { id } = (await lab.aos.status()).instances[0];

  await lab.context.close();
  await expect.poll(async () => (await lab.aos.try(["tabs"])).code).toBe(6);
  await lab.openBrowser(); // no setup page and no switch this time

  const again = await lab.open("/account");
  expect(await lab.aos.exec(again.tab, "(await fetch('/api/me')).json()")).toEqual({ user: "dummy" });
  const { instances } = await lab.aos.status();
  expect(instances.map((i) => i.id)).toEqual([id]);
});
