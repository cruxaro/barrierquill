# A virtual persistence model

Barrierquill is for developers describing a file-update protocol and checking
which old, new, empty or partially updated files it can expose after interruption.
Shalewrit owns the recovery protocol of one storage engine. Vaultsill inspects
backup objects. Barrierquill models file operations, configurable persistence
and independently stated invariants.

CrashMonkey checks bounded workloads against real filesystems. ALICE shows
that applications depend on write ordering that varies by filesystem. The
Linux fsync documentation distinguishes inode persistence from directory-entry
persistence. Barrierquill makes its assumptions explicit and holds all state
in memory. It never opens the paths contained in a scenario.
[CrashMonkey](https://www.usenix.org/conference/osdi18/presentation/mohan),
[ALICE](https://www.usenix.org/conference/osdi14/technical-sessions/presentation/pillai),
[Linux fsync](https://man7.org/linux/man-pages/man2/fsync.2.html),
[POSIX rename](https://pubs.opengroup.org/onlinepubs/9799919799/functions/rename.html)

The planner creates a dependency DAG over atomic persistence events. An inode
birth is independent of the link to it. An entry edit depends on referenced
inode births and earlier edits of the same names. File rename is a single
transaction over its source and destination entries, including cross-directory
moves. Data blocks are fixed-size atomic writes. A block version follows prior
writes to that block. File size is independently durable in writeback mode.
In ordered mode, a file extension that persists also requires the blocks
written so far for that inode. Overwriting data in an existing extent still
allows independent block writeback in either mode.

File sync forces the target inode birth, data and extent events. Directory
sync forces its inode birth and name edits touching the directory. A
cross-directory rename is one event and becomes durable as a whole if either
parent is synchronized. The global barrier forces all preceding events.
Forcing an event also forces its prerequisites. A crash may preserve any
additional dependency-closed event set. Replay applies the selected events
in creation order. Independent events touch separate metadata or block
locations and commute in the resulting image. A removed directory can remain
as an orphan whose child edits persisted independently of its own unlink.

The explorer counts durable event sets at each chosen crash boundary.
Different event sets can lead to equivalent visible files. The first failing
state includes a receipt bound to the canonical scenario hash. The user can
replay that exact state and compare it with the live image. Embedded JSON or
terminal output exposes the recovered inodes, reachable names and physical
block IDs. Unreachable inodes and their blocks remain inspectable as orphans.

The model limits scenario length, device size, inode count, pending events and
exploration. Its finite search reports exhaustion separately from a passing
invariant. A fully explored passing scenario establishes only the specified
predicates under the declared model. Device flush reliability, sector tearing,
filesystem journaling, directory rename, links, crash-time I/O errors, inode
reuse and concurrent processes are outside this version.
