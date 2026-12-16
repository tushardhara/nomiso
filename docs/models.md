# Models and providers

nomisod runs a few background jobs on a language model. Everything else works
without one. This page covers which provider to pick, what to set, what each
provider is sent and what caps the spend.

The adapters are tested against recorded API shapes (`internal/llm/*_test.go`),
not against real answers. There has been one live check. On 15 Dec 2026, job
`extract` ran through the Ollama adapter on one fictional chat with a 1.5B
local model (`TestLiveOllamaExtract`). All 4 runs passed the schema check,
taking 1.5–3.1 s each with about 460 input and 110–230 output tokens. The
content was uneven: one answer got the arithmetic wrong, and the evidence
labels varied between runs. That shows the wiring works, not that the
answers are good. Claude, OpenAI and Gemini have not been called live.
Answer quality, latency and cost with any of them are unverified.

## What needs a model

| Job kind (`NOMISO_LLM_MODEL_<KIND>`) | What it does | Without a model |
| --- | --- | --- |
| `extract` | Turns a chat pasted on the web page into proposed entries | The paste box says extraction is not available. Entries can still be saved from the assistant. |
| `place` | Puts a newly shared entry in a thread, or starts one, and proposes links | The entry is saved and searchable, but stays unplaced. |
| `refresh` | Rewrites a thread's cited understanding when its entries change | The thread keeps its last understanding, which may be none. |
| `review` | Nightly: finds overlaps, conflicts and gaps across threads | No insights. |

The `digest` job kind is retired: nomisod no longer writes or emails a daily
digest or a meeting brief, and no model is needed for them.
`NOMISO_LLM_MODEL_DIGEST` and `NOMISO_LLM_DAILY_TOKENS_DIGEST` are not read;
if still set, nomisod logs a warning at start-up. Usage rows of kind `digest`
recorded before still show in `nomisod admin usage`.

These need no model and never call one: capture (`sync_research`, the CLI),
search (`search_brain`), team context (`get_team_context`), threads
(`get_thread`), `prepare_meeting`, corrections and withdrawals.

When a job kind is off, its jobs fail at once and are not retried: a job
whose provider or model is missing is marked failed and sends nothing.
Unplaced entries are queued again when nomisod restarts. At start-up nomisod
logs one line saying which kinds are on, with their provider and model, and
why each other kind is off. For example:

```
llm: jobs: extract off: no model (set NOMISO_LLM_MODEL_EXTRACT); place on (openai gpt-example-mini); ...
```

## Settings

| Variable | File | Meaning |
| --- | --- | --- |
| `NOMISO_LLM_PROVIDER` | config.env | `anthropic`, `openai`, `gemini`, `ollama`, `replay` (development only) or `disabled`. |
| `NOMISO_LLM_MODEL_<KIND>` | config.env | The model for each job kind, as the provider names it. There are no defaults. |
| `ANTHROPIC_API_KEY` | secrets.env | Claude API key, for provider `anthropic`. |
| `OPENAI_API_KEY` | secrets.env | OpenAI API key, for provider `openai`. |
| `GEMINI_API_KEY` | secrets.env | Gemini API key, for provider `gemini`. It is sent in the `x-goog-api-key` header, never in the URL. |
| `NOMISO_LLM_BASE_URL` | config.env | Provider `openai` only: another endpoint that serves the OpenAI Responses API. |
| `NOMISO_OLLAMA_URL` | config.env | Provider `ollama` only: the Ollama server. Empty: `http://127.0.0.1:11434`. |
| `NOMISO_HOSTED` | config.env | `1` on a hosted installation: no custom endpoint is allowed. |
| `NOMISO_LLM_DAILY_TOKENS`, `NOMISO_LLM_DAILY_TOKENS_<KIND>` | config.env | Token caps (see below). |
| `NOMISO_LLM_PRICES` | config.env | Prices for the cost report (see below). |

With `NOMISO_LLM_PROVIDER` unset, nomisod chooses the way it did before
providers existed: the Claude API when `ANTHROPIC_API_KEY` is set, otherwise
recorded outputs when `NOMISO_DEV_LLM_REPLAY` is set, otherwise nothing.
Setting `OPENAI_API_KEY` alone does nothing; you must also name the provider.

nomisod refuses to start, with a message that names the variable, when:

- the provider value is unknown;
- a named provider has no key (`ollama` takes none, and `openai` with a custom endpoint may run without one);
- a named provider has no model for any job kind;
- an endpoint (`NOMISO_LLM_BASE_URL` or `NOMISO_OLLAMA_URL`) is malformed, is plain http to anything other than this machine, is set for another provider or is set on a hosted installation;
- `NOMISO_HOSTED` is not a yes/no value.

The point is that a typo neither turns the jobs off silently nor sends text
somewhere unexpected. `disabled` sends nothing, whatever keys are set.

### Endpoints and why they are narrow

`NOMISO_LLM_BASE_URL` and `NOMISO_OLLAMA_URL` decide where research text, and
any key, go. On a
self-hosted install the person who sets it already runs the machine, so any
https endpoint is theirs to choose. Plain http would expose the key and the
text to the network, so it is allowed only to `localhost`, `127.0.0.1` or
`::1`. A host name other than `localhost` is not trusted to stay local,
because DNS can change. No user, query or fragment is allowed in the URL.
nomisod never follows a redirect from a model endpoint, because a 307 would
re-send the request to a host nobody configured.

On a hosted installation (`NOMISO_HOSTED=1`), the people who configure a
workspace do not run the machine. An endpoint they chose could point at
addresses only the server can reach (server-side request forgery), so no
custom endpoint is accepted there. Provider `ollama` with its default
loopback address is still allowed: that address is on the server itself, not
one a workspace chose. Every request keeps TLS (outside
loopback), its key header and a per-attempt timeout of 5 minutes.

Many servers called "OpenAI-compatible" serve only Chat Completions. This
client speaks the Responses API (`POST <base>/responses`), which OpenAI
recommends for new projects, so the endpoint must serve it.

## What each provider is sent

Every call sends the job's instructions, its JSON output schema and its input
as one JSON document in a delimited data block, marked as data and not
instructions. Entries carry their author's name. No call ever includes
drafts or withdrawn entries. The inputs are:

- `extract`: the pasted chat text. The paste is shown to its author before anything is shared.
- `place`: the new entry (title, body, detail, the assistant's thread hint), the open threads (title, objective, understanding) and the best-matching shared entries (title, body).
- `refresh`: a thread's objective, its shared entries (each detail cut short), its previous understanding and the links between those entries.
- `review`: the titles and the start of the bodies of shared entries in threads, without their detail.

By provider, as each documents it (checked 15 Dec 2026; check again before
relying on it):

- **anthropic**: sent to the Claude API (`api.anthropic.com`). Retention and training terms: the provider's commercial terms and privacy pages.
- **openai**: sent to the OpenAI API (`api.openai.com`) or your endpoint. nomisod sends `store: false`, so the response is not kept for later retrieval. OpenAI says API data is not used for training by default and that abuse-monitoring logs, which may contain prompts and responses, are kept for up to 30 days (https://developers.openai.com/api/docs/guides/your-data).
- **openai with `NOMISO_LLM_BASE_URL`**: sent to that endpoint and nowhere else. Its terms are those of whoever runs it.
- **gemini**: sent to the Gemini API (`generativelanguage.googleapis.com`) with `generateContent`, which keeps no conversation on Google's side. Under the Gemini API terms (https://aistudio.google.com/docs/terms, effective 23 Mar 2026), use through a Cloud project without an active billing account is an *unpaid service*. There Google may use prompts and answers to improve its products, "human reviewers may read, annotate, and process your API input and output", and the terms say "Do not submit sensitive, confidential, or personal information to the Unpaid Services". On paid use, Google does not use them to improve its products, and it logs them for a limited time to detect abuse. Use a billed project for team research.
- **ollama**: sent to the Ollama server, by default on this machine, so nothing leaves it. A remote `NOMISO_OLLAMA_URL` sends the text there. A local model needs memory and a capable CPU or GPU, and it is free only in the sense that no one bills per token.
- **replay**: nothing leaves the machine. Recorded answers are read from disk.
- **disabled**: nothing leaves the machine.

## Output checks

Every answer is checked on the server against the job's full JSON schema,
whatever the provider promises. That includes the length, count and range
limits that are left out of the schema sent to the API. The job then checks
every id the answer cites against what it was sent. An answer that fails
either check is rejected and is never stored. Its tokens are still counted.

- Claude: the schema is sent as structured output (`output_config.format`).
- Gemini: the schema is sent as `generationConfig.responseFormat.text.schema`, with `mimeType: APPLICATION_JSON`, the form the API guide's REST example uses. Gemini does not enforce some keywords, such as `minLength` and `maxLength`.
- Ollama: the schema is sent as `format`, with `stream: false`, `options.num_predict` set to the output allowance that the caps reserve, and `options.num_ctx` sized to the prompt and that allowance (a power of two from 4,096 to 65,536 tokens, so the server rarely reloads the model). Without `num_ctx`, Ollama 0.5.11 used a 2,048-token window and cut longer prompts without an error: a place prompt is about 5,700 tokens. An answer whose prompt was evidently cut (more than 10 bytes a token read) is rejected. A bigger window needs more memory: Ollama allocates it for each parallel request (`OLLAMA_NUM_PARALLEL`).
- OpenAI: the schema is sent as `text.format` with `strict: true` when strict mode can take it (every property required, no `allOf`, `not`, `if`/`then`/`else`, `dependentRequired`, `dependentSchemas` or `patternProperties`). Otherwise the request uses JSON mode, and the schema goes in the instructions. All current job schemas qualify for strict mode.

A refusal, an answer cut off at the output limit, a content-filter stop or an
answer that is not JSON is an error, never a result.

## Caps and prices

The caps count tokens, not money, and they are always on. With nothing set,
the daily cap across all kinds is 300,000 tokens. Each call reserves its
input estimate plus its whole output allowance before it is sent, and is
refused if that could pass a cap. A refused place or refresh job waits for
the cap to reset. A cap value that does not parse stops start-up.

An unknown price never lifts a cap. `NOMISO_LLM_PRICES` is used only by
`nomisod admin usage` to turn tokens into dollars. A model missing from it is
listed as unpriced, and its tokens still count against the caps. If an
endpoint does not report usage, the call is counted at its full reservation,
so it cannot slip past the caps.

Usage is stored per call (`llm_usage`: job kind, the model that answered,
input and output tokens). Input tokens include cached input. Thinking or
reasoning tokens count as output: Claude and OpenAI include them in their
output totals, and for Gemini nomisod adds `thoughtsTokenCount` to
`candidatesTokenCount`. Ollama's counts are `prompt_eval_count` and
`eval_count`. Cached and thinking tokens are not stored separately. Prices change, so take
them from the provider's own pricing page on the day you set them. The
example in `deploy/nomisod/config.env.example` shows the format.
