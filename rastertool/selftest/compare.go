// Package selftest runs the streaming engine against whole-scene reference
// computations on deterministic synthetic scenes, proving pixel-level
// agreement, and measures the two approaches at several scene/tile sizes.
package selftest

import (
	"fmt"
	"math"
	"os"
	"rastertool/naive"
	"rastertool/raster"
)

// loadGrid opens a dataset and materializes band 0.
func loadGrid(dir string) (*naive.Grid, raster.Meta, error) {
	rd, err := raster.Open(dir)
	if err != nil {
		return nil, raster.Meta{}, err
	}
	g, err := naive.LoadDataset(rd)
	return g, rd.Meta, err
}

// CompareResult reports a pixel comparison.
type CompareResult struct {
	Checked      int
	Mismatch     int
	MaxAbsDiff   float64
	ValidityDiff int
}

// CompareGrids checks validity masks and values. exact=true requires bitwise
// equality on float64; otherwise a tolerance is allowed.
func CompareGrids(a, b *naive.Grid, exact bool, tol float64) CompareResult {
	var res CompareResult
	if a.W != b.W || a.H != b.H {
		res.Mismatch = -1
		return res
	}
	for i := range a.Data {
		if a.Valid[i] != b.Valid[i] {
			res.ValidityDiff++
			continue
		}
		if !a.Valid[i] {
			continue
		}
		res.Checked++
		var diff float64
		if exact {
			if math.Float64bits(a.Data[i]) != math.Float64bits(b.Data[i]) {
				res.Mismatch++
				diff = math.Abs(a.Data[i] - b.Data[i])
			}
		} else {
			diff = math.Abs(a.Data[i] - b.Data[i])
			if diff > tol {
				res.Mismatch++
			}
		}
		if diff > res.MaxAbsDiff {
			res.MaxAbsDiff = diff
		}
	}
	return res
}

// mustMkdir creates a clean temp directory under base.
func mustMkdir(base, name string) string {
	dir := base + "/" + name
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		panic(err)
	}
	return dir
}

func formatResult(name string, r CompareResult, exact bool) string {
	mode := "bitwise"
	if !exact {
		mode = fmt.Sprintf("tol=%g", r.MaxAbsDiff)
	}
	if r.Mismatch == 0 && r.ValidityDiff == 0 {
		return fmt.Sprintf("PASS %-22s %s checked=%d maxDiff=%.3g", name, mode, r.Checked, r.MaxAbsDiff)
	}
	return fmt.Sprintf("FAIL %-22s %s mismatch=%d validityDiff=%d maxDiff=%.3g",
		name, mode, r.Mismatch, r.ValidityDiff, r.MaxAbsDiff)
}
