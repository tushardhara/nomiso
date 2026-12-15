import * as T from "three";

// Each source is a knot of fibres. The first branch reaches the shared
// nucleus. The other branches fork out through the surrounding volume.
export function memory() {
  const scene = new T.Scene();
  scene.background = new T.Color(0x080921);
  const camera = new T.PerspectiveCamera(49, 1, 0.05, 80);
  const { sin, cos, PI } = Math;
  const nodes = [
    [-3.7, -0.45, 1],
    [0.2, 2.1, -1],
    [3.65, -0.65, 0.7],
  ].map((p) => new T.Vector3(...p));
  const pos = [],
    shade = [],
    data = [];
  const colors = [
    [1, 0.15, 0.32],
    [1, 0.56, 0.09],
    [0.06, 0.65, 1],
  ];
  function point(p, c, size, phase) {
    pos.push(p.x, p.y, p.z);
    shade.push(...c);
    data.push(size, phase);
  }
  let seed = 65;
  const random = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
  const noise = () => random() - 0.5;
  const center = new T.Vector3();
  nodes.forEach((node, i) => {
    const color = colors[i];
    for (let j = 0; j < 24; j++) {
      const a = j * 2.4 + i;
      const r = 4 + random() * 9;
      const link = j < 5;
      const end = link
        ? center
        : node.clone().add(new T.Vector3(r * cos(a), r * sin(a), noise() * 15));
      const mid = node
        .clone()
        .lerp(end, 0.52)
        .add(
          new T.Vector3(noise(), noise(), noise()).multiplyScalar(link ? 2 : 6),
        );
      const curve = new T.QuadraticBezierCurve3(node, mid, end);
      const path = curve.getPoints(158);
      for (let k = 0; k < 6; k++) {
        const phase = random() * PI * 2;
        const offset = random() * 0.3;
        path.forEach((p, m) => {
          const t = m / 158;
          const b = t * 10 + phase;
          const size = offset * sin(PI * t) * (link ? 0.6 : 1.6);
          point(
            new T.Vector3(
              p.x + cos(b) * size,
              p.y + sin(b) * size,
              p.z + cos(b * 2) * size,
            ),
            color,
            k === 0 ? 2.35 : 1.32,
            t + phase * 0.13,
          );
        });
      }
    }
    // Swirls of charged dust around the centre.
    for (let j = 0; j < 7200; j++) {
      const r = 0.4 + random() ** 2 * 1.6;
      const a = j * 0.008 + r * 3 + (i * 2 * PI) / 3;
      const b = sin(j * 0.011) * 1.5;
      const p = new T.Vector3(
        cos(a) * r,
        sin(a) * cos(b) * r,
        sin(a) * sin(b) * r,
      );
      point(p, color, random() + 0.23, a * 0.06);
    }
    point(node, color, 95, -1);
  });
  for (let i = 0; i < 4600; i++)
    point(
      new T.Vector3(noise() * 38, noise() * 24, noise() * 24),
      [0.46, 0.55, 1],
      random() ** 3 * 2.5,
      random(),
    );
  point(center, [1, 0.36, 0.6], 160, -1);
  point(center, [1, 0.88, 0.68], 42, -1);
  // Give each fibre particle a second address on a folded hemisphere.
  // Both positions stay on the GPU throughout the transition.
  const cortex = [];
  for (let i = 0; i < data.length; i += 2) {
    const a = random() * 2 * PI,
      y = 2 * random() - 1,
      r = Math.sqrt(1 - y * y);
    const x = r * cos(a),
      z = r * sin(a),
      side = random() < 0.5 ? -1 : 1;
    const fold =
      Math.sin(9 * x + 3 * sin(6 * y) + 2 * cos(6 * z)) +
      Math.sin(13 * y + 2 * sin(6 * z) + 2 * cos(7 * x)) +
      sin(12 * z + 3 * sin(5 * x));
    const ridge =
      0.83 + 0.17 * Math.sqrt(Math.min(1, Math.abs(fold))) + noise() * 0.036;
    if (data[i + 1] < 0 || i % 20 === 0)
      cortex.push(...pos.slice(i * 1.5, i * 1.5 + 3));
    else if (i % 14 === 0)
      cortex.push(1.2 * x + 0.15, 0.77 * y - 1.28, 1.01 * z - 1.64);
    else if (i % 26 === 0)
      cortex.push(0.36 * x, 0.96 * y - 1.78, 0.39 * z - 0.92 - 0.3 * y);
    else
      cortex.push(
        side * (0.065 + 2.44 * Math.abs(x) * ridge),
        0.5 + 1.94 * y * ridge + 0.25 * z - 0.29 * Math.exp(-16 * x * x),
        3.2 * z * ridge,
      );
  }
  const geo = new T.BufferGeometry();
  geo.setAttribute("cortex", new T.Float32BufferAttribute(cortex, 3));
  geo.setAttribute("position", new T.Float32BufferAttribute(pos, 3));
  geo.setAttribute("tint", new T.Float32BufferAttribute(shade, 3));
  geo.setAttribute("pulse", new T.Float32BufferAttribute(data, 2));
  const material = new T.ShaderMaterial({
    transparent: true,
    blending: T.AdditiveBlending,
    depthWrite: false,
    uniforms: {
      join: { value: 0 },
      turn: { value: 0 },
      time: { value: 0 },
      scale: { value: 1 },
    },
    vertexShader: `attribute vec3 cortex; uniform float join,turn; attribute vec3 tint; attribute vec2 pulse; uniform float time,scale;
    varying vec3 color; varying float glow;
    void main(){
      float peak=pow(max(0.,cos(6.283*pulse.y-time*3.1)),16.);
      vec3 q=cortex;
      float a=1.08+turn*.28;
      q.xz=mat2(cos(a),sin(a),-sin(a),cos(a))*q.xz;
      vec3 p=mix(position,q,join);
      glow=step(pulse.y,-.1);
      if(glow<.5) p.xy+=.06*vec2(sin(p.z+time+p.y*1.2),cos(time*.7+p.x));
      vec4 mv=modelViewMatrix*vec4(p,1.);
      gl_Position=projectionMatrix*mv;
      gl_PointSize=clamp(scale*pulse.x*(1.6+peak*(1.-glow))*10./max(.5,-mv.z),1.,460.);
      color=tint*mix(.28+.7*peak,.92,glow);
      vec3 cortexTint=mix(vec3(.26,.35,1.),vec3(1.,.12,.35),smoothstep(-2.,1.7,q.y+q.x*.56));
      color=mix(color,(cortexTint+.45*tint)*(.23+peak*.62)*(.21+1.42*smoothstep(-1.,2.1,q.z)),join);
      gl_PointSize*=1.-join*.06;
    }`,
    fragmentShader: `varying vec3 color; varying float glow;
    void main(){
      float r=length(gl_PointCoord-.5)*2.;
      gl_FragColor=vec4(color,mix(smoothstep(0.,1.,1.-r),pow(max(0.,1.-r),3.),glow));
    }`,
  });
  scene.add(new T.Points(geo, material));
  return (renderer, time, pan, lift, entry, buttons, join) => {
    const canvas = renderer.domElement;
    const aspect = canvas.clientWidth / canvas.clientHeight;
    camera.aspect = aspect;
    camera.updateProjectionMatrix();
    const d = Math.max(10, 11.9 / aspect) * (1 + entry * 1.3);
    const yaw = 0.45 * pan + 0.13 * sin(time * 0.42);
    camera.position.set(d * sin(yaw), lift * 2, d * cos(yaw));
    camera.lookAt(0, -d * 0.075, 0);
    camera.updateMatrixWorld();
    material.uniforms.time.value = time;
    material.uniforms.turn.value = time + pan * 3;
    material.uniforms.join.value = join;
    material.uniforms.scale.value = (canvas.height * d) / 8000;
    renderer.render(scene, camera);
    nodes.forEach((node, i) => {
      const p = node.clone().project(camera);
      buttons[i].style.left = (p.x + 1) * 50 + "%";
      buttons[i].style.top = (1 - p.y) * 50 + "%";
    });
  };
}
