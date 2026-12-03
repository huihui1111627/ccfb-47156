package selftest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"rastertool/engine"
	"rastertool/naive"
	"rastertool/raster"
	"rastertool/synth"
)

// TestEndToEndJob runs a multi-step job description through the CLI engine,
// exercising expression nesting, hydrology, topo correction, cloud shadow and
// sunshine in one pipeline, then checks outputs exist and reports are filled.
func TestEndToEndJob(t *testing.T) {
	root, err := os.MkdirTemp("", "e2e-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	spec := synth.Spec{Width: 48, Height: 40, TileX: 16, TileY: 16,
		Seed: 7, Relief: 120, CloudFrac: 0.12, Depressions: 3}
	demDir := filepath.Join(root, "dem")
	if _, _, _, err := synth.WriteDEM(demDir, spec); err != nil {
		t.Fatal(err)
	}
	cloudDir := filepath.Join(root, "cloud")
	if _, _, err := synth.WriteClouds(cloudDir, spec); err != nil {
		t.Fatal(err)
	}
	// Two band datasets.
	m, demZ, demValid, _ := synth.WriteDEM(demDir, spec)
	bands, _ := synthBands(spec, demZ, 2)
	b0 := filepath.Join(root, "b0")
	b1 := filepath.Join(root, "b1")
	writeSingleBand(b0, m, bands[0], demValid)
	writeSingleBand(b1, m, bands[1], demValid)

	job := engine.Job{
		Name:       "e2e",
		WorkDir:    filepath.Join(root, "work"),
		CacheTiles: 30,
		Datasets:   map[string]string{"dem": demDir, "cloud": cloudDir, "b0": b0, "b1": b1},
		Steps: []engine.Step{
			{Name: "ndvi", Op: "expression", Output: filepath.Join(root, "ndvi"),
				OutputType: "float32", Expression: "(b1 - b0) / (b1 + b0)",
				Inputs: map[string]string{"b1": "b1", "b0": "b0"}},
			// Nested expression reusing the first output as an input symbol.
			{Name: "ndvi_scaled", Op: "expression", Output: filepath.Join(root, "ndvi2"),
				OutputType: "int16", NoData: -32768, Expression: "x * 1000 + 10",
				Inputs: map[string]string{"x": filepath.Join(root, "ndvi")}},
			{Name: "flow", Op: "flowdir", Output: filepath.Join(root, "flow"), DEM: "dem"},
			{Name: "acc", Op: "accumulation", Output: filepath.Join(root, "acc"), DEM: "dem"},
			{Name: "streams", Op: "stream", Output: filepath.Join(root, "streams"),
				DEM: "dem", Threshold: 20},
			{Name: "aspect", Op: "slope_aspect", Output: filepath.Join(root, "aspect"), DEM: "dem"},
			{Name: "topo", Op: "topo_correct", Output: filepath.Join(root, "topo"),
				DEM: "dem", Band: "b0", SunElev: 40, SunAz: 130},
			{Name: "mask", Op: "cloud_shadow", Output: filepath.Join(root, "mask"),
				Cloud: "cloud", DEM: "dem", SunElev: 40, SunAz: 130, CloudHeight: 500},
			{Name: "sun", Op: "sunshine", Output: filepath.Join(root, "sun"),
				DEM: "dem", Date: "2026-03-20", Samples: 18},
		},
	}
	raw, _ := json.MarshalIndent(job, "", "  ")
	jobPath := filepath.Join(root, "job.json")
	if err := os.WriteFile(jobPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	reports, err := job.Run()
	if err != nil {
		t.Fatalf("job run: %v", err)
	}
	if len(reports) != len(job.Steps) {
		t.Fatalf("got %d reports, want %d", len(reports), len(job.Steps))
	}
	for _, r := range reports {
		if r.Elapsed <= 0 {
			t.Errorf("step %s has non-positive elapsed", r.Name)
		}
		t.Logf("step=%-12s op=%-14s read=%d write=%d %v",
			r.Name, r.Op, r.BlocksRead, r.BlocksWritten, r.Extra)
	}
	// Every primary output must reopen and contain at least one valid pixel.
	for _, out := range []string{"ndvi", "ndvi2", "flow", "acc", "streams",
		filepath.Join(root, "streams_length"), "aspect",
		filepath.Join(root, "aspect_slope"), "topo", "mask", "sun"} {
		dir := out
		if !filepath.IsAbs(out) {
			dir = filepath.Join(root, out)
		}
		rd, err := raster.Open(dir)
		if err != nil {
			t.Errorf("open output %s: %v", out, err)
			continue
		}
		g, err := naive.LoadDataset(rd)
		if err != nil {
			t.Errorf("load output %s: %v", out, err)
			continue
		}
		nValid := 0
		for _, v := range g.Valid {
			if v {
				nValid++
			}
		}
		if nValid == 0 {
			t.Errorf("output %s has no valid pixels", out)
		}
	}
}
