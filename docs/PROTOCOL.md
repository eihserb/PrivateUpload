# Upload protocol, version 1

Not independently audited.

## Links
- Share: `https://up.qwa.lol/ID#SECRET`
- Delete: `https://up.qwa.lol/d/ID#DELETE_TOKEN`

`ID` is 16 random bytes made by the server. `SECRET` and `DELETE_TOKEN` are separate 32-byte random values made by the browser. All are base64url without padding. Browsers do not send the part after `#`.

## Keys
HKDF-SHA-256 with an empty salt turns `SECRET` into three independent values:

| Info string | Use |
|---|---|
| `qwa-up/v1/content` | AES-256-GCM key for file chunks |
| `qwa-up/v1/meta` | AES-256-GCM key for metadata |
| `qwa-up/v1/access` | 32-byte access token |

The server stores only the SHA-256 of the access token. Downloads must present the token, so someone who knows only the ID cannot read the metadata or burn the file. The token does not reveal `SECRET`.

## Reports
The report page keeps only the ID from a pasted link and drops everything after `#`. It also removes keys from links in the details box, and the server repeats that check.

## Passwords
With a password, all three values also depend on it:

1. `salt` = HKDF-SHA-256 of `SECRET`, info `qwa-up/v1/password-salt`, 16 bytes. `SECRET` is random for each file, so the salt is unique too.
2. `stretched` = Argon2id of the password (UTF-8, Unicode NFC) with that salt: 64 MiB, 3 passes, 1 lane, 32 bytes.
3. The keys and access token come from HKDF of `SECRET || stretched`, using the info prefix `qwa-up/v1/password/` in place of `qwa-up/v1/`.

The browser also sends the hash of the ordinary link-only access token. With that token the server says only that a password is needed.

Because the real access token needs the password, someone with just the link cannot fetch anything to test guesses against. They have to guess through the server, which allows 60 wrong tokens an hour from each address. Someone who has both the link and a copy of the server's data can guess offline, so strong passwords still matter.

There is no wrapped key to store. A wrong password simply produces the wrong token and keys.

Argon2id comes from [@noble/hashes](https://github.com/paulmillr/noble-hashes). Its published audit covered version 1.0.0 in January 2022, not the version used here. Tests compare our results with Node's built-in Argon2.

## Chunks
The file is split into 8 MiB chunks; an empty file has one empty chunk. Each is sent as `nonce (12) || ciphertext || tag (16)`, with a fresh random nonce.

The additional data is the ASCII string `qwa-up/v1/chunk/INDEX/TOTAL/SIZE`: decimal, zero-based index, with the file size in bytes. A chunk that is moved, dropped or altered therefore fails to decrypt. Chunks from another file fail because every file has its own key.

## Metadata
JSON with `name` and `size`, preceded by its length as a 4-byte big-endian number, zero-padded to 4096 bytes and encrypted the same way with additional data `qwa-up/v1/meta`. Padding hides the length of the details.

Optional fields: `title` and `description` (strings), `malware` (`true` if the sender says the file may be malicious) and `hash` (the SHA-256 or SHA-512 the sender expects, in lowercase hex). A wrong type makes the whole metadata invalid.

The sender's browser checks `hash` before completing the upload, and the recipient's browser checks it again before saving. The recipient must accept a warning before downloading a file marked `malware`. The server can't see these fields, so it can't enforce the warning itself. The recipient's browser rejects the file if the encrypted `size` disagrees with the server's.

## Retrieval
1. Opening the link reads the metadata and uses no download.
2. Pressing Download uses one download, atomically, and returns a session token valid for two hours.
3. Chunks can be fetched again within that session, so a dropped connection does not lose the file.
4. After every chunk decrypts, the browser ends the session. If no downloads remain, the server deletes the file.
5. If the browser never reports back, the file is deleted when the session expires.

The lifetime starts when the upload completes. A session begun just before the deadline may run past it by up to two hours, but no new download can start.
