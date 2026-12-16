# Intelligence benchmark

This benchmark measures job `place`, the background job that files a new entry into a thread. It records how large each request is, whether the right thread is among the threads offered, and what a small local model answers. Every text is fictional. Retrieval (search) is measured separately in [`retrieval-benchmark.md`](retrieval-benchmark.md).

## Which results come from a model

| Section | Model | What it shows |
|---|---|---|
| Input size and threads offered | None. The requests are built and nothing is sent | Prompt size, and whether the right thread is offered |
| Live check on a local model | `qwen2.5-coder:1.5b` through Ollama, free, and nothing left the machine | Tokens per call, latency, and that the harness works end to end. Not quality: a 1.5B model is too small to judge it |
| What a day of placement costs | None. Arithmetic on the local model's token counts | A rough bound, not a measurement |
| Paid models | Not run | Nothing yet |

"Live" in this document means a real model answered: a free local one, never a paid one. No paid provider was called, so none of these numbers says how Claude, GPT or Gemini place entries. The paid live run waits for an approved budget.

## Job place: input size and threads offered

### Method

`nomisod admin benchmark -placement` loads the six fictional teams of `internal/bench/heldout` into one scratch database as one team. That gives 36 threads, 180 corpus entries and 156 placements, about the size of a busy installation. People get their team's name as a prefix. Each thread gets a synthetic understanding, one cited line per shared entry, so the threads offered carry text the way refreshed ones do. Then, for each placement and each input policy, it builds the exact request job place would send (`jobs.Placer.Ask`). It records:

- the data block's size, and the token caps' estimate of the input (`llm.Reservation` minus the output allowance: half a token per byte, deliberately high);
- the threads offered, and whether the right thread is among them (known-topic placements only).

With `-live` it also asks the configured model. It checks the answer as job place does, but never applies it, so every policy sees the same database. The split used to choose a policy is `dev` (fernway, saltmarsh); `heldout` is for reporting.

A policy is two `jobs.Placer` knobs: how many recently active open threads are offered besides the threads of the candidates and the hint (today 50), and how much of each thread's understanding is sent (today 300 characters).

### Result (16 Dec 2026, no model)

| split | policy | data bytes, mean | caps' input estimate, mean | threads offered | right thread offered |
|---|---|---|---|---|---|
| dev | current (50 threads, 300 chars) | 21,216 | 13,339 | 36.0 | 42/42 = 100% |
| dev | 50 threads, 120 chars | 14,690 | 10,076 | 36.0 | 42/42 = 100% |
| dev | 20 threads, 120 chars | 10,275 | 7,868 | 21.8 | 33/42 = 79% |
| dev | 5 threads, 120 chars | 5,730 | 5,596 | 7.5 | 33/42 = 79% |
| heldout | current | 21,264 | 13,363 | 36.0 | 84/84 = 100% |
| heldout | 50 threads, 120 chars | 14,738 | 10,100 | 36.0 | 84/84 = 100% |
| heldout | 20 threads, 120 chars | 10,084 | 7,773 | 21.0 | 81/84 = 96% |
| heldout | 5 threads, 120 chars | 5,794 | 5,628 | 7.5 | 73/84 = 87% |

Percentages are over known-topic placements; `nomisod admin benchmark -placement -split all` prints 95% Wilson intervals.

- The thread list is most of the prompt. Candidate bodies are already cut to 300 characters (`store.MatchBodyRunes`), so the 36 threads with their understandings make up most of the 21 KB.
- Offering fewer threads loses the right one. The threads of the eight FTS candidates hold the right thread for only 33 of 42 dev placements (79%). Cutting the recent-thread list would take the right answer away from about one placement in five. The held-out rows look better partly because the most recently loaded team's threads are "recent". Real recency (a new entry tends to belong to a recently active thread) is not in the fictional data, so the benchmark cannot show how much it would recover.
- A shorter understanding keeps every thread and sends 31% fewer bytes. Whether the model then picks the right thread as often is the open question for the live run.

### Live check on a local model (16 Dec 2026)

Ollama 0.5.11 on an Apple M3 Pro, `qwen2.5-coder:1.5b`, dev split, answers not applied. Free, and nothing left the machine. Brackets hold 95% Wilson intervals, in percent.

| policy | right | known topic | new topic | rejected | input tokens a call | output tokens | p50 / p95 |
|---|---|---|---|---|---|---|---|
| current | 10/52 = 19% [11–32] | 7/42 | 3/10 | 14 | 5,693 | 227 | 8.8 s / 11.8 s |
| 50 threads, 120 chars | 14/52 = 27% [17–40] | 9/42 | 5/10 | 9 | 3,958 | 169 | 5.6 s / 7.6 s |

- Tokens: a place call is about 5,700 input tokens today (3.7 bytes of data a token with this tokenizer). The shorter understanding cuts that by 30%, to about 4,000, at no measured loss on this model. On a production install with about 50 open threads the prompt is larger, and the cut is proportionally similar.
- Quality: a 1.5B coding model places badly either way. 19% and 27% are within each other's intervals. That says nothing about Haiku. Both the policy choice and job place's quality need the paid live run.
- Decision: the default stays at 50 threads and 300 characters. Switching to 120 characters is recommended only if the paid live run shows no loss in final placement (the target is at least 85% final placement).

### Bug found: Ollama cut every prompt to 2,048 tokens

The first live run reported exactly 2,048 input tokens on every call, and 0 of 42 known topics right. Nōmiso did not send `num_ctx`, so Ollama used its default window (2,048 tokens per the Modelfile docs, https://docs.ollama.com/modelfile; the FAQ says 4,096 and that the API's `num_ctx` overrides it, https://docs.ollama.com/faq) and silently kept only part of a prompt of about 5,700 tokens. Every Ollama job, including refresh and review with larger prompts, was answering from a fragment. The adapter now sizes `num_ctx` per call and rejects an answer whose prompt was evidently cut (`internal/llm/ollama.go`, `TestOllamaContext`, `TestOllamaCutPromptRejected`). The rerun above has the fix.

## What a day of placement costs

Two numbers from the local-model check give a rough bound for an earlier incident on the live installation. This is arithmetic, not a measurement of that installation. Its measured usage is in [`cost-benchmark.md`](cost-benchmark.md).

- One place call: about 5,700 input and 200 output tokens with 36 threads. Prompts grow with the open threads offered, up to 50.
- The owner reported 148 entries in 24 hours. At about 5,900 tokens each that is roughly 870,000 tokens of placement in a day, before any retry, refresh or review. A daily cap of 1,000,000 is then reached by placement alone with a few rejected answers retried (PR #55 limits those to two paid tries).

## Reproduce

```sh
nomisod admin benchmark -placement -split all              # input only, no model, nothing sent
NOMISO_LLM_PROVIDER=ollama NOMISO_LLM_MODEL_PLACE=qwen2.5-coder:1.5b \
  nomisod admin benchmark -placement -live -threads 50 -understanding 300,120 -split dev
```

`-live` with a paid provider is billed. It refuses to run more than `-max-calls` calls (default 120): items times policies.
