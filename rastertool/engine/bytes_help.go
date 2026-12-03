package engine

import (
	"encoding/binary"
	"math"
)

func putFloat64Bytes(b []byte, v float64) {
	binary.LittleEndian.PutUint64(b, math.Float64bits(v))
}
