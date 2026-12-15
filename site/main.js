(() => {
  const sample = document.querySelector("#sample");
  const sync = document.querySelector("#sync");
  const messages = [
    "Mira found that 71% of first-week leavers never reached the invite screen. Her finding is still in Claude. Share it with the team?",
    "Synced #41. Tomás has a survey in ChatGPT. The top reason people gave for leaving was trouble inviting teammates. Add his finding?",
    "Synced #57. In Claude Code, Kenji discovered that people can skip step 2 without an email address. Add his test result?",
    "Synced #63. All three findings now point to the invite flow. The team can check each source before deciding what to test."
  ];
  let index;
  function show(n) {
    index = n;
    const done = n === messages.length - 1;
    sample.querySelector("#report").textContent = messages[n];
    sync.hidden = done;
    sync.nextElementSibling.hidden = !done;
    if (done) sync.nextElementSibling.focus();
  }
  document.querySelector(".demo").onclick = () => {
    show(0);
    if (matchMedia("(max-width: 800px) and (orientation: portrait)").matches) {
      document.querySelector(".sky").scrollIntoView({block:"end",behavior:"instant"});
    }
    sample.showModal();
  };
  sample.querySelector(".close").onclick = () => sample.close();
  sample.onclick = event => {
    if (event.target !== sample) return;
    const box = sample.getBoundingClientRect();
    if (event.clientX < box.left || event.clientX > box.right ||
        event.clientY < box.top || event.clientY > box.bottom) sample.close();
  };
  sync.onclick = () => show(index + 1);
  sync.nextElementSibling.onclick = () => sample.close();

  /* ---------- problem: the "asked twice" wire ---------- */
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
      label.style.left = cb.offsetLeft + "px";
      label.style.top = (cb.offsetTop - label.offsetHeight - 10) + "px";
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

  citations();
  howSteps();
  twiceWire();
})();
