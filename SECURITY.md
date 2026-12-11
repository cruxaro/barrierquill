# Security and input handling

Scenario paths name objects inside a virtual filesystem. The library creates
no real files, runs no scenario-supplied code and uses no privileged APIs.
The CLI opens the explicitly named input files and writes to stdout or stderr.
Source files, raw disks, virtual machines, and OS crash facilities are outside
the simulator.

Input guards cap UTF-8 JSON bytes, nesting, scenario steps, device geometry,
inode allocations, persistence events and explored states. Unknown, repeated
and case-aliased JSON members are rejected. Every replay must match the
scenario fingerprint and its dependency-closed event set. The SHA-256
fingerprint binds the receipt to a decoded scenario; it does not authenticate
the report author. Terminal reports escape assertion identifiers, and file
contents are represented as hex.

Reports can expose the full contents of a supplied scenario, including
orphaned blocks. Use a synthetic reproduction when sharing reports publicly.
Report suspected security issues to the repository owner through a private
channel.
