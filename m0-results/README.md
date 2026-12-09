# M0 results

This folder holds the evidence for `docs/M0-matrix.md` and `docs/M0-report.md`. A matrix row is only marked as passing if something here, or a dated doc URL, backs it up.

| Path | Tracked | What it holds |
|---|---|---|
| `raw/` | no (gitignored) | Logs the stub writes: `calls.jsonl`, `oauth.jsonl`, `http.jsonl`. Hook payloads from `scripts/hook-probe.sh` and `hook-summary.tsv` |
| `hooks.md` | yes | Hook results with values stripped: field names, events, whether the transcript could be read |
| `checklist.md` | yes | The founders' yes/no results from `docs/M0-runbook.md` |
| `sync-timings.csv` | yes | One row per "nomiso sync" attempt |
| `paste-route.csv` | yes | One row per chat in the paste-route test, counts only |
| `no-typing.csv` | yes | One row per chat in the no-typing test (`docs/prompts/M0-no-typing.md`), filled in by the agent from the logs |
| `screens/` | yes | Screenshots: errors, approval prompts, mobile. Crop out email addresses |

To turn the CSVs and the stub logs into matrix tables:

```sh
go run ./m0/summarize            # reads m0-results/ by default
```

None of these files may contain tokens, passphrases or real research content.
