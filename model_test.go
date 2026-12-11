package barrierquill

import (
	"context"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func text(s string) Data { return Data{Text: &s} }

func loadExample(t testing.TB, file string) Scenario {
	t.Helper()
	f, err := os.Open("examples/" + file + ".json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	scenario, err := Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return scenario
}

func compile(t testing.TB, scenario Scenario) *Plan {
	t.Helper()
	p, err := Compile(scenario)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func contents(img Image, name string) (string, bool) {
	for _, node := range img.Nodes {
		if node.Path == name {
			return node.Hex, true
		}
	}
	return "", false
}

func TestAtomicReplaceAndMissingFileSync(t *testing.T) {
	clean := compile(t, loadExample(t, "atomic"))
	result, err := clean.Explore(t.Context(), 1000)
	if err != nil || result.Status != "pass" || !result.Complete || len(result.Points) != 6 {
		t.Fatalf("safe protocol: %+v, %v", result, err)
	}
	final, err := clean.Inspect(5, nil)
	if err != nil || len(final.Violations) != 0 || len(final.FromLive.Paths) != 0 {
		t.Fatalf("fully durable state: %+v, %v", final, err)
	}
	unsafe := compile(t, loadExample(t, "missing-file-sync"))
	broken, err := unsafe.Explore(t.Context(), 1000)
	if err != nil || broken.Status != "violation" || !broken.Complete ||
		broken.Points[0].States != 25 || broken.Points[1].States != 8 {
		t.Fatalf("missing barrier: %+v, %v", broken, err)
	}
	bad := broken.Counterexample
	if bad.Receipt.After != 3 || !slices.Equal(bad.Receipt.Durable, []int{1, 2, 6}) ||
		len(bad.Violations) != 1 || bad.Violations[0].Hex != "" {
		t.Fatalf("unexpected counterexample: %+v", bad)
	}
	again, err := unsafe.Replay(bad.Receipt)
	if err != nil || !reflect.DeepEqual(again, *bad) {
		t.Fatalf("replay differs: %+v %v", again, err)
	}
	if _, err := clean.Replay(bad.Receipt); err == nil {
		t.Fatal("receipt accepted for a different scenario")
	}
	if _, err := unsafe.Inspect(3, []int{1, 6}); err == nil {
		t.Fatal("missing rename predecessor accepted")
	}
	if _, err := unsafe.Replay(Receipt{unsafe.Fingerprint(), 4, []int{1, 2}}); err == nil {
		t.Fatal("receipt omitted acknowledged rename")
	}
	if len(Compare(final.Image, bad.Image).Paths) == 0 {
		t.Fatal("diff did not detect replaced bytes")
	}
}

func TestIndependentBlockAndLengthWriteback(t *testing.T) {
	scenario := loadExample(t, "block-order")
	p := compile(t, scenario)
	report, _ := p.Explore(t.Context(), 0)
	if report.States != 8 || report.Status != "violation" {
		t.Fatalf("writeback: %+v", report)
	}
	selected, err := p.Inspect(1, []int{2, 3})
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := contents(selected.Image, "/journal"); data != "0000000065666768" {
		t.Fatalf("expected zero fill for lost first block, got %q", data)
	}
	scenario.Ordering = "ordered"
	p = compile(t, scenario)
	report, _ = p.Explore(t.Context(), 0)
	if report.States != 5 || report.Status != "pass" || !report.Complete {
		t.Fatalf("ordered: %+v", report)
	}
	if _, err := p.Inspect(1, []int{3}); err == nil {
		t.Fatal("ordered length persisted without its written blocks")
	}
}

func TestDirectorySyncAndAtomicMove(t *testing.T) {
	s := Scenario{
		Version: 1, Ordering: "writeback", Device: Device{12, 4},
		Initial: []Initial{{Path: "/a", Kind: "dir"}, {Path: "/b", Kind: "dir"},
			{Path: "/a/file", Kind: "file", Data: text("carry")}},
		Operations: []Operation{
			{Op: "rename", Path: "/a/file", To: "/b/file"},
			{Op: "fsync-dir", Path: "/a"},
			{Op: "remove", Path: "/b/file"},
			{Op: "fsync-dir", Path: "/b"},
		},
		Assert: []Invariant{
			{ID: "source-gone", Path: "/a/file", Kind: "missing", From: 2},
			{ID: "destination-gone", Path: "/b/file", Kind: "missing", From: 4},
		},
	}
	p := compile(t, s)
	if len(p.Events()) != 2 {
		t.Fatal("rename must be a single persistence transaction")
	}
	before, err := p.Inspect(1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := contents(before.Image, "/a/file"); !found {
		t.Fatal("unpersisted rename changed source")
	}
	forced, err := p.Inspect(2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := contents(forced.Image, "/a/file"); found {
		t.Fatal("durable rename left source visible")
	}
	if data, found := contents(forced.Image, "/b/file"); !found || data != "6361727279" {
		t.Fatal("durable rename lost the destination bytes")
	}
	removed, err := p.Inspect(4, nil)
	if err != nil || len(removed.Image.Orphans) != 1 || len(removed.Violations) != 0 {
		t.Fatalf("unlink: %+v %v", removed, err)
	}
}

func TestFileSyncDoesNotForceDirectoryEntry(t *testing.T) {
	s := Scenario{
		Version: 1, Ordering: "writeback", Device: Device{2, 4},
		Operations: []Operation{
			{Op: "mkdir", Path: "/a"}, {Op: "create", Path: "/a/f"},
			{Op: "write", Path: "/a/f", Offset: 5, Data: text("Q")},
			{Op: "fsync", Path: "/a/f"}, {Op: "fsync-dir", Path: "/a"},
			{Op: "barrier"},
		},
		Assert: []Invariant{{ID: "final", Path: "/a/f", Kind: "file",
			Versions: []Data{text("\x00\x00\x00\x00\x00Q")}, From: 6}},
	}
	p := compile(t, s)
	for _, a := range []int{4, 5} {
		onlyForced, err := p.Inspect(a, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, found := contents(onlyForced.Image, "/a/f"); found {
			t.Fatal("an ancestor directory entry appeared without its own edit")
		}
	}
	all, err := p.Inspect(6, nil)
	if err != nil || len(all.Violations) != 0 {
		t.Fatalf("barrier: %+v %v", all, err)
	}
	if data, ok := contents(all.Image, "/a/f"); !ok || data != "000000000051" {
		t.Fatalf("sparse write: %q %v", data, ok)
	}
}

func TestSubsetOracle(t *testing.T) {
	for modeIndex, mode := range []string{"writeback", "ordered"} {
		for mask := 0; mask < 16; mask++ {
			s := Scenario{
				Version: 1, Ordering: mode, Device: Device{6, 2},
				Initial:    []Initial{{Path: "/target", Kind: "file", Data: text("AA")}},
				Operations: []Operation{{Op: "create", Path: "/temporary"}},
				Assert:     []Invariant{{ID: "available", Path: "/target", Kind: "file"}},
			}
			for i := 0; i < 4; i++ {
				op := Operation{Op: "write", Path: "/temporary", Offset: i / 2 * 2, Data: text("xy")}
				if mask&(1<<i) != 0 {
					op = Operation{Op: "fsync", Path: "/temporary"}
				}
				s.Operations = append(s.Operations, op)
			}
			s.Operations = append(s.Operations, Operation{Op: "rename", Path: "/temporary", To: "/target"})
			if (mask+modeIndex)%2 == 0 {
				s.Operations = append(s.Operations, Operation{Op: "fsync-dir", Path: "/"})
			}
			p := compile(t, s)
			result, err := p.Explore(t.Context(), 0)
			if err != nil || !result.Complete {
				t.Fatalf("oracle setup failed: %+v, %v", result, err)
			}
			for _, point := range result.Points {
				checkpoint := p.checkpoints[point.After]
				want := 0
				// Enumerate the whole power set, rejecting illegal choices only
				// after constructing one. This oracle has no graph DFS pruning.
				for candidate := 0; candidate < 1<<checkpoint.end; candidate++ {
					admissible := true
					for i, forced := range checkpoint.forced {
						if candidate&(1<<i) == 0 {
							admissible = admissible && !forced
							continue
						}
						for _, dep := range p.events[i].Requires {
							admissible = admissible && candidate&(1<<(dep-1)) != 0
						}
					}
					if admissible {
						want++
					}
				}
				if point.States != want {
					t.Fatalf("%s mask %d after %d got %d, want %d", mode, mask, point.After, point.States, want)
				}
			}
		}
	}
}

func TestCancellationAndBudgetAreExplicit(t *testing.T) {
	p := compile(t, loadExample(t, "atomic"))
	limited, err := p.Explore(t.Context(), 1)
	if err != nil || limited.Status != "incomplete" || limited.Complete || limited.States != 1 {
		t.Fatalf("budget verdict: %+v %v", limited, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	stopped, err := p.Explore(ctx, 0)
	if err != nil || stopped.Status != "incomplete" || stopped.States != 0 {
		t.Fatalf("canceled verdict: %+v %v", stopped, err)
	}
	unsafe := loadExample(t, "missing-file-sync")
	unsafe.CrashAfter = []int{4}
	found, err := compile(t, unsafe).Explore(t.Context(), 1)
	if err != nil || found.Status != "violation" || found.Complete {
		t.Fatalf("found violation during incomplete search: %+v %v", found, err)
	}
}

func TestInvalidInputAndLimits(t *testing.T) {
	for _, input := range []string{
		`{"version":1,"ordering":"writeback","device":{"blocks":2,"extra":true}}`,
		`{"version":1} {}`,
		`{"version":1,"version":2}`,
		`{"version":1,"Device":{"blocks":8}}`,
		`{"version":1,"verſion":2}`,
		strings.Repeat(" ", MaxScenarioBytes+1),
	} {
		if _, err := Decode(strings.NewReader(input)); err == nil {
			t.Fatal("accepted invalid JSON scenario")
		}
	}
	scenario := loadExample(t, "atomic")
	scenario.Operations[0].Path = "/../host"
	if _, err := Compile(scenario); err == nil {
		t.Fatal("accepted traversal")
	}
	scenario = loadExample(t, "atomic")
	scenario.Device.Blocks = 2
	if _, err := Compile(scenario); err == nil {
		t.Fatal("accepted write beyond device")
	}
	scenario = loadExample(t, "atomic")
	scenario.CrashAfter = []int{3, 3}
	if _, err := Compile(scenario); err == nil {
		t.Fatal("accepted repeated crash prefix")
	}
	scenario.CrashAfter = make([]int, MaxSteps+2)
	if _, err := Compile(scenario); err == nil {
		t.Fatal("accepted excessive typed crash prefixes")
	}
	scenario = loadExample(t, "atomic")
	scenario.Operations[1].Data = text(strings.Repeat("x", 100))
	if _, err := Compile(scenario); err == nil {
		t.Fatal("accepted an oversized typed write")
	}
	for _, input := range []string{
		`{"scenario":"test","after":0,"durable":null}`,
		`{"scenario":"test","durable":[]}`,
		`{"scenario":"test","after":0,"after":1,"durable":[]}`,
		`{"ſcenario":"test","after":0,"durable":[]}`,
	} {
		if _, err := DecodeReceipt(strings.NewReader(input)); err == nil {
			t.Fatal("accepted invalid receipt shape")
		}
	}
}

func BenchmarkExploreReplacement(b *testing.B) {
	p := compile(b, loadExample(b, "missing-file-sync"))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		report, err := p.Explore(context.Background(), 0)
		if err != nil || report.Status != "violation" {
			b.Fatalf("%+v %v", report, err)
		}
	}
}

func FuzzDecodeScenario(f *testing.F) {
	f.Add([]byte(`{"version":1,"ordering":"writeback","device":{"blocks":8,"block_bytes":4},"assert":[{"id":"a","path":"/","kind":"dir"}]}`))
	f.Add([]byte(`{"version":1,"version":2}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > 1<<14 {
			t.Skip()
		}
		scenario, err := Decode(strings.NewReader(string(body)))
		if err == nil {
			_, _ = Compile(scenario)
		}
	})
}
