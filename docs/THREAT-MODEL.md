# Upload: threat model and data inventory

## What the design protects against
| Threat | Protection |
|---|---|
| Server, database or disk is read | Contents and filenames are encrypted; keys are never sent |
| Chunks altered, reordered or cut short | Authenticated encryption tied to position, count and size |
| Link previews and crawlers burning the file | Only pressing Download uses a download |
| Someone who learns only the ID | Reading and downloading need the access token |
| A leaked link | An optional password is needed to see the name, download or burn the file. Guessing is limited per address |
| Two people downloading at once | The allowance is reduced in one atomic database update |
| Disguised filenames | Control and text-direction characters are replaced; files are never opened in the page |
| Disk filling | Per-file, total-storage and per-address limits |

## What it does not protect against
- **A compromised qwa.lol server** could send altered code that leaks keys. This applies to all encryption delivered by a web page.
- **Anyone with the full link** can download the file until it is gone, unless it has a password.
- **Weak passwords** can be guessed offline by someone who has the link and a copy of the server's data. We cannot recover a lost password.
- **Recipients keep what they save.** Burning removes our copy only.
- **Browser history** stores the full link on both devices.
- **We can see** the file's size, timing and download count, and connecting IP addresses in passing.
- **Malware cannot be scanned** because we cannot read files.
- **Deletion is not forensic erasure.** SSDs and provider snapshots may keep old blocks.

## Data kept
| Data | Why | Kept until |
|---|---|---|
| Random ID, state | Find the file | File is deleted |
| Encrypted chunks and metadata | The service itself | File is deleted |
| Size and chunk count | Limits and completeness | File is deleted |
| Hashes of access and delete tokens, plus a link token if there is a password | Check permission | File is deleted |
| Hash of upload token | Check permission | Upload completes |
| Downloads left, lifetime, timestamps | Burn and expiry | File is deleted |
| Hash of session token, session end | Allow retries | Session ends |
| IP address or IPv6 /64, with counters | Rate limits | Memory only, one hour at most |

A file is deleted after its last download, on expiry (seven days at most), or when its owner deletes it. Unfinished uploads are removed after six hours. No record of deleted files remains, except in database internals until they are recycled. Requests are not logged.
