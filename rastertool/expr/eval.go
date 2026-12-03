package expr

import "rastertool/raster"

// evaluator resolves variables at the current pixel position.
type evaluator struct {
	vars   map[string]varSource
	px, py int // local x/y inside the current tile window
}

type varSource struct {
	win *raster.Window
}

func newEvaluator(vars map[string]*raster.Window) *evaluator {
	m := make(map[string]varSource, len(vars))
	for k, v := range vars {
		m[k] = varSource{win: v}
	}
	return &evaluator{vars: m}
}

func (e *evaluator) resolve(name string) (float64, bool) {
	s, ok := e.vars[name]
	if !ok {
		panic("unbound variable " + name)
	}
	return s.win.At(e.px, e.py)
}

// BlockEvaluator evaluates one AST over a whole tile. Every input window must
// cover the same tile rectangle; windows spanning tile boundaries assemble
// their data transparently through the block cache.
type BlockEvaluator struct {
	root Node
	ev   *evaluator
	w, h int
}

func NewBlockEvaluator(root Node, w, h int, vars map[string]*raster.Window) *BlockEvaluator {
	return &BlockEvaluator{root: root, ev: newEvaluator(vars), w: w, h: h}
}

func (b *BlockEvaluator) Run(out []float64, outValid []bool) {
	for yy := 0; yy < b.h; yy++ {
		for xx := 0; xx < b.w; xx++ {
			b.ev.px, b.ev.py = xx, yy
			v, ok := b.root.eval(b.ev)
			idx := yy*b.w + xx
			out[idx], outValid[idx] = v, ok
		}
	}
}
