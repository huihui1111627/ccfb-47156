package engine

import (
	"rastertool/raster"
)

func readFlow(cache *raster.Cache, c, r int, m raster.Meta) (float64, bool) {
	blk, err := cache.Get(0, r/m.TileY, c/m.TileX)
	if err != nil {
		panic(err)
	}
	ly, lx := r%m.TileY, c%m.TileX
	idx := ly*m.TileX + lx
	return blk.Data[idx], blk.Valid[idx]
}

func decodeFlow(code float64) int {
	v := int(code)
	for k := 0; k < 8; k++ {
		if dirCode[k] == v {
			return k
		}
	}
	return -1
}

func tileName(br, bc int) string {
	return "r" + pad5(br) + "_c" + pad5(bc) + ".raw"
}

func pad5(v int) string {
	s := []byte("00000")
	for i := 4; i >= 0; i-- {
		s[i] = byte('0' + v%10)
		v /= 10
	}
	return string(s)
}

func scratchMeta(m raster.Meta) raster.Meta {
	mm := m
	mm.Bands = 1
	mm.Dtype = raster.Float64
	mm.NoData = -9999
	return mm
}
