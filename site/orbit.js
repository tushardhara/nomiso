import { lightRenderer } from "./light.js";
import {
  pod,
  colors,
  movePods,
  orbitTime,
  pauseOrbit,
  toggleMotion,
} from "./satellites.js";
// Coordinates are pixels in island.webp, with the dome at the origin.
import * as T from "three";
import { flight } from "./flight.js";

const sky = document.querySelector(".sky");
const canvas = document.createElement("canvas");
// Give the flight the first context. A touch device only needs one.
flight();
matchMedia("(prefers-reduced-motion: reduce)").onchange = (e) =>
  pauseOrbit(e.matches);
const light =
  matchMedia("(pointer: coarse)").matches ||
  new URLSearchParams(location.search).has("lite");
let context;
if (!light) {
  try {
    context = canvas.getContext("webgl2", { alpha: true, antialias: true });
  } catch (error) {
    console.warn("Using the lightweight orbit", error);
  }
}
if (context || canvas.getContext("2d")) start();

function start() {
  const renderer = context
    ? new T.WebGLRenderer({ canvas, context, alpha: true })
    : lightRenderer(canvas, canvas.getContext("2d"), draw);
  const camera = new T.OrthographicCamera(-1200, 472, 425, -516, 1, 3000);
  camera.position.z = 1500;
  const scene = new T.Scene();
  const sun = new T.DirectionalLight(0xfff4dc, 2.5);
  sun.position.set(-5, 8, 5);
  scene.add(sun, new T.HemisphereLight(0xfffaff, 0x8594dc, 1.95));

  // Only write depth so the back half of the orbit slips behind the dome.
  const dome = new T.Mesh(
    new T.SphereGeometry(360, 64, 40),
    new T.MeshBasicMaterial({ colorWrite: false }),
  );
  dome.renderOrder = -1;
  scene.add(dome);

  const orbit = new T.Group();
  scene.add(orbit);
  const radius = 421;
  const white = new T.MeshBasicMaterial({ color: 0xffffff });
  orbit.add(new T.Mesh(new T.TorusGeometry(radius, 1.6, 6, 192), white));
  const spark = new T.SphereGeometry(4, 8, 6);
  for (let i = 0; i < 42; i++) {
    const dot = new T.Mesh(spark, white);
    orbit.add(dot);
    dot.position.set(
      radius * Math.cos((i * Math.PI) / 21),
      radius * Math.sin((i * Math.PI) / 21),
      0,
    );
  }

  const sphere = new T.SphereGeometry(1, 32, 20);
  const pods = colors.map(pod);
  scene.add(...pods);

  const motion = document.querySelector(".motion");
  const preference = matchMedia("(prefers-reduced-motion: reduce)");
  let paused = preference.matches;
  let visible = false,
    time = 0,
    last = 0,
    tilt = 0,
    target = 0;
  let pulse = null;
  const gold = new T.MeshBasicMaterial({ color: 0xffdd44 });
  const sparks = Array.from({ length: 24 }, (_, i) => {
    const ray = new T.Mesh(sphere, i % 2 ? gold : white);
    ray.visible = false;
    scene.add(ray);
    return ray;
  });
  const halo = new T.Mesh(
    new T.TorusGeometry(1, 0.017, 6, 64),
    new T.MeshBasicMaterial({ transparent: true }),
  );
  halo.visible = false;
  scene.add(halo);
  const projected = new T.Vector3();

  function draw() {
    orbit.rotation.set(1.28, 0, 0);
    orbit.rotateOnWorldAxis(new T.Vector3(0, 0, 1), 0.28 + tilt);
    const phase = orbitTime();
    orbit.rotation.z += phase * 0.06;
    movePods(pods, phase, radius, false, tilt);
    if (pulse) {
      const elapsed = time - pulse.start;
      // An arcing trail breaks into a starburst when the finding arrives.
      const burst = Math.max(0, (elapsed - 0.6) / 0.65);
      halo.visible = burst > 0 && burst < 1;
      halo.position.set(0, 0, 500);
      halo.scale.setScalar(240 * burst);
      halo.material.opacity = 1 - burst;
      sparks.forEach((ray, i) => {
        ray.visible = burst < 1;
        if (!burst) {
          const u = Math.max(0, elapsed / 0.6 - i * 0.013);
          ray.position.copy(pulse.from).multiplyScalar(1 - u);
          ray.position.y += 100 * Math.sin(Math.PI * u);
          ray.position.z = 500;
          ray.scale.setScalar(13 - i * 0.5);
        } else {
          const angle = (Math.PI * i) / 12;
          const r = (i % 2 ? 180 : 280) * Math.sqrt(burst);
          ray.position.set(r * Math.cos(angle), r * Math.sin(angle), 500);
          ray.rotation.z = angle;
          ray.scale.set(46 * (1 - burst), 6 * (1 - burst), 2);
        }
      });
      if (burst >= 1) pulse = null;
    }
    if (renderer.guide) {
      camera.updateMatrixWorld();
      renderer.guide(tilt, sparks, halo);
    } else renderer.render(scene, camera);
  }

  function frame(now) {
    time += Math.min(50, now - last) / 1000;
    last = now;
    tilt += (target - tilt) * 0.07;
    draw();
  }
  function update() {
    motion.hidden = false;
    motion.textContent = paused ? "▶" : "Ⅱ";
    motion.setAttribute(
      "aria-label",
      paused ? "Play animation" : "Pause animation",
    );
    renderer.setAnimationLoop(visible && !paused ? frame : null);
    draw();
  }
  motion.onclick = toggleMotion;
  document.addEventListener("nomiso-motion", (e) => {
    paused = e.detail;
    update();
  });

  function hit(e) {
    const rect = canvas.getBoundingClientRect();
    return pods.find((body) => {
      projected.copy(body.position).project(camera);
      const dx = rect.left + ((1 + projected.x) * rect.width) / 2 - e.clientX;
      const dy = rect.top + ((1 - projected.y) * rect.height) / 2 - e.clientY;
      return (
        (body.position.z > 0 ||
          Math.hypot(body.position.x, body.position.y) > 360) &&
        Math.hypot(dx, dy) < Math.max(28, rect.width / 25)
      );
    });
  }
  canvas.onpointermove = (e) => {
    target = (0.5 - e.offsetY / canvas.clientHeight) * 0.38;
    canvas.style.cursor = hit(e) ? "pointer" : "";
  };
  canvas.onpointerleave = () => {
    target = 0;
  };
  canvas.onclick = (e) => {
    if (hit(e)) document.querySelector(".demo").click();
  };
  document.querySelector("#sync").addEventListener("click", () => {
    if (paused) return;
    const front = pods.reduce((a, b) => (a.position.z > b.position.z ? a : b));
    pulse = { start: time, from: front.position.clone() };
  });
  sky.append(canvas);
  new ResizeObserver(() => {
    renderer.setPixelRatio(
      Math.min(devicePixelRatio, 2, 2200 / sky.clientWidth),
    );
    renderer.setSize(sky.clientWidth, sky.clientHeight, false);
    draw();
  }).observe(sky);
  new IntersectionObserver(([entry]) => {
    visible = entry.isIntersecting;
    update();
  }).observe(sky);
}
