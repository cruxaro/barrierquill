package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orivstelq/barrierquill"
)

func TestExploreInspectDiffAndReplay(t *testing.T) {
	fixture := "../../examples/missing-file-sync.json"
	var out bytes.Buffer
	command := func(want int, args ...string) {
		t.Helper()
		out.Reset()
		status, err := run(t.Context(), args, strings.NewReader(""), &out, &out)
		if err != nil || status != want {
			t.Fatalf("%v: expected %d, got %d (%v)\n%s", args, want, status, err, out.String())
		}
	}
	command(0, "explore", "../../examples/atomic.json")
	if !strings.Contains(out.String(), "PASS") {
		t.Fatalf("expected PASS, got %s", out.String())
	}
	command(1, "explore", "-json", fixture)
	var report barrierquill.Report
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Counterexample == nil {
		t.Fatalf("expected structured counterexample: %v, %s", err, out.String())
	}
	receipt := filepath.Join(t.TempDir(), "receipt.json")
	raw, err := json.Marshal(report.Counterexample.Receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receipt, raw, 0600); err != nil {
		t.Fatal(err)
	}
	command(1, "replay", fixture, receipt)
	if !strings.Contains(out.String(), `Assertion "old-or-new" failed`) {
		t.Fatalf("replay didn't report the assertion: %s", out.String())
	}
	command(1, "inspect", "-after", "3", "-persist", "1,2,6", fixture)
	if !strings.Contains(out.String(), "Crash after step 3") {
		t.Fatalf("wrong inspector output: %s", out.String())
	}
	command(0, "diff", "-after", "3", "-right", "1,2,6", fixture)
	if !strings.Contains(out.String(), "/settings") {
		t.Fatalf("missing diff: %s", out.String())
	}
	command(0, "events", fixture)
	if !strings.Contains(out.String(), "rename") || !strings.Contains(out.String(), "requires [1 2]") {
		t.Fatalf("missing event DAG: %s", out.String())
	}
	command(2, "explore", "-states", "1", fixture)
	if !strings.Contains(out.String(), "state budget exhausted") {
		t.Fatalf("missing budget status: %s", out.String())
	}
}
