package engine

import (
	"fmt"
	"time"

	"rastertool/raster"
)

// runHydro executes the D8 pipeline. Individual ops reuse the same scratch
// stores so a job can request fill/flowdir/accumulation/stream separately
// without recomputing earlier stages.
func (j *Job) runHydro(st Step, resolve func(string) (*raster.Reader, error),
	outputs map[string]*raster.Writer, produced map[string]*raster.Reader,
	cacheTiles int, rep *StepReport) error {
	dem, err := resolve(st.DEM)
	if err != nil {
		return err
	}
	work := j.WorkDir
	if work == "" {
		work = st.Output + ".work"
	}
	h, err := NewTiledHydrology(dem, work, cacheTiles)
	if err != nil {
		return err
	}
	defer h.Close()

	m := dem.Meta
	scratchMeta := m
	scratchMeta.Bands = 1
	scratchMeta.Dtype = raster.Float64
	scratchMeta.NoData = -9999

	switch st.Op {
	case "fill":
		h.Fill()
		return j.publishScratch(st, h.FilledStore(), m, outputs, produced, rep)
	case "flowdir":
		h.Fill()
		h.FlowDirections()
		return j.publishScratch(st, h.FlowStore(), m, outputs, produced, rep)
	case "accumulation":
		h.Fill()
		h.FlowDirections()
		acc, err := raster.NewScratch(work, scratchMeta)
		if err != nil {
			return err
		}
		if err := h.Accumulate(acc, work); err != nil {
			return err
		}
		return j.publishScratch(st, acc, m, outputs, produced, rep)
	case "stream":
		h.Fill()
		h.FlowDirections()
		acc, err := raster.NewScratch(work, scratchMeta)
		if err != nil {
			return err
		}
		if err := h.Accumulate(acc, work); err != nil {
			return err
		}
		order, err := raster.NewScratch(work, scratchMeta)
		if err != nil {
			return err
		}
		length, err := raster.NewScratch(work, scratchMeta)
		if err != nil {
			return err
		}
		if err := h.StreamAndLength(acc, st.Threshold, order, length, work); err != nil {
			return err
		}
		// Two outputs: order at st.Output, length at a sibling path.
		if err := j.publishScratch(st, order, m, outputs, produced, rep); err != nil {
			return err
		}
		lenStep := st
		lenStep.Name = st.Name + "_length"
		lenStep.Op = "flow_length"
		lenStep.Output = st.Output + "_length"
		return j.publishScratch(lenStep, length, m, outputs, produced, rep)
	}
	return nil
}

// publishScratch copies a float64 scratch dataset into the job's output
// dataset (honoring requested output dtype), then registers it as a symbol.
func (j *Job) publishScratch(st Step, src *raster.ScratchStore, base raster.Meta,
	outputs map[string]*raster.Writer, produced map[string]*raster.Reader,
	rep *StepReport) error {
	w, err := j.makeWriter(st, base)
	if err != nil {
		return err
	}
	m := w.Meta
	srcCache := raster.NewCache(src, 16)
	for br := 0; br < m.BlocksY(); br++ {
		for bc := 0; bc < m.BlocksX(); bc++ {
			blk, err := srcCache.Get(0, br, bc)
			if err != nil {
				return err
			}
			out := &raster.Block{Br: br, Bc: bc,
				Data:  make([]float64, m.TileY*m.TileX),
				Valid: make([]bool, m.TileY*m.TileX)}
			x0, y0, x1, y1 := m.BlockRect(br, bc)
			for r := y0; r < y1; r++ {
				for c := x0; c < x1; c++ {
					li := (r-y0)*m.TileX + (c - x0)
					if !blk.Valid[li] {
						continue
					}
					cv, _, over := raster.ConvertValue(m.Dtype, blk.Data[li])
					if over {
						rep.Extra["overflow"]++
					}
					out.Data[li], out.Valid[li] = cv, true
				}
			}
			if err := w.WriteBlock(0, out); err != nil {
				return err
			}
		}
	}
	rep.BlocksRead += srcCache.Misses()
	return j.publish(st, w, outputs, produced, rep)
}

func (j *Job) runSlopeAspect(st Step, resolve func(string) (*raster.Reader, error),
	outputs map[string]*raster.Writer, produced map[string]*raster.Reader,
	rep *StepReport) error {
	dem, err := resolve(st.DEM)
	if err != nil {
		return err
	}
	m := dem.Meta
	sm := m
	sm.Bands = 1
	sm.Dtype = raster.Float64
	sm.NoData = -9999
	work := j.WorkDir
	if work == "" {
		work = st.Output + ".work"
	}
	slope, err := raster.NewScratch(work, sm)
	if err != nil {
		return err
	}
	aspect, err := raster.NewScratch(work, sm)
	if err != nil {
		return err
	}
	defer slope.Remove()
	defer aspect.Remove()
	if err := SlopeAspect(dem, slope, aspect); err != nil {
		return err
	}
	// Publish aspect at st.Output and slope at st.Output+"_slope".
	if err := j.publishScratch(st, aspect, m, outputs, produced, rep); err != nil {
		return err
	}
	slStep := st
	slStep.Name = st.Name + "_slope"
	slStep.Output = st.Output + "_slope"
	return j.publishScratch(slStep, slope, m, outputs, produced, rep)
}

func (j *Job) runTopo(st Step, resolve func(string) (*raster.Reader, error),
	outputs map[string]*raster.Writer, produced map[string]*raster.Reader,
	rep *StepReport) error {
	band, err := resolve(st.Band)
	if err != nil {
		return err
	}
	dem, err := resolve(st.DEM)
	if err != nil {
		return err
	}
	m := dem.Meta
	sm := m
	sm.Bands = 1
	sm.Dtype = raster.Float64
	sm.NoData = -9999
	work := j.WorkDir
	if work == "" {
		work = st.Output + ".work"
	}
	slope, err := raster.NewScratch(work, sm)
	if err != nil {
		return err
	}
	aspect, err := raster.NewScratch(work, sm)
	if err != nil {
		return err
	}
	defer slope.Remove()
	defer aspect.Remove()
	if err := SlopeAspect(dem, slope, aspect); err != nil {
		return err
	}
	w, err := j.makeWriter(st, band.Meta)
	if err != nil {
		return err
	}
	t0 := time.Now()
	topo, err := TopoCorrect(band, slope, aspect, w, st.SunElev, st.SunAz, st.Method)
	rep.Extra["topo_seconds"] = time.Since(t0).Seconds()
	if err != nil {
		return err
	}
	rep.Extra["mean_before"] = topo.MeanBefore
	rep.Extra["mean_after"] = topo.MeanAfter
	rep.Extra["std_before"] = topo.StdBefore
	rep.Extra["std_after"] = topo.StdAfter
	rep.Extra["corr_before"] = topo.SlopeCorrelation
	rep.Extra["corr_after"] = topo.SlopeCorrelationA
	return j.publish(st, w, outputs, produced, rep)
}

func (j *Job) runCloudShadow(st Step, resolve func(string) (*raster.Reader, error),
	outputs map[string]*raster.Writer, produced map[string]*raster.Reader,
	rep *StepReport) error {
	cloud, err := resolve(st.Cloud)
	if err != nil {
		return err
	}
	var dem *raster.Reader
	if st.DEM != "" {
		dem, err = resolve(st.DEM)
		if err != nil {
			return err
		}
	}
	w, err := j.makeWriter(st, cloud.Meta)
	if err != nil {
		return err
	}
	if w.Meta.Dtype == raster.Float64 {
		// masks are naturally integer; keep float for scratch compatibility
	}
	nCloud, nShadow, err := CloudShadow(cloud, dem, w, st.SunElev, st.SunAz, st.CloudHeight)
	if err != nil {
		return err
	}
	rep.Extra["cloud_pixels"] = float64(nCloud)
	rep.Extra["shadow_pixels"] = float64(nShadow)
	return j.publish(st, w, outputs, produced, rep)
}

func (j *Job) runSunshine(st Step, resolve func(string) (*raster.Reader, error),
	outputs map[string]*raster.Writer, produced map[string]*raster.Reader,
	rep *StepReport) error {
	dem, err := resolve(st.DEM)
	if err != nil {
		return err
	}
	date, err := parseDate(st.Date)
	if err != nil {
		return fmt.Errorf("step %s: %w", st.Name, err)
	}
	samples := st.Samples
	if samples <= 0 {
		samples = 24
	}
	w, err := j.makeWriter(st, dem.Meta)
	if err != nil {
		return err
	}
	if _, err := Sunshine(dem, date, samples, w); err != nil {
		return err
	}
	rep.Extra["samples"] = float64(samples)
	return j.publish(st, w, outputs, produced, rep)
}
