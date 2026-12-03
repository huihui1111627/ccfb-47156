// Package synth builds deterministic synthetic raster datasets from a fixed
// seed: terrain with ridges and oriented slopes, random clouds, and bands
// whose values follow known formulas. The self-tests use these to compare the
// streaming engine against the whole-scene reference.
package synth

import (
	"math"
	"math/rand"
	"rastertool/raster"
)

// Spec controls one synthetic scene.
type Spec struct {
	Width, Height int
	TileX, TileY  int
	Seed          int64
	// Terrain amplitude and ridge orientation.
	Relief      float64
	CloudFrac   float64
	Depressions int // number of sinks carved into the DEM
}

// PRNG returns the seeded source.
func PRNG(seed int64) *rand.Rand { return rand.New(rand.NewSource(seed)) }

// WriteDEM creates the elevation dataset and returns its metadata.
func WriteDEM(dir string, s Spec) (raster.Meta, []float64, []bool, error) {
	m := raster.Meta{
		Width: s.Width, Height: s.Height, Bands: 1,
		TileX: s.TileX, TileY: s.TileY, Dtype: raster.Float64,
		NoData: -9999, OriginX: 100.0, OriginY: 30.0,
		PixelX: 30, PixelY: -30,
	}
	rng := PRNG(s.Seed)
	z := make([]float64, s.Width*s.Height)
	valid := make([]bool, s.Width*s.Height)
	// Base: superposition of sinusoidal ridges at two orientations.
	for r := 0; r < s.Height; r++ {
		for c := 0; c < s.Width; c++ {
			fx := float64(c) / float64(s.Width)
			fy := float64(r) / float64(s.Height)
			v := 500 + s.Relief*(0.5*math.Sin(2*math.Pi*(fx*1.5+fy*0.7))+
				0.3*math.Sin(2*math.Pi*(fx*0.4-fy*1.3)+1.3)+
				0.2*math.Cos(2*math.Pi*(fx*2.1+fy*2.1)))
			z[r*s.Width+c] = v
			valid[r*s.Width+c] = true
		}
	}
	// A sharp ridge (N-S) to create sunny/shady faces.
	for r := 0; r < s.Height; r++ {
		for c := 0; c < s.Width; c++ {
			d := math.Abs(float64(c - s.Width/2))
			z[r*s.Width+c] += s.Relief * 1.2 * math.Exp(-(d*d)/(2*float64(s.Width/8)*float64(s.Width/8)))
		}
	}
	// Carve depressions.
	for k := 0; k < s.Depressions; k++ {
		cx := rng.Intn(s.Width)
		cy := rng.Intn(s.Height)
		radius := 2 + rng.Intn(s.Width/8+1)
		depth := s.Relief * (0.5 + rng.Float64())
		for r := -radius; r <= radius; r++ {
			for c := -radius; c <= radius; c++ {
				xx, yy := cx+c, cy+r
				if xx < 0 || yy < 0 || xx >= s.Width || yy >= s.Height {
					continue
				}
				d := math.Hypot(float64(c), float64(r))
				if d <= float64(radius) {
					z[yy*s.Width+xx] -= depth * (1 - d/float64(radius))
				}
			}
		}
	}
	// A few NoData holes to test barriers.
	for k := 0; k < 3; k++ {
		cx := rng.Intn(s.Width)
		cy := rng.Intn(s.Height)
		radius := 1 + rng.Intn(3)
		for r := -radius; r <= radius; r++ {
			for c := -radius; c <= radius; c++ {
				xx, yy := cx+c, cy+r
				if xx >= 0 && yy >= 0 && xx < s.Width && yy < s.Height {
					valid[yy*s.Width+xx] = false
				}
			}
		}
	}
	w, err := raster.Create(dir, m)
	if err != nil {
		return m, nil, nil, err
	}
	if err := writeGrid(w, m, z, valid); err != nil {
		return m, nil, nil, err
	}
	return m, z, valid, nil
}

// WriteBands creates multi-band imagery from known formulas over elevation.
func WriteBands(dir string, s Spec, dem []float64, nBands int, dtype raster.Dtype) (raster.Meta, [][]float64, error) {
	m := raster.Meta{
		Width: s.Width, Height: s.Height, Bands: nBands,
		TileX: s.TileX, TileY: s.TileY, Dtype: dtype,
		NoData: noDataFor(dtype), OriginX: 100, OriginY: 30, PixelX: 30, PixelY: -30,
	}
	rng := PRNG(s.Seed + 7)
	bands := make([][]float64, nBands)
	for b := 0; b < nBands; b++ {
		bands[b] = make([]float64, s.Width*s.Height)
		for i := range bands[b] {
			// Known formula: affine in elevation + band-dependent term + noise.
			bands[b][i] = 100 + 0.05*dem[i] + float64(b)*25 +
				10*math.Sin(float64(i)*0.013+float64(b)) + rng.Float64()*4
		}
	}
	w, err := raster.Create(dir, m)
	if err != nil {
		return m, nil, err
	}
	for b := 0; b < nBands; b++ {
		valid := make([]bool, s.Width*s.Height)
		for i := range valid {
			valid[i] = true
		}
		if err := writeGridBand(w, b, m, bands[b], valid); err != nil {
			return m, nil, err
		}
	}
	return m, bands, nil
}

// WriteClouds creates a binary cloud mask with roughly CloudFrac coverage.
func WriteClouds(dir string, s Spec) (raster.Meta, []bool, error) {
	m := raster.Meta{
		Width: s.Width, Height: s.Height, Bands: 1,
		TileX: s.TileX, TileY: s.TileY, Dtype: raster.UInt8,
		NoData: 255, OriginX: 100, OriginY: 30, PixelX: 30, PixelY: -30,
	}
	rng := PRNG(s.Seed + 99)
	cloud := make([]bool, s.Width*s.Height)
	target := int(float64(s.Width*s.Height) * s.CloudFrac)
	for placed := 0; placed < target; {
		cx, cy := rng.Intn(s.Width), rng.Intn(s.Height)
		radius := 1 + rng.Intn(4)
		for r := -radius; r <= radius && placed < target; r++ {
			for c := -radius; c <= radius && placed < target; c++ {
				xx, yy := cx+c, cy+r
				if xx < 0 || yy < 0 || xx >= s.Width || yy >= s.Height {
					continue
				}
				if math.Hypot(float64(c), float64(r)) <= float64(radius) &&
					rng.Float64() < 0.8 && !cloud[yy*s.Width+xx] {
					cloud[yy*s.Width+xx] = true
					placed++
				}
			}
		}
	}
	data := make([]float64, len(cloud))
	valid := make([]bool, len(cloud))
	for i := range cloud {
		valid[i] = true
		if cloud[i] {
			data[i] = 1
		}
	}
	w, err := raster.Create(dir, m)
	if err != nil {
		return m, nil, err
	}
	if err := writeGrid(w, m, data, valid); err != nil {
		return m, nil, err
	}
	return m, cloud, nil
}

func writeGrid(w *raster.Writer, m raster.Meta, data []float64, valid []bool) error {
	return writeGridBand(w, 0, m, data, valid)
}

func writeGridBand(w *raster.Writer, band int, m raster.Meta, data []float64, valid []bool) error {
	for br := 0; br < m.BlocksY(); br++ {
		for bc := 0; bc < m.BlocksX(); bc++ {
			x0, y0, x1, y1 := m.BlockRect(br, bc)
			blk := &raster.Block{Br: br, Bc: bc,
				Data:  make([]float64, m.TileY*m.TileX),
				Valid: make([]bool, m.TileY*m.TileX)}
			for r := y0; r < y1; r++ {
				for c := x0; c < x1; c++ {
					li := (r-y0)*m.TileX + (c - x0)
					gi := r*m.Width + c
					blk.Data[li] = data[gi]
					blk.Valid[li] = valid[gi]
				}
			}
			if err := w.WriteBlock(band, blk); err != nil {
				return err
			}
		}
	}
	return nil
}

func noDataFor(d raster.Dtype) float64 {
	switch d {
	case raster.UInt8:
		return 255
	case raster.UInt16:
		return 65535
	case raster.Int16:
		return -32768
	case raster.Float32, raster.Float64:
		return -9999
	default:
		return 0
	}
}
