package engine

import (
	"math"
	"rastertool/raster"
)

// TopoStats summarizes the effect of topographic normalization.
type TopoStats struct {
	ValidPixels       uint64
	MeanBefore        float64
	StdBefore         float64
	MeanAfter         float64
	StdAfter          float64
	SlopeCorrelation  float64 // corr(band, cosi) before correction
	SlopeCorrelationA float64 // corr(corrected, cosi) after correction
	C                 float64 // fitted C-correction parameter
}

// TopoCorrect applies C-correction (Teillet et al. 1982):
//
//	Lh = L * (cos(z) + c) / (cosi + c),  c = a/b from L = a + b*cosi
//
// fitted over all valid pixels. Method "cosine" instead uses
// Lh = L*cos(z)/cosi. cosi is the local solar-incidence cosine from
// slope/aspect and the given sun elevation/azimuth.
//
// Two streaming passes keep the whole scene out of memory: per-tile sums for
// the regression, then per-tile correction with before/after moments.
func TopoCorrect(bandReader *raster.Reader, slopeStore, aspectStore *raster.ScratchStore,
	out *raster.Writer, sunElev, sunAz float64, method string) (TopoStats, error) {
	m := bandReader.Meta
	bandCache := raster.NewCache(bandReader, 16)
	slopeCache := raster.NewCache(slopeStore, 16)
	aspectCache := raster.NewCache(aspectStore, 16)
	az := sunAz * math.Pi / 180
	cosZen := math.Cos((90 - sunElev) * math.Pi / 180)

	// Pass 1: regression and before-moments.
	var n, sL, sC, sLL, sCC, sLC float64
	forEachTile(m, func(br, bc int, x0, y0, x1, y1 int) {
		bw := raster.NewWindow(bandCache, 0, x0, y0, m.TileX, m.TileY)
		sw := raster.NewWindow(slopeCache, 0, x0, y0, m.TileX, m.TileY)
		aw := raster.NewWindow(aspectCache, 0, x0, y0, m.TileX, m.TileY)
		for r := y0; r < y1; r++ {
			for c := x0; c < x1; c++ {
				ly, lx := r-y0, c-x0
				L, ok1 := bw.At(lx, ly)
				sl, ok2 := sw.At(lx, ly)
				asp, ok3 := aw.At(lx, ly)
				if !ok1 || !ok2 || !ok3 {
					continue
				}
				cosi := incidenceCosine(sl, asp, sunElev, az)
				n++
				sL += L
				sC += cosi
				sLL += L * L
				sCC += cosi * cosi
				sLC += L * cosi
			}
		}
	})

	c := 0.0
	if n > 0 && method != "cosine" {
		meanL, meanC := sL/n, sC/n
		covLC := sLC/n - meanL*meanC
		varCC := sCC/n - meanC*meanC
		if varCC > 0 {
			b := covLC / varCC
			a := meanL - b*meanC
			if b != 0 {
				c = a / b
			}
		}
	}
	if c < 0 {
		c = 0
	}

	// Pass 2: correction + after-moments.
	var st TopoStats
	var sA, sAA, sAC float64
	forEachTile(m, func(br, bc int, x0, y0, x1, y1 int) {
		bw := raster.NewWindow(bandCache, 0, x0, y0, m.TileX, m.TileY)
		sw := raster.NewWindow(slopeCache, 0, x0, y0, m.TileX, m.TileY)
		aw := raster.NewWindow(aspectCache, 0, x0, y0, m.TileX, m.TileY)
		blk := &raster.Block{Br: br, Bc: bc,
			Data:  make([]float64, m.TileY*m.TileX),
			Valid: make([]bool, m.TileY*m.TileX)}
		for r := y0; r < y1; r++ {
			for c0 := x0; c0 < x1; c0++ {
				ly, lx := r-y0, c0-x0
				L, ok1 := bw.At(lx, ly)
				sl, ok2 := sw.At(lx, ly)
				asp, ok3 := aw.At(lx, ly)
				li := ly*m.TileX + lx
				if !ok1 || !ok2 || !ok3 {
					continue
				}
				cosi := incidenceCosine(sl, asp, sunElev, az)
				var corr float64
				if method == "cosine" {
					den := math.Max(cosi, 1e-6)
					corr = L * cosZen / den
				} else {
					den := math.Max(cosi+c, 1e-6)
					corr = L * (cosZen + c) / den
				}
				blk.Data[li], blk.Valid[li] = corr, true
				st.ValidPixels++
				sA += corr
				sAA += corr * corr
				sAC += corr * cosi
			}
		}
		if err := out.WriteBlock(0, blk); err != nil {
			st = buildStats(n, sL, sLL, sC, sCC, sLC, sA, sAA, sAC, c)
			_ = err
			return
		}
	})
	st = buildStats(n, sL, sLL, sC, sCC, sLC, sA, sAA, sAC, c)
	return st, nil
}

func buildStats(n, sL, sLL, sC, sCC, sLC, sA, sAA, sAC, c float64) TopoStats {
	var st TopoStats
	if n <= 0 {
		return st
	}
	st.ValidPixels = uint64(n)
	mL, _, mA := sL/n, sC/n, sA/n
	st.MeanBefore, st.MeanAfter = mL, mA
	st.StdBefore = math.Sqrt(math.Max(0, sLL/n-mL*mL))
	st.StdAfter = math.Sqrt(math.Max(0, sAA/n-mA*mA))
	st.SlopeCorrelation = pearson(n, sL, sC, sLC, sLL, sCC)
	st.SlopeCorrelationA = pearson(n, sA, sC, sAC, sAA, sCC)
	st.C = c
	return st
}

func pearson(n, sx, sy, sxy, sxx, syy float64) float64 {
	mx, my := sx/n, sy/n
	cov := sxy/n - mx*my
	vx := sxx/n - mx*mx
	vy := syy/n - my*my
	if vx <= 0 || vy <= 0 {
		return 0
	}
	return cov / math.Sqrt(vx*vy)
}

// incidenceCosine: cosi = cos(slope)cos(zen) + sin(slope)sin(zen)cos(az-aspect).
func incidenceCosine(slopeDeg, aspectDeg, sunElev, sunAzRad float64) float64 {
	return IncidenceCosinePub(slopeDeg, aspectDeg, sunElev, sunAzRad*180/math.Pi)
}

// IncidenceCosinePub takes azimuth in degrees and is shared with the
// reference implementation.
func IncidenceCosinePub(slopeDeg, aspectDeg, sunElev, sunAzDeg float64) float64 {
	slope := slopeDeg * math.Pi / 180
	asp := aspectDeg * math.Pi / 180
	zen := (90 - sunElev) * math.Pi / 180
	az := sunAzDeg * math.Pi / 180
	cosi := math.Cos(slope)*math.Cos(zen) +
		math.Sin(slope)*math.Sin(zen)*math.Cos(az-asp)
	return math.Max(-1, math.Min(1, cosi))
}

func forEachTile(m raster.Meta, f func(br, bc, x0, y0, x1, y1 int)) {
	for br := 0; br < m.BlocksY(); br++ {
		for bc := 0; bc < m.BlocksX(); bc++ {
			x0, y0, x1, y1 := m.BlockRect(br, bc)
			f(br, bc, x0, y0, x1, y1)
		}
	}
}
