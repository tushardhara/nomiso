// A second renderer for the same routes, cameras and sync timeline. The
// sprites are views of our Three.js models baked by scripts/flight-sprites.cjs.
import * as T from "three";
import { colors, orbitTime } from "./satellites.js";

let atlas;
export function lightRenderer(canvas, ctx, redraw) {
  if (!atlas) {
    atlas = new Image();
    atlas.src = "assets/flight.webp";
  }
  if (!atlas.complete) atlas.addEventListener("load", redraw, { once: true });
  let ratio = 1,
    w = canvas.width,
    h = canvas.height,
    frame;
  function begin() {
    ctx.setTransform(ratio, 0, 0, ratio, 0, 0);
    ctx.clearRect(0, 0, w, h);
  }
  function sprite(x, y, size, left, top, span, angle = 0) {
    if (!atlas.naturalWidth) return;
    ctx.save();
    ctx.translate(x, y);
    ctx.rotate(angle);
    ctx.drawImage(
      atlas,
      left,
      top,
      span,
      span,
      -size / 2,
      -size / 2,
      size,
      size,
    );
    ctx.restore();
  }
  function dot(x, y, r, color) {
    ctx.fillStyle = color;
    ctx.beginPath();
    ctx.arc(x, y, r, 0, 2 * Math.PI);
    ctx.fill();
  }
  function satellite(i, x, y, size, roll) {
    sprite(x, y, size, i * 256, 1280, 256, roll);
  }
  function ring(x, y, radius, tilt, phase) {
    ctx.save();
    ctx.translate(x, y);
    ctx.rotate(-tilt);
    ctx.strokeStyle = "#fff";
    ctx.lineWidth = Math.max(1, radius * 0.004);
    ctx.beginPath();
    ctx.ellipse(0, 0, radius, radius * 0.287, 0, 0, Math.PI);
    ctx.stroke();
    ctx.restore();
    colors.forEach((_, i) => {
      const a = phase * 0.25 + 2.78 + (i * Math.PI * 2) / 3;
      const dx = Math.cos(a),
        dy = Math.sin(a) * 0.287;
      if (Math.sin(a) < 0 && Math.hypot(dx, dy) < 0.86) return;
      satellite(
        i,
        x + radius * (dx * Math.cos(tilt) - dy * Math.sin(tilt)),
        y - radius * (dy * Math.cos(tilt) + dx * Math.sin(tilt)),
        radius * 0.31 * (1 + 0.35 * Math.sin(a)),
        -0.23 * Math.sin(2 * a + phase),
      );
    });
  }
  function guide(tilt, sparks, halo) {
    begin();
    const scale = w / 1672,
      x = 1200 * scale,
      y = 425 * scale;
    ring(x, y, 421 * scale, 0.28 + tilt, orbitTime());
    for (const s of sparks) {
      if (!s.visible) continue;
      ctx.beginPath();
      ctx.ellipse(
        x + s.position.x * scale,
        y - s.position.y * scale,
        s.scale.x * scale,
        s.scale.y * scale,
        -s.rotation.z,
        0,
        2 * Math.PI,
      );
      ctx.fillStyle = s.material.color.getStyle();
      ctx.fill();
    }
    if (halo.visible) {
      ctx.strokeStyle = "rgba(255,255,255," + halo.material.opacity + ")";
      ctx.beginPath();
      ctx.arc(x, y, halo.scale.x * scale, 0, Math.PI * 2);
      ctx.stroke();
    }
  }
  function room(ports, air, flash) {
    begin();
    for (const b of air)
      dot(
        b.mesh.position.x,
        h - b.mesh.position.y,
        b.mesh.scale.x,
        "#ffffff88",
      );
    ports.forEach(({ body, trail }, i) => {
      satellite(
        i,
        body.position.x,
        h - body.position.y,
        body.scale.x * 130,
        -body.rotation.z,
      );
      for (const bead of trail)
        if (bead.visible)
          dot(
            bead.position.x,
            h - bead.position.y,
            bead.scale.x,
            bead.material.color.getStyle(),
          );
    });
    const x = flash.position.x,
      y = h - flash.position.y;
    const glow = ctx.createRadialGradient(x, y, 0, x, y, flash.scale.x * 0.38);
    glow.addColorStop(0, "#fff8aa");
    glow.addColorStop(1, "#ffda6800");
    ctx.globalAlpha = flash.material.uniforms.strength.value;
    ctx.fillStyle = glow;
    ctx.fillRect(0, 0, w, h);
    ctx.globalAlpha = 1;
  }
  function world(camera, labs, body, time) {
    begin();
    const horizon =
      Math.min(0.51, Math.max(0, 0.5 + Math.tan(camera.rotation.x) * 1.12)) * h;
    const water = ctx.createLinearGradient(0, horizon, 0, h);
    water.addColorStop(0, "#bcf0ff");
    water.addColorStop(0.21, "#00bfd7");
    water.addColorStop(0.7, "#168fcb");
    water.addColorStop(1, "#30d9e7");
    ctx.fillStyle = water;
    ctx.fillRect(0, horizon, w, h);
    for (let i = 0; i < 280; i++) {
      const f =
        (((i * 0.618 + time * 0.022 - camera.position.z * 0.013) % 1) + 1) % 1;
      const x =
        (((i * 317 - camera.position.x * 7 + Math.sin(i + time) * 9) % w) + w) %
        w;
      ctx.fillStyle = i % 4 ? "#b5f9ff65" : "#087eb543";
      ctx.fillRect(x, horizon + (h - horizon) * f * f, 3 + f * 22, 1 + f);
    }
    function screen(p) {
      const point = p.clone().applyMatrix4(camera.matrixWorldInverse);
      const unit = (-camera.projectionMatrix.elements[5] * h) / (2 * point.z);
      return [w / 2 + point.x * unit, h / 2 - point.y * unit, unit];
    }
    const islands = [
      { position: new T.Vector3(0, 0, -22), scale: { x: 2.16 } },
      ...labs,
    ];
    islands
      .map((lab, i) => ({ lab, i }))
      .sort((a, b) => a.lab.position.z - b.lab.position.z)
      .forEach(({ lab, i }) => {
        const s = lab.scale.x;
        const [x, y, u] = screen(
          lab.position.clone().add(new T.Vector3(0, 5.8 * s, 0)),
        );
        if (u <= 0 || u * s > h * 0.65) return;
        sprite(x, y, 17 * s * u, i * 512, 0, 512);
        if (i === 0) ring(x, y - 3.2 * s * u, 3.87 * s * u, 0.28, orbitTime());
      });
    if (body.visible) {
      const [x, y, u] = screen(body.position);
      const dir = new T.Vector3(0, 0, -1).applyQuaternion(body.quaternion);
      const angle = Math.atan2(-dir.x, -dir.z);
      const index = (24 + Math.round((angle * 12) / Math.PI)) % 24;
      const roll = new T.Euler().setFromQuaternion(body.quaternion, "YXZ").z;
      sprite(
        x,
        y,
        6.8 * body.scale.x * u,
        (index % 8) * 256,
        512 + Math.floor(index / 8) * 256,
        256,
        -roll,
      );
    }
  }
  return {
    domElement: canvas,
    world,
    guide,
    room,
    setPixelRatio(value) {
      ratio = value;
    },
    setSize(width, height) {
      w = width;
      h = height;
      canvas.width = w * ratio;
      canvas.height = h * ratio;
    },
    setAnimationLoop(fn) {
      cancelAnimationFrame(frame);
      if (!fn) return;
      function tick(now) {
        frame = requestAnimationFrame(tick);
        fn(now);
      }
      frame = requestAnimationFrame(tick);
    },
  };
}
