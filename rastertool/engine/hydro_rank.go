package engine

import (
	"rastertool/raster"
)

// buildGlobalRank computes a deterministic global topological order of every
// valid flow cell. Donors always precede their receiver. The order is built
// with Kahn's algorithm using a raster-order ready queue, so it is identical
// in the tiled and whole-scene implementations.
//
// Memory is two int32 per cell (remaining donor count and the rank list);
// all raster values stay paged through the block cache. For a county-scale
// scene of a few million cells this is tens of MB, far below a full scene.
func (h *TiledHydrology) buildGlobalRank() ([]int32, []int32) {
	m := h.Meta
	n := m.Width * m.Height
	flowCache := raster.NewCache(h.flowStore, h.CacheCap)

	rem := make([]int32, n)
	valid := make([]bool, n)
	for r := 0; r < m.Height; r++ {
		for c := 0; c < m.Width; c++ {
			i := r*m.Width + c
			if _, ok := readFlow(flowCache, c, r, m); !ok {
				continue
			}
			valid[i] = true
			donors := 0
			for k := 0; k < 8; k++ {
				nc, nr := c+dirDC[k], r+dirDR[k]
				if !inBounds(m, nc, nr) {
					continue
				}
				if v, ok := readFlow(flowCache, nc, nr, m); ok &&
					v == float64(dirCode[(k+4)%8]) {
					donors++
				}
			}
			rem[i] = int32(donors)
		}
	}

	// Raster-seeded FIFO Kahn gives a valid topological order (every donor
	// precedes its receiver). The fixed E..SE donor slots in accumulation make
	// the float result bit-identical regardless of this scheduling order.
	var queue []int
	for i := 0; i < n; i++ {
		if valid[i] && rem[i] == 0 {
			queue = append(queue, i)
		}
	}
	rank := make([]int32, 0, n)
	for head := 0; head < len(queue); head++ {
		i := queue[head]
		rank = append(rank, int32(i))
		c, r := i%m.Width, i/m.Width
		code, ok := readFlow(flowCache, c, r, m)
		if !ok {
			continue
		}
		dir := decodeFlow(code)
		if dir < 0 {
			continue
		}
		nc, nr := c+dirDC[dir], r+dirDR[dir]
		if !inBounds(m, nc, nr) {
			continue
		}
		ni := nr*m.Width + nc
		if valid[ni] {
			rem[ni]--
			if rem[ni] == 0 {
				queue = append(queue, ni)
			}
		}
	}
	return rank, rem
}
