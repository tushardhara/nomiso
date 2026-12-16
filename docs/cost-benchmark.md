# Cost benchmark

What Nōmiso's model jobs cost in tokens, and what bounds that cost. Readiness PRD 2–3 and 7–8 (Nōmiso #362–#363, #367–#368). Every text is fictional.

**What is not here yet.** No paid provider has been called and no live installation's usage has been read, so nothing here is a bill. Measured token counts come from a local model's tokenizer; the dollar figures apply the prices the repository already records to those counts. Both are labelled. The owner can supply the real numbers by running `nomisod admin usage --days 30` and `nomisod admin jobs` (PR #59) on the live install.

## Measured: one place call

From [`intelligence-benchmark.md`](intelligence-benchmark.md) (16 Dec 2026, six fictional teams merged, 36 open threads, Ollama 0.5.11 with `qwen2.5-coder:1.5b`; tokens are that model's, at 3.7 bytes of data a token):

| place input policy | data sent | input tokens a call | output tokens a call |
|---|---|---|---|
| current: 50 threads offered, 300-character understandings | 21.2 KB | 5,693 | 227 |
| 50 threads, 120-character understandings | 14.7 KB | 3,958 | 169 |

The thread list is most of the prompt. It grows with the open threads offered, up to 50. Claude's tokenizer will count differently; the byte sizes are exact.

## Estimated: cost per 1,000 placed entries

Prices recorded in `deploy/nomisod/config.env.example` (taken from the Claude pricing page on 10 Dec 2026; confirm on the day): `claude-haiku-5-5` $0.10 / $0.50 and `claude-sonnet-5-5` $2 / $10 per million input / output tokens. Applied to the measured counts, one call per entry, no retries:

| model for job place | current policy | 120-character understandings |
|---|---|---|
| claude-haiku-5-5 | about $0.68 | about $0.48 |
| claude-sonnet-5-5 | about $13.70 | about $9.60 |

Computed as tokens × price. The live install's model per job kind is not known here (`nomisod admin usage` shows it), and real token counts will differ from these.

## What bounds the spend

| bound | default | what it means for placement |
|---|---|---|
| `NOMISO_LLM_DAILY_TOKENS` | 300,000 a day | about 48 place calls a day, if nothing else runs. Over it, jobs wait for the next day and entries stay searchable. |
| `NOMISO_LLM_MONTHLY_TOKENS` (PR #67) | none self-hosted; 2,000,000 per cloud workspace | about 335 place calls a month per cloud workspace |
| cloud `NOMISO_CLOUD_LLM_DAILY_TOKENS` | 100,000 a day | about 14 place calls a day per workspace |
| rejected answers (PR #55) | at most 2 paid tries | before: up to 6 tries per start, and every restart queued them again |
| `NOMISO_EMBED_DAILY_TOKENS` (PR #62) | 2,000,000 a day | embeddings were not recorded or capped at all before |

How these counts are worked out: a call is admitted only while the day's usage plus its reservation fits under the cap. A place call reserves about 17,300 tokens, its input estimate of about 13,300 (`llm.Reservation`, half a token per byte) plus its 4,000-token output allowance (`jobs.PlaceMaxTokens`). It then uses about 5,900. So the last call of a day is refused about 17,300 tokens before the cap. Each count is (cap − 17,300) ÷ 5,900 + 1, with the measured token counts, which Claude's tokenizer will change.

The daily-cap arithmetic explains the #341 incident: 148 entries in 24 hours at about 5,900 tokens each is about 870,000 tokens of placement before any retry, refresh or review.

## Levers, in order of evidence

1. **Shorter understandings in the place prompt** (120 instead of 300 characters): 30% fewer input tokens, and every thread is still offered. Not switched: it waits for the paid live run to show no loss in placement quality.
2. **Fewer threads offered:** smaller prompts, but the right thread drops out for about one placement in five on the fictional data. Not recommended.
3. **Prompt caching** of the fixed part of the place prompt (instructions and thread list) across a burst of captures: not built, not measured. It needs the provider's current caching rules checked, and a paid run to measure.
4. **Incremental refresh** (send only new entries, not the whole thread under 60 entries): not built, not measured.

## Measured: the live install, 7 days to 16 Dec 2026

From `nomisod admin usage --days 7` and `nomisod admin jobs` on a copy of the live database, taken at the 16 Dec deploy. Cost is estimated from the install's `NOMISO_LLM_PRICES`, every input token at the plain input price.

| kind | model | calls | input tokens | output tokens | estimated cost |
|---|---|---|---|---|---|
| place | claude-haiku-5-5 | 341 | 2,221,587 | 234,398 | $0.34 |
| refresh | claude-sonnet-5-5 | 86 | 661,250 | 135,714 | $2.68 |
| review | claude-sonnet-5-5 | 5 | 77,901 | 10,944 | $0.27 |
| digest (retired) | claude-sonnet-5-5 | 7 | 80,320 | 14,404 | $0.30 |
| total | | 439 | 3,041,058 | 395,460 | $3.59 |

- **Place:** 7,266 tokens and about $1.00 per 1,000 entries placed, against this benchmark's estimate of about 5,900 tokens and $0.68. The live prompt is larger than the fictional one.
- **The daily cap binds.** The install's cap is 1,000,000 tokens a day. It was 93%, 99% and 99% used on 14, 15 and 16 Dec, and 46 place jobs were postponed by it, the oldest 10 hours. Entries stay searchable meanwhile. On 16 Dec the whole day's budget went between 00:00 and about 00:25 IST, when a backlog postponed by the earlier days' caps ran at the reset: 120 place calls, 118 of which placed an entry, at 8,409 tokens an entry. That is the volume of entries, not paid retries.
- **Refresh costs the most:** $2.68 of $3.59, on Sonnet. 9 refresh jobs failed for good because the output broke citation rules: a citation in a sentence's text (6) or in a heading (3). Those calls were paid for and produced nothing. PR #70 moves such citations out of the text instead of rejecting the answer, and limits a refresh job to two paid answers, so a thread that keeps failing costs at most two calls a night.

## Not measured

- refresh, review and extract calls: per-call size and frequency;
- real Claude, GPT or Gemini token counts, and placement quality (paid run, owner approval);
- the live install's monthly usage (7 days are measured above), and refresh, review and extract sizes on fictional data.

## Reproduce

```sh
nomisod admin benchmark -placement -split all                    # sizes only, nothing sent
nomisod admin usage --days 30                                    # on an install: tokens and cost by kind and model
nomisod admin jobs                                               # queue, failures, tokens per placed entry (PR #59)
```
