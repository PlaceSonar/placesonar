// Films the animation of the README: the real widget, in front of a running service that
// knows France, with the Base Adresse Nationale. Writes docs/widget.<lang>.gif, and
// docs/widget.<lang>.png (the list, just before the click) for the readers
// who asked for less motion. Needs Docker, Node.js and Playwright:
//
//   python3 widget/example-server.py &
//   npm install --prefix /tmp/pw playwright && npx --prefix /tmp/pw playwright install chromium
//   NODE_PATH=/tmp/pw/node_modules node docs/animation/record.cjs
//
// Optional: SITE (address of example-server.py), PLACESONAR_URL, CHROMIUM (path of the browser).
const { execFileSync } = require("node:child_process");
const { copyFileSync, mkdtempSync, rmSync, writeFileSync } = require("node:fs");
const { tmpdir } = require("node:os");
const path = require("node:path");
const { chromium } = require("playwright");

const SITE = process.env.SITE || "http://localhost:8090";
const SERVICE = process.env.PLACESONAR_URL || "http://localhost:8080";
const FFMPEG = "linuxserver/ffmpeg:version-8.0.1-cli@sha256:c72eaf699cb104e84c5292ee9b2a65bf3110738dec113d7cfcef02d7bc21b056";
const DOCS = path.dirname(__dirname);
const REST = [590, 440]; // the pointer, at the beginning and at the end: no jump when it loops
const WANTED = "8 Rue de la Paix, 75002 Paris, France";

async function film(browser, lang) {
  const out = mkdtempSync(path.join(tmpdir(), "placesonar-animation-"));
  const page = await browser.newPage({ viewport: { width: 744, height: 538 }, deviceScaleFactor: 2 });
  // The page takes the place of the example form: same origin, so same tokens.
  await page.route((url) => url.pathname === "/", (route) => route.fulfill({ path: path.join(__dirname, "form.html") }));
  await page.clock.install();
  await page.goto(`${SITE}/?lang=${lang}&service=${encodeURIComponent(SERVICE)}`);
  await page.clock.pauseAt(Date.now() + 60000); // the widget only searches when the film says so

  // One picture per change, with the time it stays on the screen: multiples of 40 ms, the
  // step of ffmpeg.
  const frames = [];
  const shot = async (ms) => {
    const file = `${String(frames.length).padStart(3, "0")}.png`;
    await page.screenshot({ path: path.join(out, file), caret: "initial" });
    frames.push({ file, ms });
  };
  let at = REST;
  const move = async (x, y, steps) => {
    const [x0, y0] = at;
    for (let i = 1; i <= steps; i++) {
      const t = (1 - Math.cos((Math.PI * i) / steps)) / 2; // starts and stops softly
      await page.mouse.move(x0 + (x - x0) * t, y0 + (y - y0) * t);
      await shot(40);
    }
    at = [x, y];
  };
  const type = async (text) => {
    for (const [i, letter] of Array.from(text).entries()) {
      await page.keyboard.type(letter);
      await shot(letter === " " || i % 5 === 3 ? 120 : 80);
    }
  };
  const suggestions = async (first) => {
    frames.at(-1).ms = 320; // what it takes: 250 ms of silence, then the answer of the service
    await page.clock.runFor(250);
    await page.locator(".placesonar-option").first().filter({ hasText: first }).waitFor();
  };

  await page.mouse.move(...at);
  await shot(600);
  const field = await page.locator("#address").boundingBox();
  await move(field.x + 530, field.y + 26, 9);
  await page.mouse.down();
  await page.mouse.up();
  await shot(320);
  await type("8 rue de la paix");
  await suggestions("8 Rue de la Paix");
  await shot(1000);
  await type(" paris");
  await suggestions(WANTED);
  await shot(880);
  const option = await page.locator(".placesonar-option").first().boundingBox();
  await move(option.x + 380, option.y + 24, 8);
  await shot(640);
  copyFileSync(path.join(out, frames.at(-1).file), path.join(DOCS, `widget.${lang}.png`));
  await page.mouse.down();
  await page.mouse.up();
  await page.locator("#city.filled").waitFor();
  await shot(320);
  await move(...REST, 8);
  await shot(2200);
  await page.close();

  // The last picture is named twice, or ffmpeg forgets how long it stays.
  const list = frames.map(({ file, ms }) => `file ${file}\nduration ${ms / 1000}\n`).join("");
  writeFileSync(path.join(out, "list.txt"), `ffconcat version 1.0\n${list}file ${frames.at(-1).file}\n`);
  execFileSync("docker", ["run", "--rm", "-v", `${out}:/film`, "-w", "/film", FFMPEG, "-v", "error", "-i", "list.txt",
    "-fps_mode", "passthrough", "-filter_complex", "split[a][b];[a]palettegen[p];[b][p]paletteuse=dither=none", "film.gif"]);
  copyFileSync(path.join(out, "film.gif"), path.join(DOCS, `widget.${lang}.gif`));
  rmSync(out, { recursive: true });
  console.log(`docs/widget.${lang}.gif: ${frames.length} pictures, ${frames.reduce((sum, f) => sum + f.ms, 0) / 1000} s`);
}

(async () => {
  const browser = await chromium.launch({
    executablePath: process.env.CHROMIUM,
    // Chromium does not see that the page put in place of the example is a local one too.
    args: ["--disable-features=LocalNetworkAccessChecks"],
  });
  for (const lang of ["en", "fr"]) await film(browser, lang);
  await browser.close();
})();
