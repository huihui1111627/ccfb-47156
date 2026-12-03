package raster

import (
	"fmt"
	"math"
)

// Dtype identifies the on-disk pixel storage type.
type Dtype int

const (
	UInt8 Dtype = iota
	UInt16
	UInt32
	Int8
	Int16
	Int32
	Float32
	Float64
)

func (d Dtype) Size() int {
	switch d {
	case UInt8, Int8:
		return 1
	case UInt16, Int16:
		return 2
	case UInt32, Int32, Float32:
		return 4
	case Float64:
		return 8
	default:
		panic(fmt.Sprintf("unknown dtype %d", d))
	}
}

func (d Dtype) String() string {
	switch d {
	case UInt8:
		return "uint8"
	case UInt16:
		return "uint16"
	case UInt32:
		return "uint32"
	case Int8:
		return "int8"
	case Int16:
		return "int16"
	case Int32:
		return "int32"
	case Float32:
		return "float32"
	case Float64:
		return "float64"
	default:
		return "invalid"
	}
}

func ParseDtype(s string) (Dtype, error) {
	switch s {
	case "uint8":
		return UInt8, nil
	case "uint16":
		return UInt16, nil
	case "uint32":
		return UInt32, nil
	case "int8":
		return Int8, nil
	case "int16":
		return Int16, nil
	case "int32":
		return Int32, nil
	case "float32":
		return Float32, nil
	case "float64":
		return Float64, nil
	default:
		return 0, fmt.Errorf("unknown dtype %q", s)
	}
}

// IsFloat reports whether the type is a floating-point type.
func (d Dtype) IsFloat() bool { return d == Float32 || d == Float64 }

// MinMax returns the representable numeric range of the type.
func (d Dtype) MinMax() (float64, float64) {
	switch d {
	case UInt8:
		return 0, math.MaxUint8
	case UInt16:
		return 0, math.MaxUint16
	case UInt32:
		return 0, math.MaxUint32
	case Int8:
		return math.MinInt8, math.MaxInt8
	case Int16:
		return math.MinInt16, math.MaxInt16
	case Int32:
		return math.MinInt32, math.MaxInt32
	case Float32:
		return -math.MaxFloat32, math.MaxFloat32
	case Float64:
		return -math.MaxFloat64, math.MaxFloat64
	default:
		panic("unknown dtype")
	}
}
