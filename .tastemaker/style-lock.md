# Nōmiso landing page

Open with a guided flight between three labs. Carry the three satellite colors into the records chamber. The physical brain stays in place as findings move in and shared context returns to each teammate. Keep the field guide usable on its own. Keep the illustrated “One team. One brain.” scene after the flight.

The island laboratory shows one brain that the whole team shares. Keep the island illustration as a still, and keep the name section's plate built from the mark and the satellite pods. The Three.js layer supplies the moving satellites and signals. Preserve the dome alignment, the sample flow without WebGL and the reduced motion setting.

Use Outfit, navy ink (#13253d), cream paper (#fffaf0), coral lettering (#ff637c) with a dark outline and yellow (#ffda68) actions. Use the notebook treatment for citations, research examples and implementation status. Keep setup links and sample labels explicit.

## App pages (nomisod, internal/ui)

The signed-in pages, sign-in and the OAuth error page share one stylesheet, `internal/ui/assets/app.css`, served at `/assets/` with the Outfit font and the mark (`site/assets/mark.svg`, copied byte for byte). The pages run no script, so motion is CSS state change only: button lift and press, nav hover, disclosure chevron. All of it is off under reduced motion. There are no entrance animations, because people open these pages many times a day.

- App bar: navy ink with a coral rule underneath. The mark and name link to My page. The current page's link is a yellow pill (`aria-current="page"`). On a phone the links wrap onto more lines, so Sign out never hides.
- Cards: white sheet, 1.5px ink line, 16px radius, hard offset shadow `3px 4px 0 ink`. Proposals and unconfirmed links use a dashed rose line and a pink shadow; dashed means not confirmed.
- Kind tags carry a tint per kind: finding #cdeed6, hypothesis #e6dcff, experiment #cfe8ff, decision #ffda68, question #ffd0da. The evidence tag is outlined in muted ink.
- Buttons: white with an ink line and offset shadow. Yellow marks the main action of a form, rose with white text marks withdraw and delete.
- A thread's current understanding sits on ruled notebook paper with a pink margin line.
- Empty states sit in a dashed box with the mark; the small variant on Team has no mark.
- Sign-in is a single card on sand, headed by the island illustration.

Contrast, measured one pair at a time (`check_contrast.py`): ink on paper 14.84, on white 15.44, on yellow 11.39, on sand #f3ecdf 13.15, on each kind tint 11.2 to 12.4; muted #6b6457 on paper 5.63, on white 5.86, on sand 4.99; rose on white 6.44; white on rose 6.44; cream on navy 14.84; nav grey #b9c4d3 on navy 8.75; yellow on navy 11.39; coral on navy 5.39; ok #1f5c36 on #dff3e4 6.84; error #8f1f3d on #fde3e7 7.12. Coral on paper is 2.75, so coral never carries text on paper; it appears only as link underlines, rules and shadows.

Dark mode follows the system setting (`@media screen and (prefers-color-scheme: dark)`); there is no toggle, because a toggle would need a cookie or script on pages that run none. Printing stays light. Only tokens change: paper #0e1a2b, sheet #162840, sand #1d3250, field #0e1a2b, rule #33496b, text #fffaf0, muted #aab5c5, card edge #6a84ad, offset shadow #050b15, app bar #08121f, rose text #f28aa3, ok #8fdcaa on #0f2e1d, error #ffb3c1 on #3a1423. Yellow buttons and kind tags keep their light fills and navy text. Sign-in sits on the app-bar navy. The CLI's localhost sign-in page carries the same dark colours inline.
Dark contrast: cream on paper 16.80, on sheet 14.30, on sand 12.43; muted on the same three 8.43, 7.17, 6.23; rose text on sheet 6.33, on paper 7.44; ok 9.09; error 9.56; nav grey on app bar 10.66; cream on app bar 18.08; card edge on paper 4.59, on sheet 3.91 (UI floor 3).

## Archived direction from PR #33

The original notes below describe the previous design. Its measurements apply to that version only.

# Style lock — Nōmiso landing page (site/)

Established: 2026-12-15. Source: starter scaffolding (no reference images), mood "elegant / lab notebook" with a technical edge, palette hand-picked and checked with `check_contrast.py --matrix`.

Direction contract: a research lab notebook on warm paper. Thesis: "one shared brain for what the team learns in AI chats". First viewport: headline left, a live reaction-diffusion brain fed by four tools right. System: plain HTML/CSS/JS, GSAP + ScrollTrigger from CDN. Risk taken: the hero visual is a running simulation, not a picture.

## Palette
- Background: #f5f0e6 (role: page paper)
- Surface: #ebe3d3 (role: tinted bands, chat bubbles)
- Primary: #b0284f (role: brain rose; primary button, accent phrase, citations)
- Accent: #2b5a78 (role: slate ink; focus ring, tool chips, "tested" tags)
- Border: #d6ccb8 (role: hairlines, card edges; decorative only)
- On-primary: #ffffff
- Text primary: #1c1a22 — contrast vs background: 15.15 (AA pass)
- Text muted: #6b6457 — contrast vs background: 5.16, vs surface 4.59, vs sheet 5.53, vs rose tint #f3dde2 4.53 (all AA pass, measured)
- Button label color: white — contrast vs Primary: 6.44
- Sheet (cards): #fbf8f2, lighter than paper, so every text pairing above only gets stronger.
- Dark mode (site): follows the system setting, no toggle; printing stays light. Paper sections turn night: ink #fffaf0, paper #0e1a2b, paper-2 #13233a, sheet #162840, rule #33496b, muted #aab5c5, rose #f28aa3, rose-tint #3a1d2e, slate #8fb8d4, slate-tint #1b3448, on-rose #13253d. The illustrated scenes (the flight and the sky hero) keep the light tokens, because their lettering sits on daytime art. Yellow buttons keep navy text; card lines and offset shadows use `--edge` #6a84ad and `--shade` #050b15, which the scenes reset to ink; the one-colour tool marks are inverted. Contrast: cream on #0e1a2b 16.80, on #13233a 15.19, on the AI bubble #1f3352 12.21; muted on #13233a 7.62; rose on rose-tint 6.41, on #13233a 6.73; slate on slate-tint 6.11; navy on rose 6.57; navy on hover pink 8.38. The lowest measured pair is the code blocks' muted grey #a39c8c on #13253d, 5.66, the same as in light.

### Night surfaces (terminal, overnight check, code blocks)
- Night bg #1c1a22, night text #f5f0e6, night rose #f28aa3 (7.33:1), night blue #8fb8d4, night muted #a39c8c — all text-safe on night bg per the matrix.

## Color contract

Legal pairings (`check_contrast.py --matrix text=1c1a22 bg=f5f0e6 surface=ebe3d3 primary=b0284f accent=2b5a78 border=d6ccb8 on-primary=ffffff`):

- Text-safe (>=4.5): text/on-primary, text/bg, text/surface, text/border, accent/on-primary, bg/accent, primary/on-primary, surface/accent, bg/primary, surface/primary, accent/border
- UI-safe (>=3.0 and <4.5): primary/border
- Decorative (<3.0): text/primary, text/accent, border/on-primary, bg/border, surface/on-primary, surface/border, primary/accent, bg/on-primary, bg/surface

Tints, measured one by one: rose on rose tint 4.98, slate on slate tint #dde7ee 5.90, ink on rose tint 13.32, white on rose-deep #951f42 8.23.

Night matrix (`text=f5f0e6 bg=1c1a22 surface=26232e primary=f28aa3 accent=8fb8d4 border=3a3644 on-primary=1c1a22 muted=a39c8c`): text-safe for every text use on the mocks.

## Typography
- Display: Gloock 400 (headlines, mock titles). No italic exists; emphasis is color, not slant.
- Body: IBM Plex Sans 400/500/600.
- Data and labels: IBM Plex Mono 400/500 (tool names, timestamps, ids). Never body copy.
- Japanese: Noto Serif JP 600, subset to 脳みそ via the Google Fonts `text=` parameter.
- Scale: display clamp(2.5rem → 3.5rem) lh 1.08; h2 clamp(1.875rem → 2.625rem) lh 1.12; h3 1.25rem; lede 1.1875rem lh 1.55; body 1rem lh 1.6; sm .875rem; xs .75rem.

## Shape language
- Radius 4 / 8 / 12px. Hairline borders, one soft paper shadow. No rounded-full buttons.

## Density & spacing
- 4px base: .25 .5 .75 1 1.25 1.5 2 2.5 3 4 6 9 rem. Card padding >= 1.5rem. Section padding 6rem (connective), 9rem (threads, how).

## Structure
- Macrostructure: Long-Scroll Narrative. Nav N5 side rail (top bar under 960px). Hero H5 (code-native illustration). Features F5 annotated thread, F3 sticky scroll stack, F6 spec sheet. Close C2. Footer Ft2.

## Assets
- Logo: constructed geometric mark (two hemispheres with folds), assets/mark.svg. No prior identity existed.
- Illustration vs photography: no photography. Hero illustration is a code-native reaction-diffusion simulation; the unDraw library (~/.ideagram/undraw) was not populated, so none was used.
- Brand marks: Claude and OpenAI from Simple Icons via Iconify.

## Motion
- Engine: GSAP 3.12.5 + ScrollTrigger (CDN). Values follow interfaces/better-motion: enters 300ms ease-out, 12px rise, 4px blur, 100ms stagger; press scale 0.96 at 150ms.
- Scroll beats: hero entrance timeline, the "asked twice" wire drawn by scroll, sticky how-it-works pane cross-fade, meter fill.
- Reduced motion: no pulses, no reveals; the brain settles off-screen and draws once.

## Do not
- Original artwork only: no third-party characters, settings or likenesses, in art or in copy.
- No invented stats. Mockups say "Sample data." Status numbers come from the README.
- No em dashes in shipped copy.
