// Bake the site's own models into one transparent atlas for non-WebGL phones.
// Run with the development dependencies described in site/README.md.
const { buildSync } = require("esbuild");
const { chromium } = require("playwright");
const { writeFileSync } = require("node:fs");
const source = buildSync({
  stdin: {
    resolveDir: process.cwd(),
    contents: `
    import * as T from "three";
    import {aircraft,island} from "./site/islands.js";
    import {pod,colors} from "./site/satellites.js";
    globalThis.models={T,aircraft,island,pod,colors};
  `,
  },
  nodePaths: require.resolve.paths("three"),
  bundle: true,
  write: false,
});
(async () => {
  const browser = await chromium.launch({
    channel: "chrome",
    args: ["--enable-unsafe-swiftshader"],
  });
  try {
    const page = await browser.newPage();
    await page.addScriptTag({ content: source.outputFiles[0].text });
    const image = await page.evaluate(() => {
      const { T, aircraft, island, pod, colors } = models;
      const renderer = new T.WebGLRenderer({ alpha: true, antialias: true });
      const atlas = document.createElement("canvas");
      atlas.width = 2048;
      atlas.height = 1536;
      const ctx = atlas.getContext("2d");
      const scene = new T.Scene();
      const light = new T.DirectionalLight(0xfff4d6, 2.35);
      light.position.set(-5, 10, 4);
      scene.add(light, new T.HemisphereLight(0xfffaff, 0xb6cbff, 1.85));
      function bake(model, x, y, size, span, elevation, center) {
        const r = span / 2;
        const camera = new T.OrthographicCamera(-r, r, r, -r, 0.1, 300);
        camera.position.set(
          0,
          center + 30 * Math.sin(elevation),
          30 * Math.cos(elevation),
        );
        camera.lookAt(0, center, 0);
        renderer.setSize(size, size);
        scene.add(model);
        renderer.render(scene, camera);
        ctx.drawImage(renderer.domElement, x, y);
        scene.remove(model);
      }
      [0xf13d48, 0xfa3541, 0xffad09, 0x0079ec].forEach((c, i) =>
        bake(island(c, i === 0), 512 * i, 0, 512, 17, 0.26, 5.8),
      );
      const { body } = aircraft();
      for (let i = 0; i < 24; i++) {
        body.rotation.y = (i * Math.PI) / 12;
        bake(
          body,
          (i % 8) * 256,
          512 + Math.floor(i / 8) * 256,
          256,
          6.8,
          0.37,
          0,
        );
      }
      colors.forEach((c, i) => {
        const craft = pod(c);
        craft.scale.setScalar(0.1);
        bake(craft, i * 256, 1280, 256, 13, 0.09, 0);
      });
      return atlas.toDataURL("image/webp", 0.94).split(",")[1];
    });
    writeFileSync("site/assets/flight.webp", Buffer.from(image, "base64"));
  } finally {
    await browser.close();
  }
})();
