# Mouthpiece HTTP contract

## POST /v1/speak

Send `Authorization: Bearer <token>` and a JSON body.

| Field | Required | Meaning |
| --- | --- | --- |
| `text` | Yes | Plain text, up to 2,000 characters by default. Remove Markdown first. |
| `language` | Yes | One of the codes in `languages` from `/v1/info`, such as `en` or `ko`. |
| `voice` | No | `female` (default) or `male`. If the language has only one voice, you get that one. |
| `format` | No | `mp3` (default) or `wav`. A server without FFmpeg makes only `wav`. |

A successful response is `200 OK` with the whole clip as `audio/mpeg` or `audio/wav`: 24 kHz, mono.

| Header | Meaning |
| --- | --- |
| `Mouthpiece-Duration` | Length of the audio in seconds |
| `Mouthpiece-Elapsed-Ms` | Time the server took, including waiting |

For sound to start sooner, send long text a sentence or a paragraph at a time.

Errors have the shape `{"error":{"code":"bad_request","message":"..."}}`. Use the code for program logic.

| Status | Code | When |
| --- | --- | --- |
| 400 | `bad_request` | Invalid JSON, language, voice or format. |
| 400 | `format_unavailable` | This server can't make MP3. Ask for `wav`. |
| 401 | `unauthorized` | Missing or invalid bearer token. |
| 413 | `too_large` | The text is longer than the limit. |
| 422 | `no_speech` | There is nothing to say in the text. |
| 503 | `busy` | The queue is full. The response includes `Retry-After: 1`. |
| 503 | `unavailable` | The speech engine is unavailable. |

Clients can try the next server on a 503 or when there is no answer, but not on the other errors. One request runs at a time and four can wait.

Clients should not depend on which model a server uses. The same text may sound slightly different each time.

## Other endpoints

- `GET /healthz` returns `ok <version>` as plain text. It needs no token. The server answers only once it is ready to speak.
- `GET /v1/info` needs a token. It returns `model`, `engine`, `languages`, `voices`, `language_voices`, `formats`, `max_chars`, `running`, `queue_depth` and `queue_limit`.
  `language_voices` lists the voices each language really has, as in `{"de":["male"],"en":["female","male"]}`. Servers older than 0.2.0 don't send it, and speak only `en` and `ko`.
- `GET /stats` needs a token. It returns counts since startup, and the 50th and 95th percentiles of `elapsed_ms` and `real_time_factor` over the last 1,024 clips.

## Discovery

A server can announce itself on the local network with mDNS (Bonjour), as `_mouthpiece._tcp` under the computer's name. Earshot uses the same format, as `_earshot._tcp`. The port is the one to connect to. The TXT record has these keys:

| Key | Meaning |
| --- | --- |
| `txtvers` | `1`, the version of this format |
| `scheme` | `http` or `https` |
| `path` | `/`, or a prefix such as `/mouthpiece`: up to 200 letters, digits and `-._~/` |
| `host` | Optional. The host to use instead of the announced `.local` name |
| `api` | `1`, for the `/v1` endpoints |
| `auth` | `bearer` or `none` |
| `features` | What this server can do now: a decimal number, the sum of the values below |
| `name` | `Mouthpiece` |
| `version` | The server's version, as in `/healthz` |
| `commit` | The first 12 digits of the commit it was built from, with `-dirty` if there were other changes. Left out if unknown |
| `repo` | `https://github.com/brennanMKE/Mouthpiece` |

| Feature | Meaning |
| --- | --- |
| 1 | Real speech. Off with `--fake-engine` |
| 2 | English, `en` |
| 4 | Korean, `ko` |

Two servers of the same version can have different features, so check the number and not the version. Ignore values you don't know. Without `features`, what the server can do is unknown. `name`, `version`, `commit` and `repo` are only for people to read.

The base URL is `scheme://host:port` followed by `path`. Clients ignore keys they don't know, and skip a server whose `txtvers` or `api` they don't support.

Anyone on the network can announce a false server. Let the person choose, and never send a token to a server only because it was discovered. mDNS stays on the local network, so clients also need a way to enter an address.

`MOUTHPIECE_ADVERTISE`, or `--advertise`, decides what is announced:

- `auto` (default): the listening port, if the server listens on all addresses, such as `0.0.0.0:8091`. Otherwise nothing.
- A base URL, such as `https://speech.example/mouthpiece`: that address. Use this behind a reverse proxy. Everyone on the local network can read it, including the host name.
- `off`: nothing.

## Example

```sh
curl --fail-with-body -H "Authorization: Bearer $MOUTHPIECE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"text":"안녕하세요.","language":"ko"}' \
  -o hello.mp3 http://127.0.0.1:8091/v1/speak
```
