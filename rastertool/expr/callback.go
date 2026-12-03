package expr

// LookupFunc resolves a variable at the current pixel.
type LookupFunc func(name string) (float64, bool)

// EvalAt evaluates a parsed AST for a single pixel using the given lookup.
func EvalAt(root Node, lookup LookupFunc) (float64, bool) {
	e := &callbackEvaluator{lookup: lookup}
	return root.eval(e)
}

type callbackEvaluator struct {
	lookup LookupFunc
}

func (e *callbackEvaluator) resolve(name string) (float64, bool) {
	return e.lookup(name)
}
