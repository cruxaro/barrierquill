# Verification and measurements

```sh
GOPROXY=off go test -p=1 -parallel=1 ./...
GOPROXY=off go vet -p=1 ./...
GOMAXPROCS=1 GOPROXY=off go test -p=1 -run '^$' -fuzz FuzzDecodeScenario -fuzztime 2s .
GOMAXPROCS=1 GOPROXY=off go test -p=1 -run '^$' -bench BenchmarkExploreReplacement -benchtime=10x -count=5 .
```

The benchmark compiles one fixed missing-file-sync fixture outside the timed
section. Each measurement explores all 33 crash states over two operation
prefixes. Run five samples of ten repetitions and record the Go version,
operating system and CPU. The process has no explicit warmup. Wall time and Go
bytes allocated measure the simulator. They do not measure a host filesystem's
fsync latency or device throughput.

The small-case oracle enumerates the complete set of selections and then
rejects missing prerequisites and acknowledged writes. Concrete fixtures
independently specify allowed bytes and expected counts for block reorder,
ordered growth, atomic rename, unlink, and directories whose parents remain
unsynchronized.

## Go API

```go
scenario, err := barrierquill.Decode(input)
if err != nil {
    return err
}
plan, err := barrierquill.Compile(scenario)
if err != nil {
    return err
}
report, err := plan.Explore(ctx, 10000)
if err != nil {
    return err
}
if report.Counterexample != nil {
    recovered, err := plan.Replay(report.Counterexample.Receipt)
    if err != nil {
        return err
    }
    fmt.Println(recovered.Violations)
}
```
