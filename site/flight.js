import { memory } from "./memory.js";
import * as T from "three";
import { aircraft, island, sea, v, horizon } from "./islands.js";

const crew = [
  [
    "Mira",
    "Claude",
    41,
    "71% of first-week leavers never reached the invite screen.",
  ],
  [
    "Tomás",
    "ChatGPT",
    57,
    "Survey respondents most often said they couldn’t get their team in.",
  ],
  [
    "Kenji",
    "Claude Code",
    63,
    "People can skip step 2 without an email address. They rarely return.",
  ],
];

export function flight() {
  const root = document.querySelector("#flight");
  const $ = (selector) => root.querySelector(selector);
  const canvas = document.createElement("canvas");
  const context = canvas.getContext("webgl2", { alpha: true, antialias: true });
  if (!context) return;
  const engine = new T.WebGLRenderer({
    canvas,
    context,
    alpha: true,
    antialias: true,
  });
  const camera = new T.PerspectiveCamera(48, 1, 0.1, 520);
  const scene = new T.Scene();
  const light = new T.DirectionalLight(0xfff4d6, 2.35);
  light.position.set(-5, 10, 4);
  scene.add(light, new T.HemisphereLight(0xfffaff, 0xb6cbff, 1.85));
  scene.fog = new T.Fog(0xbcecff, 34, 135);
  const ocean = sea(),
    hub = island(0xf13d48, true);
  hub.position.set(0, 0, -22);
  hub.scale.setScalar(2.16);
  const labs = [0xfa3541, 0xffad09, 0x0079ec].map((c) => island(c));
  const { body, props } = aircraft();
  scene.add(horizon(), ocean, hub, ...labs, body);
  const markers = [...root.querySelectorAll("#stops button")];
  const brief = $(".brief"),
    go = $("#go"),
    back = $("#return"),
    still = $("#still");
  const preference = matchMedia("(prefers-reduced-motion: reduce)");
  const saved = new Set();
  const home = v(0, 15, 42);
  let paused = preference.matches,
    active = false,
    time = 0,
    last = 0;
  let joined = false,
    blend = 0;
  let stars,
    entered,
    pan = 0,
    lift = 0;
  let at = -1,
    trip = null,
    steer = 0,
    altitude = 0,
    mobile = false;
  const look = v(),
    start = v(),
    end = v(),
    aim = v();
  camera.position.copy(home);

  function message(chapter, title, clue, action) {
    $("#chapter").textContent = chapter;
    $("#goal").textContent = title;
    $("#clue").textContent = clue;
    go.textContent = action;
  }
  function panel() {
    delete brief.dataset.person;
    $("#morph").hidden = at !== 3;
    back.hidden = at === -1;
    $("#stops").hidden = at !== -1 && at !== 3;
    root.classList.toggle("inside", at === 3);
    go.disabled = false;
    markers.forEach((m, i) => {
      m.textContent = (saved.has(i) && at !== 3 ? "✓ " : "") + crew[i][0];
      m.classList.toggle("saved", saved.has(i));
    });
    if (at === -1) {
      message(
        "Shared research memory  /  " + saved.size + " of 3 synced",
        "One team. One brain.",
        "Fly to three labs and connect your team’s findings on trial drop-off.",
        saved.size === 3
          ? "Enter brain →"
          : saved.size
            ? "Resume →"
            : "Take off →",
      );
    } else if (at < 3) {
      const [name, tool, id, clue] = crew[at];
      brief.dataset.person = at;
      message(
        "Sample data  /  " + saved.size + " of 3 synced",
        name + " · " + tool + "  #" + id,
        clue,
        saved.has(at) ? "Continue →" : "Sync finding →",
      );
    } else {
      message(
        "Shared memory  /  3 of 3 synced",
        "The invite flow is the first place to look.",
        "Mira saw where people left, Tomás heard why, and Kenji found a step they could skip. Test that link before changing onboarding.",
        "See sources ↓",
      );
    }
  }
  function destination(i) {
    if (i === -1) return home.clone();
    if (i === 3) return v(0, 19, -19);
    return labs[i].position
      .clone()
      .add(v(0, 7.5, 17).multiplyScalar(labs[i].scale.x * (mobile ? 1.45 : 1)));
  }
  function target(i) {
    if (i === -1) return v(0, 7, -22);
    if (i === 3) return v(0, 18, -22);
    return labs[i].position.clone().add(v(0, 4.1 * labs[i].scale.x, 0));
  }
  function arrive(i) {
    root.style.setProperty("--portal", "0");
    trip = null;
    at = i;
    entered = time;
    joined = false;
    blend = 0;
    $("#morph").textContent = "Form brain ✦";
    camera.position.copy(destination(i));
    look.copy(target(i));
    panel();
    draw();
  }
  function travel(i) {
    if (paused || at === 3) return arrive(i);
    start.copy(camera.position);
    end.copy(destination(i));
    aim.copy(look);
    trip = { i, t: time };
    $("#stops").hidden = true;
    back.hidden = true;
    delete brief.dataset.person;
    message(
      "In flight  /  " + saved.size + " of 3 synced",
      i < 0
        ? "Returning to the islands"
        : i === 3
          ? "Entering shared memory"
          : "Flying to " + crew[i][0] + "’s lab",
      "Move left or right to bank the plane.",
      "Skip flight →",
    );
    go.disabled = false;
  }
  markers.forEach(
    (m, i) =>
      (m.onclick = () => {
        if (at !== 3) return travel(i);
        if (brief.dataset.person === String(i)) return panel();
        const [name, tool, id, clue] = crew[i];
        brief.dataset.person = i;
        message("Source #" + id, name + " · " + tool, clue, "Team answer →");
      }),
  );
  $("#morph").onclick = () => {
    panel();
    joined = !joined;
    $("#stops").hidden = joined;
    $("#morph").textContent = joined ? "Show sources" : "Form brain ✦";
    if (paused) draw();
  };
  back.onclick = () => travel(-1);
  go.onclick = () => {
    if (trip) return arrive(trip.i);
    if (at === 3) {
      if (brief.dataset.person) return panel();
      location.hash = "threads";
      return;
    }
    if (at >= 0) saved.add(at);
    const next = crew.findIndex((_, i) => !saved.has(i));
    travel(next < 0 ? 3 : next);
  };
  function draw() {
    if (at === 3) {
      stars ??= memory();
      const entry = paused ? 0 : Math.max(0, 1 - (time - entered) / 1.4) ** 3;
      root.style.setProperty("--portal", String(entry));
      blend = paused
        ? Number(joined)
        : blend + (Number(joined) - blend) * 0.075;
      stars(
        engine,
        time,
        pan,
        lift,
        entry,
        markers,
        blend * blend * (3 - 2 * blend),
      );
      return;
    }
    let bank = 0,
      fly = 1;
    if (trip) {
      const u = Math.min(1, (time - trip.t) / 2.6);
      // Pass through the glass before the camera intersects the brain mesh.
      if (trip.i === 3) {
        if (u >= 0.71) return arrive(3);
        root.style.setProperty(
          "--portal",
          String(Math.max(0, (u - 0.56) / 0.15)),
        );
      }
      if (u === 1) return arrive(trip.i);
      fly = trip.i === -1 ? Math.min(1, u * 5) : Math.min(1, (1 - u) * 6);
      const t = u * u * (3 - 2 * u),
        arc = Math.sin(u * Math.PI);
      camera.position.lerpVectors(start, end, t);
      camera.position.y += arc * (mobile ? 4 : 7);
      camera.position.x += arc * (steer * 3 + 2);
      look.lerpVectors(aim, target(trip.i), t);
      bank = arc * Math.sign(end.x - start.x) * 0.36;
    }
    camera.lookAt(look);
    camera.updateMatrixWorld();
    body.visible = at === -1 || !!trip;
    body.position
      .set(
        pan * 1.28,
        (mobile ? -0.3 : -1.26) + lift * 0.65 + Math.sin(time * 2.6) * 0.065,
        -8,
      )
      .applyQuaternion(camera.quaternion)
      .add(camera.position);
    body.quaternion.copy(camera.quaternion);
    body.rotateX(0.24);
    body.rotateY(-pan * 0.23 + 0.09 * Math.sin(time));
    body.rotateZ(-pan * 0.4 - bank + 0.045 * Math.sin(time * 1.7));
    body.scale.setScalar((mobile ? 0.26 : 0.48) * fly);
    props.forEach((p) => (p.rotation.z = time * 27));
    ocean.material.uniforms.t.value = time;
    if (at === -1 && !trip)
      markers.forEach((m, i) => {
        const pos = labs[i].position
          .clone()
          .add(v(0, [9.6, 11, 12][i] * labs[i].scale.y, 0))
          .project(camera);
        m.style.left = (pos.x + 1) * 50 + "%";
        m.style.top =
          Math.min(
            ((1 - pos.y) * root.clientHeight) / 2,
            brief.offsetTop - 12,
          ) + "px";
      });
    engine.render(scene, camera);
  }
  function frame(now) {
    time += Math.min(0.08, (now - last) / 1000);
    last = now;
    pan += (steer - pan) * 0.09;
    lift += (altitude - lift) * 0.09;
    draw();
  }
  function update() {
    still.textContent = paused ? "▶" : "Ⅱ";
    still.setAttribute("aria-label", paused ? "Play flight" : "Pause flight");
    engine.setAnimationLoop(!paused && active ? frame : null);
    if (paused && trip) arrive(trip.i);
    else if (paused) draw();
  }
  still.onclick = () => {
    paused = !paused;
    update();
  };
  preference.onchange = (e) => {
    paused = e.matches;
    update();
  };
  canvas.onpointermove = (e) => {
    if (paused) return;
    steer = (2 * e.offsetX) / canvas.clientWidth - 1;
    altitude = 1 - (2 * e.offsetY) / canvas.clientHeight;
  };
  root.addEventListener("keydown", (e) => {
    if (paused || !e.key.startsWith("Arrow")) return;
    e.preventDefault();
    steer = Number(e.key === "ArrowRight") - Number(e.key === "ArrowLeft");
    altitude = Number(e.key === "ArrowUp") - Number(e.key === "ArrowDown");
  });
  root.addEventListener("keyup", (e) => {
    if (e.key.startsWith("Arrow")) steer = altitude = 0;
  });
  canvas.onpointerleave = () => {
    steer = altitude = 0;
  };
  root.append(canvas);
  root.hidden = false;
  if (location.hash)
    document
      .getElementById(location.hash.slice(1))
      ?.scrollIntoView({ behavior: "instant" });
  new ResizeObserver(() => {
    const w = root.clientWidth,
      h = root.clientHeight;
    mobile = w / h < 1.12;
    camera.aspect = w / h;
    camera.updateProjectionMatrix();
    const ratio = Math.min(1.8, w / h);
    labs.forEach((lab, i) => {
      const z = (mobile ? [-12, 2, -10] : [-3, 8, -6])[i];
      lab.position.set(
        (mobile ? [-0.3, 0, 0.3] : [-0.33, 0.17, 0.36])[i] * ratio * (42 - z),
        0,
        z,
      );
      lab.scale.setScalar(Math.min(1.08, ratio * 0.66));
    });
    engine.setPixelRatio(Math.min(2, devicePixelRatio, 2000 / w));
    engine.setSize(w, h, false);
    if (at === 3) draw();
    else arrive(trip?.i ?? at);
  }).observe(root);
  new IntersectionObserver(([e]) => {
    active = e.isIntersecting;
    update();
  }).observe(root);
}
