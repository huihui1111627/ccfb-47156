package engine

import (
	"math"
	"rastertool/raster"
)

// D8 flow directions: code = 1 << direction index.
//
//	4  3  2      NW N NE
//	5  .  1  ->  W  . E
//	6  7  8      SW S SE
//
// Downhill flow uses the steepest-descent neighbor; ties resolve in the fixed
// order E, NE, N, NW, W, SW, S, SE (index 0..7), making every result
// bit-reproducible between the tiled and whole-scene implementations.
const (
	DirE  = 0
	DirNE = 1
	DirN  = 2
	DirNW = 3
	DirW  = 4
	DirSW = 5
	DirS  = 6
	DirSE = 7
)

// Direction vectors in (dc, dr).
var dirDC = [8]int{1, 1, 0, -1, -1, -1, 0, 1}
var dirDR = [8]int{0, -1, -1, -1, 0, 1, 1, 1}
var dirCode = [8]int{1, 2, 4, 8, 16, 32, 64, 128}
var dirDist = [8]float64{
	1, math.Sqrt2, 1, math.Sqrt2, 1, math.Sqrt2, 1, math.Sqrt2,
}

// NoFlow marks cells without a defined flow direction (NoData cells).
const NoFlow = 0

func inBounds(m raster.Meta, c, r int) bool {
	return c >= 0 && r >= 0 && c < m.Width && r < m.Height
}

// steepestDescent returns the D8 direction of steepest descent from cell
// (c, r) given neighbor elevations. Invalid neighbors are skipped. Returns
// ok=false if no lower neighbor exists. Tie order is E..SE per dirCode.
func steepestDescent(z float64, nbr [8]float64, nbrValid [8]bool) (dir int, ok bool) {
	best := math.Inf(1)
	bestDir := -1
	for k := 0; k < 8; k++ {
		if !nbrValid[k] {
			continue
		}
		grad := (z - nbr[k]) / dirDist[k]
		if grad > 0 && grad < best {
			best = grad
			bestDir = k
		}
	}
	if bestDir < 0 {
		return 0, false
	}
	return bestDir, true
}
