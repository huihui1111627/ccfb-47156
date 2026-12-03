package engine

import "math"

// HeapCell is the exported priority-flood cell used by the in-memory
// reference implementation so both share identical heap ordering.
type HeapCell = cell

// CellHeap is the exported heap type.
type CellHeap = cellHeap

// NewHeapCell constructs a priority-flood cell.
func NewHeapCell(level float64, r, c int) *cell {
	return &cell{level: level, r: r, c: c}
}

func (hc *cell) Level() float64 { return hc.level }
func (hc *cell) R() int         { return hc.r }
func (hc *cell) C() int         { return hc.c }

// Exported direction tables so the reference and engine cannot drift.
var (
	DirDC   = dirDC
	DirDR   = dirDR
	DirCode = dirCode
	DirDist = [8]float64{1, math.Sqrt2, 1, math.Sqrt2, 1, math.Sqrt2, 1, math.Sqrt2}
)
