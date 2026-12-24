// Package pokka speaks with Pokka Mini, which runs in a long-lived Python
// worker so that the model is loaded once.
package pokka

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"mouthpiece/internal/mouthpiece"
	"mouthpiece/internal/spoken"
)

//go:embed worker.py
var workerSource string

const maxAudio = 200 << 20

type Engine struct {
	ffmpeg string
	python string
	dir    string
	info   mouthpiece.EngineInfo // set before Open returns
	slot   chan struct{}
	worker *worker // guarded by slot
	closed bool
}

type worker struct {
	cmd    *exec.Cmd
	input  io.WriteCloser
	output *bufio.Reader
}

type reply struct {
	Ready      bool                `json:"ready"`
	Engine     string              `json:"engine"`
	Voices     map[string][]string `json:"voices"`
	Error      string              `json:"error"`
	Size       int                 `json:"size"`
	SampleRate int                 `json:"sample_rate"`
}

// Open starts the worker and waits until its model has loaded.
func Open(ctx context.Context, ffmpeg, python, dir string) (*Engine, error) {
	formats := []string{"mp3", "wav"}
	ffmpeg, err := exec.LookPath(ffmpeg)
	if err != nil { // only MP3 needs it
		formats = []string{"wav"}
	}
	python, err = exec.LookPath(python)
	if err != nil {
		return nil, fmt.Errorf("find Python: %w", err)
	}
	engine := &Engine{ffmpeg: ffmpeg, python: python, dir: dir, slot: make(chan struct{}, 1)}
	ready, err := engine.start(ctx)
	if err != nil {
		return nil, err
	}
	var languages []string
	for language := range ready.Voices {
		languages = append(languages, language)
	}
	slices.Sort(languages)
	engine.info = mouthpiece.EngineInfo{Model: DefaultModel, Engine: ready.Engine, Languages: languages, LanguageVoices: ready.Voices, Formats: formats}
	return engine, nil
}

func (e *Engine) Info() mouthpiece.EngineInfo { return e.info }

func (e *Engine) start(ctx context.Context) (reply, error) {
	cmd := exec.Command(e.python, "-I", "-u", "-c", workerSource, e.dir)
	// Terminal interrupts should reach the server without stopping active speech.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		return reply{}, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return reply{}, err
	}
	if err := cmd.Start(); err != nil {
		input.Close()
		output.Close()
		return reply{}, err
	}
	current := &worker{cmd: cmd, input: input, output: bufio.NewReader(output)}
	stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
	message, err := current.read()
	stop()
	if ctx.Err() != nil || err != nil || !message.Ready {
		current.close()
		if ctx.Err() != nil {
			return reply{}, ctx.Err()
		}
		return reply{}, errors.New("the speech worker could not load the model; check the Python environment and model files")
	}
	e.worker = current
	return message, nil
}

func (e *Engine) Close() {
	e.slot <- struct{}{}
	defer func() { <-e.slot }()
	e.closed = true
	e.reset()
}

func (e *Engine) reset() {
	if e.worker != nil {
		e.worker.close()
		e.worker = nil
	}
}

func (w *worker) close() {
	_ = w.cmd.Process.Kill()
	_ = w.input.Close()
	_ = w.cmd.Wait()
}

func (w *worker) read() (reply, error) {
	var message reply
	line, err := w.output.ReadBytes('\n')
	if err != nil {
		return message, err
	}
	return message, json.Unmarshal(line, &message)
}

// Speak implements mouthpiece.Engine.
func (e *Engine) Speak(ctx context.Context, input mouthpiece.Input) (mouthpiece.Result, error) {
	if !strings.ContainsFunc(input.Text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) {
		return mouthpiece.Result{}, mouthpiece.ErrNoSpeech
	}
	select {
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	case <-ctx.Done():
		return mouthpiece.Result{}, ctx.Err()
	}
	if e.closed {
		return mouthpiece.Result{}, errors.New("the speech worker is closed")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if e.worker == nil {
		if _, err := e.start(ctx); err != nil {
			return mouthpiece.Result{}, err
		}
	}
	current := e.worker
	stop := context.AfterFunc(ctx, func() { _ = current.cmd.Process.Kill() })
	pcm, rate, err := current.speak(input)
	stop()
	if ctx.Err() != nil {
		e.reset()
		return mouthpiece.Result{}, ctx.Err()
	}
	if errors.Is(err, errSpeech) {
		return mouthpiece.Result{}, err
	}
	if err != nil {
		e.reset()
		return mouthpiece.Result{}, err
	}
	audio := wav(pcm, rate)
	if input.Format == "mp3" {
		if audio, err = e.mp3(ctx, audio); err != nil {
			return mouthpiece.Result{}, err
		}
	}
	return mouthpiece.Result{Audio: audio, Duration: float64(len(pcm)) / 2 / float64(rate)}, nil
}

// errSpeech means the model failed on this text, but the worker is still well.
var errSpeech = errors.New("the model could not speak this text")

func (w *worker) speak(input mouthpiece.Input) ([]byte, int, error) {
	request := struct {
		Text     string `json:"text"`
		Language string `json:"language"`
		Voice    string `json:"voice"`
	}{spoken.Text(input.Text, input.Language), input.Language, input.Voice}
	if err := json.NewEncoder(w.input).Encode(request); err != nil {
		return nil, 0, err
	}
	message, err := w.read()
	if err != nil {
		return nil, 0, err
	}
	if message.Error != "" {
		return nil, 0, errSpeech
	}
	if message.Size < 0 || message.Size > maxAudio || message.Size%2 != 0 || message.SampleRate < 1 {
		return nil, 0, errors.New("the speech worker sent a bad answer")
	}
	pcm := make([]byte, message.Size)
	if _, err := io.ReadFull(w.output, pcm); err != nil {
		return nil, 0, err
	}
	if len(pcm) == 0 {
		return nil, 0, errSpeech
	}
	return pcm, message.SampleRate, nil
}

// wav wraps 16-bit mono samples in a WAV header.
func wav(pcm []byte, rate int) []byte {
	var b bytes.Buffer
	b.Grow(44 + len(pcm))
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+len(pcm)))
	b.WriteString("WAVEfmt ")
	_ = binary.Write(&b, binary.LittleEndian, struct {
		Size           uint32
		Format, Chans  uint16
		Rate, ByteRate uint32
		Align, Bits    uint16
	}{16, 1, 1, uint32(rate), uint32(rate * 2), 2, 16})
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(pcm)))
	b.Write(pcm)
	return b.Bytes()
}

func (e *Engine) mp3(ctx context.Context, audio []byte) ([]byte, error) {
	cmd := exec.CommandContext(ctx, e.ffmpeg, "-v", "error", "-nostdin", "-f", "wav", "-i", "pipe:0",
		"-c:a", "libmp3lame", "-b:a", "64k", "-map_metadata", "-1", "-f", "mp3", "pipe:1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdin = bytes.NewReader(audio)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("make the MP3: %w", err)
	}
	return out, nil
}
