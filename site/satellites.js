import * as T from "three";
const sphere = new T.SphereGeometry(1, 32, 20);
const ink = new T.MeshBasicMaterial({ color: 0x14263e, side: T.BackSide });
export function pod(color) {
  const body = new T.Group();
  function shell(x, y, z, w, h, d, tint) {
    const part = new T.Mesh(
      sphere,
      new T.MeshStandardMaterial({ color: tint, roughness: 0.34 }),
    );
    part.position.set(x, y, z);
    part.scale.set(w, h, d);
    const edge = new T.Mesh(sphere, ink);
    edge.position.copy(part.position);
    edge.scale.set(w + 1.6, h + 1.6, d + 1.6);
    body.add(part, edge);
  }
  shell(0, 0, 0, 46, 34, 34, 0xfff7da);
  shell(0, -10, 0, 55, 13, 40, color);
  shell(0, 6, 22, 33, 19, 15, 0x102940);
  for (const x of [-11, 11]) shell(x, 6, 37, 3, 7, 2, 0x65ffff);
  shell(0, 41, 0, 2, 16, 2, 0x263a51);
  shell(0, 55, 0, 7, 7, 7, 0xffbe16);
  shell(0, -24, 0, 22, 13, 21, 0x20375b);
  shell(0, -33, 0, 15, 6, 12, 0x6effff);

  return body;
}

export const colors = [0xff394b, 0xffbf12, 0x008ce4];

// One clock keeps the map and close-up in phase when scrolling between them.
let origin = performance.now(),
  frozen = matchMedia("(prefers-reduced-motion: reduce)").matches
    ? origin
    : null;
export function orbitTime() {
  return ((frozen ?? performance.now()) - origin) / 1000;
}
export function toggleMotion() {
  pauseOrbit(frozen === null);
}
export function pauseOrbit(paused) {
  const now = performance.now();
  if (paused) frozen ??= now;
  else if (frozen !== null) {
    origin += now - frozen;
    frozen = null;
  }
  document.dispatchEvent(new CustomEvent("nomiso-motion", { detail: paused }));
}

export function movePods(pods, time, radius, map, tilt = 0) {
  pods.forEach((body, i) => {
    const a = 2.78 + time * 0.25 + (i * 2 * Math.PI) / 3;
    body.position.set(radius * Math.cos(a), radius * Math.sin(a), 0);
    body.position.applyAxisAngle(xAxis, 1.28);
    if (!map) body.position.applyAxisAngle(zAxis, 0.28 + tilt);
    body.rotation.set(
      -0.13,
      -0.55 * Math.cos(a),
      0.23 * Math.sin(2 * a + time) - (map ? 0.28 : 0),
    );
    body.scale.setScalar(map ? 0.012 : 1 + body.position.z / 1200);
  });
}
const xAxis = new T.Vector3(1, 0, 0),
  zAxis = new T.Vector3(0, 0, 1);
