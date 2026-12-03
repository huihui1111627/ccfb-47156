// Package naive is the whole-scene, in-memory reference implementation. It
// loads every tile into one array and computes results pixel by pixel; the
// self-tests prove the streaming engine matches it exactly.
package naive

import (
	"rastertool/raster"
)

// Grid is one full in-memory raster band.
type Grid struct {
	W, H  int
	Data  []float64
	Valid []bool
}

func NewGrid(w, h int) *Grid {
	return &Grid{W: w, H: h,
		Data: make([]float64, w*h), Valid: make([]bool, w*h)}
}

func (g *Grid) idx(c, r int) int { return r*g.W + c }

// Index returns the flat array index for a cell.
func (g *Grid) Index(c, r int) int { return g.idx(c, r) }

// LoadDataset reads every tile of band 0 into memory.
func LoadDataset(rd *raster.Reader) (*Grid, error) {
	m := rd.Meta
	g := NewGrid(m.Width, m.Height)
	for br := 0; br < m.BlocksY(); br++ {
		for bc := 0; bc < m.BlocksX(); bc++ {
			blk, err := rd.ReadBlock(0, br, bc)
			if err != nil {
				return nil, err
			}
			x0, y0, x1, y1 := m.BlockRect(br, bc)
			for r := y0; r < y1; r++ {
				for c := x0; c < x1; c++ {
					li := (r-y0)*m.TileX + (c - x0)
					gi := g.idx(c, r)
					g.Data[gi] = blk.Data[li]
					g.Valid[gi] = blk.Valid[li]
				}
			}
		}
	}
	return g, nil
}

// SaveGrid writes a full grid out as tiles through a writer.
func SaveGrid(g *Grid, w *raster.Writer) (trunc, overflow uint64, err error) {
	m := w.Meta
	for br := 0; br < m.BlocksY(); br++ {
		for bc := 0; bc < m.BlocksX(); bc++ {
			x0, y0, x1, y1 := m.BlockRect(br, bc)
			blk := &raster.Block{Br: br, Bc: bc,
				Data:  make([]float64, m.TileY*m.TileX),
				Valid: make([]bool, m.TileY*m.TileX)}
			for r := y0; r < y1; r++ {
				for c := x0; c < x1; c++ {
					li := (r-y0)*m.TileX + (c - x0)
					gi := g.idx(c, r)
					if !g.Valid[gi] {
						continue
					}
					cv, t, o := raster.ConvertValue(m.Dtype, g.Data[gi])
					if t {
						trunc++
					}
					if o {
						overflow++
					}
					blk.Data[li], blk.Valid[li] = cv, true
				}
			}
			if err := w.WriteBlock(0, blk); err != nil {
				return trunc, overflow, err
			}
		}
	}
	return trunc, overflow, nil
}
