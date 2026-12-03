package raster

import (
	"encoding/binary"
	"math"
)

func decodeFunc(d Dtype) func(b []byte) float64 {
	switch d {
	case UInt8:
		return func(b []byte) float64 { return float64(b[0]) }
	case Int8:
		return func(b []byte) float64 { return float64(int8(b[0])) }
	case UInt16:
		return func(b []byte) float64 { return float64(binary.LittleEndian.Uint16(b)) }
	case Int16:
		return func(b []byte) float64 { return float64(int16(binary.LittleEndian.Uint16(b))) }
	case UInt32:
		return func(b []byte) float64 { return float64(binary.LittleEndian.Uint32(b)) }
	case Int32:
		return func(b []byte) float64 { return float64(int32(binary.LittleEndian.Uint32(b))) }
	case Float32:
		return func(b []byte) float64 { return float64(math.Float32frombits(binary.LittleEndian.Uint32(b))) }
	case Float64:
		return func(b []byte) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(b)) }
	default:
		panic("unknown dtype")
	}
}

func encodeFunc(d Dtype) func(b []byte, v float64) {
	switch d {
	case UInt8:
		return func(b []byte, v float64) { b[0] = uint8(int64(v)) }
	case Int8:
		return func(b []byte, v float64) { b[0] = byte(int8(int64(v))) }
	case UInt16:
		return func(b []byte, v float64) { binary.LittleEndian.PutUint16(b, uint16(int64(v))) }
	case Int16:
		return func(b []byte, v float64) { binary.LittleEndian.PutUint16(b, uint16(int16(int64(v)))) }
	case UInt32:
		return func(b []byte, v float64) { binary.LittleEndian.PutUint32(b, uint32(int64(v))) }
	case Int32:
		return func(b []byte, v float64) { binary.LittleEndian.PutUint32(b, uint32(int64(v))) }
	case Float32:
		return func(b []byte, v float64) { binary.LittleEndian.PutUint32(b, math.Float32bits(float32(v))) }
	case Float64:
		return func(b []byte, v float64) { binary.LittleEndian.PutUint64(b, math.Float64bits(v)) }
	default:
		panic("unknown dtype")
	}
}

// ConvertStats counts pixels affected by output type conversion.
type ConvertStats struct {
	Truncated uint64 // fractional part discarded when writing an integer type
	Overflow  uint64 // value outside representable range, saturated to min/max
}

// ConvertValue maps a float64 result onto the target dtype with saturation.
// NaN/Inf count as overflow and map to the range extreme.
func ConvertValue(d Dtype, v float64) (out float64, truncated, overflow bool) {
	min, max := d.MinMax()
	if math.IsNaN(v) || math.IsInf(v, 0) || v < min || v > max {
		if math.IsNaN(v) {
			return min, false, true
		}
		if v < 0 || math.IsInf(v, -1) {
			return min, false, true
		}
		return max, false, true
	}
	if !d.IsFloat() {
		t := math.Trunc(v)
		if t != v {
			truncated = true
		}
		return t, truncated, false
	}
	if d == Float32 {
		f := float32(v)
		if math.IsInf(float64(f), 0) {
			if v < 0 {
				return min, false, true
			}
			return max, false, true
		}
		return float64(f), false, false
	}
	return v, false, false
}
