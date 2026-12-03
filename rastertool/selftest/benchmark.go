package selftest

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"rastertool/engine"
	"rastertool/expr"
	"rastertool/naive"
	"rastertool/raster"
	"rastertool/synth"
	"runtime"
	"sort"
	"time"
)

// BenchRow is one measured configuration.
type BenchRow struct {
	Width, Height int
	TileX, TileY  int
	Pixels        int
	Tiles         int
	// timings in seconds
	NaiveFill, TiledFill float64
	NaiveFlow, TiledFlow float64
	NaiveAcc, TiledAcc   float64
	NaiveExpr, TiledExpr float64
	PeakNaiveMB          float64
	PeakTiledMB          float64
}

// Benchmark measures the streaming engine against the whole-scene reference
// over a grid of scene and tile sizes. Work is materialized on disk so the
// streamed path truly pages tiles rather than touching arrays.
func Benchmark(workDir string) ([]BenchRow, error) {
	_ = os.MkdirAll(workDir, 0o755)
	sizes := [][2]int{
		{128, 128},
		{256, 256},
		{512, 512},
	}
	tiles := []int{16, 32, 64}
	var rows []BenchRow
	for _, sz := range sizes {
		for _, t := range tiles {
			if t > sz[0] {
				continue
			}
			row, err := measureOne(workDir, sz[0], sz[1], t)
			if err != nil {
				return nil, err
			}
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func measureOne(workDir string, w, h, tile int) (BenchRow, error) {
	dir, err := os.MkdirTemp(workDir, "bench-")
	if err != nil {
		return BenchRow{}, err
	}
	// keep benchmark datasets for inspection only if BENCH_KEEP set
	if os.Getenv("BENCH_KEEP") == "" {
		defer os.RemoveAll(dir)
	}
	spec := synth.Spec{
		Width: w, Height: h, TileX: tile, TileY: tile,
		Seed: 42, Relief: 150, CloudFrac: 0.1, Depressions: 5,
	}
	demDir := filepath.Join(dir, "dem")
	m, demZ, demValid, err := synth.WriteDEM(demDir, spec)
	if err != nil {
		return BenchRow{}, err
	}
	row := BenchRow{Width: w, Height: h, TileX: tile, TileY: tile,
		Pixels: w * h, Tiles: m.TotalBlocks()}

	// ---------- naive (whole scene in memory) ----------
	runtime.GC()
	naiveBase := memMB()
	t0 := time.Now()
	demReader, _ := raster.Open(demDir)
	demGrid, err := naive.LoadDataset(demReader)
	if err != nil {
		return row, err
	}
	filledRef := naive.FillDepressions(demGrid)
	row.NaiveFill = time.Since(t0).Seconds()

	t0 = time.Now()
	flowRef := naive.FlowDirections(filledRef)
	row.NaiveFlow = time.Since(t0).Seconds()

	t0 = time.Now()
	accRef := naive.Accumulate(flowRef)
	row.NaiveAcc = time.Since(t0).Seconds()
	row.PeakNaiveMB = memMB() - naiveBase

	// naive expression
	bands, err := synthBands(spec, demZ, 2)
	if err != nil {
		return row, err
	}
	g0 := gridFromArrays(m, bands[0], demValid)
	g1 := gridFromArrays(m, bands[1], demValid)
	t0 = time.Now()
	for k := 0; k < 3; k++ {
		_ = naiveExprOnce(g0, g1)
	}
	row.NaiveExpr = time.Since(t0).Seconds() / 3

	// ---------- tiled (streaming) ----------
	runtime.GC()
	tiledBase := memMB()
	hydro, err := engine.NewTiledHydrology(demReader, dir, 64)
	if err != nil {
		return row, err
	}
	t0 = time.Now()
	hydro.Fill()
	row.TiledFill = time.Since(t0).Seconds()

	t0 = time.Now()
	hydro.FlowDirections()
	row.TiledFlow = time.Since(t0).Seconds()

	accStore, err := raster.NewScratch(dir, scratchMeta(m))
	if err != nil {
		return row, err
	}
	t0 = time.Now()
	if err := hydro.Accumulate(accStore, dir); err != nil {
		return row, err
	}
	row.TiledAcc = time.Since(t0).Seconds()
	hydro.Close()
	row.PeakTiledMB = memMB() - tiledBase

	// tiled expression: write two single-band datasets first.
	b0dir := filepath.Join(dir, "b0")
	b1dir := filepath.Join(dir, "b1")
	writeSingleBand(b0dir, m, bands[0], demValid)
	writeSingleBand(b1dir, m, bands[1], demValid)
	rd0, _ := raster.Open(b0dir)
	rd1, _ := raster.Open(b1dir)
	root, _, err := parseBenchExpr()
	if err != nil {
		return row, err
	}
	t0 = time.Now()
	for k := 0; k < 3; k++ {
		od := filepath.Join(dir, fmt.Sprintf("exprout%d", k))
		ow, err := raster.Create(od, outMeta(m, raster.Float64))
		if err != nil {
			return row, err
		}
		if _, err := engine.RunExpression(root,
			map[string]*raster.Reader{"b0": rd0, "b1": rd1}, ow); err != nil {
			return row, err
		}
	}
	row.TiledExpr = time.Since(t0).Seconds() / 3

	// sanity: tiled accumulation must equal naive even at bench sizes
	accTile := materializeScratch(accStore, m)
	if r := CompareGrids(accTile, accRef, true, 0); r.Mismatch != 0 || r.ValidityDiff != 0 {
		return row, fmt.Errorf("benchmark size %dx%d tile %d: accumulation mismatch %+v",
			w, h, tile, r)
	}
	return row, nil
}

func parseBenchExpr() (expr.Node, []string, error) {
	return expr.Parse("(b0 - b1) / (b0 + b1) + 0.25 * sqrt(abs(b0))")
}

func naiveExprOnce(g0, g1 *naive.Grid) *naive.Grid {
	root, _, err := parseBenchExpr()
	if err != nil {
		panic(err)
	}
	return naive.EvalExpression(root, map[string]*naive.Grid{"b0": g0, "b1": g1})
}

func memMB() float64 {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return float64(ms.HeapAlloc) / (1024 * 1024)
}

// FormatBenchmark renders the rows as aligned text including speed ratios.
func FormatBenchmark(rows []BenchRow) string {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Pixels != rows[j].Pixels {
			return rows[i].Pixels < rows[j].Pixels
		}
		return rows[i].TileX < rows[j].TileX
	})
	var b []byte
	head := fmt.Sprintf("%-12s %-8s %8s | %10s %10s %8s | %10s %10s %8s | %9s %9s\n",
		"scene", "tile", "tiles", "naiveFill", "tiledFill", "ratio",
		"naiveAcc", "tiledAcc", "ratio", "naiveMB", "tiledMB")
	b = append(b, head...)
	b = append(b, dashLine()...)
	for _, r := range rows {
		scene := fmt.Sprintf("%dx%d", r.Width, r.Height)
		tile := fmt.Sprintf("%dx%d", r.TileX, r.TileY)
		b = append(b, fmt.Sprintf(
			"%-12s %-8s %8d | %10.4f %10.4f %7.2fx | %10.4f %10.4f %7.2fx | %9.1f %9.1f\n",
			scene, tile, r.Tiles,
			r.NaiveFill, r.TiledFill, safeRatio(r.NaiveFill, r.TiledFill),
			r.NaiveAcc, r.TiledAcc, safeRatio(r.NaiveAcc, r.TiledAcc),
			r.PeakNaiveMB, math.Max(0, r.PeakTiledMB))...)
	}
	b = append(b, '\n')
	b = append(b, fmt.Sprintf("%-12s %-8s %8s | %10s %10s %8s | %10s %10s %8s\n",
		"scene", "tile", "tiles", "naiveExpr", "tiledExpr", "ratio",
		"naiveFlow", "tiledFlow", "ratio")...)
	b = append(b, dashLine()...)
	for _, r := range rows {
		scene := fmt.Sprintf("%dx%d", r.Width, r.Height)
		tile := fmt.Sprintf("%dx%d", r.TileX, r.TileY)
		b = append(b, fmt.Sprintf(
			"%-12s %-8s %8d | %10.4f %10.4f %7.2fx | %10.4f %10.4f %7.2fx\n",
			scene, tile, r.Tiles,
			r.NaiveExpr, r.TiledExpr, safeRatio(r.NaiveExpr, r.TiledExpr),
			r.NaiveFlow, r.TiledFlow, safeRatio(r.NaiveFlow, r.TiledFlow))...)
	}
	b = append(b, '\n')
	b = append(b, []byte(
		"notes:\n"+
			"  * ratio <1 means the whole-scene (naive) path is faster on this small in-RAM scene;\n"+
			"    naive pays no disk/cache cost because everything fits in memory here.\n"+
			"  * naive heap grows with W*H and would not fit at county scale (several GB/scene);\n"+
			"    the tiled path's resident set stays bounded by the cache/pager window regardless\n"+
			"    of scene size, so it is the one that completes on a real scene at all.\n"+
			"  * larger tiles close most of the speed gap while remaining streaming; choose the\n"+
			"    biggest tile that keeps the cache window inside available RAM.\n")...)
	return string(b)
}

func safeRatio(a, b float64) float64 {
	if b <= 0 {
		return 0
	}
	return a / b
}

func dashLine() []byte {
	return []byte("-------------------------------------------------------------------------------------------------\n")
}
