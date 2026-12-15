import * as T from "three";
import { mergeGeometries } from "three/addons/utils/BufferGeometryUtils.js";

export const v = (x, y, z) => new T.Vector3(x, y, z);
const { sin, cos, PI } = Math;
const cream = 0xfff6df,
  red = 0xe83535,
  dark = 0x16294c,
  gold = 0xffae16,
  glass = 0x16739c;
let seed = 119;
const rand = () => (seed = (seed * 16807) % 2147483647) / 2147483647;

// A two-tone shadow and fine navy contour carry the ink treatment of
// the illustrated field guide across moving surfaces at any distance.
const paint = new T.ShaderMaterial({
  vertexColors: true,
  vertexShader: `varying vec3 n,base; varying float depth;
  void main(){
    n=mat3(modelMatrix)*normal;
    base=color;
    vec4 eye=modelViewMatrix*vec4(position,1.);
    depth=-eye.z;
    gl_Position=projectionMatrix*eye;
  }`,
  fragmentShader: `varying vec3 n,base; varying float depth;
  void main(){
    vec3 N=normalize(n);
    float sun=dot(N,normalize(vec3(-.55,.9,.38)));
    float light=.3+.16*sun+.53*smoothstep(-.05,.025,sun)+.21*smoothstep(.56,.64,sun);
    vec3 c=base*light+vec3(.012,.024,.081)*(1.-smoothstep(-.08,.05,sun));
    c+=vec3(.15,.12,.083)*smoothstep(.94,1.,sun);
    gl_FragColor=vec4(mix(c,vec3(.48,.84,1.),smoothstep(55.,134.,depth)),1.);
    #include <colorspace_fragment>
  }`,
});
const outline = new T.ShaderMaterial({
  side: T.BackSide,
  vertexShader: `varying float depth;
  void main(){
    vec4 eye=modelViewMatrix*vec4(position,1.);
    depth=-eye.z;
    eye.xyz+=normalize(normalMatrix*normal)*min(.065,.00146*depth);
    gl_Position=projectionMatrix*eye;
  }`,
  fragmentShader: `varying float depth;
  void main(){
    gl_FragColor=vec4(mix(vec3(.08,.13,.24),vec3(.64,.9,1.),smoothstep(48.,122.,depth)),1.);
  }`,
});

// Bake each rigid assembly into one draw call. Local dimensions are in metres.
function assembly(build) {
  const parts = [];
  function part(geo, color, x, y, z, rx = 0, ry = 0, rz = 0) {
    geo.rotateX(rx).rotateZ(rz).rotateY(ry).translate(x, y, z);
    const rgb = new T.Color(color);
    const colors = new Float32Array(geo.attributes.position.count * 3);
    for (let i = 0; i < colors.length; i += 3) rgb.toArray(colors, i);
    geo.setAttribute("color", new T.BufferAttribute(colors, 3));
    parts.push(geo);
  }
  const ball = (c, x, y, z, a, b = a, d = a, ...r) =>
    part(new T.SphereGeometry(1, 20, 12).scale(a, b, d), c, x, y, z, ...r);
  const can = (c, x, y, z, a, h, b = a, ...r) =>
    part(new T.CylinderGeometry(a, b, h, 32), c, x, y, z, ...r);
  const box = (c, x, y, z, a, b, d, ...r) =>
    part(new T.BoxGeometry(a, b, d), c, x, y, z, ...r);
  const pipe = (c, r, points) =>
    part(
      new T.TubeGeometry(
        new T.CatmullRomCurve3(points),
        points.length * 5,
        r,
        8,
      ),
      c,
      0,
      0,
      0,
    );
  build({ ball, box, can, pipe, part, parts });
  const geo = mergeGeometries(parts);
  const model = new T.Mesh(geo, paint);
  model.add(new T.Mesh(geo, outline));
  return model;
}

export function aircraft() {
  const body = assembly(({ ball, box, can, pipe }) => {
    ball(red, 0, 0, 0, 0.49, 0.52, 1.48);
    ball(cream, 0, -0.115, 0.05, 0.47, 0.45, 1.44);
    ball(dark, 0, 0.38, -0.3, 0.42, 0.46, 0.82);
    ball(0x3caddc, 0, 0.43, -0.32, 0.4, 0.44, 0.76);
    pipe(gold, 0.035, [
      v(-0.42, 0.39, -0.16),
      v(-0.29, 0.73, -0.16),
      v(0, 0.85, -0.16),
      v(0.29, 0.73, -0.16),
      v(0.42, 0.39, -0.16),
    ]);
    ball(red, 0, 0.33, 1.15, 0.075, 0.56, 0.39, -0.37);
    ball(gold, 0, 0.64, 1.25, 0.083, 0.07, 0.3);
    ball(cream, 0, 0.08, 1.15, 1.06, 0.055, 0.28);
    for (const s of [-1, 1]) {
      ball(
        red,
        1.46 * s,
        -0.04,
        -0.23,
        1.72,
        0.11,
        0.55,
        0,
        -s * 0.08,
        s * 0.05,
      );
      ball(cream, 2.39 * s, 0.016, -0.16, 0.24, 0.11, 0.5);
      ball(gold, 3 * s, 0.05, -0.09, 0.19, 0.075, 0.32);
      ball(red, 1.24 * s, 0.05, -0.32, 0.315, 0.325, 0.81);
      can(dark, 1.24 * s, 0.05, 0.35, 0.22, 0.21, 0.265, PI / 2);
      can(gold, 1.24 * s, 0.05, 0.47, 0.18, 0.045, 0.18, PI / 2);
      can(0x39edff, 1.24 * s, 0.05, 0.5, 0.13, 0.04, 0.13, PI / 2);
      box(dark, s * 0.46, -0.36, -0.29, 0.1, 0.4, 0.14, 0, 0, s * 0.44);
      ball(dark, s * 0.56, -0.56, -0.29, 0.085, 0.18, 0.18);
    }
  });
  const props = [-1, 1].map((s) => {
    const prop = assembly(({ ball }) => {
      for (let i = 0; i < 3; i++) {
        const a = (i * PI * 2) / 3;
        ball(
          dark,
          -sin(a) * 0.44,
          cos(a) * 0.44,
          0,
          0.08,
          0.49,
          0.035,
          0,
          0,
          a,
        );
        ball(
          gold,
          -sin(a) * 0.84,
          cos(a) * 0.84,
          0,
          0.077,
          0.11,
          0.04,
          0,
          0,
          a,
        );
      }
    });
    prop.position.set(1.24 * s, 0.05, -1.11);
    body.add(prop);
    return prop;
  });
  return { body, props };
}

export function island(color, central = false) {
  const model = assembly(({ can, ball, box, pipe, part, parts }) => {
    ball(0x3dbdbc, 0, -0.36, 0, 7, 0.45, 6);
    ball(0xffdc98, 0, -0.23, 0, 6.2, 1, 5.3);
    can(0x925846, 0, 0.96, 0, 4.4, 1.4, 5.1);
    ball(0x61ba3c, 0, 1.58, 0, 4.85, 0.65, 4.4);
    for (let i = 0; i < 23; i++) {
      const a = (i * 2 * PI) / 23,
        x = cos(a) * 4.28,
        z = sin(a) * 3.89;
      ball(i % 2 ? 0x9b664e : 0x755050, x, 0.92, z, 0.81, 0.6 + rand(), 0.86);
      ball(
        i % 2 ? 0x519c33 : 0x8cce30,
        x,
        1.64,
        z,
        0.86,
        0.43 + rand() * 0.59,
        0.78,
      );
    }
    for (let i = 0; i < 6; i++) {
      const a = (i * PI) / 3 + 0.37,
        x = cos(a) * 3.82,
        z = sin(a) * 3.63,
        h = 3.4 + rand() * 1.45;
      pipe(0x99532c, 0.11, [
        v(x, 1.7, z),
        v(x - 0.18, 2.6, z),
        v(x + 0.14, h, z),
      ]);
      for (let j = 0; j < 8; j++) {
        const b = (j * PI) / 4;
        ball(
          j % 2 ? 0x85ba25 : 0x2c963a,
          x + 0.14 + cos(b) * 0.52,
          h + (j % 2) * 0.24,
          z - sin(b) * 0.52,
          0.84,
          0.095,
          0.225,
          0,
          b,
          j % 2 ? 0.37 : -0.32,
        );
      }
    }
    can(cream, 0, 3.15, 0, 2.33, 3, 2.84);
    can(color, 0, 2.86, 0, 2.63, 0.44);
    can(dark, 0, 4.5, 0, 2.88, 0.43);
    can(cream, 0, 4.77, 0, 3.04, 0.3);
    can(glass, 0, 5.36, 0, 2.55, 1);
    can(cream, 0, 5.94, 0, 3, 0.22);
    can(color, 0, 6.22, 0, 2.58, 0.4, 3);
    for (let i = 0; i < 24; i++) {
      const a = (i * PI) / 12;
      box(cream, 2.55 * cos(a), 5.4, 2.55 * sin(a), 0.11, 1, 0.11, 0, -a);
      if (i % 3 === 0)
        pipe(i % 2 ? dark : color, 0.145, [
          v(cos(a) * 3.6, 1.8, sin(a) * 3.6),
          v(cos(a) * 3, 2.65, sin(a) * 3),
          v(cos(a) * 2.56, 4.45, sin(a) * 2.56),
        ]);
    }
    if (color === 0x0079ec) {
      // Twin transmission masts.
      for (const side of [-1, 1]) {
        const h = side === 1 ? 3.6 : 2.4;
        can(cream, side, 6.4 + h / 2, 0, 0.52, h, 0.91);
        can(color, side, 6.3 + h, 0, 0.77, 0.24);
        ball(glass, side, 6.45 + h, 0, 0.58);
        can(gold, side, 7 + h, 0, 0.05, 1.3);
        ball(red, side, 7.72 + h, 0, 0.13);
        for (let j = 0; j < 3; j++)
          can(dark, side, 6.9 + j * 0.57, 0, 0.94 - 0.06 * j, 0.16);
      }
    } else if (color === 0xffad09) {
      can(cream, 0, 6.9, 0, 1.33, 1, 2.24);
      can(dark, 0, 7.65, 0, 0.46, 1.4);
      ball(gold, 0, 8, 0, 2.65, 0.41, 2.65, 0, 0, -0.54);
      ball(cream, 0.12, 8.21, 0, 2.51, 0.31, 2.51, 0, 0, -0.54);
      pipe(dark, 0.08, [v(0, 8, 0), v(1.1, 9.9, 0)]);
      ball(red, 1.1, 9.9, 0, 0.29);
    } else if (!central) {
      ball(cream, 0, 6.25, 0, 2.57, 1.45, 2.57);
      can(color, 0, 7.55, 0, 1, 0.22);
      can(dark, 0, 8, 0, 0.066, 1.3);
      ball(gold, 0, 8.76, 0, 0.24);
      can(dark, 0, 6.59, 0, 2.53, 0.16);
      for (const s of [-1, 1]) {
        can(cream, s * 3, 3.36, 0, 0.58, 2.64);
        ball(color, s * 3, 4.69, 0, 0.8, 0.42, 0.8);
      }
    } else {
      const brainStart = parts.length;
      // Paired lobes with raised, meandering ridges wrapping around the cortex.
      for (const s of [-1, 1]) {
        ball(0xde385d, s * 1.13, 9.04, 0, 1.29, 1.78, 2.18);
        for (let j = 0; j < 7; j++) {
          const u = -1.26 + j * 0.42;
          const pts = [];
          for (let k = 0; k <= 72; k++) {
            const a = (k * PI) / 36,
              b = u + 0.17 * sin(a * 4 + u * 3) + 0.065 * sin(a * 8 + u * 2);
            pts.push(
              v(
                s * (1.18 + 1.17 * sin(b)),
                9.06 + 1.82 * cos(a) * cos(b) + 0.14 * sin(b * 6),
                2.3 * sin(a) * cos(b),
              ),
            );
          }
          pipe(j % 2 ? 0xff6985 : 0xff8cad, 0.39, pts);
        }
      }
      // Match the oblique view through the field guide's glass dome.
      for (const g of parts.slice(brainStart)) {
        g.translate(0, -9, 0)
          .scale(1, 0.93, 1.11)
          .rotateY(-0.69)
          .rotateZ(-0.11)
          .translate(0, 9, 0);
      }
      ball(0xf36b89, 0.94, 7.63, 0.65, 1.2, 0.76, 1.1);
      can(0xf59197, 0.15, 6.98, 0.27, 0.42, 1.1, 0.31, 0, 0, 0.27);
      can(gold, 0, 6.54, 0, 2.87, 0.18);
      can(cream, 0, 12.02, 0, 1.02, 0.18, 1.33);
      can(color, 0, 12.22, 0, 0.56, 0.28, 1.05);
      can(dark, 0, 12.8, 0, 0.06, 1);
      ball(gold, 0, 13.39, 0, 0.24);
      for (const s of [-1, 1]) {
        can(gold, s * 2.36, 6.58, 1.22, 0.13, 0.68);
        can(dark, s * 2.36, 6.67, 1.22, 0.14, 0.095);
        pipe(red, 0.125, [
          v(s * 1.9, 2.5, 2.7),
          v(s * 1.54, 3.21, 2.25),
          v(s * 1.5, 4.4, 2.06),
        ]);
      }
    }
  });
  const surf = new T.Mesh(
    new T.PlaneGeometry(18, 18),
    new T.ShaderMaterial({
      transparent: true,
      depthWrite: false,
      vertexShader: `varying vec2 a;void main(){a=position.xy;gl_Position=projectionMatrix*modelViewMatrix*vec4(position,1.);}`,
      fragmentShader: `varying vec2 a;void main(){
      float r=length(a*vec2(1.,1.14))+.13*sin(a.x*4.)+.07*sin(a.y*7.);
      float foam=1.-smoothstep(.01,.16,abs(r-6.34));
      foam+=.65*(1.-smoothstep(.01,.11,abs(r-7.05)));
      gl_FragColor=vec4(mix(vec3(.02,.25,.44),vec3(.89,1.,1.),foam),max(foam,.63*(1.-smoothstep(4.,8.6,r))));
    }`,
    }),
  );
  surf.rotation.x = -PI / 2;
  surf.position.y = 0.03;
  model.add(surf);
  if (central) {
    const dome = new T.Mesh(
      new T.SphereGeometry(3.28, 64, 40),
      new T.ShaderMaterial({
        transparent: true,
        depthWrite: false,
        vertexShader: `varying vec3 n; varying vec3 eye;
        void main(){n=normalMatrix*normal;vec4 p=modelViewMatrix*vec4(position,1.);eye=-p.xyz;gl_Position=projectionMatrix*p;}`,
        fragmentShader: `varying vec3 n; varying vec3 eye;
        void main(){vec3 N=normalize(n);float f=pow(1.-abs(dot(N,normalize(eye))),2.);
        float g=smoothstep(.97,.995,dot(N,normalize(vec3(-.58,.68,.44))));
        gl_FragColor=vec4(mix(vec3(.32,.89,1.),vec3(1.),g+smoothstep(.44,.84,f)),.08+f*.94+g*.9);}`,
      }),
    );
    dome.position.y = 9;
    model.add(dome);
  }
  return model;
}

export function sea() {
  const water = new T.Mesh(
    new T.PlaneGeometry(800, 800),
    new T.ShaderMaterial({
      transparent: true,
      uniforms: { t: { value: 0 } },
      vertexShader: `varying vec3 p; void main(){p=(modelMatrix*vec4(position,1.)).xyz;gl_Position=projectionMatrix*viewMatrix*vec4(p,1.);}`,
      fragmentShader: `varying vec3 p;uniform float t;
      float hash(vec2 a){return fract(sin(dot(a,vec2(41.7,217.3)))*43758.5453);}
      float noise(vec2 a){vec2 i=floor(a),u=fract(a);u=u*u*(3.-2.*u);
      return mix(mix(hash(i),hash(i+vec2(1,0)),u.x),mix(hash(i+vec2(0,1)),hash(i+1.),u.x),u.y);}
      void main(){vec2 q=p.xz*vec2(.64,2.1);float d=distance(p,cameraPosition);
      float ripple=noise(q+vec2(t*.31,t*.68))*.64+noise(q*2.4-t*.44)*.36;
      float swell=noise(q*.13+t*.11);
      vec3 c=mix(vec3(.01,.36,.74),vec3(.03,.9,.91),swell*.68+ripple*.42);
      c+=smoothstep(.68,.74,ripple)*.15+smoothstep(.79,.85,ripple)*.52;
      gl_FragColor=vec4(mix(c,vec3(.63,.89,1.),smoothstep(36.,185.,d)),1.-smoothstep(90.,210.,d));}`,
    }),
  );
  water.renderOrder = -2;
  water.rotation.x = -PI / 2;
  return water;
}

export function horizon() {
  return assembly(({ can, ball }) => {
    for (let i = 0; i < 45; i++) {
      const x = (rand() - 0.5) * 215,
        z = -55 - rand() * 37;
      const h = 3 + rand() ** 3 * 18;
      can(0x357483, x, h * 0.39, z, 2, h * 0.83, 6);
      ball(0x519d63, x, h * 0.75, z, 3, h * 0.23, 3);
    }
  });
}
