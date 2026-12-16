// Run from the repository root with Playwright available to Node.
const { chromium, webkit, devices } = require("playwright");
const assert = require("node:assert/strict");
const { pathToFileURL } = require("node:url");

// Load the very same route and aircraft transforms as the browser bundle.
async function testRoutes() {
  const { buildSync } = require("esbuild");
  const { outputFiles } = buildSync({
    stdin: {
      contents:
        'export * from "./site/route.js"; export {Vector3,Object3D} from "three";',
      resolveDir: process.cwd(),
    },
    bundle: true,
    format: "esm",
    write: false,
    nodePaths: require.resolve.paths("three"),
  });
  const source = Buffer.from(outputFiles[0].contents).toString("base64");
  const { Vector3, Object3D, flightPath, fly } = await import(
    "data:text/javascript;base64," + source
  );
  const aircraft = new Object3D();
  for (const x of [-23, 0, 12, 26]) {
    const lab = new Vector3(x, 5, 9);
    const home = new Vector3(0, 13, 34);
    const routes = [
      flightPath(home, lab, false),
      flightPath(lab, new Vector3(-14, 5, 18), false),
      flightPath(lab, home, true),
    ];
    for (const path of routes) {
      for (let i = 1; i < 100; i++) {
        const u = i / 100;
        fly(aircraft, path, u, 0.4, -0.6);
        const travel = path
          .getPointAt(u + 0.001)
          .sub(path.getPointAt(u - 0.001))
          .normalize();
        const nose = new Vector3(0, 0, -1).applyQuaternion(aircraft.quaternion);
        assert.ok(nose.dot(travel) > 0.99, "plane must face along its path");
      }
    }
    const returning = routes[2];
    assert.ok(returning.getTangentAt(0.5).z > 0);
    assert.ok(returning.getTangentAt(1).z < -0.99);
  }
}

const question = "Why can’t people sign up?";
const names = ["Mira", "Tomás", "Kenji"];
const sources = ["#f41", "#f57", "#f63"];

async function checkStop(page, i) {
  const label = page
    .locator("#chapter")
    .filter({ hasText: names[i] + " shares" });
  await label.waitFor();
  assert.equal(await page.textContent("#goal"), question);
  assert.equal(
    await page.textContent("#clue"),
    await page.textContent(sources[i] + " .ftext"),
  );
}

async function checkAnswer(page) {
  assert.match(await page.textContent(".readout small"), /Tomás asks ChatGPT/);
  assert.equal(await page.textContent(".readout h2"), question);
  assert.match(await page.textContent(".readout p"), /Mira.*Kenji.*keyboard/);
  assert.match(await page.textContent("#exchange"), /See sources/);
}

async function testTour(browser) {
  const page = await browser.newPage({
    ...devices["iPhone 13"],
    reducedMotion: "reduce",
  });
  await page.goto(pathToFileURL("site/index.html").href + "?lite");
  await page.waitForSelector('#still[aria-label="Pause flight"]');
  assert.match(await page.textContent("#goal"), /what your team already knows/);
  await page.getByText("Skip flight →").waitFor();
  assert.match(await page.textContent("#clue"), /Claude.*teammate.*ChatGPT/);
  for (const i of names.keys()) await checkStop(page, i);
  await page.getByText("Sharing with Nōmiso").waitFor();
  await page.getByText(/Looking up what the team shared/).waitFor();
  await page.waitForSelector("#replay");
  await checkAnswer(page);
  assert.equal(await page.evaluate(() => scrollY), 0);
  await page.close();
}

async function testPhone(browser) {
  for (const mode of ["native", "no-webgl", "context-lost"]) {
    const page = await browser.newPage({
      ...devices["iPhone 13"],
      reducedMotion: "no-preference",
    });
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    page.setDefaultTimeout(10000);
    if (mode === "no-webgl")
      await page.addInitScript(() => {
        const get = HTMLCanvasElement.prototype.getContext;
        HTMLCanvasElement.prototype.getContext = function (type, ...args) {
          return type === "webgl2" ? null : get.call(this, type, ...args);
        };
      });
    await page.goto(pathToFileURL("site/index.html").href);
    const flight = page.locator("#flight canvas");
    await flight.waitFor();
    if (mode === "context-lost")
      await flight.evaluate((c) =>
        c.dispatchEvent(new Event("webglcontextlost")),
      );
    if (mode !== "native")
      assert.ok(await flight.evaluate((c) => !!c.getContext("2d")));
    const frame = await flight.screenshot({ scale: "css" });
    await page.waitForTimeout(300);
    assert.ok(
      !frame.equals(await flight.screenshot({ scale: "css" })),
      mode + " static flight",
    );
    await page.tap("#go");
    await page.getByText("Skip flight →").waitFor();
    await page.tap("#go");
    for (let i = 0; i < 3; i++) {
      await page.tap("#go");
      await page.tap("#go");
    }
    await page.tap("#exchange");
    await page.getByText(/Looking up what the team shared/).waitFor();
    await page.waitForSelector("#replay");
    await page.tap(".guide");
    await page.tap(".demo");
    await page.tap("#sync");
    assert.ok(
      await page.evaluate(() => {
        const sky = document.querySelector(".sky").getBoundingClientRect();
        const center = sky.top + sky.height * 0.45;
        return (
          document.querySelector("#sample").getBoundingClientRect().bottom <
            center && center < innerHeight
        );
      }),
      "Sample must leave the brain visible",
    );
    assert.deepEqual(errors, []);
    await page.close();
  }
}

async function test(browser) {
  const guide = await browser.newPage({
    javaScriptEnabled: false,
    colorScheme: "dark",
    viewport: { width: 320, height: 568 },
  });
  await guide.goto(pathToFileURL("site/index.html").href);
  assert.equal(await guide.isVisible(".demo"), false);
  assert.equal(await guide.locator(".chat").count(), 2);
  assert.equal(await guide.locator(".cite").count(), 3);
  assert.equal(await guide.locator("#run a").count(), 2);
  assert.equal(
    await guide.evaluate(() => document.documentElement.scrollWidth),
    320,
  );
  await guide.close();

  const fallback = await browser.newPage();
  await fallback.addInitScript(() => {
    HTMLCanvasElement.prototype.getContext = () => null;
  });
  await fallback.goto(pathToFileURL("site/index.html").href);
  assert.equal(await fallback.locator("img:not([alt])").count(), 0);
  assert.equal(await fallback.isVisible("#flight"), false);
  assert.equal(await fallback.isVisible(".motion"), false);
  assert.ok(
    await fallback.locator(".sky img").evaluate((img) => img.naturalWidth > 0),
  );
  await fallback.setViewportSize({ width: 812, height: 375 });
  await fallback.click(".demo");
  await fallback.click("#sync");
  assert.match(await fallback.textContent("#report"), /Mira.*Kenji/);
  assert.ok(
    await fallback
      .locator("#sample")
      .evaluate((box) => box.scrollHeight <= box.clientHeight),
    "Keep the demo question, answer and close control visible in landscape",
  );
  await fallback.keyboard.press("Escape");
  await fallback.click(".visit");
  await fallback.click("#exchange");
  await checkAnswer(fallback);
  assert.equal(await fallback.isVisible("#return"), false);
  await fallback.close();

  const direct = await browser.newPage({
    viewport: { width: 390, height: 844 },
  });
  await direct.goto(pathToFileURL("site/index.html").href + "#records");
  await direct.click("#exchange");
  await direct.waitForSelector("#replay", { timeout: 15000 });
  await direct.click("#replay");
  await direct.click("#exchange");
  await direct.click(".crew button:last-child");
  assert.match(
    await direct.textContent(".readout small"),
    /Kenji asks Claude Code/,
  );
  assert.equal(
    await direct.evaluate(() => document.documentElement.scrollWidth),
    390,
  );
  await direct.setViewportSize({ width: 844, height: 390 });
  await direct.waitForFunction(
    () =>
      document.querySelector(".console").getBoundingClientRect().bottom <=
      innerHeight,
  );
  await direct.click("#return");
  assert.equal(await direct.locator("#stops .saved").count(), 0);
  await direct.close();

  for (const reducedMotion of ["reduce", "no-preference"]) {
    const page = await browser.newPage({ reducedMotion });
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    page.setDefaultTimeout(5000);
    await page.goto(pathToFileURL("site/index.html").href);
    await page.evaluate(() => document.fonts.ready);
    for (const width of [320, 390, 768, 801, 1024, 1280, 1440]) {
      await page.setViewportSize({ width, height: 850 });
      await page.evaluate(
        () =>
          new Promise((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(resolve)),
          ),
      );
      const fits = await page.evaluate(() => {
        const rect = (selector) =>
          document.querySelector(selector).getBoundingClientRect();
        return (
          document.documentElement.scrollWidth === innerWidth &&
          rect(".sky").right >= innerWidth - 1 &&
          rect(".actions").bottom < rect(".hero").bottom
        );
      });
      assert.ok(fits, "layout at " + width);
    }
    assert.equal(
      await page.getAttribute("#still", "aria-label"),
      "Pause flight",
    );
    if (reducedMotion === "reduce") await page.click("#still");
    await page.click('#stops [data-person="2"]');
    if (reducedMotion !== "reduce") {
      await page.click("#still");
      await page.setViewportSize({ width: 1280, height: 760 });
      await page.evaluate(
        () =>
          new Promise((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(resolve)),
          ),
      );
      assert.match(await page.textContent("#go"), /Skip flight/);
      await page.click("#go");
      assert.equal(
        await page.getAttribute("#still", "aria-label"),
        "Play flight",
      );
    }
    assert.equal(
      await page.getAttribute(".motion", "aria-label"),
      "Play animation",
    );
    for (const i of [2, 0, 1]) {
      await checkStop(page, i);
      await page.click("#go");
    }
    assert.ok(await page.isVisible("#records"));
    assert.equal(await page.isVisible("#stops"), false);
    await page.click("#exchange");
    await checkAnswer(page);
    for (const [i, source] of sources.entries()) {
      await page.locator(".aerials button").nth(i).click();
      assert.equal(
        await page.locator(".crew button").nth(i).getAttribute("aria-pressed"),
        "true",
      );
      assert.ok(
        (await page.textContent(".readout small")).includes(names[i] + " asks"),
      );
      assert.equal(await page.textContent(".readout h2"), question);
      await page.click("#compare");
      assert.equal(
        await page.textContent(".readout p"),
        await page.textContent(source + " .ftext"),
      );
      await page.click("#compare");
    }
    await page.click("#return");
    assert.equal(await page.locator("#stops .saved").count(), 3);
    await page.click("#go");
    await page.click("#exchange");
    assert.equal(new URL(page.url()).hash, "#threads");
    await page.click(".back-room");
    assert.match(
      await page.textContent(".readout small"),
      /Kenji asks Claude Code/,
    );
    await page.click("#return");
    await page.click("#restart");
    assert.equal(await page.locator("#stops .saved").count(), 0);
    await page.evaluate(() =>
      document.querySelector("#top").scrollIntoView({ behavior: "instant" }),
    );
    const motion = page.locator(".motion");
    await motion.waitFor();
    assert.equal(await motion.getAttribute("aria-label"), "Play animation");
    await motion.click();
    await motion.click();
    await page.click(".demo");
    await page.click("#sync");
    assert.equal(await page.textContent("#sync-title"), question);
    assert.match(await page.textContent("#report"), /Mira.*Kenji.*keyboard/);
    assert.equal(await page.isVisible("#sync"), false);
    await page.click("#sample a");
    assert.equal(new URL(page.url()).hash, "#threads");
    for (const [i, source] of sources.entries()) {
      await page.click('.cite[href="' + source + '"]');
      assert.equal(new URL(page.url()).hash, source);
      assert.ok(
        (await page.textContent(source + ":target .fwho")).includes(names[i]),
      );
      assert.ok(
        await page
          .locator(source)
          .evaluate((li) => li.scrollWidth <= li.clientWidth),
      );
    }
    await page.click(".demo");
    assert.ok(await page.isVisible("#sync"));
    await page.keyboard.press("Escape");
    assert.equal(await page.isVisible("#sample"), false);
    assert.deepEqual(errors, []);
    await page.close();
  }
}

(async () => {
  await testRoutes();
  const browser = process.argv.includes("--webkit")
    ? await webkit.launch()
    : await chromium.launch({
        channel: "chrome",
        args: ["--enable-unsafe-swiftshader"],
      });
  try {
    await Promise.all([testTour(browser), testPhone(browser)]);
    await test(browser);
  } finally {
    await browser.close();
  }
})();
