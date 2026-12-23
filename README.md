# PrivateUpload

Share a file through a link. It is encrypted in the browser before upload and deleted after it is downloaded.

- AES-256-GCM encryption in the browser; the key stays in the part of the link that browsers don't send
- Deleted after one download by default, and after seven days at most
- Optional password, stretched with Argon2id and never sent to the server
- Files up to 1 GiB, no account, no cookies, no analytics, no request logs
- Interrupted downloads can continue without using another download
- Encrypted title and description, QR codes made in your browser, and SHA-256 and SHA-512 checks
- A malware mark that makes recipients accept a warning first
- Abuse reports, and a private admin page to act on them
- Alerts to your phone for new reports and faults
- One Go program and PostgreSQL

**Status:** early. It has not had an independent security audit. Read the [threat model](docs/THREAT-MODEL.md) before relying on it, and the [protocol](docs/PROTOCOL.md) for how it works.

The name is a tribute to [PrivateBin](https://privatebin.info/). The two projects share no code and are not affiliated.

## Build and test
Needs Go 1.27, Node 26 and a disposable PostgreSQL 17 database. The tests drop its tables.

```
cd web && npm ci && npm run build && npm test && cd ..
TEST_DATABASE_URL=postgres://... go test ./...
go build -o up .
```

## Licence
Copyright (C) 2026 eihserb. Licensed under the [GNU AGPL, version 3](LICENSE).

If you run a modified version for other people, the licence requires you to offer them your source. Point the footer's source link at your version.

The bundled JetBrains Mono and IBM Plex Sans fonts have their own licence, the SIL Open Font License 1.1, in `web/theme/fonts`. The server uses [pgx](https://github.com/jackc/pgx) and the pages use [@noble/hashes](https://github.com/paulmillr/noble-hashes) and [qr](https://github.com/paulmillr/qr), all under the MIT licence.

Report security problems as described in [SECURITY.md](SECURITY.md).

## Settings
| Variable | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | required | PostgreSQL address |
| `DATABASE_PASSWORD_FILE` | none | File holding the database password |
| `DATA_DIR` | `/data` | Encrypted file storage |
| `MAX_UPLOAD_BYTES` | 1 GiB | Largest file. The page's own limit is set in `upload.ts` |
| `MAX_STORAGE_BYTES` | 20 GiB | Total storage |
| `MAX_DOWNLOADS` | 1000 | Highest download allowance |
| `UPLOADS_PER_HOUR` | 30 | Per address |
| `UPLOAD_BYTES_PER_HOUR` | 5 GiB | Per address |
| `REQUESTS_PER_HOUR` | 10000 | Per address |
| `WRONG_TOKENS_PER_HOUR` | 60 | Per address. Slows password guessing |
| `REPORTS_PER_HOUR` | 10 | Abuse reports per address |
| `UPLOADS_ENABLED` | `true` | `false` stops new uploads, whatever the admin page says |
| `ALERT_URL_FILE` | off | File holding the address for alerts |
| `ADMIN_LISTEN` | off | Address for the admin page, such as `127.0.0.1:8099` |
| `ADMIN_PASSWORD_FILE` | none | File holding the admin password, at least 20 characters. Required with `ADMIN_LISTEN` |
| `BEHIND_PROXY` | `false` | `true` trusts `X-Forwarded-For`. Only use it behind a proxy that replaces that header |
| `LISTEN` | `:8080` | Listening address |

HTTPS is required everywhere except localhost, because browsers only allow encryption on secure pages.

## Admin page
It shows abuse reports, storage use and cleanup health. It can delete files and pause new uploads. It cannot open files.

Keep it off the internet: listen on a loopback address and connect through SSH with `ssh -L 8099:127.0.0.1:8099 you@server`, then open `http://localhost:8099`. The username can be anything. It refuses any address other than localhost.

In Docker, set `ADMIN_LISTEN=:8099` and publish the port as `127.0.0.1:8099:8099`. Without the `127.0.0.1`, Docker opens it to the internet.

## Alerts and metrics
Put an `https` address in a file and point `ALERT_URL_FILE` at it. An empty file means alerts are off. Messages are plain-text POSTs with the title in a `Title` header, which is the format [ntfy](https://ntfy.sh) uses. With ntfy, choose a long random topic, because anyone who knows it can read your alerts.

You are told about new reports, storage at 80%, less than 10% of the disk free, stopped cleanup and an unreachable database. Reports are grouped into one alert every 15 minutes, or every 5 if any involve child abuse. Messages hold counts, never file IDs or what a report says. Reports that couldn't be sent are tried again each minute.

If the whole server is down it can't alert you, so have something elsewhere watch `/healthz`, which returns 204 when the server and database are working.

`/metrics` on the admin address gives totals in Prometheus format, using the admin password.

## Command line
You can also delete a file from the command line with `up revoke ID`.
