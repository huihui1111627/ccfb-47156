package engine

import (
	"rastertool/expr"
	"rastertool/raster"
)

// ExprStats records block traffic and output conversion counts.
type ExprStats struct {
	BlocksRead    uint64
	BlocksWritten uint64
	Truncated     uint64
	Overflow      uint64
}

// RunExpression evaluates one parsed expression tile by tile. inputs maps
// each variable name to an open dataset (band 1 of each symbol). The result
// is converted to the writer's dtype with saturation; truncation and
// overflow pixels are counted.
func RunExpression(root expr.Node, inputs map[string]*raster.Reader,
	out *raster.Writer) (ExprStats, error) {
	m := out.Meta
	caches := make(map[string]*raster.Cache, len(inputs))
	for name, rd := range inputs {
		caches[name] = raster.NewCache(rd, 16)
	}

	var st ExprStats
	for br := 0; br < m.BlocksY(); br++ {
		for bc := 0; bc < m.BlocksX(); bc++ {
			x0, y0, x1, y1 := m.BlockRect(br, bc)
			w, h := x1-x0, y1-y0
			wins := make(map[string]*raster.Window, len(inputs))
			for name, cache := range caches {
				wins[name] = raster.NewWindow(cache, 0, x0, y0, m.TileX, m.TileY)
			}
			ev := expr.NewBlockEvaluator(root, m.TileX, m.TileY, wins)
			data := make([]float64, m.TileY*m.TileX)
			valid := make([]bool, m.TileY*m.TileX)
			ev.Run(data, valid)

			blk := &raster.Block{Br: br, Bc: bc,
				Data:  make([]float64, m.TileY*m.TileX),
				Valid: make([]bool, m.TileY*m.TileX)}
			for yy := 0; yy < h; yy++ {
				for xx := 0; xx < w; xx++ {
					li := yy*m.TileX + xx
					if !valid[li] {
						continue
					}
					cv, trunc, over := raster.ConvertValue(m.Dtype, data[li])
					if trunc {
						st.Truncated++
					}
					if over {
						st.Overflow++
					}
					blk.Data[li], blk.Valid[li] = cv, true
				}
			}
			if err := out.WriteBlock(0, blk); err != nil {
				return st, err
			}
		}
	}
	for _, cache := range caches {
		st.BlocksRead += cache.Misses()
	}
	st.BlocksWritten = out.Stat.BlocksWritten
	return st, nil
}
