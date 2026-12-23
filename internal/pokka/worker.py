"""Pokka Mini worker. Standard output carries responses only."""

import json
import os
import sys

# The model files are already here and checked. Never look for others.
os.environ["HF_HUB_OFFLINE"] = "1"
replies = os.fdopen(os.dup(1), "wb")
os.dup2(2, 1)  # anything a library prints goes to the log

from importlib.metadata import version

import numpy as np
from pokka import PokkaTTS

VOICES = {
    "en": {"female": "en-us-f", "male": "en-us-m"},
    "ko": {"female": "ko-f", "male": "ko"},
}


def reply(header, audio=b""):
    replies.write(json.dumps(header).encode() + b"\n" + audio)
    replies.flush()


tts = PokkaTTS.from_pretrained(sys.argv[1], backend="cpu")
tts.generate("Ready.", lang="en", voice="en-us-f")
reply({"ready": True, "engine": "pokka-tts " + version("pokka-tts"), "languages": sorted(VOICES)})

for line in sys.stdin.buffer:
    request = json.loads(line)
    try:
        language = request["language"]
        chunks = [np.asarray(chunk, dtype=np.float32).ravel()
                  for chunk in tts.stream(request["text"], lang=language, voice=VOICES[language][request["voice"]])]
        samples = np.concatenate(chunks) if chunks else np.zeros(0, dtype=np.float32)
        if not np.isfinite(samples).all():
            raise ValueError("the model made invalid audio")
        pcm = (np.clip(samples, -1, 1) * 32767).astype("<i2").tobytes()
        reply({"size": len(pcm), "sample_rate": tts.SAMPLE_RATE}, pcm)
    except Exception as problem:
        print("speak failed:", type(problem).__name__, file=sys.stderr, flush=True)
        reply({"error": "unavailable"})
