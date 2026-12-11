package barrierquill

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
)

type inode struct {
	kind  string
	size  int
	names map[string]int
}

type image struct {
	nodes  []inode
	device []string
}

func newImage(blocks int) *image {
	img := &image{nodes: make([]inode, MaxInodes+1), device: make([]string, blocks)}
	img.nodes[1] = inode{kind: "dir", names: make(map[string]int)}
	return img
}

func (img *image) clone() *image {
	out := &image{nodes: slices.Clone(img.nodes), device: slices.Clone(img.device)}
	for i, original := range img.nodes {
		if original.names != nil {
			out.nodes[i].names = make(map[string]int, len(original.names))
			for name, id := range original.names {
				out.nodes[i].names[name] = id
			}
		}
	}
	return out
}

func (img *image) resolve(name string) int {
	if name == "/" {
		return 1
	}
	id := 1
	for part := range strings.SplitSeq(name[1:], "/") {
		id = img.nodes[id].names[part]
		if id == 0 {
			return 0
		}
	}
	return id
}

type entry struct {
	dir  int
	name string
}

type slot struct {
	inode int
	index int
}

type edit struct {
	entry
	target int
}

// Event is one atomic storage action in the compiled dependency graph.
type Event struct {
	ID       int    `json:"id"`
	After    int    `json:"after"`
	Kind     string `json:"kind"`
	Detail   string `json:"detail"`
	Requires []int  `json:"requires"`
	Inode    int    `json:"inode,omitempty"`
	Block    *int   `json:"block,omitempty"`
}

type event struct {
	Event
	kind  string
	size  int
	data  string
	edits []edit
}

func (e event) apply(img *image) {
	switch e.Kind {
	case "birth":
		img.nodes[e.Inode].kind = e.kind
		if e.kind == "dir" {
			img.nodes[e.Inode].names = make(map[string]int)
		}
	case "entry", "rename":
		for _, edit := range e.edits {
			if edit.target == 0 {
				delete(img.nodes[edit.dir].names, edit.name)
			} else {
				img.nodes[edit.dir].names[edit.name] = edit.target
			}
		}
	case "block":
		img.device[*e.Block] = e.data
	case "size":
		img.nodes[e.Inode].size = e.size
	}
}

type checkpoint struct {
	end    int
	forced []bool
}

// Plan is an immutable compiled scenario. Methods can be called concurrently.
type Plan struct {
	fingerprint string
	device      Device
	initial     *image
	events      []event
	points      []int
	checks      []check
	layout      map[slot]int
	checkpoints []checkpoint
}

// Fingerprint identifies the canonical scenario bound to replay receipts.
func (p *Plan) Fingerprint() string { return p.fingerprint }

// Events returns a copy of the persistence DAG in topological order.
func (p *Plan) Events() []Event {
	out := make([]Event, len(p.events))
	for i, e := range p.events {
		out[i] = e.Event
		out[i].Requires = slices.Clone(e.Requires)
		if e.Block != nil {
			index := *e.Block
			out[i].Block = &index
		}
	}
	return out
}

type builder struct {
	plan        *Plan
	live        *image
	step        int
	ordered     bool
	nextInode   int
	nextBlock   int
	birth       [MaxInodes + 1]int
	lastSize    [MaxInodes + 1]int
	inodeEvents [MaxInodes + 1][]int
	dirEvents   [MaxInodes + 1][]int
	lastNames   map[entry]int
	lastBlocks  map[slot]int
	forced      []bool
}

// Compile validates the scenario and simulates the live execution without
// touching host paths. Errors indicate invalid operations or capacity limits.
func Compile(s Scenario) (*Plan, error) {
	points, checks, err := validate(s)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(data)
	for i := range checks {
		if checks[i].invariant.Through != nil {
			n := *checks[i].invariant.Through
			checks[i].invariant.Through = &n
		}
	}
	p := &Plan{
		fingerprint: hex.EncodeToString(hash[:]), device: s.Device, points: points, checks: checks,
		layout: make(map[slot]int),
	}
	b := builder{
		plan: p, live: newImage(s.Device.Blocks), ordered: s.Ordering == "ordered",
		nextInode: 2, lastNames: make(map[entry]int), lastBlocks: make(map[slot]int),
	}
	for i, initial := range s.Initial {
		if err := b.seed(initial); err != nil {
			return nil, fmt.Errorf("initial %d: %w", i+1, err)
		}
	}
	p.initial = b.live.clone()
	p.checkpoints = append(p.checkpoints, checkpoint{})
	for i, op := range s.Operations {
		b.step = i + 1
		if err := b.execute(op); err != nil {
			return nil, fmt.Errorf("operation %d (%s): %w", b.step, op.Op, err)
		}
		if len(p.events) > MaxEvents {
			return nil, fmt.Errorf("operation %d exceeds %d persistence events", b.step, MaxEvents)
		}
		p.checkpoints = append(p.checkpoints, checkpoint{len(p.events), slices.Clone(b.forced)})
	}
	return p, nil
}

func (b *builder) parent(name string) (entry, error) {
	if !checkPath(name) || name == "/" {
		return entry{}, fmt.Errorf("expected a non-root canonical virtual path, received %q", name)
	}
	parent := b.live.resolve(path.Dir(name))
	if parent == 0 || b.live.nodes[parent].kind != "dir" {
		return entry{}, fmt.Errorf("missing parent directory for %q", name)
	}
	return entry{parent, path.Base(name)}, nil
}

func (b *builder) allocateInode() (int, error) {
	if b.nextInode > MaxInodes {
		return 0, errors.New("inode allocation limit reached")
	}
	id := b.nextInode
	b.nextInode++
	return id, nil
}

func (b *builder) pin(key slot) (int, error) {
	if index, found := b.plan.layout[key]; found {
		return index, nil
	}
	if b.nextBlock == b.plan.device.Blocks {
		return 0, errors.New("virtual block capacity reached")
	}
	index := b.nextBlock
	b.nextBlock++
	b.plan.layout[key] = index
	return index, nil
}

func (b *builder) seed(initial Initial) error {
	location, err := b.parent(initial.Path)
	if err != nil {
		return err
	}
	if b.live.nodes[location.dir].names[location.name] != 0 ||
		(initial.Kind != "file" && initial.Kind != "dir") {
		return fmt.Errorf("duplicate node or invalid kind at %q", initial.Path)
	}
	if initial.Kind == "dir" && (initial.Text != nil || initial.Hex != nil) {
		return errors.New("directories cannot contain file bytes")
	}
	id, err := b.allocateInode()
	if err != nil {
		return err
	}
	b.live.nodes[location.dir].names[location.name] = id
	n := &b.live.nodes[id]
	n.kind = initial.Kind
	if n.kind == "dir" {
		n.names = make(map[string]int)
		return nil
	}
	text, err := initial.Data.decode(b.capacity())
	if err != nil {
		return err
	}
	n.size = len(text)
	width := b.plan.device.BlockBytes
	for i := 0; i < len(text); i += width {
		block, err := b.pin(slot{id, i / width})
		if err != nil {
			return err
		}
		body := make([]byte, width)
		copy(body, text[i:min(i+width, len(text))])
		b.live.device[block] = string(body)
	}
	return nil
}

func (b *builder) capacity() int { return b.plan.device.Blocks * b.plan.device.BlockBytes }

func (b *builder) emit(e event) int {
	slices.Sort(e.Requires)
	e.Requires = slices.Compact(e.Requires)
	for len(e.Requires) != 0 && e.Requires[0] == 0 {
		e.Requires = e.Requires[1:]
	}
	if len(e.Requires) == 0 {
		e.Requires = []int{}
	}
	e.ID, e.After = len(b.plan.events)+1, b.step
	b.plan.events = append(b.plan.events, e)
	b.forced = append(b.forced, false)
	e.apply(b.live)
	return e.ID
}

func (b *builder) writeEntries(kind, detail string, edits ...edit) int {
	e := event{Event: Event{Kind: kind, Detail: detail}, edits: edits}
	for _, edit := range edits {
		e.Requires = append(e.Requires, b.lastNames[edit.entry], b.birth[edit.dir], b.birth[edit.target])
	}
	id := b.emit(e)
	var seen int
	for _, edit := range edits {
		b.lastNames[edit.entry] = id
		if seen != edit.dir {
			b.dirEvents[edit.dir] = append(b.dirEvents[edit.dir], id)
			seen = edit.dir
		}
	}
	return id
}

func (b *builder) force(id int) {
	if id == 0 || b.forced[id-1] {
		return
	}
	b.forced[id-1] = true
	for _, dep := range b.plan.events[id-1].Requires {
		b.force(dep)
	}
}
