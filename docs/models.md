# Models and providers

Nōmiso works without a language model. Capture, search, team context and meeting preparation never call one. A model adds four optional background jobs.

## What works without a model

These features need no model and never call one:

- capture: `sync_research` and the CLI
- search: `search_brain`
- team context: `get_team_context`
- threads: `get_thread`
- meeting preparation: `prepare_meeting`
- corrections and withdrawals

## When a model is useful

nomisod can run four background jobs on a model. Each job kind has its own model setting. A kind with no model is off.

Anthropic, OpenAI and Gemini bill per token, so calls cost money. A local Ollama model has no per-token bill.

| Job kind (`NOMISO_LLM_MODEL_<KIND>`) | What it does | Without a model |
| --- | --- | --- |
| `extract` | Turns a chat pasted on the web page into proposed entries | The paste box says extraction is not available. Entries can still be saved from the assistant. |
| `place` | Puts a newly shared entry in a thread, or starts one, and proposes links | The entry is saved and searchable, but stays unplaced. |
| `refresh` | Rewrites a thread's cited understanding when its entries change | The thread keeps its last understanding, which may be none. |
| `review` | Nightly: finds overlaps, conflicts and gaps across threads | No insights. |

### When a job kind is off

A job whose provider or model is missing fails at once. It is marked failed, is not retried and sends nothing. Unplaced entries are queued again when nomisod restarts.

At start-up, nomisod logs one line that says which kinds are on, with their provider and model. The same line says why each other kind is off. For example:

```
llm: jobs: extract off: no model (set NOMISO_LLM_MODEL_EXTRACT); place on (openai gpt-example-mini); ...
```

## Choosing a provider

Pick a provider by where your team's research text may go. No hosted provider has been tested live, so this guide does not compare answer quality.

- `anthropic` sends text to the Claude API.
- `openai` sends text to the OpenAI API. It can also send to another endpoint you name, if that endpoint serves the OpenAI Responses API. Many servers called "OpenAI-compatible" serve only Chat Completions, and those do not work.
- `gemini` sends text to the Gemini API. Use a Cloud project with billing. On unpaid use, Google may use prompts and answers to improve its products.
- `ollama` sends text to an Ollama server. By default that server is on this machine, so nothing leaves it. A local model needs memory and a capable CPU or GPU. It is the only provider that has run live so far.
- `disabled` sends nothing. The four jobs stay off.

[What each provider is sent](#what-each-provider-is-sent) has the details and the providers' own terms.

### What has been tested

The adapters are tested against recorded API shapes (`internal/llm/*_test.go`), not against real answers.

There has been one live check, on 15 Dec 2026. Job `extract` ran through the Ollama adapter on one fictional chat, with a 1.5B local model (`TestLiveOllamaExtract`). All 4 runs passed the schema check. Each took 1.5–3.1 s, with about 460 input and 110–230 output tokens.

The content was uneven. One answer got the arithmetic wrong, and the evidence labels varied between runs. That shows the wiring works, not that the answers are good.

Claude, OpenAI and Gemini have not been called live. Answer quality, latency and cost with any of them are unverified.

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

### When no provider is named

With `NOMISO_LLM_PROVIDER` unset, nomisod chooses the way it did before providers existed:

1. the Claude API, when `ANTHROPIC_API_KEY` is set;
2. otherwise recorded outputs, when `NOMISO_DEV_LLM_REPLAY` is set;
3. otherwise nothing.

Setting `OPENAI_API_KEY` alone does nothing. You must also name the provider.

### Settings that stop start-up

nomisod refuses to start when any of these is true. Its message names the variable.

- The provider value is unknown.
- A named provider has no key. `ollama` takes none, and `openai` with a custom endpoint may run without one.
- A named provider has no model for any job kind.
- An endpoint (`NOMISO_LLM_BASE_URL` or `NOMISO_OLLAMA_URL`) is malformed, is plain http to anything other than this machine, is set for another provider or is set on a hosted installation.
- `NOMISO_HOSTED` is not a yes/no value.

So a typo neither turns the jobs off silently nor sends text somewhere unexpected. `disabled` sends nothing, whatever keys are set.

### The retired digest job

The `digest` job kind is retired. nomisod no longer writes or emails a daily digest or a meeting brief, so no model is needed for them.

`NOMISO_LLM_MODEL_DIGEST` and `NOMISO_LLM_DAILY_TOKENS_DIGEST` are not read. If either is still set, nomisod logs a warning at start-up. Usage rows of kind `digest` recorded before still show in `nomisod admin usage`.

### Endpoints and why they are narrow

`NOMISO_LLM_BASE_URL` and `NOMISO_OLLAMA_URL` decide where research text, and any key, go.

On a self-hosted install, the person who sets them already runs the machine. So any https endpoint is theirs to choose. These limits still apply:

- Plain http would expose the key and the text to the network. It is allowed only to `localhost`, `127.0.0.1` or `::1`.
- A host name other than `localhost` is not trusted to stay local, because DNS can change.
- No user, query or fragment is allowed in the URL.
- nomisod never follows a redirect from a model endpoint. A 307 would re-send the request to a host nobody configured.

On a hosted installation (`NOMISO_HOSTED=1`), the people who configure a workspace do not run the machine. An endpoint they chose could point at addresses only the server can reach. This attack is called server-side request forgery. So no custom endpoint is accepted there.

Provider `ollama` with its default loopback address is still allowed on a hosted installation. That address is on the server itself, not one a workspace chose. Every request keeps TLS (outside loopback), its key header and a per-attempt timeout of 5 minutes.

Many servers called "OpenAI-compatible" serve only Chat Completions. This client speaks the Responses API (`POST <base>/responses`), which OpenAI recommends for new projects. The endpoint must serve it.

## What each provider is sent

Every call sends the job's instructions, its JSON output schema and its input as one JSON document. That document goes in a delimited data block, marked as data and not instructions. Entries carry their author's name. No call ever includes drafts or withdrawn entries.

### Input of each job

- `extract`: the pasted chat text. The paste is shown to its author before anything is shared.
- `place`: the new entry (title, body, detail, the assistant's thread hint), the open threads (title, objective, understanding) and the best-matching shared entries (title, body).
- `refresh`: a thread's objective, its shared entries (each detail cut short), its previous understanding and the links between those entries.
- `review`: the titles and the start of the bodies of shared entries in threads, without their detail.

### Where it goes, by provider

This is what each provider documents, checked 15 Dec 2026. Check again before relying on it.

- `anthropic`: sent to the Claude API (`api.anthropic.com`). For retention and training terms, see the provider's commercial terms and privacy pages.
- `openai`: sent to the OpenAI API (`api.openai.com`) or your endpoint. nomisod sends `store: false`, so the response is not kept for later retrieval. OpenAI says API data is not used for training by default. It also says abuse-monitoring logs, which may contain prompts and responses, are kept for up to 30 days (https://developers.openai.com/api/docs/guides/your-data).
- `openai` with `NOMISO_LLM_BASE_URL`: sent to that endpoint and nowhere else. Its terms are those of whoever runs it.
- `gemini`: sent to the Gemini API (`generativelanguage.googleapis.com`) with `generateContent`, which keeps no conversation on Google's side. The Gemini API terms (https://aistudio.google.com/docs/terms, effective 23 Mar 2026) depend on billing:
  - Use through a Cloud project without an active billing account is an *unpaid service*. There Google may use prompts and answers to improve its products. The terms say "human reviewers may read, annotate, and process your API input and output". They also say "Do not submit sensitive, confidential, or personal information to the Unpaid Services".
  - On paid use, Google does not use them to improve its products. It logs them for a limited time to detect abuse.
  - Use a billed project for team research.
- `ollama`: sent to the Ollama server, by default on this machine, so nothing leaves it. A remote `NOMISO_OLLAMA_URL` sends the text there. A local model needs memory and a capable CPU or GPU. It is free only in the sense that no one bills per token.
- `replay`: nothing leaves the machine. Recorded answers are read from disk.
- `disabled`: nothing leaves the machine.

## Output checks

Every answer is checked on the server against the job's full JSON schema, whatever the provider promises. That includes the length, count and range limits that are left out of the schema sent to the API. The job then checks every id the answer cites against what it was sent.

An answer that fails either check is rejected and is never stored. Its tokens are still counted.

How each provider is given the schema:

- Claude: the schema is sent as structured output (`output_config.format`).
- Gemini: the schema is sent as `generationConfig.responseFormat.text.schema`, with `mimeType: APPLICATION_JSON`. That is the form the API guide's REST example uses. Gemini does not enforce some keywords, such as `minLength` and `maxLength`.
- Ollama: the schema is sent as `format`, with `stream: false`. Two options are also set:
  - `options.num_predict` is set to the output allowance that the caps reserve.
  - `options.num_ctx` is sized to the prompt and that allowance. It is a power of two from 4,096 to 65,536 tokens, so the server rarely reloads the model.

  Without `num_ctx`, Ollama 0.5.11 used a 2,048-token window and cut longer prompts without an error. A place prompt is about 5,700 tokens. An answer whose prompt was evidently cut (more than 10 bytes a token read) is rejected. A bigger window needs more memory, because Ollama allocates it for each parallel request (`OLLAMA_NUM_PARALLEL`).
- OpenAI: the schema is sent as `text.format` with `strict: true` when strict mode can take it. Strict mode needs every property required, and no `allOf`, `not`, `if`/`then`/`else`, `dependentRequired`, `dependentSchemas` or `patternProperties`. Otherwise the request uses JSON mode, and the schema goes in the instructions. All current job schemas qualify for strict mode.

A refusal, an answer cut off at the output limit, a content-filter stop or an answer that is not JSON is an error, never a result.

## Caps and prices

### Token caps

The caps count tokens, not money, and they are always on. With nothing set, the daily cap across all kinds is 300,000 tokens.

Each call reserves its input estimate plus its whole output allowance before it is sent. It is refused if that could pass a cap. A refused place or refresh job waits for the cap to reset. A cap value that does not parse stops start-up.

### Prices

An unknown price never lifts a cap. `NOMISO_LLM_PRICES` is used only by `nomisod admin usage`, to turn tokens into dollars. A model missing from it is listed as unpriced, and its tokens still count against the caps.

If an endpoint does not report usage, the call is counted at its full reservation. So it cannot slip past the caps.

Prices change, so take them from the provider's own pricing page on the day you set them. The example in `deploy/nomisod/config.env.example` shows the format.

### How usage is counted

Usage is stored per call in `llm_usage`: job kind, the model that answered, input and output tokens.

- Input tokens include cached input.
- Thinking or reasoning tokens count as output. Claude and OpenAI include them in their output totals. For Gemini, nomisod adds `thoughtsTokenCount` to `candidatesTokenCount`.
- Ollama's counts are `prompt_eval_count` and `eval_count`.
- Cached and thinking tokens are not stored separately.
