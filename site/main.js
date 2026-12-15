/* Nōmiso landing page.
   The hero brain is a Gray-Scott reaction-diffusion simulation (Karl Sims'
   "coral" parameters) masked to two hemispheres. Each finding that arrives
   along a wire seeds new folds where it lands. */
(function () {
  "use strict";

  var reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  var hasGsap = typeof window.gsap !== "undefined";
  if (hasGsap && typeof window.ScrollTrigger !== "undefined") gsap.registerPlugin(ScrollTrigger);

  /* ---------- reaction-diffusion brain ---------- */
  var brain = (function () {
    var canvas = document.querySelector(".brain-canvas");
    if (!canvas || !canvas.getContext) return null;
    var ctx = canvas.getContext("2d");

    // Brain region in the SVG viewBox (600 x 480): x 150..450, y 60..420.
    // Each hemisphere is a superellipse: flat on the inner (medial) side,
    // rounder outside, and a little wider toward the back.
    var GW = 240, GH = 288, N = GW * GH;
    var VX0 = 150, VY0 = 60, VW = 300, VH = 360;
    var CX = [226, 374], CY = 240, RX = 72, RY = 172;
    var dA = 1.0, dB = 0.5, F = 0.0545, K = 0.062;

    function lateralRx(vy) { return RX * (0.9 + 0.1 * (vy - CY) / RY); }
    function shape(vx, vy, h) {
      var medial = (vx - CX[h]) * (h === 0 ? 1 : -1) > 0;
      var rx = medial ? RX : lateralRx(vy), px = medial ? 3.4 : 2.1;
      return Math.pow(Math.abs((vx - CX[h]) / rx), px) + Math.pow(Math.abs((vy - CY) / RY), 2.3);
    }
    function outline(h) {
      var d = "";
      for (var n = 0; n <= 96; n++) {
        var t = n / 96 * Math.PI * 2, c = Math.cos(t), sn = Math.sin(t);
        var y = CY + RY * (sn < 0 ? -1 : 1) * Math.pow(Math.abs(sn), 2 / 2.3);
        var medial = (c > 0) === (h === 0);
        var rx = medial ? RX : lateralRx(y), px = medial ? 3.4 : 2.1;
        var x = CX[h] + rx * (c < 0 ? -1 : 1) * Math.pow(Math.abs(c), 2 / px);
        d += (n ? "L" : "M") + x.toFixed(1) + " " + y.toFixed(1);
      }
      return d + "Z";
    }
    [0, 1].forEach(function (h) {
      var el = document.getElementById("hemi-" + h);
      if (el) el.setAttribute("d", outline(h));
    });

    var A = new Float32Array(N), B = new Float32Array(N);
    var A2 = new Float32Array(N), B2 = new Float32Array(N);
    var mask = new Uint8Array(N), maskF = new Float32Array(N);
    var i, j, idx;

    for (j = 1; j < GH - 1; j++) {
      for (i = 1; i < GW - 1; i++) {
        idx = j * GW + i;
        var vx = VX0 + (i + 0.5) * VW / GW, vy = VY0 + (j + 0.5) * VH / GH;
        if (shape(vx, vy, 0) < 0.93 || shape(vx, vy, 1) < 0.93) { mask[idx] = 1; maskF[idx] = 1; }
      }
    }
    for (idx = 0; idx < N; idx++) { A[idx] = 1; A2[idx] = 1; }

    // Zero-flux edges: each outside cell next to the brain mirrors an inside
    // neighbour, so folds meet the outline instead of hugging it as a ring.
    var ghost = [], ghostSrc = [];
    var OFF = [-1, 1, -GW, GW, -GW - 1, -GW + 1, GW - 1, GW + 1];
    for (idx = GW + 1; idx < N - GW - 1; idx++) {
      if (mask[idx]) continue;
      for (var o = 0; o < 8; o++) {
        if (mask[idx + OFF[o]]) { ghost.push(idx); ghostSrc.push(idx + OFF[o]); break; }
      }
    }
    var G = ghost.length;
    ghost = Int32Array.from(ghost); ghostSrc = Int32Array.from(ghostSrc);

    var seed = 7;
    function rand() { seed = (seed * 16807) % 2147483647; return seed / 2147483647; }

    function plant(vx, vy, r) {
      var gi = Math.round((vx - VX0) / VW * GW), gj = Math.round((vy - VY0) / VH * GH);
      for (var y = -r; y <= r; y++) {
        for (var x = -r; x <= r; x++) {
          if (x * x + y * y > r * r || rand() < 0.25) continue;
          var p = (gj + y) * GW + (gi + x);
          if (p >= 0 && p < N && mask[p]) { B[p] = 1; A[p] = 0.5; }
        }
      }
      if (done && !frozen) wake();
    }

    function step() {
      for (var g = 0; g < G; g++) { A[ghost[g]] = A[ghostSrc[g]]; B[ghost[g]] = B[ghostSrc[g]]; }
      for (var y = 1; y < GH - 1; y++) {
        var row = y * GW;
        for (var x = 1; x < GW - 1; x++) {
          var p = row + x;
          if (!mask[p]) continue;
          var a = A[p], b = B[p];
          var lapA = -a + 0.2 * (A[p - 1] + A[p + 1] + A[p - GW] + A[p + GW]) +
            0.05 * (A[p - GW - 1] + A[p - GW + 1] + A[p + GW - 1] + A[p + GW + 1]);
          var lapB = -b + 0.2 * (B[p - 1] + B[p + 1] + B[p - GW] + B[p + GW]) +
            0.05 * (B[p - GW - 1] + B[p - GW + 1] + B[p + GW - 1] + B[p + GW + 1]);
          var abb = a * b * b;
          var na = a + dA * lapA - abb + F * (1 - a);
          var nb = b + dB * lapB + abb - (K + F) * b;
          A2[p] = na < 0 ? 0 : na > 1 ? 1 : na;
          B2[p] = nb < 0 ? 0 : nb > 1 ? 1 : nb;
        }
      }
      var t = A; A = A2; A2 = t; t = B; B = B2; B2 = t;
    }

    // Draw at display resolution with a bilinear sample and a soft threshold,
    // so folds read as ink lines rather than upscaled pixels.
    var W = 0, H = 0, img = null, gx0, gx1, gfx, gy0, gfy;
    function resize() {
      var r = canvas.getBoundingClientRect();
      var s = Math.min(window.devicePixelRatio || 1, 1.5);
      W = Math.max(1, Math.round(r.width * s));
      H = Math.max(1, Math.round(r.height * s));
      canvas.width = W; canvas.height = H;
      img = ctx.createImageData(W, H);
      gx0 = new Int32Array(W); gx1 = new Int32Array(W); gfx = new Float32Array(W);
      gy0 = new Int32Array(H); gfy = new Float32Array(H);
      for (var x = 0; x < W; x++) {
        var g = (x + 0.5) / W * GW - 0.5; if (g < 0) g = 0; if (g > GW - 1.001) g = GW - 1.001;
        gx0[x] = g | 0; gx1[x] = (g | 0) + 1; gfx[x] = g - (g | 0);
      }
      for (var y = 0; y < H; y++) {
        var h = (y + 0.5) / H * GH - 0.5; if (h < 0) h = 0; if (h > GH - 1.001) h = GH - 1.001;
        gy0[y] = h | 0; gfy[y] = h - (h | 0);
      }
      draw();
    }

    function draw() {
      if (!img) return;
      var d = img.data, o = 0;
      for (var y = 0; y < H; y++) {
        var r0 = gy0[y] * GW, r1 = r0 + GW, fy = gfy[y];
        for (var x = 0; x < W; x++) {
          var fx = gfx[x], c0 = gx0[x], c1 = gx1[x];
          var top = B[r0 + c0] + (B[r0 + c1] - B[r0 + c0]) * fx;
          var bot = B[r1 + c0] + (B[r1 + c1] - B[r1 + c0]) * fx;
          var b = top + (bot - top) * fy;
          var mt = maskF[r0 + c0] + (maskF[r0 + c1] - maskF[r0 + c0]) * fx;
          var mb = maskF[r1 + c0] + (maskF[r1 + c1] - maskF[r1 + c0]) * fx;
          var m = mt + (mb - mt) * fy;
          var t = (b - 0.2) / 0.13; t = t < 0 ? 0 : t > 1 ? 1 : t;
          d[o] = 176; d[o + 1] = 40; d[o + 2] = 79; d[o + 3] = (t * t * (3 - 2 * t)) * m * 255;
          o += 4;
        }
      }
      ctx.putImageData(img, 0, 0);
    }

    var running = false, done = false, frozen = false, visible = true, frames = 0, lastMass = 0;
    function mass() { var m = 0; for (var p = 0; p < N; p += 3) m += B[p]; return m; }

    function frame() {
      if (!running) return;
      for (var n = 0; n < 10; n++) step();
      draw();
      frames++;
      if (frames % 45 === 0) {
        var m = mass();
        if (frames > 400 && Math.abs(m - lastMass) / (m || 1) < 0.002) { done = true; running = false; return; }
        lastMass = m;
      }
      if (frames > 4000) { done = true; running = false; return; }
      requestAnimationFrame(frame);
    }

    function start() {
      if (running || !visible || frozen) return;
      running = true;
      requestAnimationFrame(frame);
    }
    function wake() { done = false; frames = 400; start(); }

    // Settle the whole pattern off-screen, a chunk per frame, then draw once.
    function settle(cb) {
      var total = 0;
      frozen = true; running = false;
      (function chunk() {
        for (var n = 0; n < 60; n++) step();
        total += 60;
        if (total < 4800) requestAnimationFrame(chunk); else { draw(); done = true; if (cb) cb(); }
      })();
    }

    if ("IntersectionObserver" in window) {
      new IntersectionObserver(function (entries) {
        visible = entries[0].isIntersecting;
        if (visible && !done) start(); else if (!visible) running = false;
      }).observe(canvas);
    }

    resize();
    var rt;
    window.addEventListener("resize", function () { clearTimeout(rt); rt = setTimeout(resize, 150); });

    return { plant: plant, start: start, settle: settle, isVisible: function () { return visible; } };
  })();

  // Wire endpoints sit on the hemisphere outlines; seeds go a little inside.
  var LANDINGS = [[183, 142], [176, 336], [417, 142], [424, 336]];

  /* ---------- hero: entrance, pulses ---------- */
  function heroStatic() {
    if (!brain) return;
    brain.plant(226, 230, 6); brain.plant(374, 250, 6);
    LANDINGS.forEach(function (p) { brain.plant(p[0], p[1], 5); });
    brain.settle();
  }

  function heroMotion() {
    var wires = [0, 1, 2, 3].map(function (n) { return document.getElementById("wire-" + n); });
    var pulses = document.querySelectorAll(".pulse"), rounds = [];
    var tl = gsap.timeline({ defaults: { ease: "power2.out" } });
    tl.from("[data-hero]", { opacity: 0, y: 12, filter: "blur(4px)", duration: 0.3, stagger: 0.1, clearProps: "filter" })
      .from(".source", { opacity: 0, y: 8, duration: 0.3, stagger: 0.1 }, 0.25)
      .from(".brain-wires .outline", { opacity: 0, duration: 0.5 }, 0.2)
      .add(function () {
        if (!brain) return;
        brain.plant(226, 230, 6); brain.plant(374, 250, 6);
        brain.start();
        pulses.forEach(function (dot, n) { fire(dot, wires[n], n, 0.15 * n); });
      }, 0.5);

    function fire(dot, wire, n, delay) {
      if (!wire) return;
      var len = wire.getTotalLength(), s = { p: 0 };
      gsap.to(s, {
        p: 1, duration: 1.1, delay: delay, ease: "power1.in",
        onStart: function () { gsap.set(dot, { opacity: 1 }); },
        onUpdate: function () {
          var pt = wire.getPointAtLength(s.p * len);
          dot.setAttribute("cx", pt.x); dot.setAttribute("cy", pt.y);
        },
        onComplete: function () {
          gsap.set(dot, { opacity: 0 });
          if (brain) brain.plant(LANDINGS[n][0], LANDINGS[n][1], 5);
          rounds[n] = (rounds[n] || 0) + 1;
          if (rounds[n] >= 6) return; // six findings per tool, then the brain rests
          var wait = 1.6 + Math.random() * 2.4;
          gsap.delayedCall(wait, function again() {
            if (brain && !brain.isVisible()) { gsap.delayedCall(1, again); return; }
            fire(dot, wire, n, 0);
          });
        }
      });
    }
  }

  /* ---------- scroll reveals ---------- */
  function reveals() {
    document.querySelectorAll("[data-reveal]").forEach(function (el) {
      var group = el.hasAttribute("data-reveal-group");
      var kids = group ? Array.prototype.filter.call(el.children, function (c) {
        return !c.classList.contains("twice") && !c.classList.contains("twice-wire");
      }) : el;
      gsap.from(kids, {
        opacity: 0, y: 12, filter: "blur(4px)",
        duration: group ? 0.3 : 0.4, stagger: group ? 0.1 : 0, ease: "power2.out",
        clearProps: "filter",
        scrollTrigger: { trigger: el, start: "top 85%", once: true }
      });
    });

    gsap.from(".meter-fill", {
      scaleX: 0, duration: 0.8, ease: "power2.out",
      scrollTrigger: { trigger: ".meter", start: "top 85%", once: true }
    });
  }

  /* ---------- problem: the "asked twice" wire, drawn by scroll ---------- */
  function twiceWire() {
    var box = document.querySelector(".histories");
    var a = document.getElementById("hit-a"), b = document.getElementById("hit-b");
    var label = document.querySelector(".twice");
    if (!box || !a || !b || !label) return;
    var ns = "http://www.w3.org/2000/svg";
    var svg = document.createElementNS(ns, "svg");
    svg.setAttribute("class", "twice-wire"); svg.setAttribute("aria-hidden", "true");
    var path = document.createElementNS(ns, "path");
    svg.appendChild(path); box.appendChild(svg);
    var st = null, lt = null;

    function layout() {
      if (window.innerWidth <= 960) return;
      // Each card's offset ignores the reveal's transform; the row's place inside
      // its card does not change with it. Together they put the wire on the rows.
      var ca = a.closest(".history"), cb = b.closest(".history");
      var ra = a.getBoundingClientRect(), rca = ca.getBoundingClientRect();
      var rb = b.getBoundingClientRect(), rcb = cb.getBoundingClientRect();
      var x1 = ca.offsetLeft + (ra.right - rca.left) + 6, y1 = ca.offsetTop + (ra.top - rca.top) + ra.height / 2;
      var x2 = cb.offsetLeft + (rb.left - rcb.left) - 6, y2 = cb.offsetTop + (rb.top - rcb.top) + rb.height / 2;
      var mx = (x1 + x2) / 2;
      path.setAttribute("d", "M" + x1 + " " + y1 + " C " + (mx + 10) + " " + y1 + ", " + (mx - 10) + " " + y2 + ", " + x2 + " " + y2);
      var len = path.getTotalLength();
      path.style.strokeDasharray = len;
      // The label sits in the free space above the second card, where the wire lands.
      label.style.left = cb.offsetLeft + "px";
      label.style.top = (cb.offsetTop - label.offsetHeight - 10) + "px";
      if (st) st.kill();
      if (lt) lt.kill();
      if (!hasGsap || reduce) { path.style.strokeDashoffset = 0; return; }
      st = gsap.fromTo(path, { strokeDashoffset: len }, {
        strokeDashoffset: 0, ease: "none",
        scrollTrigger: { trigger: box, start: "top 75%", end: "top 35%", scrub: 0.4 }
      }).scrollTrigger;
      lt = gsap.fromTo(label, { opacity: 0 }, {
        opacity: 1, ease: "none",
        scrollTrigger: { trigger: box, start: "top 45%", end: "top 35%", scrub: 0.4 }
      }).scrollTrigger;
    }
    layout();
    var t;
    window.addEventListener("resize", function () { clearTimeout(t); t = setTimeout(layout, 150); });
    if (document.fonts && document.fonts.ready) document.fonts.ready.then(layout);
  }

  /* ---------- threads: citations point at findings ---------- */
  function citations() {
    document.querySelectorAll(".cite").forEach(function (c) {
      var li = document.querySelector('[data-finding="' + c.getAttribute("data-cite") + '"]');
      if (!li) return;
      function on() { c.classList.add("is-on"); li.classList.add("is-on"); }
      function off() { c.classList.remove("is-on"); li.classList.remove("is-on"); }
      c.addEventListener("mouseenter", on); c.addEventListener("mouseleave", off);
      c.addEventListener("focus", on); c.addEventListener("blur", off);
    });
  }

  /* ---------- how: sticky pane follows the step in view ---------- */
  function howSteps() {
    var steps = document.querySelectorAll(".step");
    var panes = document.querySelectorAll(".pane");
    steps.forEach(function (s, n) {
      var mock = panes[n] && panes[n].querySelector(".mock");
      var slot = s.querySelector(".step-mock");
      if (mock && slot) slot.appendChild(mock.cloneNode(true));
    });
    if (!("IntersectionObserver" in window)) return;
    var io = new IntersectionObserver(function (entries) {
      entries.forEach(function (e) {
        if (!e.isIntersecting) return;
        var n = e.target.getAttribute("data-step");
        steps.forEach(function (s) { s.classList.toggle("is-active", s === e.target); });
        panes.forEach(function (p) { p.classList.toggle("is-active", p.getAttribute("data-pane") === n); });
      });
    }, { rootMargin: "-45% 0px -45% 0px" });
    steps.forEach(function (s) { io.observe(s); });
    steps[0] && steps[0].classList.add("is-active");
  }

  /* ---------- rail: mark the section in view ---------- */
  function rail() {
    var links = document.querySelectorAll("[data-rail]");
    if (!links.length || !("IntersectionObserver" in window)) return;
    var io = new IntersectionObserver(function (entries) {
      entries.forEach(function (e) {
        if (!e.isIntersecting) return;
        links.forEach(function (l) {
          var on = l.getAttribute("data-rail") === e.target.id;
          l.classList.toggle("is-active", on);
          if (on) l.setAttribute("aria-current", "true"); else l.removeAttribute("aria-current");
        });
      });
    }, { rootMargin: "-40% 0px -55% 0px" });
    links.forEach(function (l) {
      var s = document.getElementById(l.getAttribute("data-rail"));
      if (s) io.observe(s);
    });
  }

  citations();
  howSteps();
  rail();
  twiceWire();

  if (!hasGsap || reduce) {
    heroStatic();
  } else {
    heroMotion();
    reveals();
  }
})();
