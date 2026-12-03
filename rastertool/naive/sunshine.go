package naive

import (
	"math"
	"rastertool/engine"
	"rastertool/raster"
	"rastertool/solar"
	"time"
)

// Meta re-exports raster metadata for callers.
type Meta = raster.Meta

// Sunshine is the full-grid reference for engine.Sunshine. It must use the
// same hour-angle samples and ray march so results match pixel for pixel.
func Sunshine(dem *Grid, m Meta, date time.Time, samples int) *Grid {
	px := math.Abs(m.PixelX)
	if px == 0 {
		px = 1
	}
	py := math.Abs(m.PixelY)
	if py == 0 {
		py = px
	}
	out := NewGrid(dem.W, dem.H)
	for r := 0; r < dem.H; r++ {
		for c := 0; c < dem.W; c++ {
			i := dem.idx(c, r)
			if !dem.Valid[i] {
				continue
			}
			_, lat := m.LonLat(c, r)
			day := solar.DayInfo(date, lat)
			if day.SunriseHA == 0 && day.SunsetHA == 0 && day.DaylightHours == 0 {
				out.Data[i], out.Valid[i] = 0, true
				continue
			}
			angles := day.HourAngles(samples)
			stepHA := (day.SunsetHA - day.SunriseHA) / float64(samples)
			hoursPerSample := math.Abs(stepHA) / 15
			var lit float64
			for _, ha := range angles {
				pos := solar.SunAtHourAngle(ha, lat, day.Declination)
				if pos.Elevation <= 0 {
					continue
				}
				if !shaded(dem, c, r, dem.Data[i], pos, px, py) {
					lit += hoursPerSample
				}
			}
			out.Data[i], out.Valid[i] = lit, true
		}
	}
	return out
}

func shaded(dem *Grid, c, r int, z float64, pos solar.Position, px, py float64) bool {
	elevRad := pos.Elevation * math.Pi / 180
	azRad := pos.Azimuth * math.Pi / 180
	ux, uy := math.Cos(azRad), math.Sin(azRad)
	tanE := math.Tan(elevRad)
	if tanE <= 0 {
		return true
	}
	maxDist := math.Hypot(float64(dem.W)*px, float64(dem.H)*py)
	dist := math.Min(px, py)
	for dist <= maxDist {
		gx := float64(c)*px + ux*dist
		gy := float64(r)*py + uy*dist
		ic := int(math.Floor(gx/px + 0.5))
		ir := int(math.Floor(gy/py + 0.5))
		if !inBounds(dem, ic, ir) {
			return false
		}
		ii := dem.idx(ic, ir)
		if dem.Valid[ii] {
			rayHeight := z + dist*tanE
			if dem.Data[ii] > rayHeight {
				return true
			}
		}
		dist += math.Min(px, py)
	}
	return false
}

// TopoCorrect is the full-grid C-correction reference.
func TopoCorrect(band, slope, aspect *Grid, sunElev, sunAz float64, method string) (*Grid, engine.TopoStats) {
	n := 0
	var sL, sC, sLL, sCC, sLC float64
	cosZen := math.Cos((90 - sunElev) * math.Pi / 180)
	for i := 0; i < band.W*band.H; i++ {
		if !band.Valid[i] || !slope.Valid[i] || !aspect.Valid[i] {
			continue
		}
		cosi := engine.IncidenceCosinePub(slope.Data[i], aspect.Data[i], sunElev, sunAz)
		L := band.Data[i]
		n++
		sL += L
		sC += cosi
		sLL += L * L
		sCC += cosi * cosi
		sLC += L * cosi
	}
	c := 0.0
	if n > 0 && method != "cosine" {
		meanL, meanC := sL/float64(n), sC/float64(n)
		cov := sLC/float64(n) - meanL*meanC
		vcc := sCC/float64(n) - meanC*meanC
		if vcc > 0 {
			b := cov / vcc
			a := meanL - b*meanC
			if b != 0 {
				c = a / b
			}
		}
	}
	if c < 0 {
		c = 0
	}
	out := NewGrid(band.W, band.H)
	var sA, sAA, sAC float64
	for i := 0; i < band.W*band.H; i++ {
		if !band.Valid[i] || !slope.Valid[i] || !aspect.Valid[i] {
			continue
		}
		cosi := engine.IncidenceCosinePub(slope.Data[i], aspect.Data[i], sunElev, sunAz)
		L := band.Data[i]
		var corr float64
		if method == "cosine" {
			corr = L * cosZen / math.Max(cosi, 1e-6)
		} else {
			corr = L * (cosZen + c) / math.Max(cosi+c, 1e-6)
		}
		out.Data[i], out.Valid[i] = corr, true
		sA += corr
		sAA += corr * corr
		sAC += corr * cosi
	}
	st := engine.TopoStats{}
	if n > 0 {
		nf := float64(n)
		mL, mA := sL/nf, sA/nf
		st.ValidPixels = uint64(n)
		st.MeanBefore, st.MeanAfter = mL, mA
		st.StdBefore = math.Sqrt(math.Max(0, sLL/nf-mL*mL))
		st.StdAfter = math.Sqrt(math.Max(0, sAA/nf-mA*mA))
		st.SlopeCorrelation = pearson(nf, sL, sC, sLC, sLL, sCC)
		st.SlopeCorrelationA = pearson(nf, sA, sC, sAC, sAA, sCC)
		st.C = c
	}
	return out, st
}

func pearson(n, sx, sy, sxy, sxx, syy float64) float64 {
	mx, my := sx/n, sy/n
	cov := sxy/n - mx*my
	vx := sxx/n - mx*mx
	vy := syy/n - my*my
	if vx <= 0 || vy <= 0 {
		return 0
	}
	return cov / math.Sqrt(vx*vy)
}
