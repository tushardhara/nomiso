// Run from the repository root with Playwright available to Node.
const { chromium } = require("playwright");
const assert = require("node:assert/strict");
const { pathToFileURL } = require("node:url");

async function test(browser) {
  const fallback = await browser.newPage();
  await fallback.addInitScript(() => {
    HTMLCanvasElement.prototype.getContext = () => null;
  });
  await fallback.goto(pathToFileURL("site/index.html").href);
  assert.equal(await fallback.isVisible("#flight"), false);
  assert.equal(await fallback.isVisible(".motion"), false);
  assert.ok(
    await fallback.locator(".sky img").evaluate((img) => img.naturalWidth > 0),
  );
  await fallback.click(".demo");
  await fallback.click("#sync");
  assert.match(await fallback.textContent("#report"), /#41/);
  await fallback.close();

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
    await page.click('#stops [data-person="2"]');
    if (reducedMotion !== "reduce") {
      await page.click("#still");
      assert.equal(
        await page.getAttribute("#still", "aria-label"),
        "Play flight",
      );
    }
    for (const id of [63, 41, 57]) {
      assert.match(await page.textContent("#goal"), new RegExp("#" + id));
      await page.click("#go");
    }
    await page.click("#morph");
    assert.equal(await page.isVisible("#stops"), false);
    await page.click("#morph");
    await page.click('#stops [data-person="1"]');
    assert.match(await page.textContent("#chapter"), /#57/);
    await page.click("#go");
    await page.click("#return");
    assert.equal(await page.locator("#stops .saved").count(), 3);
    await page.click("#go");
    await page.click("#go");
    assert.equal(new URL(page.url()).hash, "#threads");
    await page.evaluate(() =>
      document.querySelector("#top").scrollIntoView({ behavior: "instant" }),
    );
    const motion = page.locator(".motion");
    await motion.waitFor();
    assert.equal(
      await motion.getAttribute("aria-label"),
      reducedMotion === "reduce" ? "Play animation" : "Pause animation",
    );
    await motion.click();
    await motion.click();
    await page.click(".demo");
    for (const id of [41, 57, 63]) {
      await page.click("#sync");
      assert.match(await page.textContent("#report"), new RegExp("#" + id));
    }
    await page.click("#sample a");
    assert.equal(new URL(page.url()).hash, "#threads");
    await page.click('[data-cite="41"]');
    assert.equal(new URL(page.url()).hash, "#f41");
    await page.click(".demo");
    assert.ok(await page.isVisible("#sync"));
    await page.keyboard.press("Escape");
    assert.equal(await page.isVisible("#sample"), false);
    assert.deepEqual(errors, []);
    await page.close();
  }
}

(async () => {
  const browser = await chromium.launch({
    channel: "chrome",
    args: ["--enable-unsafe-swiftshader"],
  });
  try {
    await test(browser);
  } finally {
    await browser.close();
  }
})();
