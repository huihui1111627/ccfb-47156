package engine

import (
	"rastertool/raster"
)

// StreamAndLength derives Strahler stream order and flow length to the
// nearest stream in a single rank-ordered, tile-paged pass.
//
//   - A cell is a stream when its accumulated area meets threshold.
//   - Stream order starts at 1; donor orders are held in 8 direction slots
//     and merged in fixed E..SE order (two equal orders raise by one).
//   - Flow length to the nearest stream is 0 on a stream cell, otherwise the
//     receiver's finalized length plus the D8 edge length. Because rank order
//     always processes donors before receivers, the receiver value is already
//     available, even when it lives in another tile.
//
// Only the compact int32 rank stays resident; raster values page through the
// block cache and on-disk slot tiles.
func (h *TiledHydrology) StreamAndLength(accumStore *raster.ScratchStore,
	threshold float64, orderStore, lengthStore *raster.ScratchStore,
	workDir string) error {
	m := h.Meta
	rank, _ := h.buildGlobalRank()

	orderPG, err := newIntPager(workDir, "islots", m, 8, h.CacheCap)
	if err != nil {
		return err
	}
	defer orderPG.remove()

	flowCache := raster.NewCache(h.flowStore, h.CacheCap)
	accumCache := raster.NewCache(accumStore, h.CacheCap)
	orderCache := raster.NewCache(orderStore, h.CacheCap)
	lengthCache := raster.NewCache(lengthStore, h.CacheCap)

	for _, idx32 := range rank {
		i := int(idx32)
		c, r := i%m.Width, i/m.Width
		br, bc := r/m.TileY, c/m.TileX
		ly, lx := r%m.TileY, c%m.TileX
		li := ly*m.TileX + lx

		av, aok := readScratch(accumCache, c, r, m)
		if !aok {
			continue // NoData cell
		}
		stream := av >= threshold

		if stream {
			slotPage, base, err := orderPG.cellBase(c, r)
			if err != nil {
				return err
			}
			// Canonical Strahler merge over donor slots E..SE.
			cur := 0
			have := false
			for k := 0; k < 8; k++ {
				d := int(slotPage.data[base+k])
				if d == 0 {
					continue
				}
				if !have {
					cur, have = d, true
				} else if d > cur {
					cur = d
				} else if d == cur {
					cur = d + 1
				}
			}
			if !have {
				cur = 1 // headwater stream
			}
			oBlk, err := orderCache.Get(0, br, bc)
			if err != nil {
				return err
			}
			oBlk.Data[li], oBlk.Valid[li] = float64(cur), true
			if err := orderCache.Put(0, oBlk); err != nil {
				return err
			}
			lBlk, err := lengthCache.Get(0, br, bc)
			if err != nil {
				return err
			}
			lBlk.Data[li], lBlk.Valid[li] = 0, true
			if err := lengthCache.Put(0, lBlk); err != nil {
				return err
			}
		} else {
			// Hillslope cell: length from its receiver, which rank order has
			// already finalized.
			var myLen float64
			code, ok := readFlow(flowCache, c, r, m)
			if ok && code != NoFlow {
				dir := decodeFlow(code)
				nc, nr := c+dirDC[dir], r+dirDR[dir]
				edge := dirDist[dir]
				if inBounds(m, nc, nr) {
					nbr, nbc := nr/m.TileY, nc/m.TileX
					nly, nlx := nr%m.TileY, nc%m.TileX
					nli := nly*m.TileX + nlx
					rBlk, err := lengthCache.Get(0, nbr, nbc)
					if err != nil {
						return err
					}
					if rBlk.Valid[nli] {
						myLen = rBlk.Data[nli] + edge
					} else {
						myLen = edge
					}
				}
			}
			lBlk, err := lengthCache.Get(0, br, bc)
			if err != nil {
				return err
			}
			lBlk.Data[li], lBlk.Valid[li] = myLen, true
			if err := lengthCache.Put(0, lBlk); err != nil {
				return err
			}
		}

		// Propagate this cell's stream order into its receiver slot. A
		// hillslope cell contributes order 0 (no entry), so only streams send.
		if !stream {
			continue
		}
		myOrder := 0.0
		{
			oBlk, _ := orderCache.Get(0, br, bc)
			myOrder = oBlk.Data[li]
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
		recvPage, rbase, err := orderPG.cellBase(nc, nr)
		if err != nil {
			return err
		}
		recvPage.data[rbase+dir] = int32(myOrder)
		orderPG.markDirty(nc, nr)
	}

	if err := orderPG.flush(); err != nil {
		return err
	}
	if err := orderCache.Flush(); err != nil {
		return err
	}
	return lengthCache.Flush()
}

func readScratch(cache *raster.Cache, c, r int, m raster.Meta) (float64, bool) {
	blk, err := cache.Get(0, r/m.TileY, c/m.TileX)
	if err != nil {
		panic(err)
	}
	ly, lx := r%m.TileY, c%m.TileX
	idx := ly*m.TileX + lx
	return blk.Data[idx], blk.Valid[idx]
}
