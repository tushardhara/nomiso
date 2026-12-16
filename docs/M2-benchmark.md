# M2 retrieval benchmark and placement check

This document tests whether full-text search alone finds the right entry when a question uses different words from it, and reports an offline check of job `place` on the same fictional dataset. You need it if you change search, the dataset or the questions: `make check` compares the benchmark's output with a saved copy, and this document reports the same numbers. The embeddings tested later are in [retrieval-benchmark.md](retrieval-benchmark.md).

Run on 10 Dec 2026, on the seeded dataset (PRD section 18), offline: no model, no network. Built as PR 17 of the [M1 to M3 build plan](https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/prompts/M1-M3.md).

**Result:** the PRD section 12 rule fails, by one question. 19 of the 25 questions written in other words (76%) have the right entry or its thread in the top 5; the rule needs 80%, which is 20. The margin is thin in both directions, so the verdict rests less on the 76% than on what is behind it (below). When a question uses the entries' own words, FTS5 finds them: 11 of 11. When it does not, it almost never finds the entry itself: 6 of 25, and all 6 came from common English words that the search keeps. With those words left out, it finds 0 of 25.

**Decision on embeddings: awaiting the user.** The rule's answer is to add embeddings, and the evidence supports it. Section 16 defers embeddings with the condition to reconsider "Retrieval benchmark below 80%", and that condition is now met. Nothing is built in this PR. The recommendation, smallest step first, is under "Decision" below.

## What was measured

- **Questions.** 36 questions a founder might ask, in `internal/bench/queries/m2_queries.json`. Each lists the entries that answer it (1 to 5, shared entries only, by answer-key key) and their thread.
  - **25 paraphrase questions.** These are the PRD's "25 questions written in different words from the entries they should find", and the rule is read on them. They follow a mechanical definition, checked by a test (`Validate`): none of a question's words matches a word in its answers' title, body or detail the way FTS5 would match it. Common English words (the list job `place` leaves out) are ignored. Example: "Did leading with the yearly amount cause buyers to give up before paying?" for the entry "Checkout abandonment doubled on days the pricing page defaulted to annual".
  - **11 keyword questions.** These are controls that use the entries' own words, such as "is SQLite enough" and "android cold start numbers".
  - Every thread is covered. The questions were written and checked before the first run and were not changed after it.
- **Search.** `store.Search` is the function `search_brain` calls. It gets the same arguments `search_brain` passes for a bare query: the reader (`fictional-ada`, who has no drafts), the text verbatim, limit 10, and the 7-day recency boost. The clock is pinned to 4 Dec 2026 10:00 IST, because the dataset's dates are fixed.
- **Threads** are the database's own. In this run they were loaded from the answer key, so placement was perfect.
- **Metrics,** per question, then averaged with every question weighted equally:
  - **PASS@5**: the right entry, or an entry in its thread, is in the top 5. This is the PRD test.
  - **ENTRY@5**: a right entry is in the top 5.
  - **RECALL@5 and RECALL@10**: the share of a question's answers found in the top 5 and the top 10.
  - **MRR@10**: 1 divided by the rank of the first right entry, or 0 if none is in the top 10.
  - **CHANCE**: the probability of PASS@5, or of ENTRY@5, for 5 entries drawn at random from the 58 the reader can see.

## Results

| Questions | N | PASS@5 | chance | ENTRY@5 | chance | Recall@5 | Recall@10 | MRR@10 |
|---|---|---|---|---|---|---|---|---|
| Keyword | 11 | 11 (100%) | 51% | 11 (100%) | 23% | 0.84 | 0.91 | 0.89 |
| **Paraphrase (the PRD 25)** | 25 | **19 (76%)** | 50% | 6 (24%) | 14% | 0.15 | 0.19 | 0.08 |
| All | 36 | 30 (83%) | 50% | 17 (47%) | 17% | 0.36 | 0.41 | 0.33 |

The same questions with common English words left out of the query (as job `place` already does for its candidates):

| Questions | PASS@5 | ENTRY@5 | Recall@10 | MRR@10 |
|---|---|---|---|---|
| Keyword | 11 (100%) | 11 (100%) | 0.91 | 0.85 |
| Paraphrase | 11 (44%) | 0 (0%) | 0.00 | 0.00 |

The full per-question table is `internal/bench/testdata/m2_report.golden`. It lists the rank, recall, the top 5 marked, and the words each question shares with its answers.

### What the numbers mean

1. **Keyword search works when the words match.** All 11 keyword questions have a right entry in the top 5, 9 of them at rank 1 (MRR 0.89). The two weaker ones are broad questions. "what did we learn about pricing" has five answers and found 2. In "who looked at offline mode", "mode" matched "WAL mode" in an unrelated entry.
2. **It does not find an entry asked about in other words.** Paraphrase ENTRY@5 is 24% against 14% by chance, and MRR is 0.08. All 6 entry hits came from common words that the search does not leave out. With those words removed, the hits fall to 0 of 25 (the second table). By construction a paraphrase shares no other word with its answers, so FTS5 has nothing else to match.
3. **Thread credit carries the 76%.** 13 of the 19 paraphrase passes are thread passes only: another entry in the right thread shared a word with the question. An example is "Have we decided whether to move to Postgres?", where the answer is "Stay on SQLite until 500 paying teams" and another entry in the same thread mentions Postgres. This is how PRD sections 2.2 and 12 expect keyword search to cope: semantic grouping happens when job `place` puts an entry in a thread. But two things weaken it here:
   - With 58 entries in 8 threads, 5 entries drawn at random reach the right thread 50% of the time. That is the CHANCE column.
   - The threads in this run were perfect, because they came from the answer key. Threads made by a model will differ, and only a live run measures them (see "How to run it").
4. **Content words alone pass 11 of 25.** With common words left out, 11 paraphrase questions still pass, all through thread credit. Each of the 11 also passes in the main run. The other 8 of the 19 passes (5 entry hits and 3 thread hits) exist only because a common English word matched.
5. **Leaving common words out does not fix anything.** It drops paraphrase PASS@5 from 76% to 44%, which is about chance (50%; several of those queries return fewer than 5 results), and leaves keyword questions where they were. The common words help here by luck. Nothing in this run says to change `search_brain`'s query handling.

## Decision

**What the rule says.** PRD section 12: "If the benchmark fails, add embeddings stored as BLOBs in SQLite and compared by brute force in Go, merged with FTS scores." The benchmark fails at 76%, one question short of 80%, and the condition in section 16 for embeddings is met. Per the plan, the decision is the user's ([`docs/prompts/M1-M3.md`](https://github.com/tushardhara/nomiso/blob/2d8426adc5670228236edc096091901ee09c1eb8/docs/prompts/M1-M3.md), "What code alone cannot close").

**Recommendation (not yet accepted):** accept the rule. It fails by one question, but the evidence behind it does not depend on that margin. Keyword search finds no entry asked about in other words except through common words. Only 11 of the 25 questions pass on their content words, all through thread credit, and those threads were perfect. Take the steps smallest first:

1. **Now, with no new service:** reword `search_brain`'s description so the assistant puts the words an entry would use, synonyms included, in `query`, and searches again with other words when nothing fits. In real use Claude or ChatGPT writes the query, not the founder, and this benchmark passes the question through verbatim. This step needs a live run to measure, so it is not proven.
2. **Then embeddings, as PRD section 12 describes them,** in their own PR after M3 and before the founder trial:
   - vectors stored as BLOBs in SQLite;
   - cosine similarity by brute force in Go;
   - merged with the bm25 ranking;
   - computed when an entry is shared, plus a one-off backfill.

   Before that PR, the user chooses the embedding provider and model. That choice adds a row to PRD section 10.4, because every shared entry's text and every search query would go to that provider, and it brings a new key and a cost line. No provider's docs were checked for this PR, which had no network.
3. **Keep embeddings only if they help.** Rerun this benchmark with the same 25 questions, and keep embeddings only if paraphrase PASS@5 reaches 80% and ENTRY@5 rises well above its 24%. If step 1 already passes the rule in a live run, or a run on real data does, the user can decide to stop before step 2.

## What this does not prove

- **The questions are the hardest reading of "different words".** No content word is shared with the answers, so ENTRY@5 near 0 for paraphrases is close to guaranteed by construction. Real questions usually share some words. The benchmark measures how much thread credit makes up for that gap, and it makes the same run repeatable for embeddings and for real data.
- **The dataset is small and synthetic.** It has 58 short, clean entries in 8 threads, written by an agent, and the questions were written by an agent too. Real entries differ in length, vocabulary and thread count, and so do bm25's statistics. With more threads, chance thread credit falls.
- **Assistant-written queries are untested.** See step 1.
- **Placement is not measured here.** The offline placement check still scores 54 of 58 (93.1%). It runs on recordings written from the answer key with four deliberate misses, so it proves the plumbing and the scorer, not a model. **The M2 exit number (85% in the expected thread) needs a live `place` run on the Claude API.**
- **Embeddings were not tried.** That needs a model.

## How to run it

- `make benchmark` prints both checks:
  - The retrieval benchmark (`go test ./internal/bench -run TestRetrievalBenchmark -v`).
  - The offline placement check (`go test ./internal/jobs -run TestPlaceSeededDataset -v`). It prints "placement check on the seeded dataset (authored recordings, not a model score)".
  - Both also run in `make check`. The benchmark's output is a golden file, so any change to search, the dataset or the questions fails the test until it is reviewed and regenerated with `-update`. Update this document with it.
- **On the server shell, for later live use:**
  - `nomisod admin -db scratch.db seed`, then `nomisod admin -db scratch.db benchmark`, prints the same report.
  - On a database loaded with `seed -unplaced`, after a live `place` run (PR 15's user step), the same command also prints the placement score against the answer key, with the misses. The retrieval part then gives thread credit from the model's threads, not the answer key's. That is the run that gives the M2 85% number and a retrieval result with real placement.
  - Since PR 24, `nomisod admin eval` (`docs/M3-eval.md`) makes that live `place` run in its own process, on the dataset's calendar, and prints the placement score and this benchmark's verdict on the threads it made. It withdraws an entry at its end, so `admin benchmark` refuses the database afterwards.
  - The command refuses a missing file, an empty database, any database with people other than the dataset's three fictional authors, and any database with shared entries beyond the dataset's. It changes no data (opening the file applies any pending schema migration, as every admin command does), and it uses the benchmark's pinned clock, not the server's.
- **On real data later:** write a question file in the same shape, with real entry ids in place of answer-key keys. The guard and the key-to-id step in `nomisod admin benchmark` are tied to the seeded dataset, so a real-data run needs its own small change.
