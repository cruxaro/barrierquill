package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/orivstelq/barrierquill"
)

func printReport(out io.Writer, report barrierquill.Report) error {
	var body strings.Builder
	fmt.Fprintf(&body, "%s; %d crash states explored\n", strings.ToUpper(report.Status), report.States)
	for _, p := range report.Points {
		status := "complete"
		if !p.Complete {
			status = "partial"
		}
		fmt.Fprintf(&body, "step %-3d %6d states  %s\n", p.After, p.States, status)
	}
	if report.Reason != "" {
		fmt.Fprintln(&body, report.Reason)
	}
	if report.Counterexample != nil {
		fmt.Fprintln(&body, "\nFirst counterexample")
		describeRecovery(&body, *report.Counterexample)
	}
	_, err := io.WriteString(out, body.String())
	return err
}

func showRecovery(out io.Writer, recovery barrierquill.Recovery, asJSON bool) (int, error) {
	status := 0
	if len(recovery.Violations) > 0 {
		status = 1
	}
	if asJSON {
		return outputStatus(status, emit(out, recovery))
	}
	var body strings.Builder
	describeRecovery(&body, recovery)
	_, err := io.WriteString(out, body.String())
	return outputStatus(status, err)
}

func describeRecovery(body *strings.Builder, recovery barrierquill.Recovery) {
	fmt.Fprintf(body, "Crash after step %d. Durable %v. Forced %v.\n", recovery.Receipt.After,
		recovery.Receipt.Durable, recovery.Forced)
	for _, fail := range recovery.Violations {
		fmt.Fprintf(body, "Assertion %q failed at %s (expected %s, recovered %s)\n",
			fail.ID, fail.Path, fail.Expected, fail.Observed)
	}
	fmt.Fprintf(body, "\n%-26s %-6s %6s %6s  %s\n", "PATH", "KIND", "INODE", "BYTES", "HEX")
	for _, node := range recovery.Image.Nodes {
		fmt.Fprintf(body, "%-26s %-6s %6d %6d  %s\n", node.Path, node.Kind, node.ID, node.Size, preview(node.Hex))
	}
	for _, node := range recovery.Image.Orphans {
		fmt.Fprintf(body, "%-26s %-6s %6d %6d  %s\n", "(orphan)", node.Kind, node.ID, node.Size, preview(node.Hex))
	}
	if len(recovery.Image.Blocks) != 0 {
		fmt.Fprintln(body, "\nBLOCK  INODE  LOGICAL  HEX")
		for _, block := range recovery.Image.Blocks {
			fmt.Fprintf(body, "%5d %6d %8d  %s\n", block.Physical, block.Inode, block.Logical, preview(block.Hex))
		}
	}
	fmt.Fprintln(body, "\nChanges from live image")
	describeDiff(body, recovery.FromLive)
	receipt, _ := json.Marshal(recovery.Receipt)
	fmt.Fprintf(body, "\nReceipt %s\n", receipt)
}

func preview(value string) string {
	if len(value) > 64 {
		return value[:64] + "…"
	}
	return value
}

func printDiff(out io.Writer, diff barrierquill.Difference) error {
	var body strings.Builder
	describeDiff(&body, diff)
	_, err := io.WriteString(out, body.String())
	return err
}

func describeDiff(body *strings.Builder, diff barrierquill.Difference) {
	if len(diff.Paths) == 0 && len(diff.BlockIDs) == 0 && !diff.Orphans && !diff.Entries {
		fmt.Fprintln(body, "Images match.")
		return
	}
	summary := func(n *barrierquill.Node) string {
		if n == nil {
			return "missing"
		}
		if n.Kind == "file" {
			return fmt.Sprintf("file inode %d, %d bytes (%s)", n.ID, n.Size, preview(n.Hex))
		}
		return fmt.Sprintf("directory inode %d", n.ID)
	}
	for _, change := range diff.Paths {
		fmt.Fprintf(body, "%s  %s -> %s\n", change.Path, summary(change.Before), summary(change.After))
	}
	if len(diff.BlockIDs) != 0 {
		fmt.Fprintf(body, "Changed physical blocks %v\n", diff.BlockIDs)
	}
	if diff.Orphans {
		fmt.Fprintln(body, "Orphan metadata changed.")
	}
	if diff.Entries {
		fmt.Fprintln(body, "Directory entries changed.")
	}
}
