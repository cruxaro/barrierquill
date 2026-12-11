package barrierquill

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Block describes a persisted physical write, including bytes beyond EOF.
type Block struct {
	Physical int    `json:"physical"`
	Inode    int    `json:"inode"`
	Logical  int    `json:"logical"`
	Hex      string `json:"hex"`
}

// Node describes one recovered inode. An empty Path denotes an orphan.
type Node struct {
	Path string `json:"path,omitempty"`
	ID   int    `json:"inode"`
	Kind string `json:"kind"`
	Size int    `json:"size"`
	Hex  string `json:"hex"`
}

// Link records one persisted directory entry, reachable or orphaned.
type Link struct {
	Directory int    `json:"directory"`
	Name      string `json:"name"`
	Target    int    `json:"target"`
}

// Image combines the recovered namespace, orphan inodes and physical device.
type Image struct {
	Nodes   []Node  `json:"nodes"`
	Orphans []Node  `json:"orphans"`
	Blocks  []Block `json:"blocks"`
	Entries []Link  `json:"entries"`
}

// Change reports a changed path, with nil for an absent side.
type Change struct {
	Path   string `json:"path"`
	Before *Node  `json:"before"`
	After  *Node  `json:"after"`
}

// Difference compares recovered images, including changes outside live paths.
type Difference struct {
	Paths    []Change `json:"paths"`
	BlockIDs []int    `json:"block_ids"`
	Orphans  bool     `json:"orphans_changed"`
	Entries  bool     `json:"entries_changed"`
}

// Compare returns differences from before to after in stable order.
func Compare(before, after Image) Difference {
	result := Difference{
		Paths: []Change{}, BlockIDs: []int{},
		Orphans: !slices.Equal(before.Orphans, after.Orphans),
		Entries: !slices.Equal(before.Entries, after.Entries),
	}
	old := make(map[string]Node, len(before.Nodes))
	for _, node := range before.Nodes {
		old[node.Path] = node
	}
	for _, current := range after.Nodes {
		if previous, ok := old[current.Path]; !ok {
			result.Paths = append(result.Paths, Change{Path: current.Path, After: &current})
		} else if previous != current {
			result.Paths = append(result.Paths, Change{current.Path, &previous, &current})
		}
		delete(old, current.Path)
	}
	for name, node := range old {
		result.Paths = append(result.Paths, Change{Path: name, Before: &node})
	}
	slices.SortFunc(result.Paths, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	left := make(map[int]Block, len(before.Blocks))
	for _, block := range before.Blocks {
		left[block.Physical] = block
	}
	for _, block := range after.Blocks {
		if left[block.Physical] != block {
			result.BlockIDs = append(result.BlockIDs, block.Physical)
		}
		delete(left, block.Physical)
	}
	for id := range left {
		result.BlockIDs = append(result.BlockIDs, id)
	}
	slices.Sort(result.BlockIDs)
	return result
}

func (p *Plan) contents(img *image, id int) string {
	size := img.nodes[id].size
	out := make([]byte, size)
	width := p.device.BlockBytes
	for offset := 0; offset < size; offset += width {
		if block, ok := p.layout[slot{id, offset / width}]; ok {
			copy(out[offset:min(offset+width, size)], img.device[block])
		}
	}
	return string(out)
}

func (p *Plan) describe(img *image, id int, name string) Node {
	n := img.nodes[id]
	return Node{Path: name, ID: id, Kind: n.kind, Size: n.size,
		Hex: hex.EncodeToString([]byte(p.contents(img, id)))}
}

func (p *Plan) snapshot(img *image) Image {
	state := Image{Nodes: []Node{}, Orphans: []Node{}, Blocks: []Block{}, Entries: []Link{}}
	var reachable [MaxInodes + 1]bool
	var visit func(int, string)
	visit = func(id int, name string) {
		reachable[id] = true
		state.Nodes = append(state.Nodes, p.describe(img, id, name))
		if name != "/" {
			name += "/"
		}
		for component, child := range img.nodes[id].names {
			visit(child, name+component)
		}
	}
	visit(1, "/")
	slices.SortFunc(state.Nodes, func(a, b Node) int { return strings.Compare(a.Path, b.Path) })
	for id, n := range img.nodes {
		if n.kind != "" && !reachable[id] {
			state.Orphans = append(state.Orphans, p.describe(img, id, ""))
		}
		for name, child := range n.names {
			state.Entries = append(state.Entries, Link{id, name, child})
		}
	}
	slices.SortFunc(state.Entries, func(a, b Link) int {
		if a.Directory != b.Directory {
			return a.Directory - b.Directory
		}
		return strings.Compare(a.Name, b.Name)
	})
	for logical, block := range p.layout {
		if data := img.device[block]; data != "" {
			state.Blocks = append(state.Blocks, Block{block, logical.inode, logical.index, hex.EncodeToString([]byte(data))})
		}
	}
	slices.SortFunc(state.Blocks, func(a, b Block) int { return a.Physical - b.Physical })
	return state
}

// Violation names the predicate and observed recovered file state.
type Violation struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Expected string `json:"expected_kind"`
	Observed string `json:"observed_kind"`
	Hex      string `json:"observed_hex"`
}

func (p *Plan) violations(after int, img *image) []Violation {
	out := []Violation{}
	for _, check := range p.checks {
		a := check.invariant
		if after < a.From || (a.Through != nil && after > *a.Through) {
			continue
		}
		kind, contents := "missing", ""
		if id := img.resolve(a.Path); id != 0 {
			kind = img.nodes[id].kind
			if kind == "file" && (kind != a.Kind || len(check.versions) != 0) {
				contents = p.contents(img, id)
			}
		}
		if kind != a.Kind || (len(check.versions) != 0 && !slices.Contains(check.versions, contents)) {
			out = append(out, Violation{a.ID, a.Path, a.Kind, kind, hex.EncodeToString([]byte(contents))})
		}
	}
	return out
}

// Receipt names every durable event at one crash prefix.
type Receipt struct {
	Scenario string `json:"scenario"`
	After    int    `json:"after"`
	Durable  []int  `json:"durable"`
}

// DecodeReceipt reads one bounded receipt for Replay.
func DecodeReceipt(r io.Reader) (Receipt, error) {
	var input struct {
		Scenario string `json:"scenario"`
		After    *int   `json:"after"`
		Durable  []int  `json:"durable"`
	}
	if err := decodeJSON(r, 8192, &input); err != nil {
		return Receipt{}, err
	}
	if input.After == nil || input.Durable == nil || len(input.Durable) > MaxEvents {
		return Receipt{}, errors.New("receipt requires an after prefix and an array of at most 512 durable events")
	}
	return Receipt{input.Scenario, *input.After, input.Durable}, nil
}

// Recovery includes exact persistence evidence and the difference from live execution.
type Recovery struct {
	Receipt    Receipt     `json:"receipt"`
	Forced     []int       `json:"forced"`
	Image      Image       `json:"image"`
	FromLive   Difference  `json:"from_live"`
	Violations []Violation `json:"violations"`
}

func (p *Plan) materialize(selected []bool) *image {
	img := p.initial.clone()
	for i, durable := range selected {
		if durable {
			p.events[i].apply(img)
		}
	}
	return img
}

func eventIDs(selected []bool) []int {
	ids := []int{}
	for i, durable := range selected {
		if durable {
			ids = append(ids, i+1)
		}
	}
	return ids
}

func (p *Plan) recovery(after int, chosen []bool, img *image, violations []Violation) Recovery {
	crash := p.snapshot(img)
	all := make([]bool, len(chosen))
	for i := range all {
		all[i] = true
	}
	live := p.snapshot(p.materialize(all))
	return Recovery{
		Receipt: Receipt{p.fingerprint, after, eventIDs(chosen)}, Forced: eventIDs(p.checkpoints[after].forced),
		Image: crash, FromLive: Compare(live, crash), Violations: violations,
	}
}

func (p *Plan) selectEvents(after int, additional []int) ([]bool, error) {
	if after < 0 || after >= len(p.checkpoints) {
		return nil, errors.New("crash prefix is out of range")
	}
	point := p.checkpoints[after]
	if len(additional) > point.end {
		return nil, errors.New("event count exceeds this prefix")
	}
	selected := slices.Clone(point.forced)
	seen := make(map[int]bool, len(additional))
	for _, id := range additional {
		if id < 1 || id > point.end || seen[id] {
			return nil, fmt.Errorf("invalid or repeated event ID %d for step %d", id, after)
		}
		seen[id], selected[id-1] = true, true
	}
	for i, durable := range selected {
		if durable {
			for _, dep := range p.events[i].Requires {
				if !selected[dep-1] {
					return nil, fmt.Errorf("event %d requires omitted event %d", i+1, dep)
				}
			}
		}
	}
	return selected, nil
}

// Inspect inserts acknowledged events automatically and selects additional
// events by ID. The supplied set must already include all other dependencies.
func (p *Plan) Inspect(after int, additional []int) (Recovery, error) {
	selection, err := p.selectEvents(after, additional)
	if err != nil {
		return Recovery{}, err
	}
	img := p.materialize(selection)
	return p.recovery(after, selection, img, p.violations(after, img)), nil
}

// Replay checks the scenario fingerprint and the complete durable set before
// reconstructing the state.
func (p *Plan) Replay(receipt Receipt) (Recovery, error) {
	if receipt.Scenario != p.fingerprint {
		return Recovery{}, errors.New("receipt fingerprint does not match this scenario")
	}
	recovered, err := p.Inspect(receipt.After, receipt.Durable)
	if err != nil {
		return Recovery{}, err
	}
	if !slices.Equal(receipt.Durable, recovered.Receipt.Durable) {
		return Recovery{}, errors.New("receipt must list every durable event in increasing order")
	}
	return recovered, nil
}
