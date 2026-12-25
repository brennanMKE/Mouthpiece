# Mouthpiece

A local text-to-speech server for Apple Silicon. Mouthpiece turns text into speech, in 14 languages, for other apps on a private network. It is the partner of [Earshot](https://github.com/brennanMKE/Earshot), which turns speech into text.

The server is written in Go. It runs [Pokka Mini](https://github.com/bgub/pokka) in a small Python worker that stays loaded. It uses the GPU, or the processor if the GPU is not available.

Every voice is computer-generated. Apps that use Mouthpiece should say so.

## Install

`mouthpiece setup` installs the server on a Mac with Apple silicon and macOS 14 or later, and downloads everything it needs. See [docs/setup.md](docs/setup.md), also for installing it from another app. [docs/deploy.md](docs/deploy.md) is for servers behind a proxy.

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

For real use, leave out `--insecure-no-auth`, and give each app a [token](#tokens). See the [HTTP contract](CONTRACT.md) for requests and errors, and [docs/deploy.md](docs/deploy.md) to install it on a Mac.

| Setting | Default | Meaning |
|---|---|---|
| `MOUTHPIECE_ADDR` | `127.0.0.1:8091` | Where it listens |
| `MOUTHPIECE_ADVERTISE` | `auto` | What to announce on the local network: `auto`, `off` or a base URL. See [Discovery](CONTRACT.md#discovery) |
| `MOUTHPIECE_TOKENS_FILE` | | Hashes of the clients' tokens. See [Tokens](#tokens) |
| `MOUTHPIECE_MAX_CHARS` | `2000` | Longest text in one request |
| `MOUTHPIECE_QUEUE` | `4` | Requests that may wait |
| `MOUTHPIECE_MODEL_DIR` | `~/.cache/mouthpiece/models` | Where the model is kept |

The log never contains the text that was spoken.

To list the servers that announce themselves, run `scripts/discover.py` on a Mac on the same network. Add `--json` for JSON.

## Tokens

Give each app its own token, with a name that says what it is for. On the Mac that runs the installed server:

```sh
mouthpiece="$HOME/Library/Application Support/Mouthpiece/bin/mouthpiece"
"$mouthpiece" token create "Shotcaller on my MacBook"
"$mouthpiece" token list
"$mouthpiece" token revoke "Shotcaller on my MacBook"
```

`create` shows the token once. The server keeps only its hash, so copy it then, or add `--output FILE` to write it to a new file instead. It also prints a `token add` command: run that on your other servers, so that one token works on all of them. Revoke it on each of them too. `list` shows the names and when they were created. A running server takes each change at once, without a restart.

The commands use `MOUTHPIECE_TOKENS_FILE` or `--tokens-file` if set, and otherwise the installed server's file.

## Languages

| Voices | Languages |
| --- | --- |
| Female and male | English `en`, Hindi `hi`, Korean `ko`, Russian `ru`, Spanish `es` |
| Female | Arabic `ar`, Chinese `zh`, Czech `cs`, French `fr`, Italian `it`, Persian `fa`, Ukrainian `uk` |
| Male | German `de`, Portuguese `pt` |

## Text that is hard to say

The model misreads some text, so `internal/spoken` rewrites it first. Clients can send it as it is.

- **Every language:** file names ("main dot go"), web addresses (the site, without the path), commit hashes (their first 7 characters, one by one), options such as `--json`, `&&` and `14+`. Port numbers can still be unclear in Hindi, Persian and Ukrainian.
- **Korean:** phone numbers are spelled out ("공일공, 일이삼사, 오육칠팔"), common names are written in Hangul ("와이파이", "넷플릭스"), and MB is "메가바이트".

Add others there when you hear one that is wrong.

## Test

```sh
go test ./...
MOUTHPIECE_INTEGRATION=1 go test -count=1 ./internal/pokka   # runs the real model
```

## Credits

- [Pokka Mini](https://github.com/bgub/pokka), Apache 2.0. It uses [Kyutai Mimi](https://huggingface.co/kyutai/mimi), CC BY 4.0.
- Voices, CC BY 4.0: Arabic, Italian, Korean, Portuguese, Russian and Spanish from [FLEURS-R](https://huggingface.co/datasets/google/fleurs-r), Czech from [Czech Speech Combined](https://huggingface.co/datasets/chosenek/czech-speech-combined), English male from LibriSpeech, French from SIWIS, German from Thorsten-Voice, Hindi from IISc SYSPIN.
- Voices, Apache 2.0: Chinese from AISHELL-3, Ukrainian from [OpenTTS](https://huggingface.co/datasets/Yehor/opentts-uk).
- Voices, CC0: English female from Kyutai's voice donations, Persian from Mana-TTS.
