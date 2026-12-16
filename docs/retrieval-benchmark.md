# Hybrid retrieval benchmark (M5)

This benchmark asks whether adding embeddings to full-text search (FTS5) finds more of the right entries, and whether it helps job `place` choose a thread. Every text is fictional, and no paid API was called.

## What to use

`NOMISO_RETRIEVAL` stays `fts` by default. Hybrid ships as an opt-in for a team that runs an embedding model, preferably a local one. Auto-placement without a model is not built.

Embeddings help with questions worded differently from the notes. On the held-out teams, hybrid search finds a right entry in the top 5 for 42 of 48 questions (88%), against 36 of 48 (75%) for FTS5 alone. The gain is concentrated in those differently worded questions: 12 of 17 against 5 of 17. Questions that use the notes' own words are found either way (16 of 16). On the M2 questions, hybrid meets the PRD section 12 rule that FTS5 fails: 25 of 25 against 19 of 25.

Placement candidates did not clearly improve. The right thread ranks first for 66 of 84 held-out placements with hybrid, against 64 of 84 with FTS5. On the pairs of threads that share vocabulary, hybrid did worse: 13 of 20 against 17 of 20. No rule that places entries without a model reached 90% precision on the held-out teams.

Why the default stays full-text search:

- The held-out retrieval gain is real in size but short of the brief's bar ("default stays `fts` unless live held-out clearly wins"). In a paired comparison, 7 questions got better and 1 got worse. An exact sign test gives p = 0.070, from 48 questions, one model and a dataset written by language models (Limitations).
- The open-source PRD ([PRD-oss.md](PRD-oss.md) section 7) asks hybrid to "meet or improve quality compared with validated baseline at lower cost". Hybrid adds a provider and an embedding call per search, so it cannot cost less than FTS5 alone. The LLM placement baseline was not run, because that needs paid calls, so the placement side of the gate is not evaluated.
- Auto-placement needs at least 90% precision among the entries it places. On the held-out teams, the best rule reached 53 of 60 (88%, interval 78 to 94%).

## Test setup

Run on 15 Dec 2026. Embeddings from `nomic-embed-text:latest` (Ollama id 0a109f422b47; `ollama show`: nomic-bert, 137M parameters, F16, 768 dimensions, context length 2048) through a local Ollama 0.5.11 on an Apple M3 Pro, plus an offline hashing embedder that has no notion of meaning. No paid API was called. Every text is fictional.

## What was built

- `internal/embed`: an `Embedder` interface (texts in, unit vectors and a token count out) with three adapters: Ollama `/api/embed`, OpenAI-compatible `/v1/embeddings`, and `Fake`, an offline feature hash.
- Migration 0014: `entry_embeddings` stores one vector per shared entry, together with the model, dimension, `embed.Version` and a SHA-256 fingerprint of the embedded text. Drafts are never embedded. Withdrawal deletes the vector in the same transaction. A change to an entry's title or body deletes its vector through a trigger. A superseded entry keeps its own vector.
- Job `embed` runs every 5 minutes, and only when hybrid is on. It sends batches of up to 32 texts or 64,000 characters, at most 2,000 entries per run. A failure is retried on a later run, and logs never contain entry text. Capture and search never wait on it.
- `store.SearchHybrid`: the FTS5 top 50 and the cosine top 50, under the same reader, draft, withdrawal and filter rules, fused by weighted reciprocal rank. If embedding the query fails or takes more than 3 s, `search_brain` falls back to FTS5 and logs the failure without the query text.
- Job `place`: with hybrid on, up to 4 entries from semantically near threads are added to the candidates the model sees. The model still decides. Any embedding failure leaves the FTS5 candidates as they were.
- `nomisod admin benchmark -heldout [-fake]`: this report.

## Configuration and what leaves the machine

| Variable | Values | Default |
|---|---|---|
| `NOMISO_EMBED_PROVIDER` | `disabled`, `ollama`, `openai` | `disabled` |
| `NOMISO_EMBED_MODEL` | the provider's model id, such as `nomic-embed-text` | none (required with a provider) |
| `NOMISO_EMBED_URL` | base URL; https, or http to a loopback address only | `http://127.0.0.1:11434` (Ollama), `https://api.openai.com/v1` (OpenAI) |
| `NOMISO_RETRIEVAL` | `fts`, `hybrid` | `fts` |
| `NOMISO_EMBED_DAILY_TOKENS` | daily cap on embedding input tokens; calls are recorded in `llm_usage` as kind `embed` | `2000000` |
| `NOMISO_HOSTED` | `1` refuses a custom `NOMISO_EMBED_URL` | empty |
| `OPENAI_API_KEY` | secret, for `openai` only | none |

Nothing is embedded or sent unless the provider is set **and** `NOMISO_RETRIEVAL=hybrid`. With a provider but `fts`, nomisod sends nothing; a test checks this. With hybrid on, the provider receives the title and body of every shared entry, and the text of every `search_brain` query. Only an entry's title and body are sent. Drafts and withdrawn entries are never sent. With Ollama on the same machine, nothing leaves it. nomisod logs a one-line description of this at start-up and never logs a key or a text.

## Method

### Dataset

`internal/bench/heldout/*.json` holds six fictional teams, each with its own domain. Each team has:

- 6 threads, two of which share vocabulary on purpose (the "collision pair");
- 30 entries: 24 shared in threads, 2 shared loose, 2 drafts by someone other than the reader, and 2 withdrawn after embedding;
- 26 placements, which are new entries with the thread they belong in, 5 of them new topics;
- 12 questions with their right entries and thread.

Placements are tagged keyword, paraphrase, near-neighbour, collision, duplicate, contradiction or noisy. Questions are tagged keyword, paraphrase, trap, near-neighbour or collision. `Validate` checks every reference, tag and status, and that the held-out split has at least 100 placements.

| split | teams (collision pair) | questions | placements |
|---|---|---|---|
| dev | fernway (rider onboarding / mechanic hiring), saltmarsh (ingest pipeline / sales pipeline) | 24 | 52 (42 known, 10 new) |
| held-out | copperleaf (recipe cards / gift and payment cards), lanternfish (landing page / story-author prompt), northbeam (charging schedule / customer billing), tidepool (spaced repetition / win-back; some Spanish, German and Portuguese) | 48 | 104 (84 known, 20 new) |

The M2 questions (`internal/bench/queries/m2_queries.json`, 25 paraphrase and 11 keyword, described in `docs/M2-benchmark.md`) were also run in all three modes on the seeded M2 dataset.

### Procedure

The procedure is `internal/bench/heldout`. Each team gets its own scratch database with a fixed clock, loaded through the store as real captures. Then:

1. Job `embed` embeds the team's entries.
2. The 2 withdrawn entries are withdrawn, which must delete their vectors.
3. Each question is embedded once and searched three ways, with the reader as author 0, limit 10 and the 7-day recency boost:
   - **fts** is `store.Search`, today's `search_brain`;
   - **vector** is the cosine scan alone;
   - **hybrid** is `store.SearchHybrid`.
4. Each placement is embedded, and every thread is ranked three ways:
   - **fts**: the threads of the entry's FTS5 matches (`store.EntryMatches`, 8), in order, which is today's provisional suggestion;
   - **vector**: threads by their nearest entry's cosine (`store.NearestThreads`);
   - **hybrid**: the two thread rankings fused the same way as search.

### Metrics

- **Entry hit@k**: a right entry is in the top k.
- **Thread hit@k**: an entry of the right thread is in the top k.
- **MRR@10**: 1 divided by the rank of the first right entry.
- **Leaks**: a draft by someone else, or a withdrawn entry, was returned. Every mode in every run had 0.
- **Placement top-1 and top-3**: over known-thread placements only.
- **Auto-placement coverage and precision.** Coverage is the share of all placements that were placed; precision is the share placed in the right thread. A new topic placed into any thread counts as wrong.
- **New-topic precision and recall.**

Every percentage carries a 95% Wilson interval. Each mode is compared with fts on the same items by an exact two-sided sign test over the items whose outcome differs.

### Tuning and freezing

Everything was tuned on the two dev teams only.

- **Fusion.** The grid was RRF k {10, 60} by vector weight {1, 1.5, 2, 3, 5}. The pick was the highest dev MRR@10, with a tie going to the lower weight. The textbook setting (k 60, equal weights; Cormack, Clarke and Büttcher, SIGIR 2009) found a right entry in the top 5 for 20 of 24 dev questions. k 10 with vector weight 3 found 24 of 24 (MRR 0.77).
- **Task prefixes.** The nomic-embed-text model card says the text "_must_ include a _task instruction prefix_" (`search_query: `, `search_document: `). On dev, the prefixes lowered vector MRR@10 from 0.79 to 0.68 and hybrid entry hit@5 from 24 to 22 of 24. They raised vector placement top-1 from 36 to 39 of 42. Retrieval is what search uses, so the prefixes were not adopted (`embed.Version` 1, no prefix).
- **Thresholds.** For the auto-place cosine cuts, the rule was the lowest cut with dev precision ≥ 90%, then the most coverage. For the new-topic cut, it was the best F1. They were computed per model and written to `internal/bench/heldout/thresholds.json`.

The settings and thresholds were committed in `eae4dfc` ("Tune hybrid fusion on the dev teams and freeze the thresholds") before any held-out team was scored. The report refuses to score held-out teams for a model with no frozen thresholds. The held-out teams were scored once after that commit. They were run again after `f92c438` (scan order only, same ranking) and `73a15fe` (adds the per-team table): every number other than latency came out identical.

| model | auto vector | auto hybrid (agree) | new-topic vector | new-topic hybrid |
|---|---|---|---|---|
| nomic-embed-text | 0.676 | 0.660 | 0.660 | 0.660 |
| fake-hash-v1 | 0.526 | 0.385 | 0.368 | 0.368 |

## Results with nomic-embed-text (live, Ollama)

### Held-out retrieval (48 questions)

| method | entry hit@1 | entry hit@5 | MRR@10 | thread hit@1 | thread hit@5 | leaks |
|---|---|---|---|---|---|---|
| fts | 22/48 = 46% [33–60] | 36/48 = 75% [61–85] | 0.56 | 23/48 = 48% [34–62] | 37/48 = 77% [63–87] | 0 |
| vector | 33/48 = 69% [55–80] | 42/48 = 88% [75–94] | 0.78 | 35/48 = 73% [59–83] | 43/48 = 90% [78–95] | 0 |
| hybrid | 32/48 = 67% [53–78] | 42/48 = 88% [75–94] | 0.76 | 34/48 = 71% [57–82] | 42/48 = 88% [75–94] | 0 |

Paired entry hit@5 against fts: vector got 7 questions better and 1 worse (p = 0.070); hybrid did the same, 7 better and 1 worse (p = 0.070).

| question tag | fts | vector | hybrid |
|---|---|---|---|
| keyword | 16/16 | 16/16 | 16/16 |
| paraphrase | 5/17 = 29% [13–53] | 12/17 = 71% [47–87] | 12/17 = 71% [47–87] |
| trap | 11/11 | 11/11 | 11/11 |
| near-neighbour | 4/6 | 5/6 | 5/6 |
| collision | 8/9 | 7/9 | 7/9 |

### M2 questions (seeded dataset, 25 paraphrase and 11 keyword)

| method | paraphrase PASS@5 (PRD 12 rule, ≥ 80%) | paraphrase ENTRY@5 | keyword ENTRY@5 | all MRR@10 |
|---|---|---|---|---|
| fts | 19/25 (76%), fails | 6/25 (24%) | 11/11 | 0.33 |
| vector | 25/25 (100%), passes | 22/25 (88%) | 10/11 | 0.74 |
| hybrid | 25/25 (100%), passes | 21/25 (84%) | 11/11 | 0.63 |

Before tuning, with k 60 and equal weights, hybrid scored 23/25 PASS@5 and 12/25 ENTRY@5 on paraphrase. M2 was not used to choose any setting.

### Held-out placement candidates (84 known-thread placements)

| method | top-1 | top-3 |
|---|---|---|
| fts | 64/84 = 76% [66–84] | 77/84 = 92% [84–96] |
| vector | 72/84 = 86% [77–92] | 84/84 = 100% [96–100] |
| hybrid | 66/84 = 79% [69–86] | 81/84 = 96% [90–99] |

Paired top-1 against fts: vector got 15 better and 7 worse (p = 0.134); hybrid got 9 better and 7 worse (p = 0.804).

This per-team table was added to the report after the held-out results had been seen. It is descriptive and was not planned in advance.

| team | fts | vector | hybrid | collision pair: fts | vector | hybrid |
|---|---|---|---|---|---|---|
| copperleaf | 16/21 | 19/21 | 16/21 | 4/4 | 3/4 | 3/4 |
| lanternfish | 17/21 | 14/21 | 13/21 | 7/7 | 3/7 | 3/7 |
| northbeam | 18/21 | 20/21 | 20/21 | 4/5 | 4/5 | 4/5 |
| tidepool | 13/21 | 19/21 | 17/21 | 2/4 | 3/4 | 3/4 |

Paraphrased placements gain the most, and collision pairs lose. Vector top-1 on paraphrase placements was 16/17, against 7/17 for fts. On collision pairs, fts got 17/20 and vector and hybrid 13/20 each. A thread pair that shares words but not meaning, such as lanternfish's landing page and story-author prompt, is where the embedding side errs.

### Held-out auto-placement and new topics (104 placements, frozen thresholds)

| rule | coverage | precision |
|---|---|---|
| fts top match's thread, always (today's provisional suggestion) | 104/104 = 100% | 64/104 = 62% [52–70] |
| vector top thread, cosine ≥ 0.676 | 71/104 = 68% [59–76] | 57/71 = 80% [70–88] |
| fts and vector agree, cosine ≥ 0.660 | 60/104 = 58% [48–67] | 53/60 = 88% [78–94] |

On dev, the same two rules reached 32/35 (91%) and 28/31 (90%). Neither held at 90% on held-out data, so auto-placement without a model stays off. A cosine is not a probability, and these cuts do not carry over to another model.

| new-topic rule | precision | recall |
|---|---|---|
| fts: no FTS5 match in any thread | 0/0 | 0/20 |
| vector: top cosine < 0.660 | 15/26 = 58% [39–74] | 15/20 = 75% [53–89] |
| hybrid: hybrid top thread's cosine < 0.660 | 15/28 = 54% [36–70] | 15/20 = 75% [53–89] |

### Dev (tuned here, for reference)

| method | entry hit@5 | MRR@10 | placement top-1 |
|---|---|---|---|
| fts | 17/24 = 71% [51–85] | 0.53 | 35/42 = 83% [69–92] |
| vector | 24/24 = 100% [86–100] | 0.79 | 36/42 = 86% [72–93] |
| hybrid | 24/24 = 100% [86–100] | 0.77 | 37/42 = 88% [75–95] |

## Results with the offline hashing embedder (plumbing only)

`embed.Fake` hashes words and 4-letter stems. It finds shared words, not shared meaning, so its scores say nothing about semantic quality. They show that loading, embedding, withdrawal, fusion and scoring run end to end without a network. The report is a golden file (`internal/bench/heldout/testdata/fake_report.golden`) checked by `make check`.

| held-out | entry hit@5 | MRR@10 | placement top-1 | best auto rule precision |
|---|---|---|---|---|
| fts | 36/48 = 75% | 0.56 | 64/84 = 76% | — |
| vector | 28/48 = 58% | 0.47 | 48/84 = 57% | 13/20 = 65% |
| hybrid | 31/48 = 65% | 0.48 | 57/84 = 68% | 32/38 = 84% (agree) |

On the M2 questions, the hashing embedder made paraphrase PASS@5 worse: 16/25 for both vector and hybrid, against 19/25 for fts. Leaks were 0. Withdrawal deleted all 12 withdrawn entries' vectors.

## Cost and latency

- **Embedding volume.** The held-out run embedded 552 texts in 90 calls: 324 entries by job `embed`, 156 placement texts again for scoring, and 72 questions. Ollama reported 32,141 input tokens, about 58 per text. For entries of this length, that is roughly 60,000 tokens to embed 1,000 entries once, plus one short embedding per search. Through Ollama that costs no money. Check a paid provider's per-token price on its pricing page before enabling it; no price is assumed here.
- **Embedding tokens and the caps.** At the time of this run, embedding tokens were not in `llm_usage`, and job `embed` logged counts only. Since PR #62, embedding calls are recorded in `llm_usage` as kind `embed`, under their own daily cap, `NOMISO_EMBED_DAILY_TOKENS` (see Configuration above). They still do not count against the LLM daily cap.
- **Latency, in process, model warm.** Query embedding is measured over all 72 questions, dev and held-out. Search is measured over the 48 held-out questions.

  | step | p50 | p95 |
  |---|---|---|
  | embedding the query (Ollama) | 9.6 ms | 10.2 ms |
  | fts search | 0.9 ms | 1.3 ms |
  | vector search | 0.3 ms | 0.6 ms |
  | hybrid search | 1.1 ms | 1.6 ms |

  The first call after Ollama loads the model took 13.6 s, which is why the embed timeout is 60 s and the search embed timeout is 3 s. A cold model makes the first searches fall back to FTS5.
- **Exact scan, by size.** The benchmark is `BenchmarkVectorScan`, run as `go test ./internal/store -run '^$' -bench VectorScan -benchtime 20x` on an Apple M3 Pro, with random 768-dimension vectors, through SQLite. Times are the median of 3 runs, per query. The query is a search with no filter. `EXPLAIN QUERY PLAN` shows the same plan, with no sort step, for the placement scan (`NearestThreads`) and for author, kind and thread filters: the `(model, version, dim)` index, then the entry by primary key. Those filtered variants were not timed.

  | entries | vector scan | hybrid search |
  |---|---|---|
  | 1,000 | 2.9 ms | 4.3 ms |
  | 10,000 | 31 ms | 38 ms |
  | 50,000 | 167 ms | 198 ms |

  The first version ordered the scan by `entries.id`, and SQLite sorted every row, vectors included, in a temporary b-tree on disk: 1.2 s at 50,000 entries. It now walks `entry_embeddings` by rowid, with no sort. The scan stops at the 50,000 newest vectors (`store.MaxVectorScan`), and older entries are then found by FTS5 only. Past that size, a vector index is the upgrade.

## Limitations

- **Small samples.** There are 48 held-out questions and 104 placements, and the intervals above are wide. A 5-point difference is within noise.
- **The data was written by language models.** Six subagents wrote the six teams from one brief, the same way for dev and held-out. A model-written paraphrase may be closer to an embedding model's notion of meaning than a founder's wording would be. Tidepool is the only team with non-English text.
- **One model, one machine.** nomic-embed-text through Ollama 0.5.11. The Ollama library lists `latest` beside `v1.5`, but the version of id 0a109f422b47 was not confirmed against a published digest. The model card cited is v1.5's on an Apple M3 Pro. Other models need their own dev calibration and a new frozen entry before held-out scoring.
- **No task prefix,** against the model card's instruction (see Tuning).
- **Truncation.** Ollama's nomic-embed-text tags list a 2K context window (`ollama show`: context length 2048), and the adapter sends `truncate: true`, so a long entry is embedded from its beginning only. The dataset entries are short.
- **No similarity floor.** The vector side always returns the nearest 50, so hybrid always mixes in some unrelated results for a query with no good answer. Fusion ranks them low, but they appear.
- **Final placement was not measured.** The placement numbers rank candidates; they are not the model's final decision. LLM placement, and hybrid placement with a model, were not run (no paid calls). The PRD's ≥ 85% final-placement target and its cost comparison against the LLM baseline are not evaluated.
- **OpenAI-compatible adapter** is tested against `httptest` only, never live.
- **Plain HTTP is allowed to loopback addresses only.** An Ollama in another container reached by service name needs TLS or host networking.
- **Migration order.** 0013 is reserved for a parallel change. The migrator skips any version at or below the highest applied, so a database that receives 0014 before 0013 never gets 0013. Merge and deploy 0013 first.
- **Example environment files.** `NOMISO_HOSTED` and `OPENAI_API_KEY` are also introduced by the provider work. Once both are merged, check that each is listed once.

## Reproduce

```sh
# Offline, no network (the golden-file test runs this):
nomisod admin benchmark -heldout -fake

# Live, with a local Ollama and the model pulled:
ollama pull nomic-embed-text
NOMISO_EMBED_PROVIDER=ollama NOMISO_EMBED_MODEL=nomic-embed-text nomisod admin benchmark -heldout

# Scan timing:
go test ./internal/store -run '^$' -bench VectorScan -benchtime 20x
```

A new model prints "Not scored" for the held-out teams until its dev thresholds are added to `thresholds.json` and committed. Tune on dev, freeze, then score held-out once.

## Sources (read 15 Dec 2026)

- Ollama embed API: https://docs.ollama.com/api/embed and https://github.com/ollama/ollama/blob/main/docs/api.md. Observed on 0.5.11: 768 dimensions, unit length; an unknown model gives HTTP 404 with `{"error": "..."}`.
- nomic-embed-text on Ollama (tags, 2K context): https://ollama.com/library/nomic-embed-text
- nomic-embed-text-v1.5 model card (task prefixes, 8192 sequence length): https://huggingface.co/nomic-ai/nomic-embed-text-v1.5
- OpenAI embeddings API (at most 2048 inputs, 8192 tokens per input, 300,000 tokens per request): https://developers.openai.com/api/reference/resources/embeddings/methods/create
- Reciprocal rank fusion: Cormack, Clarke and Büttcher, "Reciprocal Rank Fusion outperforms Condorcet and individual Rank Learning Methods", SIGIR 2009.
