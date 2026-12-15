// Render the hero still, site/assets/island.webp, from the site's own models.
// Run with the development dependencies described in site/README.md.
// orbit.js expects a 1672x941 image with the dome centred at (1200, 425)
// and a radius of about 360 pixels.
const { buildSync } = require("esbuild");
const { chromium } = require("playwright");
const { writeFileSync } = require("node:fs");
const source = buildSync({
  stdin: {
    resolveDir: process.cwd(),
    contents: `
    import * as T from "three";
    import {island} from "./site/islands.js";
    globalThis.models={T,island};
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
      const { T, island } = models;
      const W = 1672,
        H = 941,
        S = 2; // supersample, then scale down once at the end
      const out = document.createElement("canvas");
      out.width = W * S;
      out.height = H * S;
      const ctx = out.getContext("2d");
      ctx.scale(S, S);
      let seed = 7;
      const rand = () => (seed = (seed * 16807) % 2147483647) / 2147483647;

      // Sky and a calm sea on the horizon.
      const horizon = 792;
      const sky = ctx.createLinearGradient(0, 0, 0, horizon);
      sky.addColorStop(0, "#72b8f2");
      sky.addColorStop(0.55, "#b5dcfb");
      sky.addColorStop(1, "#e9f6ff");
      ctx.fillStyle = sky;
      ctx.fillRect(0, 0, W, horizon);
      const sea = ctx.createLinearGradient(0, horizon, 0, H);
      sea.addColorStop(0, "#5fc8e6");
      sea.addColorStop(0.3, "#1a9ad6");
      sea.addColorStop(1, "#0a6db8");
      ctx.fillStyle = sea;
      ctx.fillRect(0, horizon, W, H - horizon);
      ctx.strokeStyle = "#e3fbff";
      ctx.lineCap = "round";
      for (let i = 0; i < 46; i++) {
        const y = horizon + 8 + rand() ** 1.6 * (H - horizon);
        const x = rand() * W,
          len = 8 + (y - horizon) * 0.22 * rand();
        ctx.lineWidth = 1 + (y - horizon) / 70;
        ctx.globalAlpha = 0.55;
        ctx.beginPath();
        ctx.moveTo(x, y);
        ctx.lineTo(x + len, y);
        ctx.stroke();
      }
      ctx.globalAlpha = 1;

      // Toon clouds: an ink edge, a shaded body and a lit top.
      function cloud(x, y, w, puffs, flat = true) {
        const parts = [];
        for (let i = 0; i < puffs; i++) {
          const u = puffs === 1 ? 0.5 : i / (puffs - 1);
          const r = w * (0.13 + 0.12 * Math.sin(Math.PI * u) + 0.05 * rand());
          parts.push([x + (u - 0.5) * w, y - r * (0.35 + 0.5 * rand()), r]);
        }
        ctx.save();
        if (flat) {
          ctx.beginPath();
          ctx.rect(x - w, 0, w * 2, y + 3);
          ctx.clip();
        }
        const pass = (grow, dx, dy, color) => {
          ctx.fillStyle = color;
          for (const [px, py, r] of parts) {
            ctx.beginPath();
            ctx.arc(px + dx * r, py + dy * r, r * grow, 0, 2 * Math.PI);
            ctx.fill();
          }
        };
        pass(1, 0, 0, "#16294c");
        pass(0.965, 0, 0, "#cfe2f6");
        pass(0.86, -0.06, -0.1, "#ffffff");
        ctx.restore();
        if (flat) {
          ctx.fillStyle = "#16294c";
          const left = parts[0][0] - parts[0][2],
            right = parts.at(-1)[0] + parts.at(-1)[2];
          ctx.fillRect(left + 4, y, right - left - 8, 3);
        }
      }

      const renderer = new T.WebGLRenderer({ alpha: true, antialias: true });
      const scene = new T.Scene();
      const light = new T.DirectionalLight(0xfff4d6, 2.35);
      light.position.set(-5, 10, 4);
      scene.add(light, new T.HemisphereLight(0xfffaff, 0xb6cbff, 1.85));
      // Orthographic view of a model, drawn into the still with its target at (x, y).
      function draw(model, x, y, pxPerUnit, elevation, target, frame) {
        const [l, r, t, b] = frame.map((v) => v / pxPerUnit);
        const camera = new T.OrthographicCamera(l, r, t, b, 0.1, 300);
        camera.position.set(
          0,
          target + 30 * Math.sin(elevation),
          30 * Math.cos(elevation),
        );
        camera.lookAt(0, target, 0);
        const w = frame[1] - frame[0],
          h = frame[2] - frame[3];
        renderer.setSize(w * S, h * S, false);
        scene.add(model);
        renderer.render(scene, camera);
        scene.remove(model);
        ctx.drawImage(renderer.domElement, x + frame[0], y - frame[2], w, h);
      }

      // Clouds keep clear of the headline on the left.
      cloud(540, 70, 230, 5);
      cloud(120, 792, 280, 7);
      cloud(500, 792, 210, 5);
      cloud(840, 792, 190, 5);

      // The three teammates' labs, far out on the water.
      [
        [0xfa3541, 260, 846, 15],
        [0xffad09, 520, 812, 10],
        [0x0079ec, 770, 828, 12.5],
      ].forEach(([color, x, y, size]) =>
        draw(island(color), x, y, size, 0.22, 4, [-140, 140, 160, -90]),
      );

      // The hub, drawn flat in the style of the mark: a brain under a glass dome.
      const cx = 1200,
        cy = 425,
        R = 360;
      ctx.lineJoin = ctx.lineCap = "round";
      ctx.strokeStyle = "#13253d";
      const shape = (path, fill, width = 6) => {
        ctx.fillStyle = fill;
        ctx.fill(path);
        if (width) {
          ctx.lineWidth = width;
          ctx.stroke(path);
        }
      };
      const rect = (x, y, w, h) => {
        const p = new Path2D();
        p.rect(x, y, w, h);
        return p;
      };
      // Tower below the dome.
      const tw = 290;
      shape(rect(cx - tw, cy + R - 20, tw * 2, 200), "#fff7da");
      shape(rect(cx - tw, cy + R + 22, tw * 2, 58), "#16739c", 5);
      ctx.fillStyle = "#fff7da";
      for (let x = cx - tw + 36; x < cx + tw; x += 44)
        ctx.fillRect(x - 6, cy + R + 22, 12, 58);
      ctx.lineWidth = 5;
      ctx.stroke(rect(cx - tw, cy + R + 22, tw * 2, 58));
      shape(rect(cx - tw, cy + R + 98, tw * 2, 30), "#ff394b", 5);
      // Brain stem, then the brain from mark.svg at 11.4x.
      const k = 11.4,
        bx = cx - 26 * k,
        by = cy + 30 - 27 * k;
      const stem = new Path2D(
        `M${cx - 30} ${cy + 200}Q${cx - 22} ${cy + 290} ${cx - 52} ${cy + R - 4}H${cx + 52}Q${cx + 22} ${cy + 290} ${cx + 30} ${cy + 200}Z`,
      );
      shape(stem, "#f59197");
      ctx.save();
      ctx.translate(bx, by);
      ctx.scale(k, k);
      ctx.lineWidth = 0.55;
      const leaf = new Path2D("M25 9Q24 3 18 2M25 9Q27 1 36 3Q34 10 25 9");
      const brain = new Path2D(
        "M26 13Q17 6 12 15Q5 15 5 24C-3 33 7 42 14 39Q19 47 26 41Q35 47 39 38C51 38 52 26 46 22Q45 14 39 15Q35 6 26 13Z",
      );
      const folds = new Path2D(
        "M26 13V41M12 15Q10 21 14 22M5 24Q11 23 10 29M14 39Q12 31 20 31M20 21Q23 25 18 27M39 15Q40 22 34 21M46 22Q40 22 41 28M39 38Q40 32 34 32M33 26Q29 29 32 34",
      );
      ctx.fillStyle = "#80cf97";
      ctx.fill(leaf);
      ctx.stroke(leaf);
      ctx.fillStyle = "#ff8298";
      ctx.fill(brain);
      // Toon shading inside the outline: a lit crown and a shaded underside.
      ctx.save();
      ctx.clip(brain);
      ctx.fillStyle = "#e65f7c";
      ctx.beginPath();
      ctx.ellipse(26, 47, 30, 11, 0, 0, 2 * Math.PI);
      ctx.fill();
      ctx.fillStyle = "#ffb0bf";
      for (const [x, y, rx, ry] of [
        [14, 18, 5, 2.4],
        [36, 18, 5, 2.4],
        [8, 26, 2.2, 3],
        [44, 26, 2.2, 3],
      ]) {
        ctx.beginPath();
        ctx.ellipse(x, y, rx, ry, -0.3, 0, 2 * Math.PI);
        ctx.fill();
      }
      ctx.restore();
      ctx.stroke(brain);
      ctx.stroke(folds);
      ctx.restore();
      // Glass, rim highlights and the gold collar.
      const glass = ctx.createRadialGradient(
        cx - 120,
        cy - 130,
        20,
        cx,
        cy,
        R,
      );
      glass.addColorStop(0, "rgba(255,255,255,.12)");
      glass.addColorStop(0.7, "rgba(191,233,251,.1)");
      glass.addColorStop(1, "rgba(127,211,243,.72)");
      // Mast on top of the dome.
      ctx.lineWidth = 9;
      ctx.beginPath();
      ctx.moveTo(cx, cy - R - 20);
      ctx.lineTo(cx, cy - R - 92);
      ctx.stroke();
      const ball = new Path2D();
      ball.arc(cx, cy - R - 100, 17, 0, 2 * Math.PI);
      shape(ball, "#ffbe16", 6);
      const cap = new Path2D();
      cap.ellipse(cx, cy - R + 4, 74, 26, 0, Math.PI, 2 * Math.PI);
      cap.closePath();
      shape(cap, "#ff394b", 6);
      const dome = new Path2D();
      dome.arc(cx, cy, R, 0, 2 * Math.PI);
      shape(dome, glass, 7);
      ctx.strokeStyle = "#ffffff";
      ctx.lineWidth = 26;
      ctx.beginPath();
      ctx.arc(cx, cy, R - 46, 1.12 * Math.PI, 1.42 * Math.PI);
      ctx.stroke();
      ctx.fillStyle = "#ffffff";
      ctx.beginPath();
      ctx.arc(cx - 0.86 * (R - 46), cy - 0.22 * (R - 46), 12, 0, 2 * Math.PI);
      ctx.fill();
      ctx.strokeStyle = "#13253d";
      const collar = new Path2D();
      collar.ellipse(cx, cy + R - 14, tw + 40, 42, 0, 0, 2 * Math.PI);
      shape(collar, "#ffbe16", 7);
      ctx.globalAlpha = 0.3;
      ctx.lineWidth = 4;
      ctx.beginPath();
      ctx.ellipse(cx, cy + R - 24, tw + 22, 26, 0, 0.1 * Math.PI, 0.9 * Math.PI);
      ctx.stroke();
      ctx.globalAlpha = 1;

      // A bank of cloud around the foot of the tower.
      cloud(1010, 960, 330, 6, false);
      cloud(1330, 975, 420, 7, false);
      cloud(1620, 930, 260, 5, false);

      const small = document.createElement("canvas");
      small.width = W;
      small.height = H;
      const sctx = small.getContext("2d");
      sctx.imageSmoothingQuality = "high";
      sctx.drawImage(out, 0, 0, W, H);
      return small.toDataURL("image/webp", 0.9).split(",")[1];
    });
    writeFileSync(
      process.argv[2] || "site/assets/island.webp",
      Buffer.from(image, "base64"),
    );
  } finally {
    await browser.close();
  }
})();
