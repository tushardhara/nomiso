import { lightRenderer } from "./light.js";
import {
  pod,
  colors,
  movePods,
  orbitTime,
  toggleMotion,
} from "./satellites.js";
import { flightPath, fly } from "./route.js";
import { recordsRoom } from "./memory.js";
import * as T from "three";
import { aircraft, island, sea, v, horizon } from "./islands.js";

const crew = [
  {
    name: "Mira",
    tool: "Claude",
    source: "#f41",
    work: "Mira checks the signup numbers in Claude.",
  },
  {
    name: "Tomás",
    tool: "ChatGPT",
    source: "#f57",
    work: "Tomás reads customer feedback in ChatGPT.",
  },
  {
    name: "Kenji",
    tool: "Claude Code",
    source: "#f63",
    work: "Kenji tests the signup form with Claude Code.",
  },
];
const question = "Why can’t people sign up?";

export function flight() {
  const root = document.querySelector("#flight");
  const $ = (selector) => root.querySelector(selector);
  let canvas = document.createElement("canvas");
  const small = matchMedia("(pointer: coarse)").matches;
  let world;
  if (!new URLSearchParams(location.search).has("lite")) {
    try {
      const gl = canvas.getContext("webgl2", {
        alpha: true,
        antialias: !small,
      });
      if (gl) world = createWorld(canvas, gl);
    } catch (error) {
      console.warn("Unable to start 3D flight", error);
      canvas = document.createElement("canvas");
    }
  }
  const { camera, labs, body } = world ?? {
    camera: new T.PerspectiveCamera(48, 1, 0.1, 520),
    labs: crew.map(() => new T.Object3D()),
    body: new T.Object3D(),
  };
  function lightweight() {
    const ctx = canvas.getContext("2d");
    return ctx ? lightRenderer(canvas, ctx, draw) : null;
  }
  let engine = world?.engine ?? lightweight();
  const markers = [...root.querySelectorAll("#stops button")];
  const brief = $(".brief"),
    go = $("#go"),
    back = $("#return"),
    still = $("#still");
  let touring = !!engine && !location.hash;
  const live = root.querySelectorAll("[aria-live]");
  function setTour(enabled) {
    touring = enabled;
    live.forEach((region) =>
      region.setAttribute("aria-live", enabled ? "off" : "polite"),
    );
  }
  setTour(touring);
  function takeControl(event) {
    if (touring && event.target !== still && event.target.closest("button, a"))
      setTour(false);
  }
  root.addEventListener("click", takeControl, true);
  root.addEventListener("focusin", takeControl);
  const saved = new Set();
  const home = v(0, 15, 42);
  let paused = !engine,
    active = false,
    time = 0,
    last = 0;
  const records = $("#records"),
    exchange = $("#exchange"),
    compare = $("#compare");
  const people = [...records.querySelectorAll(".crew button")];
  const targets = [...records.querySelectorAll(".aerials button")];
  targets.forEach((target, i) => (target.onclick = () => people[i].click()));
  // The tour and the notebook show the same three examples.
  const findings = crew.map(
    ({ source }) => document.querySelector(source + " .ftext").textContent,
  );
  const received = [
    "Tomás heard that customers couldn’t find Join. Kenji tested it on a phone and saw the keyboard cover the button.",
    "Mira spotted the problem on phones. In Kenji’s test, the keyboard covered the Join button.",
    "Your keyboard hid Join during testing. That may explain why customers told Tomás they couldn’t find it.",
  ];
  let room,
    entered,
    selected = 1,
    synced = false,
    started = null,
    before = true;
  let pan = 0,
    lift = 0;
  let at = -1,
    trip = null,
    steer = 0,
    altitude = 0,
    mobile = false;
  const look = v();
  function dock(i) {
    const eye = destination(i);
    if (i === 3) return v(0, 19, -17);
    const dist =
      i === -1 ? 8 : Math.min(7, (eye.z - labs[i].position.z) * 0.42);
    return eye.add(
      v(0, i === -1 ? (mobile ? -1.3 : -2.24) : -dist * 0.35, -dist),
    );
  }
  camera?.position.copy(home);

  function message(chapter, title, clue, action) {
    $("#chapter").textContent = chapter;
    $("#goal").textContent = title;
    $("#clue").textContent = clue;
    go.textContent = action;
  }
  function readout() {
    const { name, tool } = crew[selected];
    const busy = started !== null;
    people.forEach((button, i) =>
      button.setAttribute("aria-pressed", String(selected === i)),
    );
    $("#records small").textContent =
      busy && before
        ? "Sharing with Nōmiso"
        : before
          ? "Demo · Before sharing"
          : "Demo · " + name + " asks " + tool;
    $("#records h2").textContent = before ? name + " · " + tool : question;
    $("#records p").textContent = before
      ? findings[selected]
      : busy
        ? "Looking up what the team shared with Nōmiso…"
        : received[selected];
    exchange.textContent = busy
      ? "Skip animation"
      : synced
        ? "See sources ↓"
        : "Show answer →";
    compare.hidden = !synced;
    $("#replay").hidden = !synced || paused;
    compare.textContent = before ? "Show answer" : "Before sharing";
  }
  people.forEach(
    (button, i) =>
      (button.onclick = () => {
        selected = i;
        readout();
        if (paused) draw();
      }),
  );
  function complete() {
    synced = true;
    started = null;
    before = false;
    readout();
  }
  exchange.onclick = sync;
  function sync() {
    if (synced) {
      document.querySelector(".back-room").hidden = false;
      location.hash = "threads";
      return;
    }
    if (paused || started !== null) complete();
    else {
      started = time;
      readout();
    }
    if (paused) draw();
  }
  $("#replay").onclick = () => {
    synced = false;
    before = true;
    exchange.click();
  };
  compare.onclick = () => {
    before = !before;
    readout();
  };
  function panel() {
    delete brief.dataset.person;
    records.hidden = at !== 3;
    brief.hidden = at === 3;
    back.hidden = at === -1 || !engine;
    $("#restart").hidden = at !== -1 || saved.size === 0;
    $("#stops").hidden = at !== -1;
    root.classList.toggle("inside", at === 3);
    markers.forEach((m, i) => {
      m.setAttribute(
        "aria-label",
        crew[i].name + (saved.has(i) ? ", visited" : ""),
      );
      m.classList.toggle("saved", saved.has(i));
    });
    if (at === -1) {
      message(
        "Shared memory for AI chats",
        "Ask AI what your team already knows.",
        "Share what you learn in Claude. A teammate can find it in ChatGPT.",
        saved.size === 3
          ? "See results →"
          : saved.size
            ? "Resume →"
            : "Start demo →",
      );
    } else if (at < 3) {
      const { name, tool } = crew[at];
      brief.dataset.person = at;
      message(
        "Demo · " + name + " shares from " + tool,
        question,
        findings[at],
        saved.size === 2 && !saved.has(at) ? "Enter records room →" : "Next →",
      );
    } else readout();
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
    const focusNext = root.contains(document.activeElement);
    started = null;
    before = !synced;
    if (engine) {
      camera.position.copy(destination(i));
      look.copy(target(i));
    }
    panel();
    if (focusNext && !root.contains(document.activeElement))
      (at === 3 ? exchange : go).focus({ preventScroll: true });
    draw();
  }
  function route(i, departure) {
    const from = dock(at),
      to = dock(i);
    return {
      i,
      t: departure,
      curve: flightPath(from, to, i === -1),
      startOffset: destination(at).sub(from),
      endOffset: i === 3 ? v(0, 1, 8) : destination(i).sub(to),
    };
  }
  function travel(i) {
    if (paused || at === 3) return arrive(i);
    trip = route(i, time);
    $("#restart").hidden = true;
    $("#stops").hidden = true;
    back.hidden = true;
    delete brief.dataset.person;
    // Keep the introduction readable through the first automatic takeoff.
    if (touring && at === -1) {
      go.textContent = "Skip flight →";
      return;
    }
    message(
      i < 0
        ? "Demo"
        : i === 3
          ? "Demo · Nōmiso"
          : "Demo · Flying to " + crew[i].name,
      i < 0 ? "Returning to the islands" : question,
      i < 0
        ? "Choose a teammate to visit their lab."
        : i === 3
          ? "All three teammates chose to share their findings with Nōmiso."
          : crew[i].work,
      "Skip flight →",
    );
  }
  markers.forEach(
    (m, i) =>
      (m.onclick = () => {
        travel(i);
        go.focus({ preventScroll: true });
      }),
  );
  back.onclick = () => travel(-1);
  $("#restart").onclick = () => {
    saved.clear();
    document.querySelector(".back-room").hidden = true;
    selected = 1;
    synced = false;
    arrive(-1);
    go.focus({ preventScroll: true });
  };
  go.onclick = advance;
  function advance() {
    if (trip) return arrive(trip.i);
    if (at >= 0) {
      // A sync from the guide preview must not consume the flight's finale.
      if (!saved.has(at)) synced = false;
      saved.add(at);
    }
    const next = crew.findIndex((_, i) => !saved.has(i));
    travel(next < 0 ? 3 : next);
  }
  function draw() {
    if (!engine) return;
    if (at === 3) {
      room ??= recordsRoom(targets);
      root.style.setProperty(
        "--portal",
        String(paused ? 0 : Math.max(0, 1 - (time - entered) / 0.75)),
      );
      if (started !== null) {
        if (time - started >= 2.9) complete();
        else if (before && time - started >= 1.45) {
          before = false;
          readout();
        }
      }
      const progress = started === null ? 0 : (time - started) / 2.9;
      room(engine, time, progress, selected, records.clientHeight);
      return;
    }
    body.visible = at === -1 || !!trip;
    const scale = mobile ? 0.26 : 0.48;
    if (trip) {
      const { i, curve, startOffset, endOffset } = trip;
      const u = Math.min(1, (time - trip.t) / (i === -1 ? 3.8 : 2.8));
      if (u === 1) return arrive(i);
      if (i === 3)
        root.style.setProperty(
          "--portal",
          String(Math.max(0, (u - 0.78) / 0.22)),
        );
      const t = u * u * (3 - 2 * u);
      const arc = Math.sin(t * Math.PI);
      fly(body, curve, t, pan, lift);
      const offset = startOffset.clone().lerp(endOffset, t);
      offset.y += arc * 4;
      camera.position.copy(body.position).add(offset);
      // Keep the aircraft framed below the horizon as the camera cranes up.
      const pitch = (index) => {
        const d = target(index).sub(destination(index));
        return Math.atan2(d.y, -d.z);
      };
      const angle = T.MathUtils.lerp(pitch(at), i === 3 ? 0 : pitch(i), t);
      const follow = -Math.atan2(offset.y, offset.z) + (mobile ? 0.015 : 0.065);
      camera.rotation.set(
        T.MathUtils.lerp(angle, follow, Math.min(1, arc * 2.5)),
        0,
        0,
      );
      if (i === 3) body.scale.setScalar(scale);
      else body.scale.setScalar(scale * Math.min(1, offset.z / 7));
    } else {
      camera.lookAt(look);
      body.position.copy(dock(at));
      body.position.y += Math.sin(time * 2.6) * 0.065;
      body.rotation.set(
        0.04 + lift * 0.13,
        -pan * 0.16,
        -pan * 0.48 + 0.045 * Math.sin(time * 1.7),
      );
      body.scale.setScalar(scale);
    }
    camera.updateMatrixWorld();
    if (world) {
      const { props, ocean } = world;
      props.forEach((p) => (p.rotation.z = time * 27));
      ocean.material.uniforms.t.value = time;
    }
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
    if (world) {
      movePods(world.satellites, orbitTime(), 3.87, true);
      engine.render(world.scene, camera);
    } else engine.world(camera, labs, body, time);
  }
  function frame(now) {
    if (last) time += Math.min(0.08, (now - last) / 1000);
    last = now;
    pan += (steer - pan) * 0.09;
    lift += (altitude - lift) * 0.09;
    // Follow the visible scene clock so pause and slow frames preserve each stop.
    if (touring && !trip && entered !== undefined) {
      const dwell = time - entered;
      if (at === 3) {
        if (synced) setTour(false);
        else if (started === null && dwell >= 2) sync();
      } else if (dwell >= (at === -1 ? 2.5 : 4.5)) advance();
    }
    draw();
  }
  function update() {
    still.textContent = paused ? "▶ Play" : "Ⅱ";
    still.classList.toggle("play", paused);
    still.setAttribute("aria-label", paused ? "Play flight" : "Pause flight");
    last = 0;
    engine.setAnimationLoop(!paused && active ? frame : null);
    if (paused) draw();
  }
  still.onclick = toggleMotion;
  document.addEventListener("nomiso-motion", (e) => {
    if (!engine) return;
    paused = e.detail;
    if (at === 3) readout();
    update();
  });
  root.onpointermove = (e) => {
    if (paused) return;
    if (e.target !== canvas) return;
    const rect = canvas.getBoundingClientRect();
    steer = (2 * (e.clientX - rect.left)) / rect.width - 1;
    altitude = 1 - (2 * (e.clientY - rect.top)) / rect.height;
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
  root.onpointerup =
    root.onpointercancel =
    root.onpointerleave =
      () => {
        steer = altitude = 0;
      };
  if (engine) root.append(canvas);
  root.hidden = !engine;
  still.hidden = !engine;
  $(".aerials").hidden = !engine;
  const visit = document.querySelector(".visit");
  visit.hidden = false;
  function openRoom() {
    root.hidden = false;
    setTour(false);
    arrive(3);
    root.scrollIntoView({ behavior: "instant" });
    exchange.focus({ preventScroll: true });
  }
  document.querySelector(".back-room").onclick = visit.onclick = (e) => {
    e.preventDefault();
    openRoom();
  };
  if (location.hash === "#records") openRoom();
  else if (location.hash)
    document
      .getElementById(location.hash.slice(1))
      ?.scrollIntoView({ behavior: "instant" });
  if (!engine) return;
  function resize() {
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
    engine.setPixelRatio(
      Math.min(
        small ? 1.5 : 2,
        devicePixelRatio,
        2000 / w,
        Math.sqrt(2600000 / (w * h)),
      ),
    );
    engine.setSize(w, h, false);
    if (trip) trip = route(trip.i, trip.t);
    if (at === 3 || trip) draw();
    else {
      const since = entered;
      arrive(at);
      entered = since ?? time;
    }
  }
  if (world)
    canvas.addEventListener(
      "webglcontextlost",
      () => {
        engine.setAnimationLoop(null);
        const old = canvas;
        canvas = document.createElement("canvas");
        old.replaceWith(canvas);
        world = null;
        engine = lightweight();
        if (!engine) {
          root.hidden = true;
          return;
        }
        resize();
        update();
      },
      { once: true },
    );
  new ResizeObserver(resize).observe(root);
  new IntersectionObserver(([e]) => {
    active = e.isIntersecting;
    update();
  }).observe(root);
}

function createWorld(canvas, context) {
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
  const orbit = new T.Group();
  const satellites = colors.map(pod);
  orbit.position.y = 9;
  orbit.rotation.z = 0.28;
  orbit.add(...satellites);
  const ring = new T.Mesh(
    new T.TorusGeometry(3.87, 0.02, 6, 160),
    new T.MeshBasicMaterial({ color: 0xffffff }),
  );
  ring.rotation.x = 1.28;
  orbit.add(ring);
  hub.add(orbit);
  return { engine, camera, scene, ocean, labs, body, props, satellites };
}
