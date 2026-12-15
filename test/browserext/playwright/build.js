import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

// Builds aos from this checkout, unless AOS_BROWSER_EXT_PROGRAM names one.
export default function build() {
  if (process.env.AOS_BROWSER_EXT_PROGRAM) {
    process.env.AOS_E2E_PROGRAM = resolve(process.env.AOS_BROWSER_EXT_PROGRAM);
    return;
  }
  const dir = mkdtempSync(join(tmpdir(), "aos-e2e-bin-"));
  const exe = join(dir, process.platform === "win32" ? "aos.exe" : "aos");
  execFileSync("go", ["build", "-o", exe, "./cmd/aos"], { cwd: join(import.meta.dirname, "../../.."), stdio: "inherit" });
  process.env.AOS_E2E_PROGRAM = exe;
  return () => rmSync(dir, { recursive: true, force: true });
}
