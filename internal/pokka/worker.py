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
    "ar": {"female": "ar"},
    "cs": {"female": "cs"},
    "de": {"male": "de"},
    "es": {"female": "es", "male": "es-m"},
    "fa": {"female": "fa"},
    "fr": {"female": "fr"},
    "hi": {"female": "hi", "male": "hi-m"},
    "it": {"female": "it"},
    "pt": {"male": "pt"},
    "ru": {"female": "ru-f", "male": "ru"},
    "uk": {"female": "uk"},
    "zh": {"female": "zh"},
}
# The model also speaks Japanese, but only with pyopenjtalk-plus, which isn't installed.


def voice_for(language, wanted):
    voices = VOICES[language]
    return voices.get(wanted) or next(iter(voices.values()))


def reply(header, audio=b""):
    replies.write(json.dumps(header).encode() + b"\n" + audio)
    replies.flush()


def load():
    # On the CPU, the model's threads spin while they wait for each other. On a
    # busy Mac that can take minutes, so use the GPU where there is one.
    for backend in ("metal", "cpu"):
        try:
            tts = PokkaTTS.from_pretrained(sys.argv[1], backend=backend)
            tts.generate("Ready.", lang="en", voice="en-us-f")
            print("speaking with", backend, file=sys.stderr, flush=True)
            return tts
        except Exception as problem:
            print(backend, "failed:", type(problem).__name__, file=sys.stderr, flush=True)
            if backend == "cpu":
                raise


tts = load()
reply({"ready": True, "engine": "pokka-tts " + version("pokka-tts"), "voices": {language: sorted(voices) for language, voices in VOICES.items()}})

for line in sys.stdin.buffer:
    request = json.loads(line)
    try:
        language = request["language"]
        chunks = [np.asarray(chunk, dtype=np.float32).ravel()
                  for chunk in tts.stream(request["text"], lang=language, voice=voice_for(language, request["voice"]))]
        samples = np.concatenate(chunks) if chunks else np.zeros(0, dtype=np.float32)
        if not np.isfinite(samples).all():
            raise ValueError("the model made invalid audio")
        pcm = (np.clip(samples, -1, 1) * 32767).astype("<i2").tobytes()
        reply({"size": len(pcm), "sample_rate": tts.SAMPLE_RATE}, pcm)
    except Exception as problem:
        print("speak failed:", type(problem).__name__, file=sys.stderr, flush=True)
        reply({"error": "unavailable"})
