# Rights review for the Apache-2.0 release

**Date:** 15 Dec 2026.
**Scope:** every file tracked in git at `origin/main` commit `9ad34b9`, the Go module graph in `go.mod` and `go.sum`, and the commit history (251 commits).
**Decision under review:** the owner chose the Apache License 2.0 for the open-source release, subject to this review.

## What merging this PR confirms

Merging the PR that adds this file is the owner's confirmation that:

1. The owner holds the rights needed to license this repository, as set out in [section 1](#1-contributors).
2. The repository's own code and documentation are licensed under Apache-2.0 (`LICENSE`), with the copyright line in `NOTICE`.
3. The files listed in `NOTICE` keep their own licenses and are not covered by the Apache grant.
4. Every item under [Before merge](#before-merge) has been resolved or deliberately accepted.

Items under [After merge](#after-merge) remain open and are tracked here.

## Summary

- **Go dependencies:** no incompatible licenses. Every module that ends up in `nomisod` or `nomiso` is MIT, BSD-3-Clause or Apache-2.0, plus SQLite, which is public domain. One MPL-2.0 module appears in `go.sum`, but it is reached only through a dependency's tests and is not compiled into anything.
- **Contributors:** one human author. The other names in the history are AI coding tools and GitHub's merge button.
- **Bundled code and fonts:** three.js (MIT) and Outfit (OFL-1.1). Both are compatible, and their license files are already beside them.
- **Needs the owner:**
  - Four of the five AI-generated illustrations. Two of them, `island.webp` and `records.webp`, are One Piece fan art by the site's own description.
  - The three product logos.
  - Private vulnerability reporting, which is off.
- **No Go binaries or video files are tracked.** `bin/` is in `.gitignore` and has never been committed. The only checked-in build output is `site/assets/orbit.min.js` (section 3).

## 1. Contributors

These are the distinct names from `git log --format='%an%n%cn%n%(trailers:key=Co-Authored-By,valueonly)'`. Email addresses are left out on purpose.

| Name | Role in the history | Commits | What it is |
|---|---|---|---|
| Tushar Dhara | author | 248 | The owner. Sole human author. |
| Tushar Dhara | committer | 213 | |
| GitHub | committer | 35 | Commits made with GitHub's web merge button. All 35 are merge commits; none adds content of its own. |
| Claude | author and committer | 3 | An AI coding tool (Anthropic). The skeleton and two M0 documents on 9 Dec 2026. |
| Claude Opus 5.5 | `Co-Authored-By` trailer | 206 | An AI coding tool (Anthropic), working at the owner's direction. |
| Claude Fable 5.2 | `Co-Authored-By` trailer | 3 | An AI coding tool (Anthropic), working at the owner's direction. |

**Findings**

- No other person has contributed, so no other contributor has to consent to the license.
- The repository has no CLA and no DCO. From now on, `CONTRIBUTING.md` states the inbound = outbound rule: contributions come in under Apache-2.0, as section 5 of the license provides.
- Two points only the owner can confirm. Both are under [Before merge](#before-merge):
  - Much of the history is AI-assisted. Do the terms of the AI tools used let the owner own and license their output?
  - Does any employment, client or company agreement claim rights in this work?

## 2. Go dependencies

**Method**

- Read each module's license file from the module cache. `go mod download -json <module>@<version>` gives the `Dir`.
- Decided whether a module is compiled into the binaries with `go list -deps ./cmd/...`, for `GOOS=linux` (the server image) and `GOOS=darwin` (the CLI on a Mac).
- For modules that are not compiled in, found the reason with `go mod why -m`.

The repository vendors no Go code (there is no `vendor/` directory).

| Module | Version | License | In the binaries | Compatible with Apache-2.0 |
|---|---|---|---|---|
| github.com/dustin/go-humanize | v1.1.0 | MIT | yes | yes |
| github.com/golang-jwt/jwt/v5 | v5.3.1 | MIT | no (tests of go-sdk) | yes |
| github.com/google/go-cmp | v0.7.0 | BSD-3-Clause | no (tests of jsonschema-go) | yes |
| github.com/google/jsonschema-go | v0.4.3 | MIT | yes (direct) | yes |
| github.com/google/pprof | v0.0.0-20261016150608-1facf8f91b50 | Apache-2.0 | no (tests of sqlite) | yes |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause | yes | yes |
| github.com/hashicorp/golang-lru/v2 | v2.0.7 | MPL-2.0 | no (tests of libc) | yes, see note 1 |
| github.com/mattn/go-isatty | v0.0.24 | MIT | macOS builds only | yes |
| github.com/modelcontextprotocol/go-sdk | v1.9.1 | Apache-2.0, part MIT, see note 2 | yes (direct) | yes |
| github.com/ncruces/go-strftime | v1.1.0 | MIT | macOS builds only | yes |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | yes | yes |
| github.com/segmentio/asm | v1.1.3 | MIT | yes | yes |
| github.com/segmentio/encoding | v0.5.4 | MIT | yes | yes |
| github.com/yosida95/uritemplate/v3 | v3.0.2 | BSD-3-Clause | yes | yes |
| golang.org/x/mod | v0.42.0 | BSD-3-Clause | no (tests of libc) | yes |
| golang.org/x/oauth2 | v0.35.0 | BSD-3-Clause | yes | yes |
| golang.org/x/sync | v0.24.0 | BSD-3-Clause | yes | yes |
| golang.org/x/sys | v0.49.0 | BSD-3-Clause | yes | yes |
| golang.org/x/time | v0.15.0 | BSD-3-Clause | yes | yes |
| golang.org/x/tools | v0.52.0 | BSD-3-Clause | no (tests of go-sdk) | yes |
| modernc.org/cc/v4 | v4.30.6-0.20261101114202-1b9d1a076f6b | BSD-3-Clause | no (tests of libc) | yes |
| modernc.org/ccgo/v4 | v4.38.1 | BSD-3-Clause | no (tests of libc) | yes |
| modernc.org/fileutil | v1.4.0 | BSD-3-Clause | no (tests of sqlite) | yes |
| modernc.org/gc/v2 | v2.6.5 | BSD-3-Clause | no (tests of libc) | yes |
| modernc.org/gc/v3 | v3.2.0 | BSD-3-Clause | no (tests of libc) | yes |
| modernc.org/goabi0 | v0.2.0 | BSD-3-Clause | no (tests of libc) | yes |
| modernc.org/libc | v1.80.1 | BSD-3-Clause, see note 3 | yes | yes |
| modernc.org/mathutil | v1.7.1 | BSD-3-Clause | yes | yes |
| modernc.org/memory | v1.12.1 | BSD-3-Clause, see note 4 | yes | yes |
| modernc.org/opt | v0.2.0 | BSD-3-Clause | no (tests of libc) | yes |
| modernc.org/sortutil | v1.2.1 | BSD-3-Clause | no (tests of libc) | yes |
| modernc.org/sqlite | v1.64.0 | BSD-3-Clause, see note 5 | yes (direct) | yes |
| modernc.org/strutil | v1.2.1 | BSD-3-Clause | no (tests of libc) | yes |
| modernc.org/token | v1.1.0 | BSD-3-Clause | no (tests of libc) | yes |

Every binary also links the Go standard library, which is BSD-3-Clause.

**Notes**

1. **golang-lru/v2 (MPL-2.0)** is a weak, file-level copyleft license, and it would be compatible even if it were linked. `go mod why -m` shows it is reached only through `modernc.org/libc.test`, so it is not compiled into `nomisod` or `nomiso`. If a future dependency starts linking it, the MPL files must stay under the MPL and their source must remain available. Changing Nōmiso's own license would not be required.
2. **go-sdk's** `LICENSE` says the MCP project is moving from MIT to Apache-2.0:
   - New code is Apache-2.0.
   - Older contributions whose authors have not agreed to relicense stay MIT.
   - Documentation is CC-BY-4.0.

   All three are compatible. The module has no `NOTICE` file, so nothing extra has to be carried.
3. **libc** is BSD-3-Clause. Its `LICENSE-3RD-PARTY.md` lists code taken from Go (BSD-3-Clause), musl libc (MIT), go-netdb (MIT) and NixOS/nixpkgs (MIT). All of it is permissive.
4. **memory** includes code from Go and mmap-go, both BSD-3-Clause. Its `LICENSE-LOGO` file only links to the project logo's Wikimedia Commons page. That is an attribution reference, not a code license.
5. **sqlite** carries the SQLite C library translated to Go, and SQLite is public domain. Its `LICENSE-3RD-PARTY.md` (sections 1 to 4) shows:
   - Nothing linked into a program is copyleft.
   - sqlite-vec (MIT) is linked only when `modernc.org/sqlite/vec` is imported. Nōmiso imports only `modernc.org/sqlite`.
6. **The golang.org/x modules** each ship Google's `PATENTS` file. It is an extra patent grant and asks nothing of the user.
7. **No dependency has a `NOTICE` file.** Apache-2.0 section 4(d) therefore adds no notices for the binaries to carry. MIT and BSD do require their copyright and license text in binary distributions. See [After merge](#after-merge), item 4.

**Tools used only to build or test the site.** These are not committed and not shipped:

| Tool | Version | License |
|---|---|---|
| esbuild | 0.28.2 | MIT |
| Playwright | 1.66.0 | Apache-2.0 |
| three | 0.187.0 | MIT (its build is bundled, see section 3) |

## 3. Bundled files and assets

**Searches**

- Tracked files with license names: `git ls-files | grep -iE 'license|copying|notice|\.min\.'`.
- Tracked media and binaries: `git ls-files | grep -iE '\.(mp4|mov|png|jpe?g|gif|zip|tar|gz|exe|bin|db|sqlite)$'`. This found nothing.
- The site loads nothing from a CDN: `site/index.html` and `site/styles.css` contain no remote `src`, `href`, `@import` or `url()`.

### site/assets

| File | What it is | Origin | License | Status |
|---|---|---|---|---|
| `orbit.min.js` | Minified bundle of `site/orbit.js` and the modules it imports | Built with esbuild from this repository's code and three.js r187. Its built-in license block says "Copyright 2010-2026 Three.js Authors, SPDX-License-Identifier: MIT". The command is in `site/README.md`. | Own code: Apache-2.0. three.js: MIT | OK. Listed in `NOTICE`. |
| `three-LICENSE.txt` | three.js license | mrdoob/three.js | MIT | OK |
| `outfit.woff2` | Outfit typeface | Outfitio/Outfit-Fonts | OFL-1.1, no Reserved Font Name | OK. The font stays under the OFL, not Apache-2.0. Listed in `NOTICE`. |
| `outfit-LICENSE.txt` | Outfit license | Outfitio/Outfit-Fonts | OFL-1.1 | OK |
| `mark.svg` | The Nōmiso brain mark, hand-written SVG paths | Added in `e7ba328` with the first landing page | Assumed to be the project's own | **Owner to confirm** that it was drawn for this project and does not copy an existing mark. |
| `logos/claude.svg` | Claude logo | Simple Icons according to `site/README.md`. Not verified: its markup (48 px size, no `<title>`) differs from `github.svg`. | Trademark of Anthropic, not licensed under Apache-2.0 | **Owner action**, see [After merge](#after-merge), item 2. Listed in `NOTICE`. |
| `logos/github.svg` | GitHub logo | Simple Icons according to `site/README.md`. Its markup matches Simple Icons' format. | Trademark of GitHub, not licensed under Apache-2.0 | **Owner action**, as above. Listed in `NOTICE`. |
| `logos/openai.svg` | OpenAI logo | Simple Icons according to `site/README.md`. Not verified: Simple Icons removed its OpenAI icon in PR #13944, merged 29 Nov 2025, before this file was added. | Trademark of OpenAI, not licensed under Apache-2.0 | **Owner action**: confirm where it came from, then replace it or check OpenAI's brand terms. Listed in `NOTICE`. |
| `flight.webp` | Sprite atlas of the islands, aircraft and satellites | Rendered by `scripts/flight-sprites.cjs` from this repository's own three.js models | Apache-2.0 | OK |
| `sky.webp` | Sky and clouds | AI-generated | Unclear: depends on the generator's terms | **Owner to confirm** which generator made it and that its terms allow redistribution. |
| `crew.webp` | Three manga-style portraits of the fictional teammates | AI-generated | As above | **Owner to confirm**: which generator, and that the portraits are not modelled on real people or existing characters. |
| `island.webp` | A giant brain in a glass dome on a lab island | AI-generated. `site/README.md` calls the lab illustrations "generated fan art", and the design follows One Piece's Egghead island. | Unclear: possibly a derivative of a copyrighted work | **Owner decision before merge**, see [Before merge](#before-merge), item 3. |
| `records.webp` | The records chamber, a brain in a glass tank | AI-generated. `site/README.md` says the room "adapts the daily exchange in chapter 1067" of One Piece. | As above | **Owner decision before merge**, as above. |
| `scientist.webp` | Dr. Vegapunk, a One Piece character | AI-generated fan art | Derivative of a copyrighted character | Being removed in a separate PR (`oss/m1-site`). It stays in the tree until that PR is merged. |

**Simple Icons and trademarks.** Simple Icons is released under CC0-1.0, but its disclaimer says that this "doesn't mean to imply that all icons within the project are also CC0". Each logo remains its owner's trademark either way. That is why `NOTICE` lists all three logos as outside the Apache grant.

### Elsewhere in the repository

| Path | Finding |
|---|---|
| `bin/` | Not tracked: it is in `.gitignore`, and `git log --all -- 'bin/*'` is empty. No built binaries or videos have ever been committed. No action. |
| [`m0-results/`](https://github.com/tushardhara/nomiso/tree/2d8426adc5670228236edc096091901ee09c1eb8/m0-results) | Markdown, two CSV files and a `.gitkeep`. Dummy data only. No binaries or media. Removed from the tree since this review. |
| `internal/*/testdata/` | Fictional chats, golden files and seeded data. The files in `internal/jobs/testdata/eval-recordings/` are written from the seeded dataset's answer key, with placeholder model names such as `test-model-digest` (see `docs/M3-eval.md`). They are not output from a live model. |
| `internal/oauth/token_test.go` | Uses the PKCE test vector from RFC 7636, appendix B. That is a published test vector, so it is fine to use. |
| `internal/mcpserver`, `internal/oauth` | "Ported from the M0 stub" means the project's own [`m0/`](https://github.com/tushardhara/nomiso/tree/2d8426adc5670228236edc096091901ee09c1eb8/m0) code (removed from the tree since this review), not third-party code. |
| `docs/` | Short quotations from vendor documentation (Claude API, Litestream, MCP specification and others), each with its source URL, used for reference. Low risk. |

**Git history.** Removing a file from the tree does not remove it from history, and a public repository keeps old commits reachable. That applies to `scientist.webp` and to any other image removed later. Rewriting history would change every commit hash and break existing clones and pull requests. It is not recommended unless the owner is asked to remove the file.

## 4. Third-party names and marks

These product and company names appear in the documentation and on the site:

| Name | Files that mention it |
|---|---|
| Claude | README, 15 docs, 5 site files |
| ChatGPT | README, 15 docs, 4 site files |
| Codex | README, 10 docs, 1 site file |
| Anthropic | 2 docs |
| OpenAI | 4 docs, 1 site file |
| Resend | README, 6 docs, 1 site file |
| Cloudflare | README, 9 docs, 1 site file |
| GitHub | 1 doc, 3 site files |
| Litestream | 5 docs |
| One Piece | README, 1 site file |

Naming a product to say that Nōmiso works with it is ordinary practice. The risk is a reader thinking the project is endorsed.

`README.md` already says that Nōmiso is not affiliated with One Piece. **Recommendation:** add one line for the rest, near the License section of the README:

> Claude, Anthropic, ChatGPT, Codex, OpenAI, Resend, Cloudflare and GitHub are trademarks of their respective owners. Nōmiso is an independent project and is not affiliated with, sponsored by or endorsed by any of them.

`README.md` is owned by another PR, so this PR does not edit it.

## 5. Open items for the owner

### Before merge

1. **Ownership.** Confirm that you are the only human author and that no employment, client or company agreement claims rights in this work.
2. **AI-assisted output.** Confirm that the terms of the AI tools used let you own and license their output: the code and the generated illustrations.
3. **Fan-art illustrations.** Decide what happens to `island.webp` and `records.webp`. `site/README.md` describes them as One Piece fan art, which raises the same question as `scientist.webp`. The choices:
   - replace them with original artwork;
   - remove them;
   - keep them, accepting the risk.

   If they are kept, consider excluding them from the Apache grant in `NOTICE`.
4. **Other generated images.** Confirm the generator and its terms for `sky.webp` and `crew.webp`, and that `crew.webp` does not depict real people.
5. **Private vulnerability reporting.** Turn it on: Settings, then Advanced Security, then **Enable** next to "Private vulnerability reporting" ([GitHub docs](https://docs.github.com/en/code-security/how-tos/report-and-fix-vulnerabilities/configure-vulnerability-reporting/configure-for-a-repository)). `SECURITY.md` relies on it. On 15 Dec 2026 the repository API reported it as off.
6. **Merge order.** `oss/m1-site` removes `scientist.webp`. Until it is merged, the image is in the tree.

### After merge

1. **README.md** (its own PR): add a License section ("Apache-2.0, see `LICENSE` and `NOTICE`") and the not-affiliated line from [section 4](#4-third-party-names-and-marks).
2. **Logos.**
   - Replace `logos/openai.svg` with a text label, or confirm that OpenAI's brand terms allow its use.
   - Check the Anthropic and GitHub brand terms for the other two logos.
3. **mark.svg.** Confirm that it is original.
4. **Release artifacts.** If binaries or container images are ever published, ship the license texts of the linked modules with them. MIT and BSD require that for binary distribution. Generate the bundle with a license tool from the "in the binaries" rows in section 2.
5. **Re-run this review** whenever `go.mod` changes or a new file is added under `site/assets`.
