# Mouthpiece

A local text-to-speech server for Apple Silicon. Mouthpiece turns text into speech, in English and Korean, for other apps on a private network. It is the partner of [Earshot](https://github.com/brennanMKE/Earshot), which turns speech into text.

The server is written in Go. It runs [Pokka Mini](https://github.com/bgub/pokka) in a small Python worker that stays loaded, using the processor only.

Every voice is computer-generated. Apps that use Mouthpiece should say so.

## Run locally

Install Go, FFmpeg and [uv](https://docs.astral.sh/uv/).

```sh
uv venv --python 3.12 .venv
uv pip install --python .venv/bin/python --only-binary :all: -r requirements.txt
export MOUTHPIECE_PYTHON="$PWD/.venv/bin/python"
go run ./cmd/mouthpiece fetch-model
go run ./cmd/mouthpiece serve --insecure-no-auth
```

Open `http://127.0.0.1:8091/ui/` to type text and hear it. The model is about 162 MB. It is pinned by version, and every file is checked at startup.

Add `--fake-engine` to get a short tone instead of speech, without Python or the model. That is useful for testing an app that calls Mouthpiece.

For real use, set `MOUTHPIECE_TOKENS_FILE` and leave out `--insecure-no-auth`. See the [HTTP contract](CONTRACT.md) for requests and errors, and [docs/deploy.md](docs/deploy.md) to install it on a Mac.

| Setting | Default | Meaning |
|---|---|---|
| `MOUTHPIECE_ADDR` | `127.0.0.1:8091` | Where it listens |
| `MOUTHPIECE_ADVERTISE` | `auto` | What to announce on the local network: `auto`, `off` or a base URL. See [Discovery](CONTRACT.md#discovery) |
| `MOUTHPIECE_TOKENS_FILE` | | Hashes of the clients' tokens |
| `MOUTHPIECE_MAX_CHARS` | `2000` | Longest text in one request |
| `MOUTHPIECE_QUEUE` | `4` | Requests that may wait |
| `MOUTHPIECE_MODEL_DIR` | `~/.cache/mouthpiece/models` | Where the model is kept |

The log never contains the text that was spoken.

To list the servers that announce themselves, run `scripts/discover.py` on a Mac on the same network. Add `--json` for JSON.

## Korean numbers and names

The model misreads some Korean text, so `internal/spoken` rewrites it first: phone numbers are spelled out ("공일공, 일이삼사, 오육칠팔") and common names are written in Hangul ("와이파이", "넷플릭스"). Add others there when you hear one that is wrong.

## Test

```sh
go test ./...
MOUTHPIECE_INTEGRATION=1 go test -count=1 ./internal/pokka   # runs the real model
```

## Credits

- [Pokka Mini](https://github.com/bgub/pokka), Apache 2.0. It uses [Kyutai Mimi](https://huggingface.co/kyutai/mimi), CC BY 4.0.
- Voices: Korean from [FLEURS-R](https://huggingface.co/datasets/google/fleurs-r), CC BY 4.0. English male from LibriSpeech, CC BY 4.0. English female from Kyutai's voice donations, CC0.
