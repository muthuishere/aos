// What the specs share: the real aos, a dummy Chromium profile with the bundled
// extension, and a local site with a pretend login. Playwright only plays the
// person at the browser and looks at the pages; everything under test goes
// through the aos command line.
import { test as base, chromium, expect } from "@playwright/test";
import { spawn } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";

export { expect };
export const EXTENSION = "meklcbamophjdgjcdkafekjdmhkgiegk";

class AOS {
  constructor(home, idle) {
    this.env = {
      ...process.env,
      HOME: home, USERPROFILE: home,
      LOCALAPPDATA: join(home, "local"),
      AOS_CONFIG_DIR: join(home, "config"),
      AOS_NO_SKILL_AUTOINSTALL: "1", // never touch the installed skill
      AOS_HOST: "local",
      AOS_BROWSER_EXT_PORT: "0",
      AOS_BROWSER_EXT_IDLE: String(idle),
    };
    this.listeners = new Set();
  }

  // try runs `aos browser-ext ...` and gives back whatever happened.
  try(args, stdin = "") {
    return new Promise((resolve, reject) => {
      const p = spawn(process.env.AOS_E2E_PROGRAM, ["browser-ext", ...args], { env: this.env });
      let out = "", err = "";
      p.stdout.on("data", (d) => { out += d; });
      p.stderr.on("data", (d) => { err += d; });
      p.on("error", reject);
      p.on("close", (code) => resolve({ code, out: out.trim(), err: err.trim() }));
      p.stdin.on("error", () => {}); // it may end without reading
      p.stdin.end(stdin);
    });
  }

  async run(...args) {
    const r = await this.try(args);
    if (r.code !== 0) throw new Error(`aos browser-ext ${args.join(" ")}: exit ${r.code}\n${r.out}\n${r.err}`);
    return r.out;
  }

  // exec gives the script's value as JSON has it.
  async exec(tab, script, ...more) {
    return JSON.parse(await this.run("exec", script, `--tab=${tab}`, "--json", ...more)).value;
  }

  async status() {
    return JSON.parse(await this.run("status", "--json"));
  }

  // listen starts a listener and waits until it is in the page.
  async listen(tab, script, ...more) {
    const p = spawn(process.env.AOS_E2E_PROGRAM, ["browser-ext", "listen", script, `--tab=${tab}`, ...more], { env: this.env, stdio: ["ignore", "pipe", "pipe"] });
    const l = { process: p, lines: [], err: "" };
    this.listeners.add(p);
    p.stderr.on("data", (d) => { l.err += d; });
    createInterface({ input: p.stdout }).on("line", (line) => l.lines.push(JSON.parse(line)));
    l.ended = new Promise((resolve) => p.on("close", (code) => { this.listeners.delete(p); resolve(code); }));
    l.events = () => l.lines.filter((m) => m.type === "event").map((m) => m.data);
    await expect.poll(() => l.lines[0]?.type ?? l.err, { message: "the listener starts" }).toBe("listening");
    l.id = l.lines[0].sub;
    return l;
  }
}

async function startSite() {
  const page = (title, body) => `<!doctype html><meta charset=utf-8><title>${title}</title>${body}`;
  const pages = {
    "/app": page("app", `
      <h1 id=head>Orders</h1><ul id=list><li>tea<li>milk</ul>
      <button id=add onclick="added()">Add</button><p id=count>0</p>
      <script>
        const secret = "a const of the page"; window.app = { version: 7, total: (n) => n * 2 };
        let n = 0; function added() { document.querySelector("#count").textContent = ++n }
      </script>`),
    "/next": page("next", "<h1>Next</h1>"),
    "/strict": page("strict", "<p id=x>as it was</p>"),
    "/login": page("login", "<form method=post><input name=user id=user><input name=password id=password type=password><button>Sign in</button></form>"),
  };
  const server = createServer(async (req, res) => {
    const { pathname } = new URL(req.url, "http://localhost");
    const user = /session=([\w-]+)/.exec(req.headers.cookie || "")?.[1];
    if (req.method === "POST" && pathname === "/login") {
      let body = "";
      for await (const part of req) body += part;
      const form = new URLSearchParams(body);
      if (form.get("user") !== "dummy" || form.get("password") !== "not-a-real-password") return res.writeHead(403).end("no");
      res.writeHead(303, { Location: "/account", "Set-Cookie": "session=dummy; HttpOnly; Path=/; Max-Age=3600" });
      return res.end();
    }
    if (pathname === "/api/me") {
      res.writeHead(user ? 200 : 401, { "Content-Type": "application/json" });
      return res.end(JSON.stringify({ user: user || null }));
    }
    if (pathname === "/account" && !user) return res.writeHead(303, { Location: "/login" }).end();
    const body = pathname === "/account" ? page("account", `<p id=who>${user}</p>`) : pages[pathname];
    if (!body) return res.writeHead(404).end("none");
    const headers = { "Content-Type": "text/html" };
    if (pathname === "/strict") headers["Content-Security-Policy"] = "default-src 'none'; script-src 'none'; require-trusted-types-for 'script'";
    res.writeHead(200, headers).end(body);
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return { url: `http://127.0.0.1:${server.address().port}`, close: () => { server.closeAllConnections(); server.close(); } };
}

export class Lab {
  static async start({ headless, idle }) {
    const lab = new Lab();
    lab.headless = headless;
    lab.home = await mkdtemp(join(tmpdir(), "aos-e2e-"));
    lab.profile = join(lab.home, "profile");
    lab.aos = new AOS(lab.home, idle);
    lab.site = await startSite();
    // What a person runs. Here it only unpacks the extension and gives the
    // page that tells the extension which profile it is in.
    lab.setup = JSON.parse(await lab.aos.run("install", "--browser=test", `--exe=${chromium.executablePath()}`,
      `--data-dir=${lab.profile}`, "--no-open", "--no-wait", "--json"));
    await lab.openBrowser();
    return lab;
  }

  // --load-extension stands in for "Load unpacked".
  async openBrowser() {
    this.context = await chromium.launchPersistentContext(this.profile, {
      channel: "chromium", headless: this.headless, // the headless shell has no extensions
      args: [`--disable-extensions-except=${this.setup.folder}`, `--load-extension=${this.setup.folder}`],
    });
  }

  // allowUserScripts clicks the real switch on chrome://extensions, in the
  // dummy profile. aos never does this: for a person it is their decision.
  async allowUserScripts(on = true) {
    const page = await this.context.newPage();
    await page.goto(`chrome://extensions/?id=${EXTENSION}`);
    const toggle = page.locator("#allow-user-scripts #crToggle");
    await expect(toggle).toHaveAttribute("aria-pressed", String(!on));
    await toggle.click();
    await expect(toggle).toHaveAttribute("aria-pressed", String(on));
    await page.close();
  }

  async pair() {
    // Re-ensure the server and a fresh setup session right before opening the
    // page so a slow cold browser launch on Windows cannot hit a short idle timer.
    this.setup = JSON.parse(await this.aos.run("install", "--browser=test", `--exe=${chromium.executablePath()}`,
      `--data-dir=${this.profile}`, "--no-open", "--no-wait", "--json"));
    const page = await this.context.newPage();
    await page.goto(this.setup.page);
    await expect.poll(async () => (await this.aos.status()).instances[0]?.labels?.profile, { message: "the extension registers" }).toBeTruthy();
    await page.close();
  }

  // open has aos open the page and finds it again as a Playwright page.
  async open(path) {
    const url = `${this.site.url}${path}${path.includes("?") ? "&" : "?"}t=${++this.opened}`;
    const tab = await this.aos.run("open", url);
    // aos can be done before Playwright has heard of the new page.
    const find = () => this.context.pages().find((p) => p.url() === url);
    await expect.poll(() => !!find(), { message: `a page at ${url}` }).toBe(true);
    return { tab, page: find(), url };
  }
  opened = 0;

  async stop() {
    for (const p of this.aos.listeners) p.kill();
    await this.context?.close().catch(() => {});
    const { code, err } = await this.aos.try(["uninstall", "--all"]);
    this.site.close();
    await rm(this.home, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    if (code !== 0) throw new Error(`uninstall --all: exit ${code}\n${err}`);
  }
}

// lab: one browser for a spec file. Set `idle` (seconds) and `ready` with test.use.
export const test = base.extend({
  idle: [120, { scope: "worker", option: true }],
  ready: [true, { scope: "worker", option: true }],
  lab: [async ({ headless, idle, ready }, use) => {
    const lab = await Lab.start({ headless, idle });
    try {
      if (ready) {
        await lab.allowUserScripts();
        await lab.pair();
      }
      await use(lab);
    } finally {
      await lab.stop();
    }
  }, { scope: "worker", timeout: 60_000 }],
});
