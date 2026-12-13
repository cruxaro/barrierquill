# Barrierquill

Describe a file-update sequence and ask which bytes and directory entries it
can leave after a crash. Barrierquill compiles the sequence into an in-memory
persistence model, then checks a predicate over every admitted durable event
set within a stated budget. A failure includes a receipt for its precise state.

## Inspect an atomic replacement

Use Go 1.27 or later.

Download the [v0.1.0 source archive and SHA-256 manifest](https://github.com/cruxaro/barrierquill/releases/tag/v0.1.0)
with access to the private repository. Verify the archive with
`shasum -a 256 -c SHA256SUMS` before extracting it. Run the commands below
from the extracted directory or a source checkout.

```sh
GOPROXY=off go install -trimpath ./cmd/barrierquill
barrierquill explore examples/atomic.json
barrierquill explore -json examples/missing-file-sync.json > report.json
jq .counterexample.receipt report.json > receipt.json
barrierquill replay examples/missing-file-sync.json receipt.json
```

The first case writes a temporary file, synchronizes it, renames it over the
old file, and synchronizes the parent. At every crash point the old or new
contents satisfy the configured assertion. The second case omits file sync.
The receipt reconstructs a durable rename with an empty replacement. The
directory sync acknowledged its directory edits while the data and file
length could still be lost under the declared model.

Use the event graph for dependency IDs. Compare the old and replacement states
at the same operation boundary:

```sh
barrierquill events examples/missing-file-sync.json
barrierquill diff -after 3 -right 1,2,6 examples/missing-file-sync.json
barrierquill inspect -after 3 -persist 1,2,6 examples/missing-file-sync.json
```

The inspector shows reachable names, inode IDs, byte contents, orphaned
metadata, physical blocks and changes from live execution. Add `-json` for
unabridged bytes and directory entries. All output goes to stdout. Exploration
exits 0 for a complete pass, 1 for a found violation, or 2 when a budget
stops the search before a verdict. Input errors exit 64.

## Model a sequence

A version-one scenario contains a device, initial durable entries, operations,
an optional list of crash prefixes, and assertions. The root directory always
exists. For an independently durable block/length example:

```json
{
  "version": 1,
  "ordering": "writeback",
  "device": {"blocks": 8, "block_bytes": 4},
  "initial": [{"path": "/record", "kind": "file"}],
  "operations": [{"op": "write", "path": "/record", "text": "new-data"}],
  "crash_after": [1],
  "assert": [
    {"id": "empty-or-full", "path": "/record", "kind": "file",
     "versions": [{}, {"text": "new-data"}]}
  ]
}
```

`text` stores UTF-8 bytes. `hex` accepts arbitrary bytes. Omit both to use
empty content. List parents before children in the initial image. Paths are
canonical absolute names in the virtual namespace. Components allow ASCII
letters, digits, dot, underscore and hyphen.

| Operation | Fields | Effect |
|---|---|---|
| `mkdir`, `create` | `path` | Allocate a directory or an empty file and link its name |
| `write` | `path`, optional byte `offset`, `text` or `hex` | Replace affected blocks and grow the file if needed |
| `remove` | `path` | Unlink a file or an empty directory |
| `rename` | `path`, `to` | Atomically replace a regular file name, possibly across directories |
| `fsync` | `path` | Acknowledge the file's inode, size and block writes |
| `fsync-dir` | `path` | Acknowledge direct directory edits without synchronizing descendant contents |
| `barrier` | | Force every issued persistence event |

Each assertion selects a node type of `file`, `dir` or `missing`. File
assertions may list acceptable content versions. Their default window starts
at operation 0. Use inclusive `from` and `through` to test a postcondition
only at relevant crash borders. Absent `crash_after`, exploration selects
every operation border, including the initial image. Inspection and replay
accept any valid operation prefix.

In writeback mode an extended length can reach persistent memory before some
data blocks. Missing blocks read as zero. In ordered mode a new length
requires the data written so far for that inode. Both modes allow independent
writeback of overwrites to separate existing blocks. A rename is atomic over
its source and destination entries, and synchronizing either parent forces
that event. Persisting an entry does not make an unsynchronized ancestor
path visible. [Design and persistence assumptions](docs/design.md)

## Library and verification

Use `Decode` and `Compile` to create an immutable plan. Call `Explore` with a
context and state budget. An `Inspect` selection lists additional event IDs,
with forced events included automatically. `Replay` checks the receipt's
scenario fingerprint and complete durable event set. `Compare` compares two
images. [API example and verification](docs/verification.md)

The device supports up to 256 blocks of 64 bytes each, 96 allocated inodes,
128 operations and 512 persistence events. The explorer defaults to 10,000
state visits and a three-second CLI timeout. File and block addresses are
retained for diagnosis after unlink and reused only in a new plan.
The simulator does not model a particular operating system or storage device.
