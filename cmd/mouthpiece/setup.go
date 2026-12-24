package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"mouthpiece/internal/setup"
)

const setupUsage = `usage: mouthpiece setup [--plan] [--json]
       mouthpiece setup --remove [--model] [--tokens] [--json]

Installs this program as a server for this person, with everything it needs.
It is safe to run again. --plan only says what would be downloaded.
--remove keeps the model and the tokens unless you name them.`

// errReported means that the output already has the error.
var errReported = errors.New("reported")

func setupCommand(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("setup", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprintln(stderr, setupUsage) }
	asJSON := flags.Bool("json", false, "")
	plan := flags.Bool("plan", false, "")
	remove := flags.Bool("remove", false, "")
	model := flags.Bool("model", false, "")
	tokens := flags.Bool("tokens", false, "")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() > 0 || *plan && *remove || (*model || *tokens) && !*remove {
		return errors.New(setupUsage)
	}
	report := func(e setup.Event) { describe(stdout, e, *remove) }
	if *asJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetEscapeHTML(false)
		report = func(e setup.Event) { _ = encoder.Encode(e) }
	}
	// Go on if the reader of the output goes away: a half-done switch is worse.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	s, err := setup.New(version, report)
	if err == nil {
		switch {
		case *plan:
			err = s.Plan(ctx)
		case *remove:
			err = s.Remove(ctx, *model, *tokens)
		default:
			err = s.Run(ctx)
		}
	}
	if err == nil || !*asJSON {
		return err
	}
	problem := &setup.Error{Code: "failed", Message: err.Error()}
	errors.As(err, &problem)
	report(setup.Event{Event: "error", Code: problem.Code, Message: problem.Message})
	return errReported
}

// describe writes an event for a person.
func describe(w io.Writer, e setup.Event, removed bool) {
	switch e.Event {
	case "plan":
		for _, step := range e.Steps {
			if step.Bytes > 0 {
				fmt.Fprintf(w, "To download: %s, %.0f MB\n", step.ID, float64(step.Bytes)/1e6)
			}
		}
	case "progress":
		if *e.Total > 0 {
			fmt.Fprintf(w, "\r%s: %.0f of %.0f MB ", e.Step, float64(*e.Done)/1e6, float64(*e.Total)/1e6)
			if *e.Done == *e.Total {
				fmt.Fprintln(w)
			}
		}
	case "done":
		if removed {
			fmt.Fprintln(w, "Mouthpiece is removed.")
			return
		}
		fmt.Fprintf(w, "Mouthpiece %s is ready at %s\n", e.Version, e.URL)
	}
}
