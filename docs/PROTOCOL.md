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

## Chunks
The file is split into 8 MiB chunks; an empty file has one empty chunk. Each is sent as `nonce (12) || ciphertext || tag (16)`, with a fresh random nonce.

The additional data is the ASCII string `qwa-up/v1/chunk/INDEX/TOTAL/SIZE`: decimal, zero-based index, with the file size in bytes. A chunk that is moved, dropped or altered therefore fails to decrypt. Chunks from another file fail because every file has its own key.

## Metadata
JSON with `name` and `size`, preceded by its length as a 4-byte big-endian number, zero-padded to 4096 bytes and encrypted the same way with additional data `qwa-up/v1/meta`. Padding hides the filename length. The recipient's browser rejects the file if the encrypted `size` disagrees with the server's.

## Retrieval
1. Opening the link reads the metadata and uses no download.
2. Pressing Download uses one download, atomically, and returns a session token valid for two hours.
3. Chunks can be fetched again within that session, so a dropped connection does not lose the file.
4. After every chunk decrypts, the browser ends the session. If no downloads remain, the server deletes the file.
5. If the browser never reports back, the file is deleted when the session expires.

The lifetime starts when the upload completes. A session begun just before the deadline may run past it by up to two hours, but no new download can start.
