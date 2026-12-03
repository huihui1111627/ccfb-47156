package engine

import (
	"math"
	"rastertool/raster"
)

// SlopeAspect computes Horn (1981) slope and aspect tile by tile with a
// one-tile halo. Slope is in degrees, aspect in degrees clockwise from north
// (0=N, 90=E, 180=S, 270=W); perfectly flat cells get aspect -1.
//
// dz/dx = ((z6+2z8+z5) - (z4+2z1+z2)) / (8*px)
// dz/dy = ((z6+2z7+z8) - (z4+2z3+z2)) / (8*py)
// with Horn's 3x3 kernel numbering:
//
//	z4 z3 z2
//	z5  . z1
//	z6 z7 z8
//
// NoData neighbors make the center cell NoData (same rule in the reference).
func SlopeAspect(demReader *raster.Reader, slopeStore, aspectStore *raster.ScratchStore) error {
	m := demReader.Meta
	px := math.Abs(m.PixelX)
	py := math.Abs(m.PixelY)
	if px == 0 {
		px = 1
	}
	if py == 0 {
		py = px
	}
	cache := raster.NewCache(demReader, 16)

	for br := 0; br < m.BlocksY(); br++ {
		for bc := 0; bc < m.BlocksX(); bc++ {
			x0, y0, x1, y1 := m.BlockRect(br, bc)
			win := raster.NewWindow(cache, 0, x0-1, y0-1, m.TileX+2, m.TileY+2)
			slopeBlk := &raster.Block{Br: br, Bc: bc,
				Data:  make([]float64, m.TileY*m.TileX),
				Valid: make([]bool, m.TileY*m.TileX)}
			aspectBlk := &raster.Block{Br: br, Bc: bc,
				Data:  make([]float64, m.TileY*m.TileX),
				Valid: make([]bool, m.TileY*m.TileX)}

			for r := y0; r < y1; r++ {
				for c := x0; c < x1; c++ {
					wx, wy := c-(x0-1), r-(y0-1)
					z := [9]float64{}
					ok := true
					// window offsets for z1..z8 around center (wx,wy)
					offs := [9][2]int{
						{0, 0},   // 0 center unused
						{1, 0},   // z1 E
						{1, -1},  // z2 NE
						{0, -1},  // z3 N
						{-1, -1}, // z4 NW
						{-1, 0},  // z5 W
						{-1, 1},  // z6 SW
						{0, 1},   // z7 S
						{1, 1},   // z8 SE
					}
					for i := 1; i < 9; i++ {
						v, valid := win.At(wx+offs[i][0], wy+offs[i][1])
						if !valid {
							ok = false
							break
						}
						z[i] = v
					}
					li := (r-y0)*m.TileX + (c - x0)
					if !ok {
						continue
					}
					dx := ((z[6] + 2*z[8] + z[5]) - (z[4] + 2*z[1] + z[2])) / (8 * px)
					dy := ((z[6] + 2*z[7] + z[8]) - (z[4] + 2*z[3] + z[2])) / (8 * py)
					slope := math.Atan(math.Hypot(dx, dy)) * 180 / math.Pi
					slopeBlk.Data[li], slopeBlk.Valid[li] = slope, true
					if dx == 0 && dy == 0 {
						aspectBlk.Data[li], aspectBlk.Valid[li] = -1, true
					} else {
						// Aspect: direction the slope faces, clockwise from N.
						asp := math.Atan2(dx, -dy) * 180 / math.Pi
						if asp < 0 {
							asp += 360
						}
						aspectBlk.Data[li], aspectBlk.Valid[li] = asp, true
					}
				}
			}
			if err := slopeStore.WriteBlock(0, slopeBlk); err != nil {
				return err
			}
			if err := aspectStore.WriteBlock(0, aspectBlk); err != nil {
				return err
			}
		}
	}
	return nil
}
