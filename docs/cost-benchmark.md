# Cost benchmark

What Nōmiso's background model jobs cost in tokens, and what keeps that cost bounded.

## Findings

- The live installation spent an estimated $3.59 on model calls in the 7 days to 16 Dec 2026. Refresh was the largest part: $2.68, on Sonnet.
- The daily token cap binds there. The cap of 1,000,000 tokens a day was 93%, 99% and 99% used on 14, 15 and 16 Dec, and 46 place jobs were postponed by it. Entries stay searchable while they wait.
- Live placement used more tokens than the fictional benchmark predicts: 7,266 tokens per placed entry, against about 5,900. The live prompt is larger than the fictional one.
- Most of a place prompt is the list of open threads. Sending 120 characters of each thread's understanding instead of 300 cuts input tokens by 30%. It stays off until a paid run shows that placement quality holds.

## What is measured and what is estimated

This document has three kinds of number.

| Kind | Which figures | How they were made |
|---|---|---|
| Measured on fictional data | One place call | Requests built from six fictional teams and answered by a local model. Tokens are that model's count |
| Estimated | Cost per 1,000 placed entries; place calls a day under each cap | Measured token counts times recorded prices, or worked out from the caps |
| Measured on the live installation | The 7 days to 16 Dec 2026 | `nomisod admin usage` and `nomisod admin jobs` on a copy of the live database. Token counts are measured; the cost column is estimated from the installation's prices |

No paid provider was called for the fictional benchmark. Its token counts come from a local model's tokenizer, and its dollar figures apply the prices the repository records to those counts. Nothing here is a bill. The benchmark texts are fictional; the live figures are counts only, with no entry text. A 30-day live figure needs `nomisod admin usage --days 30` and `nomisod admin jobs` (PR #59) on the live installation.

## Measured: the live installation, 7 days to 16 Dec 2026

From `nomisod admin usage --days 7` and `nomisod admin jobs` on a copy of the live database, taken at the 16 Dec deploy. The cost is estimated from the installation's `NOMISO_LLM_PRICES`, with every input token at the plain input price.

| kind | model | calls | input tokens | output tokens | estimated cost |
|---|---|---|---|---|---|
| place | claude-haiku-5-5 | 341 | 2,221,587 | 234,398 | $0.34 |
| refresh | claude-sonnet-5-5 | 86 | 661,250 | 135,714 | $2.68 |
| review | claude-sonnet-5-5 | 5 | 77,901 | 10,944 | $0.27 |
| digest (retired) | claude-sonnet-5-5 | 7 | 80,320 | 14,404 | $0.30 |
| total | | 439 | 3,041,058 | 395,460 | $3.59 |

- Place used 7,266 tokens and about $1.00 per 1,000 entries placed. This benchmark's estimate is about 5,900 tokens and $0.68. The live prompt is larger than the fictional one.
- The daily cap binds. The installation's cap is 1,000,000 tokens a day. It was 93%, 99% and 99% used on 14, 15 and 16 Dec, and 46 place jobs were postponed by it, the oldest 10 hours. Entries stay searchable meanwhile.
- On 16 Dec the whole day's budget went between 00:00 and about 00:25 IST. A backlog postponed by the earlier days' caps ran at the reset: 120 place calls, 118 of which placed an entry, at 8,409 tokens an entry. That spend came from the number of entries, not from paid retries.
- Refresh costs the most: $2.68 of $3.59, on Sonnet. 9 refresh jobs failed for good because the output broke citation rules: a citation in a sentence's text (6) or in a heading (3). Those calls were paid for and produced nothing.
- PR #70 moves such citations out of the text instead of rejecting the answer. It also limits a refresh job to two paid answers, so a thread that keeps failing costs at most two calls a night.

## Measured: one place call on fictional data

From [`intelligence-benchmark.md`](intelligence-benchmark.md), 16 Dec 2026: six fictional teams merged into one database, 36 open threads, Ollama 0.5.11 with `qwen2.5-coder:1.5b`. Tokens are that model's count, at 3.7 bytes of data a token.

| place input policy | data sent | input tokens a call | output tokens a call |
|---|---|---|---|
| current: 50 threads offered, 300-character understandings | 21.2 KB | 5,693 | 227 |
| 50 threads, 120-character understandings | 14.7 KB | 3,958 | 169 |

The thread list is most of the prompt. It grows with the open threads offered, up to 50. Claude's tokenizer will count differently; the byte sizes are exact.

## Estimated: cost per 1,000 placed entries

The prices are the ones recorded in `deploy/nomisod/config.env.example`, taken from the Claude pricing page on 10 Dec 2026; confirm them on the day. `claude-haiku-5-5` costs $0.10 / $0.50 and `claude-sonnet-5-5` $2 / $10 per million input / output tokens. Applied to the measured counts, with one call per entry and no retries:

| model for job place | current policy | 120-character understandings |
|---|---|---|
| claude-haiku-5-5 | about $0.68 | about $0.48 |
| claude-sonnet-5-5 | about $13.70 | about $9.60 |

Computed as tokens × price. Real token counts will differ from these. The live table above shows which model each job kind used on the live installation.

## What bounds the spend

| bound | default | what it means for placement |
|---|---|---|
| `NOMISO_LLM_DAILY_TOKENS` | 300,000 a day | about 48 place calls a day, if nothing else runs. Over it, jobs wait for the next day and entries stay searchable. |
| `NOMISO_LLM_MONTHLY_TOKENS` (PR #67) | none self-hosted; 2,000,000 per cloud workspace | about 335 place calls a month per cloud workspace |
| cloud `NOMISO_CLOUD_LLM_DAILY_TOKENS` | 100,000 a day | about 14 place calls a day per workspace |
| rejected answers (PR #55) | at most 2 paid tries | before: up to 6 tries per start, and every restart queued them again |
| `NOMISO_EMBED_DAILY_TOKENS` (PR #62) | 2,000,000 a day | embeddings were not recorded or capped at all before |

How the place-call counts are worked out:

- A call is admitted only while the day's usage plus its reservation fits under the cap.
- A place call reserves about 17,300 tokens: its input estimate of about 13,300 (`llm.Reservation`, half a token per byte) plus its 4,000-token output allowance (`jobs.PlaceMaxTokens`). It then uses about 5,900.
- So the last call of a day is refused about 17,300 tokens before the cap.
- Each count is (cap − 17,300) ÷ 5,900 + 1, with the measured token counts, which Claude's tokenizer will change.

The same arithmetic explains an earlier incident on the live installation, when the owner reported 148 entries in 24 hours. At about 5,900 tokens each, that is about 870,000 tokens of placement before any retry, refresh or review.

## Levers, in order of evidence

1. Shorter understandings in the place prompt (120 instead of 300 characters): 30% fewer input tokens, and every thread is still offered. Not switched on: it waits for the paid live run to show no loss in placement quality.
2. Fewer threads offered: smaller prompts, but the right thread drops out for about one placement in five on the fictional data. Not recommended.
3. Prompt caching of the fixed part of the place prompt (instructions and thread list) across a burst of captures: not built, not measured. It needs the provider's current caching rules checked, and a paid run to measure.
4. Incremental refresh (send only new entries, not the whole thread under 60 entries): not built, not measured.

## Not measured

- refresh, review and extract calls on fictional data: per-call size and frequency (the live table above has 7 days of refresh and review calls);
- Claude, GPT or Gemini token counts on the fictional benchmark, and placement quality (paid run, owner approval);
- the live installation's monthly usage (7 days are measured above).

## Reproduce

```sh
nomisod admin benchmark -placement -split all                    # sizes only, nothing sent
nomisod admin usage --days 30                                    # on an install: tokens and cost by kind and model
nomisod admin jobs                                               # queue, failures, tokens per placed entry (PR #59)
```
