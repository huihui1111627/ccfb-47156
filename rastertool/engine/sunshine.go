package engine

import (
	"math"
	"rastertool/raster"
	"rastertool/solar"
	"time"
)

// Sunshine computes daily insolation duration in hours for every DEM cell.
//
// The day between geometric sunrise and sunset is split into samples hourly
// angles. At each sample the sun position comes from the NOAA algorithm; a
// cell is sunlit only if no terrain blocks the ray toward the sun. The ray is
// marched outward in ground steps of roughly one pixel, sampling the DEM
// through the block cache, so an obstructing ridge may live in a tile far
// away. Both this and the reference implementation use identical steps and
// therefore agree pixel for pixel.
func Sunshine(demReader *raster.Reader, date time.Time, samples int,
	out *raster.Writer) (float64, error) {
	m := demReader.Meta
	demCache := raster.NewCache(demReader, 16)
	px := math.Abs(m.PixelX)
	if px == 0 {
		px = 1
	}
	py := math.Abs(m.PixelY)
	if py == 0 {
		py = px
	}

	for br := 0; br < m.BlocksY(); br++ {
		for bc := 0; bc < m.BlocksX(); bc++ {
			x0, y0, x1, y1 := m.BlockRect(br, bc)
			blk := &raster.Block{Br: br, Bc: bc,
				Data:  make([]float64, m.TileY*m.TileX),
				Valid: make([]bool, m.TileY*m.TileX)}
			for r := y0; r < y1; r++ {
				for c := x0; c < x1; c++ {
					z, ok := demAt(demCache, c, r, m)
					if !ok {
						continue
					}
					lon, lat := m.LonLat(c, r)
					hours := sunshineAt(demCache, m, c, r, z, lat, lon, date, samples, px, py)
					li := (r-y0)*m.TileX + (c - x0)
					blk.Data[li], blk.Valid[li] = hours, true
				}
			}
			if err := out.WriteBlock(0, blk); err != nil {
				return 0, err
			}
		}
	}
	return 24, nil
}

func sunshineAt(cache *raster.Cache, m raster.Meta, c, r int, z,
	lat, lon float64, date time.Time, samples int, px, py float64) float64 {
	day := solar.DayInfo(date, lat)
	if day.SunriseHA == 0 && day.SunsetHA == 0 && day.DaylightHours == 0 {
		return 0 // polar night
	}
	angles := day.HourAngles(samples)
	stepHA := (day.SunsetHA - day.SunriseHA) / float64(samples)
	hoursPerSample := math.Abs(stepHA) / 15
	decl := day.Declination

	var lit float64
	for _, ha := range angles {
		pos := solar.SunAtHourAngle(ha, lat, decl)
		if pos.Elevation <= 0 {
			continue
		}
		if !terrainShaded(cache, m, c, r, z, pos, px, py) {
			lit += hoursPerSample
		}
	}
	return lit
}

// terrainShaded marches toward the sun in ~1-pixel ground steps and compares
// the ray height against the terrain profile.
func terrainShaded(cache *raster.Cache, m raster.Meta, c, r int, z float64,
	pos solar.Position, px, py float64) bool {
	elevRad := pos.Elevation * math.Pi / 180
	azRad := pos.Azimuth * math.Pi / 180
	// Horizontal unit vector toward the sun in ground units.
	ux, uy := math.Cos(azRad), math.Sin(azRad)
	tanE := math.Tan(elevRad)
	if tanE <= 0 {
		return true
	}

	// Maximum search distance: far enough that even the tallest possible
	// terrain cannot block; use scene diagonal as a hard bound.
	maxDist := math.Hypot(float64(m.Width)*px, float64(m.Height)*py)
	dist := math.Min(px, py) // start one pixel away
	for dist <= maxDist {
		gx := float64(c)*px + ux*dist
		gy := float64(r)*py + uy*dist
		ic := int(math.Floor(gx/px + 0.5))
		ir := int(math.Floor(gy/py + 0.5))
		if !inBounds(m, ic, ir) {
			return false
		}
		gz, ok := demAt(cache, ic, ir, m)
		if ok {
			rayHeight := z + dist*tanE
			if gz > rayHeight {
				return true
			}
		}
		dist += math.Min(px, py)
	}
	return false
}
