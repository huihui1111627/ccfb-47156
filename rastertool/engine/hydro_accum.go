package engine

import (
	"rastertool/raster"
)

// Accumulate computes D8 flow accumulation.
//
// A compact global topological rank (int32 per cell) guarantees every donor
// is finalized before its receiver. The 8-direction donor slots live in a
// block-paged LRU write-back pager so the working set stays resident while
// total state can exceed RAM; outputs go through the tiled scratch store.
// Each value is 1 (itself) plus donor slots summed in fixed E..SE order,
// giving bit-identical results to the whole-scene reference.
func (h *TiledHydrology) Accumulate(outStore *raster.ScratchStore, workDir string) error {
	m := h.Meta
	rank, _ := h.buildGlobalRank()

	pg, err := newPager(workDir, "slots", m, 8, h.CacheCap)
	if err != nil {
		return err
	}
	defer pg.remove()

	flowCache := raster.NewCache(h.flowStore, h.CacheCap)
	outCache := raster.NewCache(outStore, h.CacheCap)

	for _, idx32 := range rank {
		i := int(idx32)
		c, r := i%m.Width, i/m.Width
		br, bc := r/m.TileY, c/m.TileX
		ly, lx := r%m.TileY, c%m.TileX
		li := ly*m.TileX + lx

		slotPage, base, err := pg.cellBase(c, r)
		if err != nil {
			return err
		}
		val := 1.0
		for k := 0; k < 8; k++ {
			val += slotPage.data[base+k]
		}

		outBlk, err := outCache.Get(0, br, bc)
		if err != nil {
			return err
		}
		outBlk.Data[li], outBlk.Valid[li] = val, true
		if err := outCache.Put(0, outBlk); err != nil {
			return err
		}

		code, ok := readFlow(flowCache, c, r, m)
		if !ok || code == NoFlow {
			continue
		}
		dir := decodeFlow(code)
		nc, nr := c+dirDC[dir], r+dirDR[dir]
		if !inBounds(m, nc, nr) {
			continue
		}
		recvPage, rbase, err := pg.cellBase(nc, nr)
		if err != nil {
			return err
		}
		recvPage.data[rbase+dir] = val
		pg.markDirty(nc, nr)
	}

	if err := pg.flush(); err != nil {
		return err
	}
	return outCache.Flush()
}
