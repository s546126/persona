// The cloud panel at /cloud (docs/design/machine-cloud-ops.md "The panel"), at a desktop width (1280) and a phone's
// (390), light and dark: every state side by side, the question before a computer is kept online, linking a server,
// an uninstalled provider that offers only connecting again, no provider at all, and a hub without the new parts.
// Saves a screenshot of each.
//
//   MOCK_CLOUD_PANEL=1 PORT=<port> python3 scripts/mock/mock_hub.py &
//   (cd web && PERSONA_HUB_URL=http://127.0.0.1:<port> npx vite --port <web port> --strictPort --host 127.0.0.1 &)
//   node web/e2e/cloud-panel.mjs http://127.0.0.1:<web port> <artifact directory> --hub http://127.0.0.1:<port> [--lang en|zh-Hans|ja] [--chromium <executable>]
//
// Everything is the fake hub's (scripts/mock/cloud_panel_mock.py): no provider is asked and no server is started.
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { chromium } from "playwright-core";

const args = process.argv.slice(2);
const flag = (name, fallback) => (args.includes(name) ? args[args.indexOf(name) + 1] : fallback);
const [base, out] = args;
const hub = flag("--hub");
const lang = flag("--lang", "en");
const executable = flag("--chromium");
if (!base || !out || !hub || ![base, hub].every((u) => ["127.0.0.1", "localhost"].includes(new URL(u).hostname))) {
  console.error("usage: node web/e2e/cloud-panel.mjs <loopback web URL> <artifact directory> --hub <loopback mock URL> [--lang …] [--chromium …]");
  process.exit(2);
}
mkdirSync(out, { recursive: true });
const watchdog = setTimeout(() => { console.log("VERDICT TIMEOUT cloud panel"); process.exit(2); }, 600_000);
const failures = [];
const check = (ok, what, detail = "") => {
  console.log(`${ok ? "ok  " : "FAIL"} ${what}${detail ? `: ${detail}` : ""}`);
  if (!ok) failures.push(what);
};
const mock = async (query = "") => (await fetch(`${hub}/mock/cloud_panel${query}`)).json();
const browser = await chromium.launch(executable ? { executablePath: executable, headless: true } : { channel: "chrome", headless: true });

for (const theme of ["light", "dark"]) {
  for (const width of [1280, 390]) {
    const name = `${theme}-${width}`;
    const phone = width < 600;
    const context = await browser.newContext({ viewport: { width, height: phone ? 844 : 900 }, deviceScaleFactor: phone ? 2 : 1, hasTouch: phone });
    await context.addInitScript(([t, l]) => {
      localStorage.setItem("persona.theme", t);
      localStorage.setItem("persona.language", l);
    }, [theme, lang]);
    const page = await context.newPage();
    const errors = [];
    page.on("pageerror", (e) => errors.push(String(e)));
    const shot = (what, fullPage = false) => page.screenshot({ path: join(out, `${name}-${what}.png`), fullPage });
    const at = (key) => page.locator(`[data-cloud-server$="/${key}"]`);
    const go = async (scenario, ready) => {
      await mock(`?scenario=${scenario}`);
      await page.goto(`${base}/cloud`);
      await page.waitForSelector(ready);
    };
    await page.goto(`${base}/settings?token=mock`);
    await page.waitForSelector("aside, nav");

    await go("full", "[data-cloud-server]");
    await page.waitForFunction(() => document.querySelectorAll("[data-cloud-server]").length === 7);
    check((await page.locator("[data-needs-owner]").count()) === 2, `${name}: two servers need the owner`);
    const first = await page.locator("[data-cloud-server]").first().getAttribute("data-needs-owner");
    check(first === "true", `${name}: what needs the owner comes first`);
    check((await at("droplet-9").locator("[data-testid=cloud-connect-again]").count()) === 1, `${name}: an uninstalled provider offers connecting again`);
    check((await at("droplet-9").locator("[data-testid=cloud-keep-switch], [data-testid=cloud-start]").count()) === 0, `${name}: and nothing that acts on the server`);
    const wide = await page.evaluate(() => [...document.querySelectorAll("[data-testid=cloud-panel] *")].filter((e) => e.getBoundingClientRect().right > innerWidth + 1).length);
    check(wide === 0, `${name}: nothing is wider than the page`, String(wide));
    await shot("panel");
    await page.locator("[data-testid=cloud-providers]").scrollIntoViewIfNeeded();
    await shot("providers");

    await at("droplet-9").scrollIntoViewIfNeeded();
    await at("i-0abc").locator("[data-testid=cloud-keep-limits]").click();
    await page.waitForSelector("[data-testid=cloud-keep-dialog]");
    await shot("keep-online");
    check((await mock()).requests.length === 0, `${name}: opening the question asks nothing of the hub`);
    await page.locator("[data-testid=cloud-keep-confirm]").click();
    await page.waitForSelector("[data-testid=cloud-keep-dialog]", { state: "detached" });
    const kept = (await mock()).requests.at(-1);
    check(kept?.body?.on === true && kept?.body?.confirm === true, `${name}: keeping online is sent with its yes`);

    await at("i-0123").locator("[data-testid=cloud-link-to]").click();
    await page.waitForSelector('[role="menuitem"]');
    await shot("link");
    await page.keyboard.press("Escape");

    await go("empty", "[data-testid=cloud-add-provider]");
    await shot("empty");
    await go("old_hub", "[data-cloud-server]");
    check((await page.locator("[data-testid=cloud-keep-switch]").count()) === 0, `${name}: no switch on a hub without it`);
    check(errors.length === 0, `${name}: no page errors`, errors.join(" | "));
    await context.close();
  }
}
await browser.close();
clearTimeout(watchdog);
console.log(failures.length ? `VERDICT FAIL ${failures.length}` : "VERDICT PASS cloud panel");
process.exit(failures.length ? 1 : 0);
