// Command harness2-jb-runner is the JobBench OpenCode launcher: stage a task
// workspace, run OpenCode in it, keep the artifacts. It is the Go port of
// harness2/benchmarks/jb_opencode_runner.py.
package main

import (
	"os"

	"github.com/HongSon04/HarnessGo/v2/internal/benchmarks/jobbench"
)

func main() {
	os.Exit(jobbench.RunJobBenchOpencode())
}
