import * as T from "three";
import { pod, colors } from "./satellites.js";

// The tank stays in place while the three aerials exchange findings.
// Dimensions are CSS pixels measured from the top left of the flight stage.
export function recordsRoom(targets) {
  const scene = new T.Scene();
  const camera = new T.OrthographicCamera(0, 1, 1, 0, 0.1, 1800);
  camera.position.z = 900;
  const lamp = new T.DirectionalLight(0xfff0ce, 2.6);
  lamp.position.set(-2, 6, 3);
  scene.add(lamp, new T.HemisphereLight(0xcaefff, 0x49bfbc, 2));

  const sphere = new T.SphereGeometry(1, 12, 8);
  const pearl = new T.MeshBasicMaterial({ color: 0xfffbe1 });
  const ports = colors.map((color) => {
    const body = pod(color);
    const signal = new T.MeshBasicMaterial({ color });
    const trail = Array.from(
      { length: 32 },
      (_, i) => new T.Mesh(sphere, i % 3 ? signal : pearl),
    );
    scene.add(body, ...trail);
    return { body, trail };
  });
  const bubble = new T.ShaderMaterial({
    transparent: true,
    depthWrite: false,
    vertexShader: `varying vec3 n;
      void main(){n=normal;gl_Position=projectionMatrix*modelViewMatrix*vec4(position,1.);}`,
    fragmentShader: `varying vec3 n;
      void main(){
        float rim=pow(1.-abs(n.z),1.6);
        float shine=smoothstep(.92,.98,dot(n,normalize(vec3(-.5,.6,.5))));
        gl_FragColor=vec4(.85,1.,.99,.9*rim+.82*shine);
      }`,
  });
  const air = Array.from({ length: 74 }, (_, i) => {
    const mesh = new T.Mesh(sphere, bubble);
    scene.add(mesh);
    return {
      mesh,
      lane: (i % 2 ? 1 : -1) * (0.255 + 0.053 * Math.sin(23 * i)),
      seed: i * 0.618,
    };
  });
  const flash = new T.Mesh(
    new T.PlaneGeometry(1, 1),
    new T.ShaderMaterial({
      transparent: true,
      depthWrite: false,
      blending: T.AdditiveBlending,
      uniforms: { strength: { value: 0 } },
      vertexShader: `varying vec2 q;
      void main(){q=uv-.5;gl_Position=projectionMatrix*modelViewMatrix*vec4(position,1.);}`,
      fragmentShader: `varying vec2 q;uniform float strength;
      void main(){gl_FragColor=vec4(1.,.61,.26,strength*(1.-smoothstep(.0,.5,length(q))));}`,
    }),
  );
  scene.add(flash);

  return (renderer, time, progress, selected, stageHeight) => {
    const w = renderer.domElement.clientWidth,
      h = renderer.domElement.clientHeight;
    camera.right = w;
    camera.top = h;
    camera.updateProjectionMatrix();
    const center = new T.Vector3(w * 0.5, h - stageHeight * 0.38, 0);
    flash.position.copy(center);
    flash.scale.set(stageHeight, stageHeight * 0.7, 1);
    flash.material.uniforms.strength.value = Math.max(
      0,
      1 - Math.abs(progress - 0.5) * 6,
    );
    air.forEach(({ mesh, lane, seed }) => {
      const u = (seed + time * (0.06 + (seed % 1) * 0.08)) % 1;
      mesh.position.set(
        w * 0.5 + stageHeight * lane + 4 * Math.sin(time + seed),
        h - stageHeight * (0.59 - u * 0.56),
        1,
      );
      mesh.scale.setScalar((1 + (seed % 4)) * Math.sin(u * Math.PI));
    });
    ports.forEach(({ body, trail }, i) => {
      const side = i - 1;
      const x = w * 0.5 + side * Math.min(w * 0.345, stageHeight * 0.49);
      const y = h - stageHeight * (side ? 0.46 : 0.62);
      const size = Math.min(0.95, w / 970, stageHeight / 730);
      body.position.set(
        x + Math.sin(time * 0.8 + i) * size * 9,
        y + Math.cos(time * 1.6 + i) * size * 10,
        80,
      );
      body.rotation.set(-0.14, -side * 0.52, 0.12 * Math.cos(time + i));
      body.scale.setScalar(size * (selected === i ? 1.23 : 1));
      const hit = targets[i].style;
      hit.left = body.position.x + "px";
      hit.top = h - body.position.y + "px";
      hit.width = Math.max(44, body.scale.x * 112) + "px";
      body.updateMatrix();
      const antenna = new T.Vector3(0, 55, 0).applyMatrix4(body.matrix);
      const bend = antenna.clone().lerp(center, 0.46);
      bend.y += stageHeight * (side ? 0.19 : 0);
      bend.x += stageHeight * (side ? 0.04 * side : 0.085);
      bend.z = 170;
      const path = new T.QuadraticBezierCurve3(antenna, bend, center);
      trail.forEach((bead, k) => {
        const t = (progress < 0.5 ? progress : progress - 0.5) * 2.7 - k * 0.01;
        bead.visible = t > 0 && t < 1;
        if (!bead.visible) return;
        path.getPoint(progress < 0.5 ? t : 1 - t, bead.position);
        bead.scale.setScalar(size * (9 - k * 0.24));
      });
    });
    if(renderer.room)renderer.room(ports,air,flash);
    else renderer.render(scene, camera);
  };
}
