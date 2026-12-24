# Install Mouthpiece from another app

`mouthpiece setup` installs the server for the person who runs it. It needs nothing but a Mac with Apple silicon, macOS 14 or later and someone logged in: no Homebrew, Python, FFmpeg or administrator password. An app can carry the program and run it, which is how Shotcaller does it. Earshot has the same command.

It has been tested on macOS 26 and 27. macOS 14 and 15 should work, but nobody has tried them yet.

It downloads Python and five packages (46 MB) and the model (162 MB). Every file is pinned by its SHA-256.

| Command | What it does |
| --- | --- |
| `setup` | Installs or updates, starts the server and waits until it can speak |
| `setup --plan` | Says what would be downloaded, and changes nothing |
| `setup --remove` | Stops the server and removes it. Add `--model` or `--tokens` to remove those too |

Afterwards, `mouthpiece token create <name> --output FILE` makes a token for the app. The server refuses everyone until there is one.

## Output with --json

Each line of standard output is one JSON object. Ignore events and keys you don't know.

```json
{"event":"plan","steps":[{"id":"python","bytes":22754654},{"id":"packages","bytes":23109688},{"id":"model","bytes":162022722},{"id":"start","bytes":0}]}
{"event":"progress","step":"model","done":1048576,"total":162022722}
{"event":"done","url":"http://127.0.0.1:8091","version":"0.2.0"}
{"event":"error","code":"offline","message":"The download stopped, because the server can't be reached. Setup can go on from here later."}
```

`bytes` and `total` count what still has to be downloaded. The last line is `done` with exit status 0, or `error` with status 1.

| Code | Meaning |
| --- | --- |
| `offline` | A download server can't be reached |
| `disk_full` | There is not enough free space |
| `port_in_use` | Another program uses the server's port |
| `unsupported` | Not Apple silicon, or macOS is too old |
| `checksum` | A download is not the pinned file |
| `newer_installed` | A newer version is installed but doesn't answer. If it answers, the last line is `done` with its version |
| `busy` | Another setup is running |
| `cancelled` | Setup was asked to stop |
| `failed` | Anything else; see the message |

## What to rely on

- It is safe to run again. It skips what is there, and goes on with a download that was interrupted.
- An installed server keeps running until everything for the new one is ready. If the new one doesn't start, the old one comes back. Tokens, port and `--advertise` are kept, also from `deploy/install.sh`.
- SIGTERM stops it at any time. While it switches servers, it first puts the old one back, so wait for it to end. It goes on if the app that reads its output goes away.
- Without FFmpeg the server makes WAV but not MP3. If you install FFmpeg later, run `setup` again.

Files are in `~/Library/Application Support/Mouthpiece`, `~/.cache/mouthpiece`, `~/Library/Logs/mouthpiece` and `~/Library/LaunchAgents`.
