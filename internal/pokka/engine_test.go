package pokka

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mouthpiece/internal/mouthpiece"
)

func TestModelFiles(t *testing.T) {
	files, err := Files("/models")
	if err != nil || len(files) != 44 {
		t.Fatalf("got %d files, %v", len(files), err)
	}
	for _, f := range files {
		if len(f.Hash) != 64 || f.Size < 1 || !strings.HasPrefix(f.Path, "/models/pokka-mini/") || !strings.HasPrefix(f.URL, "https://") {
			t.Errorf("bad entry %+v", f)
		}
	}
}

func TestWAV(t *testing.T) {
	b := wav([]byte{1, 2, 3, 4}, 24000)
	if len(b) != 48 || !bytes.HasPrefix(b, []byte("RIFF\x28\x00\x00\x00WAVEfmt ")) || !bytes.HasSuffix(b, []byte("data\x04\x00\x00\x00\x01\x02\x03\x04")) {
		t.Fatalf("% x", b)
	}
}

// TestSpeech runs the real model. It needs MOUTHPIECE_PYTHON and FFmpeg, and
// downloads the model the first time unless MOUTHPIECE_MODEL_DIR has it.
func TestSpeech(t *testing.T) {
	if os.Getenv("MOUTHPIECE_INTEGRATION") == "" {
		t.Skip("set MOUTHPIECE_INTEGRATION=1 to run the model")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	root := os.Getenv("MOUTHPIECE_MODEL_DIR")
	if root == "" {
		home, _ := os.UserHomeDir()
		root = filepath.Join(home, ".cache", "mouthpiece", "models")
	}
	dir, err := Fetch(ctx, root, DefaultModel)
	if err != nil {
		t.Fatal(err)
	}
	python := os.Getenv("MOUTHPIECE_PYTHON")
	if python == "" {
		python = "python3"
	}
	e, err := Open(ctx, "ffmpeg", python, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	say := func(ctx context.Context, text, language, voice, format string) (mouthpiece.Result, error) {
		return e.Speak(ctx, mouthpiece.Input{Text: text, Language: language, Voice: voice, Format: format})
	}
	sentences := map[string]string{
		"ar": "لقد أصلحت ثلاثة ملفات.", "cs": "Opravil jsem tři soubory.", "de": "Ich habe drei Dateien geändert.",
		"en": "Press the round button once.", "es": "He corregido tres archivos.", "fa": "من سه فایل را درست کردم.",
		"fr": "J'ai corrigé trois fichiers.", "hi": "मैंने तीन फ़ाइलें ठीक कर दी हैं।", "it": "Ho corretto tre file.",
		"ko": "둥근 버튼을 한 번 눌러 주세요.", "pt": "Eu corrigi três arquivos.", "ru": "Я исправил три файла.",
		"uk": "Я виправив три файли.", "zh": "我修改了三个文件。",
	}
	if len(e.Info().Languages) != len(sentences) {
		t.Errorf("languages: %v", e.Info().Languages)
	}
	for _, language := range e.Info().Languages {
		for _, voice := range []string{"female", "male"} {
			text := sentences[language]
			r, err := say(ctx, text, language, voice, "mp3")
			if err != nil || r.Duration < 0.8 || r.Duration > 8 || len(r.Audio) < 4000 {
				t.Errorf("%s %s: %.1f s, %d bytes, %v", language, voice, r.Duration, len(r.Audio), err)
			}
		}
	}
	// The model used to say these twice, after a long pause.
	for text, longest := range map[string]float64{"감사합니다.": 1.5, "이 작업은 오 분 정도 걸립니다.": 3.5, "노트 파일을 읽어 주세요. 항구에 배가 몇 척 있나요?": 6} {
		if r, err := say(ctx, text, "ko", "female", "wav"); err != nil || r.Duration > longest {
			t.Errorf("%s: %.1f s, %v", text, r.Duration, err)
		}
	}
	if r, err := say(ctx, "Hello.", "en", "female", "wav"); err != nil || !strings.HasPrefix(string(r.Audio), "RIFF") {
		t.Errorf("wav: %v", err)
	}
	if _, err := say(ctx, "?! 🙂", "en", "female", "wav"); !errors.Is(err, mouthpiece.ErrNoSpeech) {
		t.Errorf("symbols only: %v", err)
	}

	// Someone who leaves in the middle must not break it for the next person.
	short, stop := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stop()
	if _, err := say(short, strings.Repeat("This is a long message. ", 80), "en", "male", "wav"); err == nil {
		t.Error("a canceled request succeeded")
	}
	if _, err := say(ctx, "Still here.", "en", "male", "mp3"); err != nil {
		t.Errorf("after a canceled request: %v", err)
	}
}
