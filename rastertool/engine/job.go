// Package engine turns a job description (a sequence of raster operations
// expressed over chunked datasets) into new chunked datasets, streaming tiles
// so that a full scene never has to fit in memory.
package engine

import (
	"fmt"
	"os"
	"time"

	"rastertool/expr"
	"rastertool/raster"
)

// Step is one operation in a job.
type Step struct {
	Name       string  `json:"name"`
	Op         string  `json:"op"`
	Output     string  `json:"output"`
	OutputType string  `json:"output_type"` // dtype name; default float64
	NoData     float64 `json:"no_data"`

	// expression
	Expression string            `json:"expression"`
	Inputs     map[string]string `json:"inputs"`

	// shared raster references (dataset paths)
	DEM       string  `json:"dem"`
	Band      string  `json:"band"`
	Cloud     string  `json:"cloud"`
	Threshold float64 `json:"threshold"` // stream area threshold
	Method    string  `json:"method"`    // topo correction method

	// sun geometry / cloud
	Date        string  `json:"date"`     // YYYY-MM-DD for sunshine
	SunElev     float64 `json:"sun_elev"` // degrees
	SunAz       float64 `json:"sun_az"`   // degrees clockwise from N
	CloudHeight float64 `json:"cloud_height"`
	Samples     int     `json:"samples"` // daily sunshine samples
}

// Job is the top-level description file.
type Job struct {
	Name       string            `json:"name"`
	WorkDir    string            `json:"work_dir"`
	CacheTiles int               `json:"cache_tiles"`
	Datasets   map[string]string `json:"datasets"` // alias -> directory
	Steps      []Step            `json:"steps"`
}

// StepReport holds runtime statistics for one step.
type StepReport struct {
	Name          string
	Op            string
	Elapsed       time.Duration
	BlocksRead    uint64
	BlocksWritten uint64
	Extra         map[string]float64
}

// Run executes every step in order.
func (j *Job) Run() ([]StepReport, error) {
	if j.WorkDir != "" {
		if err := os.MkdirAll(j.WorkDir, 0o755); err != nil {
			return nil, fmt.Errorf("create work dir: %w", err)
		}
	}
	readers := map[string]*raster.Reader{}
	for alias, dir := range j.Datasets {
		rd, err := raster.Open(dir)
		if err != nil {
			return nil, fmt.Errorf("open dataset %s: %w", alias, err)
		}
		readers[alias] = rd
	}
	// Produced datasets become new symbols.
	produced := map[string]*raster.Reader{}
	outputs := map[string]*raster.Writer{}
	resolve := func(path string) (*raster.Reader, error) {
		if rd, ok := readers[path]; ok {
			return rd, nil
		}
		if rd, ok := produced[path]; ok {
			return rd, nil
		}
		return nil, fmt.Errorf("unknown dataset reference %q", path)
	}

	cacheTiles := j.CacheTiles
	if cacheTiles <= 0 {
		cacheTiles = 16
	}
	var reports []StepReport

	// Physical IO snapshots let every step report real block traffic,
	// including reads that happen through caches back onto Reader/Writer
	// stores (which is why some steps would otherwise show zero reads).
	snapshot := func() (reads, writes uint64) {
		for _, rd := range readers {
			reads += rd.Stat.BlocksRead
		}
		for _, rd := range produced {
			reads += rd.Stat.BlocksRead
		}
		for _, w := range outputs {
			writes += w.Stat.BlocksWritten
		}
		return reads, writes
	}

	for si, st := range j.Steps {
		rep := StepReport{Name: st.Name, Op: st.Op, Extra: map[string]float64{}}
		r0, w0 := snapshot()
		t0 := time.Now()
		switch st.Op {
		case "expression":
			if err := j.runExpression(st, resolve, outputs, produced, &rep); err != nil {
				return reports, err
			}
		case "fill", "flowdir", "accumulation", "stream", "slope_aspect",
			"topo_correct", "cloud_shadow", "sunshine":
			if err := j.runRasterStep(st, resolve, outputs, produced, cacheTiles, &rep); err != nil {
				return reports, err
			}
		default:
			return reports, fmt.Errorf("step %d (%s): unknown op %q", si, st.Name, st.Op)
		}
		rep.Elapsed = time.Since(t0)
		r1, w1 := snapshot()
		// Physical traffic observed on persistent stores this step.
		rep.BlocksRead += r1 - r0
		rep.BlocksWritten += w1 - w0
		reports = append(reports, rep)
	}
	return reports, nil
}

func (j *Job) runExpression(st Step, resolve func(string) (*raster.Reader, error),
	outputs map[string]*raster.Writer, produced map[string]*raster.Reader,
	rep *StepReport) error {
	root, names, err := expr.Parse(st.Expression)
	if err != nil {
		return fmt.Errorf("step %s: %w", st.Name, err)
	}
	ins := map[string]*raster.Reader{}
	for _, nm := range names {
		path, ok := st.Inputs[nm]
		if !ok {
			return fmt.Errorf("step %s: expression variable %q has no input", st.Name, nm)
		}
		rd, err := resolve(path)
		if err != nil {
			return err
		}
		ins[nm] = rd
	}
	ref := firstReader(ins)
	w, err := j.makeWriter(st, ref.Meta)
	if err != nil {
		return err
	}
	est, err := RunExpression(root, ins, w)
	if err != nil {
		return err
	}
	rep.BlocksRead, rep.BlocksWritten = est.BlocksRead, est.BlocksWritten
	rep.Extra["truncated"] = float64(est.Truncated)
	rep.Extra["overflow"] = float64(est.Overflow)
	return j.publish(st, w, outputs, produced, rep)
}

func (j *Job) runRasterStep(st Step, resolve func(string) (*raster.Reader, error),
	outputs map[string]*raster.Writer, produced map[string]*raster.Reader,
	cacheTiles int, rep *StepReport) error {
	switch st.Op {
	case "fill", "flowdir", "accumulation", "stream":
		return j.runHydro(st, resolve, outputs, produced, cacheTiles, rep)
	case "slope_aspect":
		return j.runSlopeAspect(st, resolve, outputs, produced, rep)
	case "topo_correct":
		return j.runTopo(st, resolve, outputs, produced, rep)
	case "cloud_shadow":
		return j.runCloudShadow(st, resolve, outputs, produced, rep)
	case "sunshine":
		return j.runSunshine(st, resolve, outputs, produced, rep)
	}
	return nil
}

func firstReader(m map[string]*raster.Reader) *raster.Reader {
	for _, rd := range m {
		return rd
	}
	return nil
}

func (j *Job) makeWriter(st Step, base raster.Meta) (*raster.Writer, error) {
	m := base
	m.Bands = 1
	if st.OutputType != "" {
		dt, err := raster.ParseDtype(st.OutputType)
		if err != nil {
			return nil, err
		}
		m.Dtype = dt
	} else {
		m.Dtype = raster.Float64
	}
	if st.NoData != 0 {
		m.NoData = st.NoData
	}
	return raster.Create(st.Output, m)
}

// publish closes a writer and reopens the result as a reader symbol.
func (j *Job) publish(st Step, w *raster.Writer,
	outputs map[string]*raster.Writer, produced map[string]*raster.Reader,
	rep *StepReport) error {
	rep.BlocksWritten += w.Stat.BlocksWritten
	outputs[st.Output] = w
	rd, err := raster.Open(st.Output)
	if err != nil {
		return err
	}
	produced[st.Output] = rd
	return nil
}
