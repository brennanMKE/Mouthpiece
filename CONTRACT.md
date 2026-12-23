# Mouthpiece HTTP contract

## POST /v1/speak

Send `Authorization: Bearer <token>` and a JSON body.

| Field | Required | Meaning |
| --- | --- | --- |
| `text` | Yes | Plain text, up to 2,000 characters by default. Remove Markdown first. |
| `language` | Yes | `en` or `ko`. |
| `voice` | No | `female` (default) or `male`. |
| `format` | No | `mp3` (default) or `wav`. |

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
| 401 | `unauthorized` | Missing or invalid bearer token. |
| 413 | `too_large` | The text is longer than the limit. |
| 422 | `no_speech` | There is nothing to say in the text. |
| 503 | `busy` | The queue is full. The response includes `Retry-After: 1`. |
| 503 | `unavailable` | The speech engine is unavailable. |

Clients can try the next server on a 503 or when there is no answer, but not on the other errors. One request runs at a time and four can wait.

Clients should not depend on which model a server uses. The same text may sound slightly different each time.

## Other endpoints

- `GET /healthz` returns `ok <version>` as plain text. It needs no token.
- `GET /v1/info` needs a token. It returns `model`, `engine`, `languages`, `voices`, `formats`, `max_chars`, `running`, `queue_depth` and `queue_limit`.
- `GET /stats` needs a token. It returns counts since startup, and the 50th and 95th percentiles of `elapsed_ms` and `real_time_factor` over the last 1,024 clips.

## Example

```sh
curl --fail-with-body -H "Authorization: Bearer $MOUTHPIECE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"text":"안녕하세요.","language":"ko"}' \
  -o hello.mp3 http://127.0.0.1:8091/v1/speak
```
