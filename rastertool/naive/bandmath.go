package naive

import (
	"math"
	"rastertool/expr"
)

// EvalExpression evaluates a parsed AST over full in-memory grids.
func EvalExpression(root expr.Node, vars map[string]*Grid) *Grid {
	w, h := firstGrid(vars).W, firstGrid(vars).H
	out := NewGrid(w, h)
	for r := 0; r < h; r++ {
		for c := 0; c < w; c++ {
			v, ok := expr.EvalAt(root, func(name string) (float64, bool) {
				g := vars[name]
				i := r*w + c
				return g.Data[i], g.Valid[i]
			})
			i := r*w + c
			if ok {
				out.Data[i], out.Valid[i] = v, true
			}
		}
	}
	return out
}

func firstGrid(m map[string]*Grid) *Grid {
	for _, g := range m {
		return g
	}
	return nil
}

// CloudShadow is the full-grid reference for engine.CloudShadow.
func CloudShadow(cloud, dem *Grid, px, py, sunElev, sunAz, cloudHeight float64) *Grid {
	if px == 0 {
		px = 1
	}
	if py == 0 {
		py = px
	}
	out := NewGrid(cloud.W, cloud.H)
	azRad := (sunAz + 180) * math.Pi / 180
	ground := cloudHeight / math.Tan(sunElev*math.Pi/180)
	stepC := math.Cos(azRad) * ground / px
	stepR := math.Sin(azRad) * ground / py
	rayLen := math.Hypot(stepC, stepR)
	nSteps := int(math.Ceil(rayLen)) + 1

	// Mark clouds first.
	for i := 0; i < cloud.W*cloud.H; i++ {
		if cloud.Valid[i] && cloud.Data[i] >= 0.5 {
			out.Data[i], out.Valid[i] = 1, true
		}
	}
	for r := 0; r < cloud.H; r++ {
		for c := 0; c < cloud.W; c++ {
			i := cloud.idx(c, r)
			if !cloud.Valid[i] || cloud.Data[i] < 0.5 {
				continue
			}
			var baseZ float64
			haveZ := false
			if dem != nil && dem.Valid[i] {
				baseZ, haveZ = dem.Data[i], true
			}
			cloudTop := baseZ + cloudHeight
			for s := 1; s <= nSteps; s++ {
				t := float64(s)
				pc := float64(c) + stepC*t/float64(nSteps)
				pr := float64(r) + stepR*t/float64(nSteps)
				ic, ir := int(math.Round(pc)), int(math.Round(pr))
				if !inBounds(cloud, ic, ir) {
					break
				}
				if haveZ {
					rayZ := cloudTop - cloudHeight*(t/float64(nSteps))
					ii := cloud.idx(ic, ir)
					if dem.Valid[ii] && dem.Data[ii] >= rayZ {
						break
					}
				}
				ii := cloud.idx(ic, ir)
				if !out.Valid[ii] || int(out.Data[ii]) == 0 {
					out.Data[ii], out.Valid[ii] = 2, true
				}
			}
		}
	}
	return out
}
