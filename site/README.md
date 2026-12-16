# Island laboratory

Open `index.html` directly. All assets are local. The demo uses fictional findings and makes no network requests. See [Assets](#assets) for where each image and font comes from.

## Flight

On a fresh visit, the plane takes off after 2.5 seconds. The opening explanation stays visible through takeoff. Each lab shows one clue about a fictional signup problem, and the flight ends with Tomás asking ChatGPT what his teammates found. The tour runs once and stays on the result. Choosing a flight action or focusing it with the keyboard hands control to the visitor. Direct links with a fragment skip the tour. The flight and orbit start playing even with [reduced motion](https://developer.mozilla.org/en-US/docs/Web/CSS/Reference/At-rules/@media/prefers-reduced-motion) enabled. That setting still reduces CSS transitions and disables smooth scrolling.

Choose a lab or use **Start demo** for the manual route. Move the pointer or use arrow keys while a flight control has focus to bank. Visit the three labs, then choose **Show answer** in the records room. Select a satellite or portrait to compare each person’s original finding with the answer they can get from the team. **See sources** jumps to the same three findings in the illustrated guide. Open `index.html#records` to go straight to that example. Pause to hold your position, or skip the current flight to arrive immediately. While paused, travel and sync are instant. Use Restart flight on the map to clear your progress. Opening the records room directly leaves your collected findings unchanged. Use Play to resume after pausing. On touchscreens, drag horizontally to bank. The [touch-action](https://developer.mozilla.org/en-US/docs/Web/CSS/Reference/Properties/touch-action) setting keeps vertical scrolling and pinch zoom available.

The guide’s **Try the demo** button opens a shorter version. Share the sample finding from Claude to see how it helps a teammate in ChatGPT. The two example chats and their linked sources also work without JavaScript.

The flight gets first access to WebGL. On touch devices the guide uses Canvas 2D. If WebGL 2 is unavailable or the flight [loses its graphics context](https://developer.mozilla.org/en-US/docs/Web/API/HTMLCanvasElement/webglcontextlost_event), a lightweight renderer uses [drawImage](https://developer.mozilla.org/en-US/docs/Web/API/CanvasRenderingContext2D/drawImage) with views of the original models. It follows the same flight route and exchange timeline. Append `?lite` to force this mode, or `?lite#records` for the room. Without any canvas support the guide and portrait controls still work.

In the records room, three fictional teammates send their findings to one shared brain at once, and each gets back what the others learned. In the product, each teammate chooses to share, and their assistant retrieves findings on request. See the [connector guide](../docs/connectors.md) for setup and links to the current Claude and ChatGPT plan requirements. The aircraft follows a [Catmull-Rom spline](https://threejs.org/docs/pages/CatmullRomCurve3.html). Its nose tracks the [path tangent](https://threejs.org/docs/pages/Curve.html#getTangentAt) while the camera follows independently. The return leg loops beyond the map viewpoint for a forward approach. The flight and guide share satellite models, orbital phase and pause state.

The flight uses [perspective projection](https://threejs.org/docs/pages/PerspectiveCamera.html), geometry built in `islands.js`, and a water shader. `flight.js` handles the guided route. `memory.js` animates the same three satellite models and uses [quadratic curves](https://threejs.org/docs/pages/QuadraticBezierCurve3.html) for the two directions of the exchange. The anatomy is stylized.

## Development

Edit `orbit.js` for the 3D layer. The checked-in bundle lets a static host or a local file run without installing packages. From the repository root, use a temporary directory to rebuild and test with installed Chrome.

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

The [orthographic camera](https://threejs.org/docs/pages/OrthographicCamera.html) matches the island artwork. A [depth-only material](https://threejs.org/docs/pages/Material.html#colorWrite) hides the rear orbit. The [renderer](https://threejs.org/docs/pages/WebGLRenderer.html) runs only while the scene is in view and motion is enabled. The HTML demo also works without WebGL.

## Assets

- Original to this project: `mark.svg`, `shared-brain.svg`, the 3D models in `islands.js` and `satellites.js`, `flight.webp`, which `scripts/flight-sprites.cjs` renders from those models, and the hero and records room stills `island.webp` and `records.webp`. `scripts/stills.cjs` draws both stills around the brain from the mark, and renders the hero's three lab islands from `islands.js`.
- AI-generated still illustrations: `crew.webp` (teammate portraits) and `sky.webp` (flight backdrop).
- `logos/`: the Claude, OpenAI and GitHub marks come from Simple Icons. They are trademarks of their owners and appear only to name the tools Nōmiso works with. Nōmiso is not affiliated with or endorsed by them.
- `outfit.woff2`: the Outfit typeface, under the SIL Open Font License 1.1 in `outfit-LICENSE.txt`.
- `orbit.min.js` bundles three.js, under the MIT License in `three-LICENSE.txt`.
