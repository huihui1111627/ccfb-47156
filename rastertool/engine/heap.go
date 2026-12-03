package engine

// cell is a priority-flood heap entry. Lower level pops first; for equal
// levels the strict (r, c) ordering removes all nondeterminism, so the tiled
// engine and the whole-scene reference pop cells in exactly the same order.
type cell struct {
	level float64
	r, c  int
	index int
}

type cellHeap []*cell

func (h cellHeap) Len() int { return len(h) }
func (h cellHeap) Less(i, j int) bool {
	a, b := h[i], h[j]
	if a.level != b.level {
		return a.level < b.level
	}
	if a.r != b.r {
		return a.r < b.r
	}
	return a.c < b.c
}
func (h cellHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}
func (h *cellHeap) Push(x any) {
	c := x.(*cell)
	c.index = len(*h)
	*h = append(*h, c)
}
func (h *cellHeap) Pop() any {
	old := *h
	n := len(old)
	c := old[n-1]
	*h = old[:n-1]
	return c
}
