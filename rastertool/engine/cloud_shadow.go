package engine

import (
	"math"
	"rastertool/raster"
)

// Cloud / shadow mask codes written to the output dataset.
const (
	MaskClear  = 0
	MaskCloud  = 1
	MaskShadow = 2
)

// CloudShadow projects the ground shadow of every cloud pixel and marks both
// clouds and shadows as unusable.
//
// The cloud mask input uses 1 = cloud. For a cloud top at height h above the
// terrain, the shadow is displaced opposite the sun by ground distance
//
//	d = h / tan(elevation)
//
// along azimuth (azimuth+180°). The ray is rasterized with unit sub-pixel
// steps (DDA), sampling the DEM when present so the shadow stops where
// terrain rises into the ray; without a DEM a flat earth is assumed. Because
// every cloud ray writes through the shared block cache, a shadow landing in
// another tile is recorded identically to the whole-scene computation.
func CloudShadow(cloudReader *raster.Reader, demReader *raster.Reader,
	out *raster.Writer, sunElev, sunAz, cloudHeight float64) (uint64, uint64, error) {
	m := cloudReader.Meta
	cloudCache := raster.NewCache(cloudReader, 16)
	outCache := raster.NewCache(out, 16)
	var demCache *raster.Cache
	if demReader != nil {
		demCache = raster.NewCache(demReader, 16)
	}
	px := math.Abs(m.PixelX)
	if px == 0 {
		px = 1
	}
	py := math.Abs(m.PixelY)
	if py == 0 {
		py = px
	}

	// Shadow points away from the sun.
	azRad := (sunAz + 180) * math.Pi / 180
	groundDist := cloudHeight / math.Tan(sunElev*math.Pi/180)
	dxGround := math.Cos(azRad) * groundDist
	dyGround := math.Sin(azRad) * groundDist
	// Convert ground displacement to pixel columns/rows.
	stepC := dxGround / px
	stepR := dyGround / py
	rayLen := math.Hypot(stepC, stepR)

	var nCloud, nShadow uint64

	// First mark all clouds, then cast rays. Deterministic raster order.
	for br := 0; br < m.BlocksY(); br++ {
		for bc := 0; bc < m.BlocksX(); bc++ {
			x0, y0, x1, y1 := m.BlockRect(br, bc)
			win := raster.NewWindow(cloudCache, 0, x0, y0, m.TileX, m.TileY)
			for r := y0; r < y1; r++ {
				for c := x0; c < x1; c++ {
					v, ok := win.At(c-x0, r-y0)
					if ok && v >= 0.5 {
						setMask(outCache, m, c, r, MaskCloud)
						nCloud++
					}
				}
			}
		}
	}
	outCache.Flush()

	// DDA along each cloud ray, unit sub-pixel steps.
	nSteps := int(math.Ceil(rayLen)) + 1
	if nSteps < 1 {
		nSteps = 1
	}
	for br := 0; br < m.BlocksY(); br++ {
		for bc := 0; bc < m.BlocksX(); bc++ {
			x0, y0, x1, y1 := m.BlockRect(br, bc)
			win := raster.NewWindow(cloudCache, 0, x0, y0, m.TileX, m.TileY)
			for r := y0; r < y1; r++ {
				for c := x0; c < x1; c++ {
					v, ok := win.At(c-x0, r-y0)
					if !ok || v < 0.5 {
						continue
					}
					var baseZ float64
					haveZ := false
					if demCache != nil {
						if z, zok := demAt(demCache, c, r, m); zok {
							baseZ, haveZ = z, true
						}
					}
					cloudTop := baseZ + cloudHeight
					for s := 1; s <= nSteps; s++ {
						t := float64(s)
						pc := float64(c) + stepC*t/float64(nSteps)
						pr := float64(r) + stepR*t/float64(nSteps)
						ic, ir := int(math.Round(pc)), int(math.Round(pr))
						if !inBounds(m, ic, ir) {
							break
						}
						// Terrain occlusion: ray height above the start cell
						// drops linearly from cloudHeight to 0 along the ray.
						if haveZ {
							rayZ := cloudTop - cloudHeight*(t/float64(nSteps))
							if gz, ok := demAt(demCache, ic, ir, m); ok && gz >= rayZ {
								break
							}
						}
						cur, curOK := getMask(outCache, m, ic, ir)
						if !curOK || cur == MaskClear {
							setMask(outCache, m, ic, ir, MaskShadow)
							nShadow++
						}
					}
				}
			}
		}
	}
	outCache.Flush()
	return nCloud, nShadow, nil
}

func demAt(cache *raster.Cache, c, r int, m raster.Meta) (float64, bool) {
	blk, err := cache.Get(0, r/m.TileY, c/m.TileX)
	if err != nil {
		panic(err)
	}
	ly, lx := r%m.TileY, c%m.TileX
	idx := ly*m.TileX + lx
	return blk.Data[idx], blk.Valid[idx]
}

func setMask(cache *raster.Cache, m raster.Meta, c, r int, code int) {
	br, bc := r/m.TileY, c/m.TileX
	blk, _ := cache.Get(0, br, bc)
	ly, lx := r%m.TileY, c%m.TileX
	idx := ly*m.TileX + lx
	// Clouds take precedence over shadows.
	if blk.Valid[idx] && int(blk.Data[idx]) == MaskCloud && code == MaskShadow {
		return
	}
	blk.Data[idx] = float64(code)
	blk.Valid[idx] = true
	if err := cache.Put(0, blk); err != nil {
		panic(err)
	}
}

func getMask(cache *raster.Cache, m raster.Meta, c, r int) (int, bool) {
	br, bc := r/m.TileY, c/m.TileX
	blk, _ := cache.Get(0, br, bc)
	ly, lx := r%m.TileY, c%m.TileX
	idx := ly*m.TileX + lx
	// blk.Valid is the source of truth: a sparse/NoData cell (clear) reads
	// invalid even though its on-disk byte equals the NoData value.
	return int(blk.Data[idx]), blk.Valid[idx]
}
