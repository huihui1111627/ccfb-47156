package engine

import (
	"container/heap"
	"rastertool/raster"
)

// Cell state during priority flood, stored in a float64 scratch grid.
const (
	stateUnvisited = 0
	stateQueued    = 1
	stateDone      = 2
)

// TiledHydrology holds the scratch caches used by the streaming D8 workflow.
// All intermediate products live in on-disk scratch stores; only a small LRU
// window of tiles is resident at any time.
type TiledHydrology struct {
	Meta raster.Meta

	dem    *raster.Cache // original elevation, read-only
	filled *raster.Cache // filled elevation (float64 scratch)
	flow   *raster.Cache // flow direction code (float64 scratch)
	state  *raster.Cache // flood state (float64 scratch)

	filledStore *raster.ScratchStore
	flowStore   *raster.ScratchStore
	stateStore  *raster.ScratchStore

	CacheCap int // LRU window size shared by hydrology stages
}

// NewTiledHydrology opens caches around an elevation reader.
func NewTiledHydrology(demReader *raster.Reader, workDir string, cacheTiles int) (*TiledHydrology, error) {
	if cacheTiles < 16 {
		cacheTiles = 16
	}
	m := demReader.Meta
	sm := m
	sm.Bands = 1
	sm.Dtype = raster.Float64
	sm.NoData = -9999
	fillStore, err := raster.NewScratch(workDir, sm)
	if err != nil {
		return nil, err
	}
	flowStore, err := raster.NewScratch(workDir, sm)
	if err != nil {
		fillStore.Remove()
		return nil, err
	}
	stateStore, err := raster.NewScratch(workDir, sm)
	if err != nil {
		fillStore.Remove()
		flowStore.Remove()
		return nil, err
	}
	return &TiledHydrology{
		Meta:        m,
		dem:         raster.NewCache(demReader, cacheTiles),
		filled:      raster.NewCache(fillStore, cacheTiles),
		flow:        raster.NewCache(flowStore, cacheTiles),
		state:       raster.NewCache(stateStore, cacheTiles),
		filledStore: fillStore,
		flowStore:   flowStore,
		stateStore:  stateStore,
		CacheCap:    cacheTiles,
	}, nil
}

func (h *TiledHydrology) Close() {
	_ = h.filled.Flush()
	_ = h.flow.Flush()
	_ = h.state.Flush()
	h.filledStore.Remove()
	h.flowStore.Remove()
	h.stateStore.Remove()
}

// FilledStore / FlowStore expose scratch stores for later stages.
func (h *TiledHydrology) FilledStore() *raster.ScratchStore { return h.filledStore }
func (h *TiledHydrology) FlowStore() *raster.ScratchStore   { return h.flowStore }

func (h *TiledHydrology) getState(c, r int) int {
	blk, err := h.state.Get(0, r/h.Meta.TileY, c/h.Meta.TileX)
	if err != nil {
		panic(err)
	}
	ly, lx := r%h.Meta.TileY, c%h.Meta.TileX
	return int(blk.Data[ly*h.Meta.TileX+lx])
}

func (h *TiledHydrology) setState(c, r, v int) {
	br, bc := r/h.Meta.TileY, c/h.Meta.TileX
	blk, _ := h.state.Get(0, br, bc)
	ly, lx := r%h.Meta.TileY, c%h.Meta.TileX
	idx := ly*h.Meta.TileX + lx
	blk.Data[idx] = float64(v)
	blk.Valid[idx] = true
	if err := h.state.Put(0, blk); err != nil {
		panic(err)
	}
}

func (h *TiledHydrology) getDem(c, r int) (float64, bool) {
	blk, err := h.dem.Get(0, r/h.Meta.TileY, c/h.Meta.TileX)
	if err != nil {
		panic(err)
	}
	ly, lx := r%h.Meta.TileY, c%h.Meta.TileX
	idx := ly*h.Meta.TileX + lx
	return blk.Data[idx], blk.Valid[idx]
}

func (h *TiledHydrology) getFilled(c, r int) (float64, bool) {
	blk, err := h.filled.Get(0, r/h.Meta.TileY, c/h.Meta.TileX)
	if err != nil {
		panic(err)
	}
	ly, lx := r%h.Meta.TileY, c%h.Meta.TileX
	idx := ly*h.Meta.TileX + lx
	return blk.Data[idx], blk.Valid[idx]
}

func (h *TiledHydrology) setFilled(c, r int, v float64) {
	br, bc := r/h.Meta.TileY, c/h.Meta.TileX
	blk, _ := h.filled.Get(0, br, bc)
	ly, lx := r%h.Meta.TileY, c%h.Meta.TileX
	idx := ly*h.Meta.TileX + lx
	blk.Data[idx], blk.Valid[idx] = v, true
	if err := h.filled.Put(0, blk); err != nil {
		panic(err)
	}
}

func (h *TiledHydrology) setFlow(c, r int, code int) {
	br, bc := r/h.Meta.TileY, c/h.Meta.TileX
	blk, _ := h.flow.Get(0, br, bc)
	ly, lx := r%h.Meta.TileY, c%h.Meta.TileX
	idx := ly*h.Meta.TileX + lx
	blk.Data[idx], blk.Valid[idx] = float64(code), true
	if err := h.flow.Put(0, blk); err != nil {
		panic(err)
	}
}

// Fill runs streaming priority-flood depression filling.
//
// Explicit rule for flats and depressions:
//  1. Every valid border cell seeds a min-heap at its DEM elevation, so water
//     can always escape at the scene border.
//  2. Pop the lowest cell. For each unvisited neighbor:
//     - higher ground keeps its own elevation;
//     - a lower/equal neighbor (depression bottom or flat) is raised to the
//     popped level, i.e. the depression fills to its spill elevation;
//     - tie order comes from the strict heap ordering (level, r, c), so the
//     tiled engine and whole-scene reference visit cells identically.
//  3. NoData cells are never enqueued and act as barriers.
func (h *TiledHydrology) Fill() {
	m := h.Meta
	pq := &cellHeap{}
	heap.Init(pq)

	seed := func(c, r int) {
		z, ok := h.getDem(c, r)
		if !ok || h.getState(c, r) != stateUnvisited {
			return
		}
		h.setState(c, r, stateQueued)
		h.setFilled(c, r, z)
		heap.Push(pq, &cell{level: z, r: r, c: c})
	}
	for c := 0; c < m.Width; c++ {
		seed(c, 0)
		seed(c, m.Height-1)
	}
	for r := 1; r < m.Height-1; r++ {
		seed(0, r)
		seed(m.Width-1, r)
	}

	for pq.Len() > 0 {
		cur := heap.Pop(pq).(*cell)
		if h.getState(cur.c, cur.r) == stateDone {
			continue
		}
		h.setState(cur.c, cur.r, stateDone)
		for k := 0; k < 8; k++ {
			nc, nr := cur.c+dirDC[k], cur.r+dirDR[k]
			if !inBounds(m, nc, nr) || !h.getDemOK(nc, nr) {
				continue
			}
			if h.getState(nc, nr) != stateUnvisited {
				continue
			}
			nz, _ := h.getDem(nc, nr)
			fillLevel := cur.level
			if nz > cur.level {
				fillLevel = nz
			}
			h.setFilled(nc, nr, fillLevel)
			h.setState(nc, nr, stateQueued)
			heap.Push(pq, &cell{level: fillLevel, r: nr, c: nc})
		}
	}
	h.filled.Flush()
	h.state.Flush()
}

func (h *TiledHydrology) getDemOK(c, r int) bool {
	_, ok := h.getDem(c, r)
	return ok
}

// FlowDirections derives D8 directions from the filled DEM tile by tile with
// a one-tile halo. Direction is the steepest descent; equal-gradient ties
// resolve in fixed E..SE order. Cells with no lower valid neighbor (a filled
// interior sump) keep NoFlow.
func (h *TiledHydrology) FlowDirections() {
	m := h.Meta
	for br := 0; br < m.BlocksY(); br++ {
		for bc := 0; bc < m.BlocksX(); bc++ {
			x0, y0, x1, y1 := m.BlockRect(br, bc)
			win := raster.NewWindow(h.filled, 0, x0-1, y0-1, m.TileX+2, m.TileY+2)
			for r := y0; r < y1; r++ {
				for c := x0; c < x1; c++ {
					z, ok := win.At(c-(x0-1), r-(y0-1))
					if !ok {
						continue
					}
					var nbr [8]float64
					var nbrOK [8]bool
					for k := 0; k < 8; k++ {
						nbr[k], nbrOK[k] = win.At(
							c-(x0-1)+dirDC[k], r-(y0-1)+dirDR[k])
					}
					dir, found := steepestDescent(z, nbr, nbrOK)
					if found {
						h.setFlow(c, r, dirCode[dir])
					}
				}
			}
		}
	}
	h.flow.Flush()
}
