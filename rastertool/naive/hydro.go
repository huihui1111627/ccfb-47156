package naive

import (
	"container/heap"
	"math"
	"rastertool/engine"
)

// direction tables reused from the engine so the two implementations can
// never drift apart.
var (
	dirDC   = engine.DirDC
	dirDR   = engine.DirDR
	dirCode = engine.DirCode
	dirDist = engine.DirDist
)

func inBounds(g *Grid, c, r int) bool {
	return c >= 0 && r >= 0 && c < g.W && r < g.H
}

// FillDepressions mirrors the engine's priority flood on a full grid and
// returns the filled elevation.
func FillDepressions(dem *Grid) *Grid {
	pq := &engine.CellHeap{}
	heap.Init(pq)
	state := make([]byte, dem.W*dem.H) // 0 unvisited, 1 queued, 2 done
	filled := NewGrid(dem.W, dem.H)

	seed := func(c, r int) {
		i := dem.idx(c, r)
		if !dem.Valid[i] || state[i] != 0 {
			return
		}
		state[i] = 1
		filled.Data[i], filled.Valid[i] = dem.Data[i], true
		heap.Push(pq, engine.NewHeapCell(dem.Data[i], r, c))
	}
	for c := 0; c < dem.W; c++ {
		seed(c, 0)
		seed(c, dem.H-1)
	}
	for r := 1; r < dem.H-1; r++ {
		seed(0, r)
		seed(dem.W-1, r)
	}

	for pq.Len() > 0 {
		cur := heap.Pop(pq).(*engine.HeapCell)
		i := dem.idx(cur.C(), cur.R())
		if state[i] == 2 {
			continue
		}
		state[i] = 2
		for k := 0; k < 8; k++ {
			nc, nr := cur.C()+dirDC[k], cur.R()+dirDR[k]
			if !inBounds(dem, nc, nr) {
				continue
			}
			ni := dem.idx(nc, nr)
			if !dem.Valid[ni] || state[ni] != 0 {
				continue
			}
			level := cur.Level()
			if dem.Data[ni] > cur.Level() {
				level = dem.Data[ni]
			}
			filled.Data[ni], filled.Valid[ni] = level, true
			state[ni] = 1
			heap.Push(pq, engine.NewHeapCell(level, nr, nc))
		}
	}
	return filled
}

// FlowDirections computes D8 steepest-descent codes (0 = no flow).
func FlowDirections(filled *Grid) *Grid {
	flow := NewGrid(filled.W, filled.H)
	for r := 0; r < filled.H; r++ {
		for c := 0; c < filled.W; c++ {
			i := filled.idx(c, r)
			if !filled.Valid[i] {
				continue
			}
			z := filled.Data[i]
			var nbr [8]float64
			var ok [8]bool
			for k := 0; k < 8; k++ {
				nc, nr := c+dirDC[k], r+dirDR[k]
				if inBounds(filled, nc, nr) {
					ni := filled.idx(nc, nr)
					nbr[k], ok[k] = filled.Data[ni], filled.Valid[ni]
				}
			}
			if dir, found := steepest(z, nbr, ok); found {
				flow.Data[i], flow.Valid[i] = float64(dirCode[dir]), true
			}
		}
	}
	return flow
}

// Accumulate returns upstream contributing area in cells (each cell = 1).
// Donor values land in direction-indexed slots and are summed in fixed
// E..SE order so the float result is scheduling-independent and matches the
// tiled engine bit for bit.
func Accumulate(flow *Grid) *Grid {
	acc := NewGrid(flow.W, flow.H)
	rem := make([]int, flow.W*flow.H)
	slots := make([][8]float64, flow.W*flow.H)
	for r := 0; r < flow.H; r++ {
		for c := 0; c < flow.W; c++ {
			i := flow.idx(c, r)
			if !flow.Valid[i] {
				continue
			}
			donors := 0
			for k := 0; k < 8; k++ {
				nc, nr := c+dirDC[k], r+dirDR[k]
				if !inBounds(flow, nc, nr) {
					continue
				}
				ni := flow.idx(nc, nr)
				if flow.Valid[ni] && int(flow.Data[ni]) == dirCode[(k+4)%8] {
					donors++
				}
			}
			rem[i] = donors
		}
	}
	var ready []int
	for i := range rem {
		if flow.Valid[i] && rem[i] == 0 {
			ready = append(ready, i)
		}
	}
	for len(ready) > 0 {
		i := ready[0]
		ready = ready[1:]
		// Canonical summation: own cell then donors in E..SE slot order.
		val := 1.0
		for k := 0; k < 8; k++ {
			val += slots[i][k]
		}
		acc.Data[i], acc.Valid[i] = val, true
		c, r := i%flow.W, i/flow.W
		dir := decode(int(flow.Data[i]))
		if dir < 0 {
			continue
		}
		nc, nr := c+dirDC[dir], r+dirDR[dir]
		if !inBounds(flow, nc, nr) {
			continue
		}
		ni := flow.idx(nc, nr)
		slots[ni][dir] = val
		rem[ni]--
		if rem[ni] == 0 {
			ready = append(ready, ni)
		}
	}
	return acc
}

// StreamOrderAndLength returns Strahler order (invalid off-stream) and flow
// length to the nearest stream in pixel units. Donor orders are held in
// direction slots and merged in fixed E..SE order, matching the tiled engine.
func StreamOrderAndLength(flow, acc *Grid, threshold float64) (order, length *Grid) {
	order = NewGrid(flow.W, flow.H)
	length = NewGrid(flow.W, flow.H)
	rem := make([]int, flow.W*flow.H)
	ordSlots := make([][8]int, flow.W*flow.H)
	ordSet := make([][8]bool, flow.W*flow.H)
	for r := 0; r < flow.H; r++ {
		for c := 0; c < flow.W; c++ {
			i := flow.idx(c, r)
			if !flow.Valid[i] {
				continue
			}
			donors := 0
			for k := 0; k < 8; k++ {
				nc, nr := c+dirDC[k], r+dirDR[k]
				if !inBounds(flow, nc, nr) {
					continue
				}
				ni := flow.idx(nc, nr)
				if flow.Valid[ni] && int(flow.Data[ni]) == dirCode[(k+4)%8] {
					donors++
				}
			}
			rem[i] = donors
		}
	}
	var ready []int
	for i := range rem {
		if flow.Valid[i] && rem[i] == 0 {
			ready = append(ready, i)
		}
	}
	for len(ready) > 0 {
		i := ready[0]
		ready = ready[1:]
		c, r := i%flow.W, i/flow.W
		stream := acc.Valid[i] && acc.Data[i] >= threshold
		var myOrder int
		if stream {
			// Canonical Strahler merge over donor slots E..SE.
			cur := 0
			have := false
			for k := 0; k < 8; k++ {
				if !ordSet[i][k] {
					continue
				}
				d := ordSlots[i][k]
				if !have {
					cur, have = d, true
				} else if d > cur {
					cur = d
				} else if d == cur && d > 0 {
					cur = d + 1
				}
			}
			if cur == 0 {
				cur = 1 // headwater
			}
			myOrder = cur
			order.Data[i], order.Valid[i] = float64(cur), true
			length.Data[i], length.Valid[i] = 0, true
		} else {
			length.Valid[i] = true
		}
		dir := decode(int(flow.Data[i]))
		if dir < 0 {
			continue
		}
		nc, nr := c+dirDC[dir], r+dirDR[dir]
		if !inBounds(flow, nc, nr) {
			continue
		}
		ni := flow.idx(nc, nr)
		if stream {
			ordSlots[ni][dir] = myOrder
			ordSet[ni][dir] = true
		} else {
			length.Data[i] = length.Data[ni] + dirDist[dir]
		}
		rem[ni]--
		if rem[ni] == 0 {
			ready = append(ready, ni)
		}
	}
	return order, length
}

func steepest(z float64, nbr [8]float64, ok [8]bool) (int, bool) {
	best := math.Inf(1)
	bestDir := -1
	for k := 0; k < 8; k++ {
		if !ok[k] {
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

func decode(code int) int {
	for k := 0; k < 8; k++ {
		if dirCode[k] == code {
			return k
		}
	}
	return -1
}
