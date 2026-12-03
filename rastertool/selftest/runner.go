package selftest

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"rastertool/engine"
	"rastertool/expr"
	"rastertool/naive"
	"rastertool/raster"
	"rastertool/solar"
	"rastertool/synth"
	"strings"
	"time"
)

// Run executes the full correctness suite under workDir and returns the
// printed report lines and whether everything passed.
func Run(workDir string, verbose bool) ([]string, bool) {
	_ = os.MkdirAll(workDir, 0o755)
	var lines []string
	okAll := true
	logf := func(f string, a ...any) {
		s := fmt.Sprintf(f, a...)
		lines = append(lines, s)
		if verbose {
			fmt.Println(s)
		}
	}

	// Several scene shapes and tile sizes, including tiles larger than the
	// scene and non-divisible dimensions.
	scenes := []synth.Spec{
		{Width: 64, Height: 48, TileX: 16, TileY: 16, Seed: 1, Relief: 120, CloudFrac: 0.12, Depressions: 4},
		{Width: 50, Height: 40, TileX: 32, TileY: 20, Seed: 2, Relief: 90, CloudFrac: 0.2, Depressions: 3},
		{Width: 96, Height: 72, TileX: 24, TileY: 24, Seed: 3, Relief: 160, CloudFrac: 0.08, Depressions: 6},
		{Width: 40, Height: 40, TileX: 64, TileY: 64, Seed: 4, Relief: 70, CloudFrac: 0.15, Depressions: 2},
	}

	const sunElev, sunAz, cloudHeight = 38.0, 135.0, 600.0
	date := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	const threshold = 25

	for si, spec := range scenes {
		sceneDir := filepath.Join(workDir, fmt.Sprintf("scene%d", si))
		_ = os.MkdirAll(sceneDir, 0o755)
		logf("== scene %d: %dx%d tile %dx%d seed %d ==", si,
			spec.Width, spec.Height, spec.TileX, spec.TileY, spec.Seed)

		// --- synthetic inputs ---
		demDir := filepath.Join(sceneDir, "dem")
		m, demZ, demValid, err := synth.WriteDEM(demDir, spec)
		fail(err)
		cloudDir := filepath.Join(sceneDir, "cloud")
		_, cloudMask, err := synth.WriteClouds(cloudDir, spec)
		fail(err)
		// One single-band dataset per band, so expression variables map 1:1.
		const nBands = 4
		bandDirs := make([]string, nBands)
		bandGrids := make([]*naive.Grid, nBands)
		fullBands, err := synthBands(spec, demZ, nBands)
		fail(err)
		for b := 0; b < nBands; b++ {
			bd := filepath.Join(sceneDir, fmt.Sprintf("band%d", b))
			bandDirs[b] = bd
			writeSingleBand(bd, m, fullBands[b], demValid)
			bandGrids[b] = gridFromArrays(m, fullBands[b], demValid)
		}

		demReader, err := raster.Open(demDir)
		fail(err)
		demGrid, err := naive.LoadDataset(demReader)
		fail(err)

		// ========== 1. expression (many random, nested) ==========
		rng := rand.New(rand.NewSource(spec.Seed + 1000))
		for t := 0; t < 12; t++ {
			exprText := randomExpression(rng, nBands, 3)
			root, names, err := expr.Parse(exprText)
			fail(err)
			// tiled
			inReaders := map[string]*raster.Reader{}
			inGrids := map[string]*naive.Grid{}
			for _, nm := range names {
				bi := int(nm[1] - '0')
				rd, err := raster.Open(bandDirs[bi])
				fail(err)
				inReaders[nm] = rd
				inGrids[nm] = bandGrids[bi]
			}
			outDir := filepath.Join(sceneDir, fmt.Sprintf("expr%d", t))
			w, err := raster.Create(outDir, outMeta(m, raster.Float64))
			fail(err)
			_, err = engine.RunExpression(root, inReaders, w)
			fail(err)
			tiledGrid, _, err := loadGrid(outDir)
			fail(err)
			// naive
			refGrid := naive.EvalExpression(root, inGrids)
			res := CompareGrids(tiledGrid, refGrid, true, 0)
			label := fmt.Sprintf("expr[%s]", trunc(exprText, 24))
			report(logf, &okAll, label, res, true)
		}

		// Nested hand-written expression reusing an earlier result symbol is
		// covered by the job-level test; here add a deterministic NDVI-style.
		root, _, err := expr.Parse("(b3 - b2) / (b3 + b2) + 0.5 * sqrt(abs(b1))")
		fail(err)
		inReaders := map[string]*raster.Reader{}
		inGrids := map[string]*naive.Grid{}
		for bi, nm := range []string{"b1", "b2", "b3"} {
			rd, err := raster.Open(bandDirs[bi])
			fail(err)
			inReaders[nm] = rd
			inGrids[nm] = bandGrids[bi]
		}
		outDir := filepath.Join(sceneDir, "expr_ndvi")
		w, err := raster.Create(outDir, outMeta(m, raster.Float64))
		fail(err)
		_, err = engine.RunExpression(root, inReaders, w)
		fail(err)
		tiledGrid, _, err := loadGrid(outDir)
		fail(err)
		report(logf, &okAll, "expr[ndvi-style]",
			CompareGrids(tiledGrid, naive.EvalExpression(root, inGrids), true, 0), true)

		// ========== hydrology reference ==========
		filledRef := naive.FillDepressions(demGrid)
		flowRef := naive.FlowDirections(filledRef)
		accRef := naive.Accumulate(flowRef)
		orderRef, lenRef := naive.StreamOrderAndLength(flowRef, accRef, threshold)
		slopeRef, aspectRef := naive.SlopeAspect(demGrid, math.Abs(m.PixelX), math.Abs(m.PixelY))

		// ========== 4. fill + flowdir + accumulation (tiled) ==========
		hydro, err := engine.NewTiledHydrology(demReader, sceneDir, 25)
		fail(err)
		hydro.Fill()
		hydro.FlowDirections()
		filledTile := materializeScratch(hydro.FilledStore(), m)
		flowTile := materializeScratch(hydro.FlowStore(), m)
		report(logf, &okAll, "fill", CompareGrids(filledTile, filledRef, true, 0), true)
		report(logf, &okAll, "flowdir", CompareGrids(flowTile, flowRef, true, 0), true)

		accStore, err := raster.NewScratch(sceneDir, scratchMeta(m))
		fail(err)
		fail(hydro.Accumulate(accStore, sceneDir))
		accTile := materializeScratch(accStore, m)
		report(logf, &okAll, "accumulation", CompareGrids(accTile, accRef, true, 0), true)

		// ========== 3. stream order + flow length ==========
		orderStore, err := raster.NewScratch(sceneDir, scratchMeta(m))
		fail(err)
		lengthStore, err := raster.NewScratch(sceneDir, scratchMeta(m))
		fail(err)
		fail(hydro.StreamAndLength(accStore, threshold, orderStore, lengthStore, sceneDir))
		report(logf, &okAll, "stream_order",
			CompareGrids(materializeScratch(orderStore, m), orderRef, true, 0), true)
		report(logf, &okAll, "flow_length",
			CompareGrids(materializeScratch(lengthStore, m), lenRef, true, 0), true)
		hydro.Close()

		// ========== 4b. slope/aspect ==========
		slopeStore, err := raster.NewScratch(sceneDir, scratchMeta(m))
		fail(err)
		aspectStore, err := raster.NewScratch(sceneDir, scratchMeta(m))
		fail(err)
		fail(engine.SlopeAspect(demReader, slopeStore, aspectStore))
		report(logf, &okAll, "slope",
			CompareGrids(materializeScratch(slopeStore, m), slopeRef, true, 0), true)
		report(logf, &okAll, "aspect",
			CompareGrids(materializeScratch(aspectStore, m), aspectRef, true, 0), true)

		// ========== 2. cloud + shadow ==========
		cloudReader, err := raster.Open(cloudDir)
		fail(err)
		cloudOut := filepath.Join(sceneDir, "cloudmask")
		maskM := outMeta(m, raster.UInt8)
		maskM.NoData = 255 // 0 is a real "clear" code, never NoData
		cw, err := raster.Create(cloudOut, maskM)
		fail(err)
		_, _, err = engine.CloudShadow(cloudReader, demReader, cw, sunElev, sunAz, cloudHeight)
		fail(err)
		maskTile, _, err := loadGrid(cloudOut)
		fail(err)
		cloudGrid := gridFromArrays(m, boolToFloat(cloudMask), makeBool(m.Width*m.Height, true))
		maskRef := naive.CloudShadow(cloudGrid, demGrid,
			math.Abs(m.PixelX), math.Abs(m.PixelY), sunElev, sunAz, cloudHeight)
		report(logf, &okAll, "cloud_shadow", CompareGrids(maskTile, maskRef, true, 0), true)

		// ========== 5. topographic correction ==========
		bandReader, err := raster.Open(bandDirs[0])
		fail(err)
		topoOut := filepath.Join(sceneDir, "topo")
		tw, err := raster.Create(topoOut, outMeta(m, raster.Float64))
		fail(err)
		tstats, err := engine.TopoCorrect(bandReader, slopeStore, aspectStore, tw,
			sunElev, sunAz, "c")
		fail(err)
		topoTile, _, err := loadGrid(topoOut)
		fail(err)
		topoRef, rstats := naive.TopoCorrect(bandGrids[0], slopeRef, aspectRef,
			sunElev, sunAz, "c")
		report(logf, &okAll, "topo_correct",
			CompareGrids(topoTile, topoRef, false, 1e-7), false)
		// The required observable: same-crop brightness spread must shrink and
		// correlation with illumination must weaken after correction.
		improved := tstats.StdAfter <= tstats.StdBefore+1e-9 &&
			math.Abs(tstats.SlopeCorrelationA) <= math.Abs(tstats.SlopeCorrelation)+1e-9
		reportBool(logf, &okAll, "topo_variance_shrinks",
			improved, fmt.Sprintf("std %.3g->%.3g |corr| %.3g->%.3g c=%.3g",
				tstats.StdBefore, tstats.StdAfter,
				math.Abs(tstats.SlopeCorrelation), math.Abs(tstats.SlopeCorrelationA), tstats.C))
		_ = rstats

		// ========== 6. sunshine, vs naive AND independent ray check ==========
		sunOut := filepath.Join(sceneDir, "sunshine")
		sw, err := raster.Create(sunOut, outMeta(m, raster.Float64))
		fail(err)
		const samples = 24
		_, err = engine.Sunshine(demReader, date, samples, sw)
		fail(err)
		sunTile, _, err := loadGrid(sunOut)
		fail(err)
		sunRef := naive.Sunshine(demGrid, m, date, samples)
		report(logf, &okAll, "sunshine_vs_naive",
			CompareGrids(sunTile, sunRef, true, 0), true)
		sunIndep := independentSunshine(demGrid, m, date, samples)
		report(logf, &okAll, "sunshine_ray_check",
			CompareGrids(sunTile, sunIndep, true, 0), true)

		// ========== 7. dtype truncation / overflow counts ==========
		root7, _, err := expr.Parse("b0 * 3.7 - 50")
		fail(err)
		rd0, err := raster.Open(bandDirs[0])
		fail(err)
		iout := filepath.Join(sceneDir, "int16out")
		iw, err := raster.Create(iout, outMeta(m, raster.Int16))
		fail(err)
		est, err := engine.RunExpression(root7, map[string]*raster.Reader{"b0": rd0}, iw)
		fail(err)
		ref7 := naive.EvalExpression(root7, map[string]*naive.Grid{"b0": bandGrids[0]})
		refOut := filepath.Join(sceneDir, "int16ref")
		rw, err := raster.Create(refOut, outMeta(m, raster.Int16))
		fail(err)
		truncRef, overRef, err := naive.SaveGrid(ref7, rw)
		fail(err)
		intTile, _, err := loadGrid(iout)
		fail(err)
		intRef, _, err := loadGrid(refOut)
		fail(err)
		report(logf, &okAll, "dtype_values", CompareGrids(intTile, intRef, true, 0), true)
		reportBool(logf, &okAll, "dtype_counts",
			est.Truncated == truncRef && est.Overflow == overRef,
			fmt.Sprintf("trunc %d/%d overflow %d/%d",
				est.Truncated, truncRef, est.Overflow, overRef))

		_ = cloudMask
	}

	return lines, okAll
}

// ---------- helpers ----------

func fail(err error) {
	if err != nil {
		panic(err)
	}
}

func report(logf func(string, ...any), okAll *bool, name string, r CompareResult, exact bool) {
	if r.Mismatch != 0 || r.ValidityDiff != 0 {
		*okAll = false
	}
	logf("  %s", formatResult(name, r, exact))
}

func reportBool(logf func(string, ...any), okAll *bool, name string, pass bool, detail string) {
	if !pass {
		*okAll = false
		logf("  %s %-22s %s", map[bool]string{true: "PASS", false: "FAIL"}[pass], name, detail)
		return
	}
	logf("  PASS %-22s %s", name, detail)
}

func outMeta(m raster.Meta, d raster.Dtype) raster.Meta {
	mm := m
	mm.Bands = 1
	mm.Dtype = d
	return mm
}

func scratchMeta(m raster.Meta) raster.Meta {
	mm := m
	mm.Bands = 1
	mm.Dtype = raster.Float64
	mm.NoData = -9999
	return mm
}

func materializeScratch(s *raster.ScratchStore, m raster.Meta) *naive.Grid {
	g := naive.NewGrid(m.Width, m.Height)
	for br := 0; br < m.BlocksY(); br++ {
		for bc := 0; bc < m.BlocksX(); bc++ {
			blk, err := s.ReadBlock(0, br, bc)
			fail(err)
			x0, y0, x1, y1 := m.BlockRect(br, bc)
			for r := y0; r < y1; r++ {
				for c := x0; c < x1; c++ {
					li := (r-y0)*m.TileX + (c - x0)
					gi := r*m.Width + c
					g.Data[gi] = blk.Data[li]
					g.Valid[gi] = blk.Valid[li]
				}
			}
		}
	}
	return g
}

func gridFromArrays(m raster.Meta, data []float64, valid []bool) *naive.Grid {
	g := naive.NewGrid(m.Width, m.Height)
	copy(g.Data, data)
	copy(g.Valid, valid)
	return g
}

func boolToFloat(b []bool) []float64 {
	out := make([]float64, len(b))
	for i, v := range b {
		if v {
			out[i] = 1
		}
	}
	return out
}

func makeBool(n int, v bool) []bool {
	out := make([]bool, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func trunc(s string, n int) string {
	s = strings.ReplaceAll(s, " ", "")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// synthBands mirrors synth.WriteBands but returns arrays without writing a
// multi-band dataset.
func synthBands(s synth.Spec, dem []float64, nBands int) ([][]float64, error) {
	rng := synth.PRNG(s.Seed + 7)
	bands := make([][]float64, nBands)
	for b := 0; b < nBands; b++ {
		bands[b] = make([]float64, s.Width*s.Height)
		for i := range bands[b] {
			bands[b][i] = 100 + 0.05*dem[i] + float64(b)*25 +
				10*math.Sin(float64(i)*0.013+float64(b)) + rng.Float64()*4
		}
	}
	return bands, nil
}

func writeSingleBand(dir string, m raster.Meta, data []float64, valid []bool) {
	mm := m
	mm.Bands = 1
	mm.Dtype = raster.Float64
	mm.NoData = -9999
	w, err := raster.Create(dir, mm)
	fail(err)
	for br := 0; br < mm.BlocksY(); br++ {
		for bc := 0; bc < mm.BlocksX(); bc++ {
			x0, y0, x1, y1 := mm.BlockRect(br, bc)
			blk := &raster.Block{Br: br, Bc: bc,
				Data:  make([]float64, mm.TileY*mm.TileX),
				Valid: make([]bool, mm.TileY*mm.TileX)}
			for r := y0; r < y1; r++ {
				for c := x0; c < x1; c++ {
					li := (r-y0)*mm.TileX + (c - x0)
					gi := r*mm.Width + c
					blk.Data[li] = data[gi]
					blk.Valid[li] = valid[gi]
				}
			}
			fail(w.WriteBlock(0, blk))
		}
	}
}

// randomExpression builds a nested arithmetic expression over b0..b(n-1).
func randomExpression(rng *rand.Rand, nBands, maxDepth int) string {
	var gen func(depth int) string
	gen = func(depth int) string {
		if depth <= 0 || rng.Intn(3) == 0 {
			// Always reference a band so the expression has a raster domain.
			return fmt.Sprintf("b%d", rng.Intn(nBands))
		}
		switch rng.Intn(6) {
		case 0, 1:
			op := []string{"+", "-", "*", "/"}[rng.Intn(4)]
			return "(" + gen(depth-1) + op + gen(depth-1) + ")"
		case 2:
			return "sqrt(abs(" + gen(depth-1) + "))"
		case 3:
			return "max(" + gen(depth-1) + "," + gen(depth-1) + ")"
		case 4:
			return "(" + gen(depth-1) + "-" + gen(depth-1) + ")/(" +
				gen(depth-1) + "+" + gen(depth-1) + ")"
		default:
			return "round(" + gen(depth-1) + "*2)/2"
		}
	}
	return gen(maxDepth)
}

// independentSunshine is a separately written ray-march cross-check: at each
// sample it compares the horizon angle along the sun direction against the
// solar elevation, rather than reusing the engine/naive routine.
func independentSunshine(dem *naive.Grid, m raster.Meta, date time.Time, samples int) *naive.Grid {
	px, py := math.Abs(m.PixelX), math.Abs(m.PixelY)
	out := naive.NewGrid(dem.W, dem.H)
	for r := 0; r < dem.H; r++ {
		for c := 0; c < dem.W; c++ {
			i := dem.Index(c, r)
			if !dem.Valid[i] {
				continue
			}
			_, lat := m.LonLat(c, r)
			day := solar.DayInfo(date, lat)
			if day.DaylightHours == 0 && day.SunriseHA == 0 && day.SunsetHA == 0 {
				out.Data[i], out.Valid[i] = 0, true
				continue
			}
			ang := day.HourAngles(samples)
			step := math.Abs((day.SunsetHA-day.SunriseHA)/float64(samples)) / 15
			var lit float64
			z0 := dem.Data[i]
			for _, ha := range ang {
				pos := solar.SunAtHourAngle(ha, lat, day.Declination)
				if pos.Elevation <= 0 {
					continue
				}
				az := pos.Azimuth * math.Pi / 180
				ux, uy := math.Cos(az), math.Sin(az)
				blocked := false
				d := math.Min(px, py)
				maxD := math.Hypot(float64(dem.W)*px, float64(dem.H)*py)
				for d <= maxD && !blocked {
					ic := int(math.Floor((float64(c)*px+ux*d)/px + 0.5))
					ir := int(math.Floor((float64(r)*py+uy*d)/py + 0.5))
					if ic < 0 || ir < 0 || ic >= dem.W || ir >= dem.H {
						break
					}
					j := dem.Index(ic, ir)
					if dem.Valid[j] {
						horizon := math.Atan((dem.Data[j] - z0) / d)
						if horizon >= pos.Elevation*math.Pi/180 {
							blocked = true
						}
					}
					d += math.Min(px, py)
				}
				if !blocked {
					lit += step
				}
			}
			out.Data[i], out.Valid[i] = lit, true
		}
	}
	return out
}
