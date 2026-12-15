# Island laboratory

Open `index.html` directly. All assets are local. The demo uses fictional findings and makes no network requests. The lab and Dr. Vegapunk illustrations are generated fan art. The satellites are original 3D models made from primitives. The Claude, OpenAI and GitHub marks come from Simple Icons. License files for Outfit and Three.js are beside the assets.

## Flight

Choose a lab or use Take off for the guided route. Move the pointer or use arrow keys while a flight control has focus to bank. Collect the three sample findings, then choose **Sync all three** in the records room. Select a satellite or portrait to compare each person’s original finding with what they can investigate after the exchange. Open `index.html#records` to go straight to that example. Pause to hold your position, or skip the current flight to arrive immediately. With reduced motion, travel is instant. Use Restart flight on the map to clear your progress. Opening the records room directly leaves your collected findings unchanged. Without WebGL 2 the field guide and records room still work, with portrait controls and an instant sync.

The sky, crew panels and records chamber are generated still illustrations. The room adapts the [daily exchange in chapter 1067](https://onepiece.fandom.com/wiki/Chapter_1067) for three fictional teammates. The manual group sync illustrates the story. It does not change how the service saves individual findings. The aircraft follows a [Catmull-Rom spline](https://threejs.org/docs/pages/CatmullRomCurve3.html). Its nose tracks the [path tangent](https://threejs.org/docs/pages/Curve.html#getTangentAt) while the camera follows independently. The return leg loops beyond the map viewpoint for a forward approach. The flight and guide share satellite models, orbital phase and pause state.

The flight uses [perspective projection](https://threejs.org/docs/pages/PerspectiveCamera.html), geometry built in `islands.js`, and a water shader. `flight.js` handles the guided route. `memory.js` animates the same three satellite models and uses [quadratic curves](https://threejs.org/docs/pages/QuadraticBezierCurve3.html) for the two directions of the exchange. The anatomy is stylized.

## Development

Edit `orbit.js` for the 3D layer. The checked-in bundle lets a static host or a local file run without installing packages. From the repository root, use a temporary directory to rebuild and test with installed Chrome.

```sh
deps=$(mktemp -d)
npm install --prefix "$deps" three@0.187.0 esbuild@0.28.2 playwright@1.66.0
export NODE_PATH="$deps/node_modules"
"$NODE_PATH/.bin/esbuild" site/orbit.js --bundle --minify --supported:template-literal=false --outfile=site/assets/orbit.min.js
node scripts/site-test.cjs
# Optional WebKit run
"$deps/node_modules/.bin/playwright" install webkit
node scripts/site-test.cjs --webkit
```

The [orthographic camera](https://threejs.org/docs/pages/OrthographicCamera.html) matches the island artwork. A [depth-only material](https://threejs.org/docs/pages/Material.html#colorWrite) hides the rear orbit. The [renderer](https://threejs.org/docs/pages/WebGLRenderer.html) runs only while the scene is in view and motion is enabled. The HTML demo also works without WebGL.
