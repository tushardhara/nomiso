# The landing page

This folder is the static landing page at <https://tushardhara.github.io/nomiso/>. It explains Nōmiso with a short interactive demo. Every finding in it is fictional, and the page makes no network requests.

## Preview it

Open `site/index.html` in a browser. All assets are local, so no server or build is needed.

Useful links:

- `index.html#records` opens the records room directly.
- `index.html?lite` forces the lightweight renderer. `?lite#records` does the same for the records room.

## Test it

From the repository root, install the tools into a temporary folder, then run the test with your installed Chrome:

```sh
deps=$(mktemp -d)
npm install --prefix "$deps" three@0.187.0 esbuild@0.28.2 playwright@1.66.0
export NODE_PATH="$deps/node_modules"
"$NODE_PATH/.bin/esbuild" site/orbit.js --bundle --minify --target=safari15 --supported:template-literal=false --outfile=site/assets/orbit.min.js
node scripts/site-test.cjs
# After changing the aircraft, islands or satellites, refresh the sprite atlas and stills.
node scripts/flight-sprites.cjs
node scripts/stills.cjs
# Optional WebKit run
"$deps/node_modules/.bin/playwright" install webkit
node scripts/site-test.cjs --webkit
```

The esbuild step rebuilds `assets/orbit.min.js` from `orbit.js`. The bundle is checked in, so a static host or a local file runs without installing packages.

## How the demo works

On a fresh visit, a plane takes off after 2.5 seconds and visits three labs. Each lab shows one clue about a fictional sign-up problem. The flight ends with Tomás asking ChatGPT what his teammates found. The tour runs once, then stays on the result. A link with a fragment skips the tour.

Controls:

- Choose a lab, or press **Start demo** for the manual route.
- Move the pointer, or use the arrow keys while a flight control has focus, to bank. On touchscreens, drag sideways.
- Pause holds your position. Skip arrives at once. Restart flight, on the map, clears your progress.
- In the records room, press **Show answer**. Select a satellite or portrait to compare each person's finding with the answer the team gets. **See sources** jumps to the same findings in the guide.

The guide's **Try the demo** button opens a shorter version. The two example chats and their sources work without JavaScript.

In the records room, three teammates share their findings at once. In the product, each person chooses to share, and their assistant looks findings up on request. [docs/connectors.md](../docs/connectors.md) has the setup and plan requirements.

### Motion and accessibility

The flight and orbit play even with [reduced motion](https://developer.mozilla.org/en-US/docs/Web/CSS/Reference/At-rules/@media/prefers-reduced-motion) turned on. That setting still reduces CSS transitions and turns off smooth scrolling. [touch-action](https://developer.mozilla.org/en-US/docs/Web/CSS/Reference/Properties/touch-action) keeps vertical scrolling and pinch zoom working on touchscreens.

### Rendering

- The flight gets first access to WebGL. On touch devices the guide uses Canvas 2D.
- Without WebGL 2, or if the flight [loses its graphics context](https://developer.mozilla.org/en-US/docs/Web/API/HTMLCanvasElement/webglcontextlost_event), a lightweight renderer draws views of the same models with [drawImage](https://developer.mozilla.org/en-US/docs/Web/API/CanvasRenderingContext2D/drawImage). It follows the same route and timeline.
- Without any canvas support, the guide and portrait controls still work.
- The renderer runs only while the scene is in view and motion is on.

### Code map

| File | What it does |
|---|---|
| `orbit.js` | The 3D layer, bundled into `assets/orbit.min.js` |
| `flight.js` | The guided flight |
| `route.js` | The flight paths |
| `light.js` | The lightweight renderer |
| `islands.js` | The island geometry and water shader |
| `satellites.js` | The satellite models shared by the flight and the guide |
| `memory.js` | The records room exchange |
| `main.js` | The short "Try the demo" chat in the guide |

Notes for 3D work: the aircraft follows a [Catmull-Rom spline](https://threejs.org/docs/pages/CatmullRomCurve3.html), and its nose tracks the [path tangent](https://threejs.org/docs/pages/Curve.html#getTangentAt). The flight uses a [perspective camera](https://threejs.org/docs/pages/PerspectiveCamera.html). The guide uses an [orthographic camera](https://threejs.org/docs/pages/OrthographicCamera.html) to match the island artwork, and a [depth-only material](https://threejs.org/docs/pages/Material.html#colorWrite) hides the rear orbit. `memory.js` uses [quadratic curves](https://threejs.org/docs/pages/QuadraticBezierCurve3.html) for the two directions of the exchange. The anatomy is stylized.

## Assets

- Original to this project: `mark.svg`, `shared-brain.svg`, the 3D models in `islands.js` and `satellites.js`, and `flight.webp`, which `scripts/flight-sprites.cjs` renders from those models. Also the hero and records room stills, `island.webp` and `records.webp`. `scripts/stills.cjs` draws both stills around the brain from the mark, and renders the hero's three lab islands from `islands.js`.
- AI-generated still illustrations: `crew.webp` (teammate portraits) and `sky.webp` (flight backdrop).
- `logos/`: the Claude, OpenAI and GitHub marks come from Simple Icons. They are trademarks of their owners and appear only to name the tools Nōmiso works with. Nōmiso is not affiliated with or endorsed by them.
- `outfit.woff2`: the Outfit typeface, under the SIL Open Font License 1.1 in `outfit-LICENSE.txt`.
- `orbit.min.js` bundles three.js, under the MIT License in `three-LICENSE.txt`.
