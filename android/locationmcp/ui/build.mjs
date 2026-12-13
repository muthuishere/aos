// node build.mjs --out <dir> --version 1.1.0 --code 2 --level 2 [--zip file.zip]
// level 1 is the baseline that ships inside the APK; level 2 adds the logic-tools panel. Same source, compile-time switch,
// so the level 1 bundle contains none of level 2's code.
import { build } from "esbuild";
import { cpSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const arg = (n, d) => { const i = process.argv.indexOf("--" + n); return i > 0 ? process.argv[i + 1] : d; };
const out = resolve(arg("out", join(here, "dist")));
const version = arg("version", "0.0.0"), code = Number(arg("code", "1")), level = Number(arg("level", "2"));
rmSync(out, { recursive: true, force: true }); mkdirSync(out, { recursive: true });
await build({
  entryPoints: [join(here, "src/main.jsx")], bundle: true, minify: true, outfile: join(out, "app.js"), format: "iife", target: ["chrome100"],
  jsx: "automatic", define: { "process.env.NODE_ENV": '"production"', __UI_LEVEL__: String(level), __UI_VERSION__: JSON.stringify(version) }, legalComments: "none",
});
cpSync(join(here, "src/index.html"), join(out, "index.html")); cpSync(join(here, "src/app.css"), join(out, "app.css"));
writeFileSync(join(out, "bundle.json"), JSON.stringify({ version, code, level, min_bridge_api: 1 }) + "\n");
const zip = arg("zip", "");
if (zip) { rmSync(resolve(zip), { force: true }); execFileSync("zip", ["-X", "-q", "-r", resolve(zip), "."], { cwd: out }); }
console.log("built", { out, version, code, level, zip: zip || undefined });
