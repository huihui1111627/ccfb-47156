// Command rastertool runs chunked raster computation jobs, the correctness
// self-test suite and the streaming-vs-whole-scene benchmark.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"rastertool/engine"
	"rastertool/selftest"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "run":
		if len(os.Args) < 3 {
			fatal("usage: rastertool run <job.json>")
		}
		runJob(os.Args[2])
	case "selftest":
		runSelfTest()
	case "bench":
		runBench()
	case "help", "-h", "--help":
		usage()
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `rastertool — chunked raster computation engine

usage:
  rastertool run <job.json>      execute a job description, print block IO
                                 and per-step timing
  rastertool selftest            correctness suite vs whole-scene reference
  rastertool bench               timing/memory comparison across sizes
`)
}

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, "error:", msg)
	os.Exit(1)
}

func runJob(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		fatal(err.Error())
	}
	var job engine.Job
	if err := json.Unmarshal(raw, &job); err != nil {
		fatal("parse job: " + err.Error())
	}
	if job.WorkDir == "" {
		job.WorkDir, _ = os.MkdirTemp("", "rastertool-work-")
	}
	fmt.Printf("job: %s\n", orDefault(job.Name, path))
	reports, err := job.Run()
	if err != nil {
		fatal(err.Error())
	}
	var totalRead, totalWritten uint64
	fmt.Println()
	fmt.Printf("%-20s %-14s %12s %12s %12s  %s\n",
		"step", "op", "readBlocks", "writeBlocks", "elapsed(s)", "details")
	for _, r := range reports {
		totalRead += r.BlocksRead
		totalWritten += r.BlocksWritten
		fmt.Printf("%-20s %-14s %12d %12d %12.4f  %s\n",
			orDefault(r.Name, "-"), r.Op, r.BlocksRead, r.BlocksWritten,
			r.Elapsed.Seconds(), formatExtra(r.Extra))
	}
	fmt.Println()
	fmt.Printf("total blocks read:    %d\n", totalRead)
	fmt.Printf("total blocks written: %d\n", totalWritten)
	fmt.Println("note: the whole-scene reference would hold the entire scene in RAM;")
	fmt.Println("run 'rastertool selftest' and 'rastertool bench' for pixel-level and timing comparisons.")
}

func runSelfTest() {
	work, err := os.MkdirTemp("", "rastertool-selftest-")
	if err != nil {
		fatal(err.Error())
	}
	if os.Getenv("SELFTEST_KEEP") == "" {
		defer os.RemoveAll(work)
	}
	lines, ok := selftest.Run(work, true)
	fmt.Println(stringsJoin(lines, "\n"))
	if ok {
		fmt.Println("\nALL SELF-TESTS PASSED")
		return
	}
	fmt.Println("\nSELF-TEST FAILURES DETECTED")
	os.Exit(1)
}

func runBench() {
	work, err := os.MkdirTemp("", "rastertool-bench-")
	if err != nil {
		fatal(err.Error())
	}
	if os.Getenv("BENCH_KEEP") == "" {
		defer os.RemoveAll(work)
	}
	rows, err := selftest.Benchmark(work)
	if err != nil {
		fatal(err.Error())
	}
	fmt.Println("streaming (tiled) vs whole-scene (naive), seconds; ratio = naive/tiled")
	fmt.Println(selftest.FormatBenchmark(rows))
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func formatExtra(extra map[string]float64) string {
	if len(extra) == 0 {
		return ""
	}
	out := ""
	for k, v := range extra {
		out += fmt.Sprintf("%s=%.4g ", k, v)
	}
	return out
}

func stringsJoin(ss []string, sep string) string {
	out := ""
	for i, s := range ss {
		if i > 0 {
			out += sep
		}
		out += s
	}
	return out
}
