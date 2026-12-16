# Cloud readiness

Where the free cloud evaluation path stands against the readiness PRD (Nōmiso #367–#368) and the open-source PRD section 6. Operations are in [`cloud.md`](cloud.md); cost numbers in [`cost-benchmark.md`](cost-benchmark.md).

**Verdict (16 Dec 2026): not ready for anyone outside the team.** The operator can create isolated workspaces by hand on one machine, with token caps per workspace. There is no self-serve onboarding. Nobody has measured per-workspace resource use. The data policy is blank, and no budget is approved. **A cloud launch needs the owner's approval** (readiness PRD 10).

## Built

| area | state | where |
|---|---|---|
| Isolation | One container, network and volume per workspace; non-root, read-only, no capabilities, CPU, memory and process limits | `deploy/cloud`, `docs/cloud.md` |
| People and workspaces | 5 people per workspace; capacity ceiling per host; `pause` refuses new workspaces | `NOMISO_MAX_PEOPLE`, `NOMISO_CLOUD_MAX_WORKSPACES` |
| Model spend per workspace | Daily cap 100,000 tokens; monthly cap 2,000,000 (PR #67); embeddings recorded and capped (PR #62) | `docs/configuration.md` |
| Abuse limits | Per-IP limits on OAuth, and on sign-in form posts (PR #65); per-address and server-wide sign-in limits | `docs/cloud.md` |
| Lifecycle | Export, delete with a recovery window, purge | `workspace.sh` |
| Hosted mode | `NOMISO_HOSTED=1` refuses custom model and embedding endpoints | `docs/configuration.md` |

## Missing

| need | why it matters | effort / owner |
|---|---|---|
| Self-serve signup with email verification and abuse checks | Today an operator types each workspace. A free path needs onboarding without the operator | engineering; owner decides whether it is wanted |
| Fleet-wide spend cap and budget alarm | Worst case is workspaces × monthly cap; nothing adds workspaces up or alerts | engineering, after the owner sets a budget |
| Per-workspace cost report for the operator | Each workspace's `nomisod admin usage` is the only view | small: a `workspace.sh usage` loop |
| Storage limit per workspace, idle suspension | A workspace can grow its volume without bound; idle ones hold memory | engineering |
| Bring-your-own model key | Lets teams pay their own model costs instead of the operator | engineering; owner decides |
| Cloud backups | Workspaces have exports only; the host's own backup, if any, is the operator's | operator and owner |
| Status page and AI connectivity check | Users cannot tell "AI is behind" from "AI is off"; PR #61 covers the in-app part | engineering |
| Measured resource use | CPU, memory, disk, mail and tokens per workspace under idle, normal and heavy load | a load run on the target host: owner approval |
| Data and provider policy | Hosting region, operator access, sub-processors, retention, export and deletion, limits, abuse contact: all `TODO(owner)` in `docs/cloud.md` | owner |
| Approved operating budget | Every limit above is a planning number until then | owner |

## Cost per workspace (planning)

From `docs/cloud.md` (open-source PRD section 6), scenario estimates and not bills: about ₹162–225 per active workspace-month, of which model calls are ₹60–65. The token caps bound the model part. At the measured place prompt (about 5,900 tokens used and 17,300 reserved a call), 2,000,000 tokens a month is about 335 placements, and the price depends on the model chosen ([`cost-benchmark.md`](cost-benchmark.md)).

## Before any launch

1. The owner approves a budget, and the caps are set from it.
2. A paid live run of placement quality and cost (readiness PRD 4) on the chosen model.
3. A measured load run of one workspace on the target host.
4. The data and provider policy filled in and published.
5. Private vulnerability reporting turned on for the repository (owner, GitHub settings).
