package naive

import (
	"math"
	"rastertool/engine"
)

// SlopeAspect mirrors the engine's Horn computation on full grids.
func SlopeAspect(dem *Grid, px, py float64) (slope, aspect *Grid) {
	if px == 0 {
		px = 1
	}
	if py == 0 {
		py = px
	}
	slope = NewGrid(dem.W, dem.H)
	aspect = NewGrid(dem.W, dem.H)
	for r := 0; r < dem.H; r++ {
		for c := 0; c < dem.W; c++ {
			z := [9]float64{}
			ok := true
			offs := [9][2]int{
				{0, 0}, {1, 0}, {1, -1}, {0, -1}, {-1, -1},
				{-1, 0}, {-1, 1}, {0, 1}, {1, 1},
			}
			for i := 1; i < 9; i++ {
				nc, nr := c+offs[i][0], r+offs[i][1]
				if !inBounds(dem, nc, nr) || !dem.Valid[dem.idx(nc, nr)] {
					ok = false
					break
				}
				z[i] = dem.Data[dem.idx(nc, nr)]
			}
			idx := dem.idx(c, r)
			if !ok {
				continue
			}
			dx := ((z[6] + 2*z[8] + z[5]) - (z[4] + 2*z[1] + z[2])) / (8 * px)
			dy := ((z[6] + 2*z[7] + z[8]) - (z[4] + 2*z[3] + z[2])) / (8 * py)
			slope.Data[idx] = math.Atan(math.Hypot(dx, dy)) * 180 / math.Pi
			slope.Valid[idx] = true
			if dx == 0 && dy == 0 {
				aspect.Data[idx] = -1
			} else {
				asp := math.Atan2(dx, -dy) * 180 / math.Pi
				if asp < 0 {
					asp += 360
				}
				aspect.Data[idx] = asp
			}
			aspect.Valid[idx] = true
		}
	}
	return slope, aspect
}

// IncidenceCosine is the shared cosi formula (delegates to engine).
func IncidenceCosine(slopeDeg, aspectDeg, sunElev, sunAz float64) float64 {
	return engine.IncidenceCosinePub(slopeDeg, aspectDeg, sunElev, sunAz)
}
