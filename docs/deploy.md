# Deploy Mouthpiece on macOS

Mouthpiece runs as a user LaunchAgent and listens on `127.0.0.1:8091`. A reverse proxy on the private network exposes it. It starts only once someone is logged in to the Mac. Update one Mac at a time and check it before the next.

## Prepare

Install FFmpeg and uv. Without `--binary`, the installer also needs Go.

```sh
app="$HOME/Library/Application Support/Mouthpiece"
umask 077
mkdir -p "$app"
uv venv --python 3.12 "$app/.venv"
uv pip install --python "$app/.venv/bin/python" --only-binary :all: -r requirements.txt
```

Give each client its own token. Keep the token in the client's secret settings, and put only its SHA-256 hash and a label in the token file here:

```
<64-character SHA-256 hash> <label>
```

## Install or update

```sh
./deploy/install.sh --tokens-file ./tokens.txt
```

Later updates reuse the installed token file. For a prebuilt program, add `--binary /path/to/mouthpiece`. If the new version doesn't start, the installer puts the old one back.

Over SSH, Homebrew may not be on the `PATH`. Give full paths then, such as `/opt/homebrew/bin/uv` and `--ffmpeg /opt/homebrew/bin/ffmpeg`.

- Program and token hashes: `~/Library/Application Support/Mouthpiece/`
- Logs: `~/Library/Logs/mouthpiece/`

## Reverse proxy

Add this to the `proxy` array of the PhotonHTTP configuration, and keep the other routes. Retries stay off, because the client chooses the next server.

```json
{
  "path": "/mouthpiece",
  "upstream": "http://127.0.0.1:8091",
  "stripPrefix": true,
  "forwardedHeaders": "x-forwarded",
  "timeouts": {"connect": 2, "response": 130, "idle": 60},
  "retries": 0,
  "health": {"failures": 3, "cooldown": 5, "path": "/healthz", "interval": 10}
}
```

## Discovery

Behind a proxy, Mouthpiece announces nothing by default. To let clients on the local network find it, give the installer the proxy's base URL:

```sh
./deploy/install.sh --advertise https://speech.example/mouthpiece
```

Later updates keep this value. Use `--advertise off` to stop. See [Discovery](../CONTRACT.md#discovery) for what others on the network can read.

macOS may ask for permission to use the local network. Someone at the Mac has to answer, and until then clients may not find the server.

## Check

Run this from where the client runs. It checks what the server must refuse, then speaks in both languages and voices. The token file holds the client's own token, not its hash.

```sh
scripts/check.sh "$MOUTHPIECE_BASE" ./client.token ./clips
```
