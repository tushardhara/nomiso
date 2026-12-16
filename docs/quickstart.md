# Quickstart: try Nōmiso on your computer

Run Nōmiso in Docker, sign in and look around. You do not need a domain, an email service or an API key. Your data stays on this computer.

## What you need

- macOS or Linux. Windows has not been tested.
- Git.
- Docker with Compose 2.24 or newer. Check with `docker compose version`.
- Port 8080 free on this computer.

## 1. Start the server

```sh
git clone https://github.com/tushardhara/nomiso.git
cd nomiso
docker compose up -d --wait
```

The first start builds the image from source, because no release image is published yet. You will see a `denied` line for the image before the build. That is expected.

Check that it works:

```sh
curl http://localhost:8080/healthz
```

You should see `"status":"ok"`.

## 2. Load demo data (optional)

This adds three fictional people and their research, so there is something to look at. Do it now, before step 3. It refuses to run once real people exist.

```sh
docker compose exec nomisod nomisod admin seed
```

It reports one refused capture that holds a fake API key. That is expected: it shows the secret check working.

## 3. Add yourself as the admin

Use your own short name (a-z, 0-9 and `-`) and email address.

```sh
docker compose exec nomisod nomisod admin bootstrap alex alex@example.com
```

## 4. Sign in

Use Chrome or Firefox. They keep the sign-in cookie on `http://localhost`. Other browsers have not been checked.

1. Open <http://localhost:8080/signin> and enter your email address.
2. Read the newest message in the local mailbox:

   ```sh
   docker compose exec nomisod sh -c 'cat "$(ls -1t /data/mail/* | head -n 1)"'
   ```

3. Type the 6-digit code into the sign-in page, or open the link from the message in the same browser.

## 5. Look around

With demo data, open **Threads** and **Team** to see what the fictional team found.

Next steps:

- Capture Claude Code or Codex sessions with the [nomiso CLI](cli.md). It accepts this local address, but that has not been tested end to end.
- Connect Claude and ChatGPT. They need a public https address: [self-host.md](self-host.md).
- Stop, upgrade or remove Nōmiso: [upgrade.md](upgrade.md).

## If something goes wrong

| Problem | What to do |
|---|---|
| `port is already allocated` | Another program uses port 8080. Stop it, then run step 1 again. |
| `env_file` error | Your Docker Compose is older than 2.24. Update Docker. |
| The mailbox is empty | Wait a few seconds after step 4.1, then read it again. |
| `seed` says the database already has people | You added yourself first. Skip demo data, or start again from empty (see [upgrade.md](upgrade.md#remove-nōmiso)). |
| The logs show jobs failed with `no LLM configured` | Expected without an AI model. Those jobs are off ([models.md](models.md)). |
| Anything else | Run `docker compose logs nomisod` and read the last lines. |
