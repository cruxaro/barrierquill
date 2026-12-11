# Engineering discussion

- A persisted state is represented by an event subset. Prerequisites capture
  dependencies, and selecting a sync operation forces its dependency closure.
  Replaying any admissible set in creation order gives the declared result.
- File bytes and directory names occupy different parts of the model. A
  durable rename can expose an inode whose earlier writes are still volatile.
  Making file synchronization implicitly persist its path would hide this case.
- Event IDs are stable across deterministic compilation. The scenario digest
  prevents accidentally replaying an old receipt against an edited scenario.
- The search branches on inclusion versus exclusion and prunes events whose
  prerequisites have already been excluded. Exact enumeration is exponential.
  A state cap and a deadline preserve honesty when a proof cannot finish.
- Tests use fixtures with independently derived state counts and a separate
  powerset enumerator for small graphs. Model behavior remains separate from
  empirically measured filesystem guarantees.
- Review found that typed library input could reach the fingerprint encoder
  before the planner checked data and path lengths. Shape checks now precede
  encoding. Receipt decoding also checks field presence, so a missing prefix
  cannot silently mean operation zero.
- At larger scale, symbolic bitsets, checkpoint sharing and reachability
  reduction could improve time and memory. Physical validation would need a
  separate harness with an instrumented target and a defined power-loss model.
