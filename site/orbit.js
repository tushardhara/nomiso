// Coordinates are pixels in island.webp, with the dome at the origin.
import * as T from "three";
import { flight } from "./flight.js";

const sky = document.querySelector(".sky");
const canvas = document.createElement("canvas");
const context = canvas.getContext("webgl2", { alpha: true, antialias: true });
if (context) start();

function start() {
  const renderer = new T.WebGLRenderer({ canvas, context, alpha: true });
  const camera = new T.OrthographicCamera(-1200, 472, 425, -516, 1, 3000);
  camera.position.z = 1500;
  const scene = new T.Scene();
  const sun = new T.DirectionalLight(0xfff4dc, 2.5);
  sun.position.set(-5, 8, 5);
  scene.add(sun, new T.HemisphereLight(0xfffaff, 0x8594dc, 1.95));

  // Only write depth so the back half of the orbit slips behind the dome.
  const dome = new T.Mesh(new T.SphereGeometry(360, 64, 40),
    new T.MeshBasicMaterial({ colorWrite: false }));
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
    dot.position.set(radius * Math.cos(i * Math.PI / 21), radius * Math.sin(i * Math.PI / 21), 0);
  }

  const sphere = new T.SphereGeometry(1, 32, 20);
  const ink = new T.MeshBasicMaterial({ color: 0x14263e, side: T.BackSide });
  function pod(color) {
    const body = new T.Group();
    function shell(x,y,z,w,h,d,tint) {
      const part = new T.Mesh(sphere, new T.MeshStandardMaterial({color:tint, roughness:0.34}));
      part.position.set(x,y,z);
      part.scale.set(w,h,d);
      const edge = new T.Mesh(sphere, ink);
      edge.position.copy(part.position);
      edge.scale.set(w+1.6,h+1.6,d+1.6);
      body.add(part,edge);
    }
    shell(0,0,0,46,34,34,0xfff7da);
    shell(0,-10,0,55,13,40,color);
    shell(0,6,22,33,19,15,0x102940);
    for (const x of [-11,11]) shell(x,6,37,3,7,2,0x65ffff);
    shell(0,41,0,2,16,2,0x263a51);
    shell(0,55,0,7,7,7,0xffbe16);
    shell(0,-24,0,22,13,21,0x20375b);
    shell(0,-33,0,15,6,12,0x6effff);
    scene.add(body);
    return body;
  }
  const pods = [0xff394b,0xffbf12,0x008ce4].map(pod);
  const sample = document.querySelector("#sample");
  const motion = document.querySelector(".motion");
  const preference = matchMedia("(prefers-reduced-motion: reduce)");
  let paused = preference.matches;
  let visible = false, time = 0, last = 0, tilt = 0, target = 0;
  let pulse = null;
  const gold = new T.MeshBasicMaterial({color:0xffdd44});
  const sparks = Array.from({length:24}, (_,i) => {
    const ray = new T.Mesh(sphere, i%2 ? gold : white);
    scene.add(ray);
    return ray;
  });
  const halo = new T.Mesh(new T.TorusGeometry(1,0.017,6,64),
    new T.MeshBasicMaterial({transparent:true}));
  scene.add(halo);
  const projected = new T.Vector3();

  function draw() {
    orbit.rotation.set(1.28,0,0);
    orbit.rotateOnWorldAxis(new T.Vector3(0,0,1),0.28 + tilt);
    orbit.rotation.z += time * 0.06;
    orbit.updateMatrixWorld();
    pods.forEach((body,i) => {
      const a = time * 0.19 + 2.78 + i * 2*Math.PI/3;
      body.position.set(radius*Math.cos(a),radius*Math.sin(a),0).applyMatrix4(orbit.matrixWorld);
      body.rotation.set(-0.13,-0.55*Math.cos(a),0.23*Math.sin(a*2+time));
      body.scale.setScalar(1 + body.position.z/1200);
    });
    if (pulse) {
      const elapsed = time - pulse.start;
      // An arcing trail breaks into a starburst when the finding arrives.
      const burst = Math.max(0, (elapsed - 0.6) / 0.65);
      halo.visible = burst > 0 && burst < 1;
      halo.position.set(0,0,500);
      halo.scale.setScalar(240 * burst);
      halo.material.opacity = 1 - burst;
      sparks.forEach((ray,i) => {
        ray.visible = burst < 1;
        if (!burst) {
          const u = Math.max(0, elapsed/0.6 - i*0.013);
          ray.position.copy(pulse.from).multiplyScalar(1-u);
          ray.position.y += 100*Math.sin(Math.PI*u);
          ray.position.z = 500;
          ray.scale.setScalar(13 - i*0.5);
        } else {
          const angle = Math.PI*i/12;
          const r = (i%2 ? 180 : 280)*Math.sqrt(burst);
          ray.position.set(r*Math.cos(angle),r*Math.sin(angle),500);
          ray.rotation.z = angle;
          ray.scale.set(46*(1-burst),6*(1-burst),2);
        }
      });
      if (burst >= 1) pulse = null;
    }
    renderer.render(scene,camera);
  }

  function frame(now) {
    time += Math.min(50, now-last)/1000;
    last = now;
    tilt += (target-tilt)*0.07;
    draw();
  }
  function update() {
    motion.hidden = false;
    motion.textContent = paused ? "▶" : "Ⅱ";
    motion.setAttribute("aria-label", paused ? "Play animation" : "Pause animation");
    renderer.setAnimationLoop(visible && !paused ? frame : null);
    draw();
  }
  motion.onclick = () => { paused = !paused; update(); };
  preference.onchange = e => { paused = e.matches; update(); };
  function hit(e) {
    const rect = canvas.getBoundingClientRect();
    return pods.find(body => {
      projected.copy(body.position).project(camera);
      const dx = rect.left + (1+projected.x)*rect.width/2 - e.clientX;
      const dy = rect.top + (1-projected.y)*rect.height/2 - e.clientY;
      return (body.position.z > 0 || Math.hypot(body.position.x,body.position.y)>360)
        && Math.hypot(dx,dy) < Math.max(28,rect.width/25);
    });
  }
  canvas.onpointermove = e => {
    target = (0.5 - e.offsetY/canvas.clientHeight)*0.38;
    canvas.style.cursor = hit(e) ? "pointer" : "";
  };
  canvas.onpointerleave = () => { target = 0; };
  canvas.onclick = e => { if (hit(e)) sample.showPopover(); };
  document.querySelector("#sync").addEventListener("click", () => {
    if (paused) return;
    const front = pods.reduce((a,b) => a.position.z>b.position.z ? a : b);
    pulse = {start:time, from:front.position.clone()};
  });
  sky.append(canvas);
  new ResizeObserver(() => {
    renderer.setPixelRatio(Math.min(devicePixelRatio,2,2200/sky.clientWidth));
    renderer.setSize(sky.clientWidth,sky.clientHeight,false);
    draw();
  }).observe(sky);
  new IntersectionObserver(([entry]) => { visible = entry.isIntersecting; update(); }).observe(sky);
}

if (context) flight();
