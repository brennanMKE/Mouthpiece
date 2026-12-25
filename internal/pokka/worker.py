"""Pokka Mini worker. Standard output carries responses only."""

import json
import os
import sys
import time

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


# The model sometimes misses the end of a sentence. It then stays silent for about
# two seconds, and often says the sentence again. The Korean female voice does it
# most. So make each sentence by itself, and after a long pause try again, stopping
# more readily. Not at once, because that can cut a sentence short.
STOP_AT = (-4.0, -6.0, -7.0, -6.0, -7.0, -5.0, -6.0, -7.0)  # eos_threshold; -4 is the default
LONGEST_PAUSE = 0.7  # seconds
MOST_TIME = 3  # seconds for one sentence, after which no new try starts
STEP = 480  # samples, 20 ms


def longest_pause(samples):
    """Return the longest silence between sounds, as its first and last step."""
    steps = len(samples) // STEP
    loud = np.flatnonzero(np.abs(samples[:steps * STEP]).reshape(steps, STEP).max(axis=1) > 0.01)
    if len(loud) < 2:
        return 0, 0
    widest = int(np.argmax(np.diff(loud)))
    return int(loud[widest]) + 1, int(loud[widest + 1])


def without_long_pauses(stream_audio):
    allowed = round(LONGEST_PAUSE * 24000 / STEP)

    def attempt(number, tokens, voice, seed, options, whole=False):
        """Return the samples and whether they are good. Unless whole, give up at a long pause."""
        samples = np.zeros(0, dtype=np.float32)
        stream = stream_audio(tokens, voice, seed=seed + 1000 * number, eos_threshold=STOP_AT[number], **options)
        for chunk, _ in stream:
            samples = np.concatenate([samples, np.asarray(chunk, dtype=np.float32).ravel()])
            if whole:
                continue
            loud = np.flatnonzero(np.abs(samples) > 0.01)
            if len(loud) and len(samples) - loud[-1] > (allowed + 1) * STEP:
                stream.close()
                return samples[:loud[-1]], False
        start, end = longest_pause(samples)
        return (samples, True) if end - start <= allowed else (samples[:start * STEP], False)

    def stream(tokens, voice, *, seed=0, **options):
        started = time.monotonic()
        first, good = attempt(0, tokens, voice, seed, options)
        samples = first
        for number in range(1, len(STOP_AT)):
            if good or time.monotonic() - started > MOST_TIME:
                break
            samples, good = attempt(number, tokens, voice, seed, options)
            good = good and len(samples) >= 0.75 * len(first)  # or it was cut short
        if not good:
            # Keep every word of the first try, but shorten its silence.
            samples, _ = attempt(0, tokens, voice, seed, options, whole=True)
            while (pause := longest_pause(samples))[1] - pause[0] > allowed:
                samples = np.concatenate([samples[:(pause[0] + allowed // 2) * STEP], samples[(pause[1] - allowed // 2) * STEP:]])
        yield samples, None

    return stream


def load():
    # On the CPU, the model's threads spin while they wait for each other. On a
    # busy Mac that can take minutes, so use the GPU where there is one.
    for backend in ("metal", "cpu"):
        try:
            tts = PokkaTTS.from_pretrained(sys.argv[1], backend=backend)
            tts.model.stream_audio = without_long_pauses(tts.model.stream_audio)
            tts.generate("Ready.", lang="en", voice="en-us-f")
            print("speaking with", backend, file=sys.stderr, flush=True)
            return tts
        except Exception as problem:
            print(backend, "failed:", type(problem).__name__, problem, file=sys.stderr, flush=True)
            if backend == "cpu":
                raise


tts = load()
reply({"ready": True, "engine": "pokka-tts " + version("pokka-tts"), "voices": {language: sorted(voices) for language, voices in VOICES.items()}})

for line in sys.stdin.buffer:
    request = json.loads(line)
    try:
        language = request["language"]
        chunks = [np.asarray(chunk, dtype=np.float32).ravel()
                  for chunk in tts.stream(request["text"], lang=language, voice=voice_for(language, request["voice"]),
                                         min_tokens_per_chunk=1)]
        samples = np.concatenate(chunks) if chunks else np.zeros(0, dtype=np.float32)
        if not np.isfinite(samples).all():
            raise ValueError("the model made invalid audio")
        pcm = (np.clip(samples, -1, 1) * 32767).astype("<i2").tobytes()
        reply({"size": len(pcm), "sample_rate": tts.SAMPLE_RATE}, pcm)
    except Exception as problem:
        print("speak failed:", type(problem).__name__, file=sys.stderr, flush=True)
        reply({"error": "unavailable"})
