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
	"strconv"
	"strings"
	"time"

	"github.com/orivstelq/barrierquill"
)

const usage = `Usage: barrierquill COMMAND [flags] SCENARIO

  explore [-states N] [-timeout 3s] [-json] SCENARIO
  events [-json] SCENARIO
  inspect -after N [-persist ID,ID] [-json] SCENARIO
  diff -after N [-left ID,ID] [-right ID,ID] [-json] SCENARIO
  replay [-json] SCENARIO RECEIPT
  version

Use "-" for a scenario on standard input. Modes that inspect a state
include acknowledged events automatically. Replay uses a JSON receipt.`

func main() {
	code, err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "barrierquill: %v\n", err)
	}
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdin io.Reader, out, stderr io.Writer) (int, error) {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Fprintln(out, usage)
		return outputStatus(0, err)
	}
	if args[0] == "version" || args[0] == "--version" {
		_, err := fmt.Fprintln(out, "barrierquill 0.1.0")
		return outputStatus(0, err)
	}
	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	asJSON := flags.Bool("json", false, "print structured JSON")
	var after, limit int
	var timeout time.Duration
	var left, right string
	switch command {
	case "explore":
		flags.IntVar(&limit, "states", 10_000, "maximum visited crash states")
		flags.DurationVar(&timeout, "timeout", 3*time.Second, "deadline for exploration")
	case "inspect":
		flags.IntVar(&after, "after", -1, "number of applied operations")
		flags.StringVar(&left, "persist", "", "comma-separated additional event IDs")
	case "diff":
		flags.IntVar(&after, "after", -1, "number of applied operations")
		flags.StringVar(&left, "left", "", "comma-separated left event IDs")
		flags.StringVar(&right, "right", "", "comma-separated right event IDs")
	case "replay", "events":
	default:
		return 64, fmt.Errorf("unknown command %q", command)
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 64, err
	}
	want := 1
	if command == "replay" {
		want = 2
	}
	if flags.NArg() != want {
		return 64, errors.New("wrong number of file arguments")
	}
	if command == "explore" && (timeout <= 0 || timeout > time.Minute || limit < 1 || limit > barrierquill.MaxStates) {
		return 64, errors.New("exploration needs 1..100000 states and a positive timeout up to one minute")
	}
	plan, err := loadPlan(flags.Arg(0), stdin)
	if err != nil {
		return 64, err
	}
	switch command {
	case "events":
		events := plan.Events()
		if *asJSON {
			return outputStatus(0, emit(out, events))
		}
		for _, event := range events {
			if _, err := fmt.Fprintf(out, "%3d  step %-3d %-7s %s  requires %v\n",
				event.ID, event.After, event.Kind, event.Detail, event.Requires); err != nil {
				return 74, err
			}
		}
		return 0, nil
	case "explore":
		interruptible, stop := signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
		budget, cancel := context.WithTimeout(interruptible, timeout)
		defer cancel()
		report, err := plan.Explore(budget, limit)
		if err != nil {
			return 64, err
		}
		status := 0
		switch report.Status {
		case "violation":
			status = 1
		case "incomplete":
			status = 2
		}
		if *asJSON {
			return outputStatus(status, emit(out, report))
		}
		return outputStatus(status, printReport(out, report))
	case "inspect", "diff":
		ids, err := parseIDs(left)
		if err != nil {
			return 64, err
		}
		image, err := plan.Inspect(after, ids)
		if err != nil {
			return 64, err
		}
		if command == "inspect" {
			return showRecovery(out, image, *asJSON)
		}
		ids, err = parseIDs(right)
		if err != nil {
			return 64, err
		}
		other, err := plan.Inspect(after, ids)
		if err != nil {
			return 64, err
		}
		diff := barrierquill.Compare(image.Image, other.Image)
		if *asJSON {
			return outputStatus(0, emit(out, diff))
		}
		return outputStatus(0, printDiff(out, diff))
	default:
		receipt, err := loadReceipt(flags.Arg(1))
		if err != nil {
			return 64, err
		}
		recovered, err := plan.Replay(receipt)
		if err != nil {
			return 64, err
		}
		return showRecovery(out, recovered, *asJSON)
	}
}

func outputStatus(status int, err error) (int, error) {
	if err != nil {
		return 74, err
	}
	return status, nil
}

func emit(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func openRegular(name string) (*os.File, error) {
	info, err := os.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("use a regular input file or provide the scenario on stdin")
	}
	return os.Open(name)
}

func loadPlan(name string, stdin io.Reader) (*barrierquill.Plan, error) {
	reader := stdin
	if name != "-" {
		file, err := openRegular(name)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		reader = file
	}
	scenario, err := barrierquill.Decode(reader)
	if err != nil {
		return nil, err
	}
	return barrierquill.Compile(scenario)
}

func loadReceipt(name string) (barrierquill.Receipt, error) {
	file, err := openRegular(name)
	if err != nil {
		return barrierquill.Receipt{}, err
	}
	defer file.Close()
	return barrierquill.DecodeReceipt(file)
}

func parseIDs(value string) ([]int, error) {
	if value == "" {
		return nil, nil
	}
	if len(value) > 4*barrierquill.MaxEvents {
		return nil, errors.New("event list exceeds the supported size")
	}
	out := []int{}
	for field := range strings.SplitSeq(value, ",") {
		number, err := strconv.Atoi(strings.TrimSpace(field))
		if err != nil || number <= 0 || number > barrierquill.MaxEvents {
			return nil, fmt.Errorf("invalid event ID %q", field)
		}
		out = append(out, number)
	}
	return out, nil
}
