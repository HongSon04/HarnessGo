package main

import (
	"path/filepath"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/proposer"
)

// newProposerFor builds the proposer for a benchmark adapter's proposer channel.
func newProposerFor(adapter model.BenchmarkAdapter, runsRoot string, k int, seed *int) (model.Proposer, error) {
	spec := adapter.Spec().Channels["proposer"]
	return proposer.NewProposer(
		spec,
		filepath.Join(runsRoot, "_audit", summaryNamespace(adapter, k, seed)),
		2,
		config.VertexProject(),
		config.VertexRegion(),
	)
}
