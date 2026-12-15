# Nōmiso landing page

Open with a guided flight between three labs. Carry the three satellite colors into the records chamber. The physical brain stays in place as findings move in and shared context returns to each teammate. Keep the field guide usable on its own.

The island laboratory shows one brain that the whole team shares. Keep the island illustration as a still, and keep the name section's plate built from the mark and the satellite pods. The Three.js layer supplies the moving satellites and signals. Preserve the dome alignment, the sample flow without WebGL and the reduced motion setting.

Use Outfit, navy ink (#13253d), cream paper (#fffaf0), coral lettering (#ff637c) with a dark outline and yellow (#ffda68) actions. Use the notebook treatment for citations, research examples and implementation status. Keep setup links and sample labels explicit.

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
- Dark mode: not needed; single light mode. Night surfaces are used inside mocks only (below).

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
