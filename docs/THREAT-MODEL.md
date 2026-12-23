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
| Outsiders reaching the admin page | It has its own port for SSH tunnels only, a separate password, and checks against requests from other sites |
| Reports used to find real file IDs | The reply is the same whether or not the file exists |
| Disk filling | Per-file, total-storage and per-address limits |

## What it does not protect against
- **A compromised qwa.lol server** could send altered code that leaks keys. This applies to all encryption delivered by a web page.
- **Anyone with the full link** can download the file until it is gone, unless it has a password.
- **Weak passwords** can be guessed offline by someone who has the link and a copy of the server's data. We cannot recover a lost password.
- **Recipients keep what they save.** Burning removes our copy only.
- **Browser history** stores the full link on both devices.
- **We can see** the file's size, timing and download count, and connecting IP addresses in passing.
- **Malware cannot be scanned** because we cannot read files. We rely on reports, and cannot check whether a report is true.
- **The malware mark is only the sender's word.** A dishonest sender simply won't set it, and a modified page or other client can skip the warning.
- **A matching hash proves the file is the same one, not that it is safe.** We never send hashes to anyone.
- **Alerts go to an address the operator picks.** Whoever runs it learns how many reports arrive and when, but not which files or why.
- **False reports** can lead an operator to delete a harmless file. Reports never delete anything by themselves.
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
| Abuse reports: file ID, reason, details, time | Act on abuse | Dismissed, or 30 days |
| IP address or IPv6 /64, with counters | Rate limits | Memory only, one hour at most |

A file is deleted after its last download, on expiry (seven days at most), or when its owner deletes it. Unfinished uploads are removed after six hours. No record of deleted files remains, except in database internals until they are recycled. Requests are not logged. Admin actions are logged by type and time, without file IDs.
