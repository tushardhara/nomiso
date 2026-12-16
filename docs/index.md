# Nōmiso documentation

## Get started

- [Quickstart](quickstart.md): try Nōmiso on your computer.
- [Self-host for your team](self-host.md): a public https address, email and invitations.
- [Stop, upgrade, roll back or remove](upgrade.md).

## Use it

- [Connect your assistant](connectors.md): Claude, ChatGPT, Claude Code and Codex.
- [The nomiso CLI](cli.md): share Claude Code and Codex sessions.
- [Manage people](admin.md): invitations, admins, disabling people.

## Run it

- [Configuration](configuration.md): every setting.
- [Email](mail.md): SMTP, Resend or the local mailbox.
- [AI models](models.md): optional providers, what they receive, token caps.
- [Back up and restore](backup-restore.md).
- [Continuous backup with Litestream](BACKUP.md).
- [Deploy on a shared server behind Cloudflare](DEPLOY.md): the `deploy/nomisod` kit.
- [Export and import](export-format.md).
- [Hosted workspaces](cloud.md): an operator kit for several teams; not a public service.

## Understand it

- [How Nōmiso works](architecture.md): the parts, the jobs and what leaves the server.
- [Project status](production-readiness.md): what is tested, known limits and open decisions.
- Benchmarks: [cost](cost-benchmark.md), [placement](intelligence-benchmark.md), [hybrid search](retrieval-benchmark.md), [search baseline](M2-benchmark.md) and [end-to-end checks](M3-eval.md).

## Design records

These are kept because code cites their section numbers. You do not need them to use Nōmiso.

- [PRD.md](PRD.md): the original product requirements.
- [PRD-oss.md](PRD-oss.md): the open-source plan.
- [Rights review](oss/rights-review.md): licences and assets for the Apache 2.0 release.
- Older build notes and experiments were removed from the tree. Read them [at commit 2d8426a](https://github.com/tushardhara/nomiso/tree/2d8426adc5670228236edc096091901ee09c1eb8/docs).
