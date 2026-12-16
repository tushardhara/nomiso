(() => {
  const sample = document.querySelector("#sample");
  const demo = document.querySelector(".demo");
  const sync = document.querySelector("#sync");
  const sources = sample.querySelector("a");
  const who = sample.querySelector(".kicker");
  const title = sample.querySelector("h2");
  const report = sample.querySelector("#report");
  const prompt = [who.textContent, title.textContent, report.textContent];

  demo.hidden = false;
  demo.onclick = () => {
    [who.textContent, title.textContent, report.textContent] = prompt;
    sync.hidden = false;
    sources.hidden = true;
    if (matchMedia("(max-width: 800px) and (orientation: portrait)").matches) {
      document
        .querySelector(".sky")
        .scrollIntoView({ block: "end", behavior: "instant" });
    }
    sample.showModal();
  };
  sample.querySelector(".close").onclick = () => sample.close();
  sample.onclick = (event) => {
    if (event.target !== sample) return;
    const box = sample.getBoundingClientRect();
    if (
      event.clientX < box.left ||
      event.clientX > box.right ||
      event.clientY < box.top ||
      event.clientY > box.bottom
    )
      sample.close();
  };
  sync.onclick = () => {
    who.textContent = "Demo · Tomás asks ChatGPT";
    title.textContent = "Why can’t people sign up?";
    report.textContent =
      "Mira spotted the problem on phones. In Kenji’s test, the keyboard covered the Join button.";
    sync.hidden = true;
    sources.hidden = false;
    sources.focus();
  };
  sources.onclick = () => sample.close();

  for (const cite of document.querySelectorAll(".cite")) {
    const finding = document.querySelector(cite.hash);
    cite.onmouseenter = cite.onfocus = () => finding.classList.add("is-on");
    cite.onmouseleave = cite.onblur = () => finding.classList.remove("is-on");
  }
})();
