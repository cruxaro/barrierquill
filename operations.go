package barrierquill

import (
	"errors"
	"fmt"
)

func (b *builder) execute(op Operation) error {
	if op.Op != "write" && (op.Offset != 0 || op.Text != nil || op.Hex != nil) {
		return errors.New("offset and data are only valid for write")
	}
	if op.Op != "rename" && op.To != "" {
		return errors.New("to is only valid for rename")
	}
	if op.Op == "barrier" {
		if op.Path != "" {
			return errors.New("barrier takes no path")
		}
		for id := range b.plan.events {
			b.force(id + 1)
		}
		return nil
	}
	if !checkPath(op.Path) {
		return fmt.Errorf("invalid virtual path %q", op.Path)
	}
	switch op.Op {
	case "mkdir":
		return b.create(op.Path, "dir")
	case "create":
		return b.create(op.Path, "file")
	case "write":
		return b.write(op)
	case "remove":
		return b.remove(op.Path)
	case "rename":
		return b.rename(op.Path, op.To)
	case "fsync", "fsync-dir":
		id := b.live.resolve(op.Path)
		kind := "file"
		if op.Op == "fsync-dir" {
			kind = "dir"
		}
		if id == 0 || b.live.nodes[id].kind != kind {
			return fmt.Errorf("%s requires a live %s", op.Op, kind)
		}
		b.force(b.birth[id])
		events := b.inodeEvents[id]
		if kind == "dir" {
			events = b.dirEvents[id]
		}
		for _, dirty := range events {
			b.force(dirty)
		}
		return nil
	default:
		return fmt.Errorf("unknown operation %q", op.Op)
	}
}

func (b *builder) create(name, kind string) error {
	e, err := b.parent(name)
	if err != nil {
		return err
	}
	if b.live.nodes[e.dir].names[e.name] != 0 {
		return fmt.Errorf("%q already exists", name)
	}
	id, err := b.allocateInode()
	if err != nil {
		return err
	}
	b.birth[id] = b.emit(event{Event: Event{Kind: "birth", Detail: "allocate " + name, Inode: id}, kind: kind})
	b.writeEntries("entry", "link "+name, edit{e, id})
	return nil
}

func (b *builder) write(op Operation) error {
	id := b.live.resolve(op.Path)
	if id == 0 || b.live.nodes[id].kind != "file" {
		return errors.New("write requires a live file")
	}
	data, err := op.Data.decode(b.capacity())
	if err != nil {
		return err
	}
	if op.Offset < 0 || op.Offset > b.capacity() || len(data) > b.capacity()-op.Offset {
		return errors.New("write extent exceeds the virtual device limit")
	}
	if len(data) == 0 {
		return nil
	}
	width := b.plan.device.BlockBytes
	end := op.Offset + len(data)
	for start := op.Offset; start < end; {
		logical := start / width
		off := start % width
		count := min(width-off, end-start)
		key := slot{id, logical}
		physical, err := b.pin(key)
		if err != nil {
			return err
		}
		body := make([]byte, width)
		copy(body, b.live.device[physical])
		copy(body[off:off+count], data[start-op.Offset:start-op.Offset+count])
		updated := b.emit(event{
			Event: Event{Kind: "block", Detail: fmt.Sprintf("%s block %d", op.Path, logical),
				Inode: id, Block: &physical, Requires: []int{b.birth[id], b.lastBlocks[key]}},
			data: string(body),
		})
		b.lastBlocks[key] = updated
		b.inodeEvents[id] = append(b.inodeEvents[id], updated)
		start += count
	}
	if end > b.live.nodes[id].size {
		deps := []int{b.birth[id], b.lastSize[id]}
		if b.ordered {
			for block, update := range b.lastBlocks {
				if block.inode == id {
					deps = append(deps, update)
				}
			}
		}
		size := b.emit(event{
			Event: Event{Kind: "size", Detail: fmt.Sprintf("%s length %d", op.Path, end),
				Inode: id, Requires: deps},
			size: end,
		})
		b.lastSize[id] = size
		b.inodeEvents[id] = append(b.inodeEvents[id], size)
	}
	return nil
}

func (b *builder) remove(name string) error {
	e, err := b.parent(name)
	if err != nil {
		return err
	}
	id := b.live.nodes[e.dir].names[e.name]
	if id == 0 {
		return errors.New("remove requires an existing entry")
	}
	if len(b.live.nodes[id].names) != 0 {
		return errors.New("remove requires an empty directory")
	}
	b.writeEntries("entry", "unlink "+name, edit{e, 0})
	return nil
}

func (b *builder) rename(from, to string) error {
	source, err := b.parent(from)
	if err != nil {
		return err
	}
	target, err := b.parent(to)
	if err != nil {
		return err
	}
	id := b.live.nodes[source.dir].names[source.name]
	if id == 0 || b.live.nodes[id].kind != "file" {
		return errors.New("rename source must be a live file")
	}
	if existing := b.live.nodes[target.dir].names[target.name]; existing != 0 && b.live.nodes[existing].kind == "dir" {
		return errors.New("rename cannot replace a directory")
	}
	if source != target {
		b.writeEntries("rename", from+" -> "+to, edit{source, 0}, edit{target, id})
	}
	return nil
}
