// Package solar computes solar position (elevation, azimuth) and
// sunrise/sunset using the NOAA solar position algorithm. All angles are in
// degrees unless noted; azimuth is measured clockwise from north.
package solar

import (
	"math"
	"time"
)

const rad = math.Pi / 180
const deg = 180 / math.Pi

// Position describes the sun at one instant.
type Position struct {
	Elevation float64 // degrees above horizon
	Zenith    float64 // degrees from vertical
	Azimuth   float64 // degrees clockwise from north (0..360)
	HourAngle float64 // degrees, 0 at solar noon, negative in the morning
}

// fractionalYearDay returns UTC fractional day of year used by NOAA.
func fractionalYearDay(t time.Time) float64 {
	start := time.Date(t.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
	return t.Sub(start).Hours()/24 + 1
}

// declination returns solar declination in degrees (NOAA formula).
func declination(day float64) float64 {
	return 0.006918 - 0.399912*math.Cos(2*math.Pi*day/365) +
		0.070257*math.Sin(2*math.Pi*day/365) -
		0.006758*math.Cos(4*math.Pi*day/365) +
		0.000907*math.Sin(4*math.Pi*day/365) -
		0.002697*math.Cos(6*math.Pi*day/365) +
		0.00148*math.Sin(6*math.Pi*day/365)
}

// equationOfTime returns minutes (NOAA formula).
func equationOfTime(day float64) float64 {
	b := 2 * math.Pi * (day - 1) / 365
	return 229.18 * (0.000075 + 0.001868*math.Cos(b) - 0.032077*math.Sin(b) -
		0.014615*math.Cos(2*b) - 0.040849*math.Sin(2*b))
}

// SunAt computes the solar position at instant t (UTC) for the given location.
func SunAt(t time.Time, lat, lon float64) Position {
	day := fractionalYearDay(t)
	decl := declination(day) * deg
	eot := equationOfTime(day)
	// True solar time in minutes.
	tst := math.Mod(float64(t.Hour()*60+t.Minute())+float64(t.Second())/60+
		4*lon+eot, 1440)
	ha := (tst/4 - 180) // degrees
	latR, declR, haR := lat*rad, decl*rad, ha*rad
	cosZen := math.Sin(latR)*math.Sin(declR) +
		math.Cos(latR)*math.Cos(declR)*math.Cos(haR)
	cosZen = clamp(cosZen, -1, 1)
	zen := math.Acos(cosZen) * deg
	elev := 90 - zen
	// Azimuth: clockwise from north.
	cosAz := (math.Sin(declR) - math.Sin(latR)*cosZen) /
		(math.Cos(latR) * math.Sin(zen))
	cosAz = clamp(cosAz, -1, 1)
	az := math.Acos(cosAz) * deg
	if ha > 0 {
		az = 360 - az // afternoon sun is in the west
	}
	return Position{Elevation: elev, Zenith: zen, Azimuth: math.Mod(az+360, 360), HourAngle: ha}
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// SunAtHourAngle is a fast variant used when the hour angle is known.
func SunAtHourAngle(ha, lat, decl float64) Position {
	latR, declR, haR := lat*rad, decl*rad, ha*rad
	cosZen := math.Sin(latR)*math.Sin(declR) +
		math.Cos(latR)*math.Cos(declR)*math.Cos(haR)
	cosZen = clamp(cosZen, -1, 1)
	zen := math.Acos(cosZen) * deg
	elev := 90 - zen
	cosAz := (math.Sin(declR) - math.Sin(latR)*cosZen) /
		(math.Cos(latR) * math.Sin(zen))
	cosAz = clamp(cosAz, -1, 1)
	az := math.Acos(cosAz) * deg
	if ha > 0 {
		az = 360 - az
	}
	return Position{Elevation: elev, Zenith: zen, Azimuth: math.Mod(az+360, 360), HourAngle: ha}
}

// DayParams holds the once-a-day solar geometry for one location.
type DayParams struct {
	Declination   float64 // degrees
	SunriseHA     float64 // degrees, negative
	SunsetHA      float64 // degrees, positive
	DaylightHours float64
}

// DayInfo computes declination and sunrise/sunset hour angles. Polar cases
// clamp to the horizon (0 elevation): either full dark or full daylight at
// the geometric horizon.
func DayInfo(t time.Time, lat float64) DayParams {
	day := fractionalYearDay(t)
	decl := declination(day) * deg
	cosH0 := -math.Tan(lat*rad) * math.Tan(decl*rad)
	dp := DayParams{Declination: decl}
	switch {
	case cosH0 >= 1:
		// Sun never rises (polar night).
		dp.SunriseHA, dp.SunsetHA = 0, 0
	case cosH0 <= -1:
		// Midnight sun: sun stays above horizon all day.
		dp.SunriseHA, dp.SunsetHA = -180, 180
		dp.DaylightHours = 24
	default:
		h0 := math.Acos(cosH0) * deg
		dp.SunriseHA, dp.SunsetHA = -h0, h0
		dp.DaylightHours = 2 * h0 / 15
	}
	return dp
}

// HourAngles returns evenly spaced sample hour angles between sunrise and
// sunset (inclusive of the interior steps). n is the number of sub-daily
// samples; the returned slice length is n and each angle is the midpoint of
// its sampling interval, giving simple trapezoid-equivalent integration.
func (d DayParams) HourAngles(n int) []float64 {
	if n <= 0 {
		return nil
	}
	step := (d.SunsetHA - d.SunriseHA) / float64(n)
	out := make([]float64, n)
	for i := range out {
		out[i] = d.SunriseHA + (float64(i)+0.5)*step
	}
	return out
}

// StepHours converts an hour-angle step into hours.
func StepHours(haStep float64) float64 { return math.Abs(haStep) / 15 }
