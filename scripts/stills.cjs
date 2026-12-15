// Draw the two 1672x941 stills from the Nōmiso mark and the site's own models:
// site/assets/island.webp (hero) and site/assets/records.webp (records room).
// Run with the development dependencies described in site/README.md.
// orbit.js expects the hero dome centred at (1200, 425) with a radius of about
// 360 pixels. memory.js expects the records brain 50% across and 38% down.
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
    const images = await page.evaluate(() => {
      const { T, island } = models;
      const W = 1672,
        H = 941,
        S = 2, // supersample, then scale down once at the end
        ink = "#13253d";
      const out = document.createElement("canvas");
      out.width = W * S;
      out.height = H * S;
      const ctx = out.getContext("2d");
      let seed;
      const rand = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
      const shape = (path, fill, width = 6, stroke = ink) => {
        if (fill) {
          ctx.fillStyle = fill;
          ctx.fill(path);
        }
        if (width) {
          ctx.lineWidth = width;
          ctx.strokeStyle = stroke;
          ctx.stroke(path);
        }
      };
      const box = (x, y, w, h, r = 0) => {
        const p = new Path2D();
        p.roundRect(x, y, w, h, r);
        return p;
      };
      // The brain from mark.svg at k times its size, centred on (x, y),
      // with a stem down to `foot`.
      function brain(x, y, k, foot) {
        const top = y + 14 * k,
          mid = (top + foot) / 2 + 20;
        const stem = new Path2D(
          `M${x - 30} ${top}Q${x - 22} ${mid} ${x - 52} ${foot}H${x + 52}Q${x + 22} ${mid} ${x + 30} ${top}Z`,
        );
        shape(stem, "#f59197");
        ctx.save();
        ctx.translate(x - 26 * k, y - 27 * k);
        ctx.scale(k, k);
        ctx.lineWidth = 0.55;
        ctx.strokeStyle = ink;
        const leaf = new Path2D("M25 9Q24 3 18 2M25 9Q27 1 36 3Q34 10 25 9");
        const lobes = new Path2D(
          "M26 13Q17 6 12 15Q5 15 5 24C-3 33 7 42 14 39Q19 47 26 41Q35 47 39 38C51 38 52 26 46 22Q45 14 39 15Q35 6 26 13Z",
        );
        const folds = new Path2D(
          "M26 13V41M12 15Q10 21 14 22M5 24Q11 23 10 29M14 39Q12 31 20 31M20 21Q23 25 18 27M39 15Q40 22 34 21M46 22Q40 22 41 28M39 38Q40 32 34 32M33 26Q29 29 32 34",
        );
        ctx.fillStyle = "#80cf97";
        ctx.fill(leaf);
        ctx.stroke(leaf);
        ctx.fillStyle = "#ff8298";
        ctx.fill(lobes);
        // Toon shading inside the outline: a lit crown and a shaded underside.
        ctx.save();
        ctx.clip(lobes);
        ctx.fillStyle = "#e65f7c";
        ctx.beginPath();
        ctx.ellipse(26, 47, 30, 11, 0, 0, 2 * Math.PI);
        ctx.fill();
        ctx.fillStyle = "#ffb0bf";
        for (const [lx, ly, rx, ry] of [
          [14, 18, 5, 2.4],
          [36, 18, 5, 2.4],
          [8, 26, 2.2, 3],
          [44, 26, 2.2, 3],
        ]) {
          ctx.beginPath();
          ctx.ellipse(lx, ly, rx, ry, -0.3, 0, 2 * Math.PI);
          ctx.fill();
        }
        ctx.restore();
        ctx.stroke(lobes);
        ctx.stroke(folds);
        ctx.restore();
      }
      const small = document.createElement("canvas");
      small.width = W;
      small.height = H;
      const sctx = small.getContext("2d");
      sctx.imageSmoothingQuality = "high";
      function save() {
        sctx.clearRect(0, 0, W, H);
        sctx.drawImage(out, 0, 0, W, H);
        return small.toDataURL("image/webp", 0.9).split(",")[1];
      }

      // Hero: sky, sea and the three labs, with the hub on the right.
      ctx.setTransform(S, 0, 0, S, 0, 0);
      seed = 7;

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
      // Tower below the dome.
      const tw = 290;
      shape(box(cx - tw, cy + R - 20, tw * 2, 200), "#fff7da");
      shape(box(cx - tw, cy + R + 22, tw * 2, 58), "#16739c", 5);
      ctx.fillStyle = "#fff7da";
      for (let x = cx - tw + 36; x < cx + tw; x += 44)
        ctx.fillRect(x - 6, cy + R + 22, 12, 58);
      shape(box(cx - tw, cy + R + 22, tw * 2, 58), null, 5);
      shape(box(cx - tw, cy + R + 98, tw * 2, 30), "#ff394b", 5);
      brain(cx, cy + 30, 11.4, cy + R - 4);
      // Glass, rim highlights and the gold collar.
      const glass = ctx.createRadialGradient(cx - 120, cy - 130, 20, cx, cy, R);
      glass.addColorStop(0, "rgba(255,255,255,.12)");
      glass.addColorStop(0.7, "rgba(191,233,251,.1)");
      glass.addColorStop(1, "rgba(127,211,243,.72)");
      // Mast on top of the dome.
      const mast = new Path2D(`M${cx} ${cy - R - 20}V${cy - R - 92}`);
      shape(mast, null, 9);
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
      const collar = new Path2D();
      collar.ellipse(cx, cy + R - 14, tw + 40, 42, 0, 0, 2 * Math.PI);
      shape(collar, "#ffbe16", 7);
      ctx.globalAlpha = 0.3;
      ctx.strokeStyle = ink;
      ctx.lineWidth = 4;
      ctx.beginPath();
      ctx.ellipse(
        cx,
        cy + R - 24,
        tw + 22,
        26,
        0,
        0.1 * Math.PI,
        0.9 * Math.PI,
      );
      ctx.stroke();
      ctx.globalAlpha = 1;

      // A bank of cloud around the foot of the tower.
      cloud(1010, 960, 330, 6, false);
      cloud(1330, 975, 420, 7, false);
      cloud(1620, 930, 260, 5, false);

      const hero = save();

      // Records room: the same brain in a tank, between galleries of notebooks.
      ctx.setTransform(S, 0, 0, S, 0, 0);
      seed = 11;
      {
        const cx = 836;
        // Chamber and the glow of the tank.
        ctx.fillStyle = "#0c1927";
        ctx.fillRect(0, 0, W, H);
        const glow = ctx.createRadialGradient(cx, 330, 40, cx, 330, 760);
        glow.addColorStop(0, "#2a8f96");
        glow.addColorStop(0.45, "#173f55");
        glow.addColorStop(1, "#0c1927");
        ctx.fillStyle = glow;
        ctx.fillRect(0, 0, W, H);

        // Shelves of notebooks on both walls, three galleries high.
        const spines = [
          "#b0284f",
          "#2b5a78",
          "#ffad09",
          "#fa3541",
          "#0079ec",
          "#80cf97",
          "#fff7da",
          "#f28aa3",
          "#8fb8d4",
        ];
        for (const side of [-1, 1]) {
          for (let tier = 0; tier < 4; tier++) {
            const top = 40 + tier * 168,
              h = 120;
            // Galleries narrow toward the tank so the room reads as a ring.
            const inner = 470 - tier * 6,
              x0 = side < 0 ? -10 : W - inner,
              x1 = side < 0 ? inner : W + 10;
            shape(box(x0, top, x1 - x0, h + 16), "#2b2030", 5);
            for (let row = 0; row < 2; row++) {
              const base = top + 12 + (row + 1) * (h / 2) - 4;
              let x = x0 + 14;
              while (x < x1 - 14) {
                const w = 9 + rand() * 11,
                  bh = h / 2 - 16 - rand() * 14;
                if (x + w > x1 - 14) break;
                ctx.fillStyle = spines[Math.floor(rand() * spines.length)];
                ctx.globalAlpha = 0.5 + 0.35 * (1 - tier / 4);
                ctx.fillRect(x, base - bh, w, bh);
                ctx.globalAlpha = 1;
                x += w + 2;
              }
              ctx.fillStyle = "#5a3b33";
              ctx.fillRect(x0, base, x1 - x0, 7);
            }
            // Gallery rail.
            ctx.strokeStyle = ink;
            ctx.lineWidth = 11;
            ctx.beginPath();
            ctx.moveTo(x0, top + h + 30);
            ctx.lineTo(x1, top + h + 30);
            ctx.stroke();
            ctx.strokeStyle = "#ffbe16";
            ctx.lineWidth = 5;
            ctx.stroke();
            for (let x = x0 + 30; x < x1; x += 64) {
              ctx.fillStyle = "#ffbe16";
              ctx.fillRect(x - 2, top + h + 30, 4, 18);
            }
            // Posts between bays and a hanging lamp in each.
            for (let k = 0; k < 3; k++) {
              const px = side < 0 ? 150 + k * 160 : W - 150 - k * 160;
              if (px > x0 && px < x1) {
                ctx.fillStyle = ink;
                ctx.fillRect(px - 5, top, 10, h + 16);
              }
              const lx = px - side * 80,
                ly = top + 34;
              if (lx < x0 + 20 || lx > x1 - 20) continue;
              const lamp = ctx.createRadialGradient(lx, ly, 2, lx, ly, 38);
              lamp.addColorStop(0, "rgba(255,214,120,.75)");
              lamp.addColorStop(1, "rgba(255,214,120,0)");
              ctx.fillStyle = lamp;
              ctx.fillRect(lx - 38, ly - 38, 76, 76);
              ctx.strokeStyle = ink;
              ctx.lineWidth = 3;
              ctx.beginPath();
              ctx.moveTo(lx, top);
              ctx.lineTo(lx, ly - 7);
              ctx.stroke();
              const bulb = new Path2D();
              bulb.arc(lx, ly, 7, 0, 2 * Math.PI);
              shape(bulb, "#ffd678", 3);
            }
          }
        }

        // Light from the skylight.
        ctx.fillStyle = "rgba(220,255,250,.07)";
        for (const [a, b] of [
          [-260, -120],
          [-60, 70],
          [140, 260],
        ]) {
          ctx.beginPath();
          ctx.moveTo(cx + a * 0.4, 0);
          ctx.lineTo(cx + b * 0.4, 0);
          ctx.lineTo(cx + b * 1.6, 600);
          ctx.lineTo(cx + a * 1.6, 600);
          ctx.fill();
        }

        // Pipes from the base out to the galleries.
        const pipe = (pts, color) => {
          const p = new Path2D();
          p.moveTo(...pts[0]);
          p.bezierCurveTo(...pts[1], ...pts[2], ...pts[3]);
          shape(p, null, 30);
          shape(p, null, 20, color);
        };
        for (const s of [-1, 1]) {
          pipe(
            [
              [cx + s * 300, 640],
              [cx + s * 420, 640],
              [cx + s * 430, 520],
              [cx + s * 560, 500],
            ],
            "#e83535",
          );
          pipe(
            [
              [cx + s * 330, 660],
              [cx + s * 470, 670],
              [cx + s * 520, 600],
              [cx + s * 700, 590],
            ],
            "#ffbe16",
          );
        }

        // The tank.
        const tx = cx - 300,
          tw = 600,
          ty = 28,
          th = 560;
        const tank = box(tx, ty, tw, th, 36);
        const water = ctx.createLinearGradient(tx, 0, tx + tw, 0);
        water.addColorStop(0, "rgba(64,224,208,.55)");
        water.addColorStop(0.5, "rgba(120,240,225,.35)");
        water.addColorStop(1, "rgba(30,170,180,.6)");
        shape(tank, water, 0);

        brain(cx, 358, 10, ty + th);

        // Glass highlights, outline and gold caps.
        ctx.strokeStyle = "rgba(255,255,255,.55)";
        ctx.lineWidth = 18;
        ctx.beginPath();
        ctx.moveTo(tx + 60, ty + 70);
        ctx.lineTo(tx + 60, ty + th - 70);
        ctx.stroke();
        ctx.lineWidth = 7;
        ctx.beginPath();
        ctx.moveTo(tx + 96, ty + 90);
        ctx.lineTo(tx + 96, ty + 220);
        ctx.stroke();
        shape(tank, null, 7);
        shape(box(tx - 26, ty - 22, tw + 52, 40, 16), "#ffbe16");
        shape(box(tx - 30, ty + th - 14, tw + 60, 40, 16), "#ffbe16");

        // Base below the tank, after the hub tower.
        const bx = cx - 330,
          bw = 660,
          btop = ty + th + 26;
        shape(box(bx, btop, bw, 140), "#fff7da");
        shape(box(bx, btop + 18, bw, 44), "#16739c", 5);
        ctx.fillStyle = "#fff7da";
        for (let x = bx + 34; x < bx + bw; x += 44)
          ctx.fillRect(x - 6, btop + 18, 12, 44);
        shape(box(bx, btop + 18, bw, 44), null, 5);
        shape(box(bx, btop + 78, bw, 24), "#e83535", 5);
        shape(box(bx, btop, bw, 140), null, 6);

        // Walkway toward the tank.
        const floor = new Path2D();
        floor.moveTo(cx - 140, btop + 140);
        floor.lineTo(cx + 140, btop + 140);
        floor.lineTo(cx + 420, H);
        floor.lineTo(cx - 420, H);
        floor.closePath();
        shape(floor, "#22384d", 6);
        ctx.strokeStyle = "rgba(143,184,212,.35)";
        ctx.lineWidth = 3;
        for (let i = 1; i < 6; i++) {
          const u = i / 6,
            y = btop + 140 + (H - btop - 140) * u * u,
            half = 140 + 280 * u * u;
          ctx.beginPath();
          ctx.moveTo(cx - half, y);
          ctx.lineTo(cx + half, y);
          ctx.stroke();
        }
        for (const s of [-1, 1]) {
          ctx.strokeStyle = ink;
          ctx.lineWidth = 12;
          const rail = () => {
            ctx.beginPath();
            ctx.moveTo(cx + s * 150, btop + 108);
            ctx.lineTo(cx + s * 450, H - 70);
          };
          rail();
          ctx.stroke();
          ctx.strokeStyle = "#ffbe16";
          ctx.lineWidth = 6;
          rail();
          ctx.stroke();
          for (let i = 0; i <= 4; i++) {
            const u = i / 4,
              x = cx + s * (150 + 300 * u),
              y = btop + 108 + (H - 70 - btop - 108) * u;
            ctx.strokeStyle = ink;
            ctx.lineWidth = 10;
            ctx.beginPath();
            ctx.moveTo(x, y);
            ctx.lineTo(x, y + 30 + 40 * u);
            ctx.stroke();
            ctx.strokeStyle = "#ffbe16";
            ctx.lineWidth = 5;
            ctx.stroke();
          }
        }
      }
      return { hero, records: save() };
    });
    const dir = process.argv[2] || "site/assets";
    for (const [name, data] of [
      ["island", images.hero],
      ["records", images.records],
    ])
      writeFileSync(`${dir}/${name}.webp`, Buffer.from(data, "base64"));
  } finally {
    await browser.close();
  }
})();
