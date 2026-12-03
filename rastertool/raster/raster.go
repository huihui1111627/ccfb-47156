// Package raster implements a chunked (tiled) on-disk raster format and
// cached block access. A dataset is a directory containing metadata.json plus
// one raw binary file per (band, block-row, block-col). Missing block files
// mean every pixel of the block is NoData, which lets sparse outputs (e.g.
// cloud masks) take almost no space.
package raster

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Meta describes a dataset. Pixel (c, r) occupies ground position
//
//	x = OriginX + (c + 0.5) * PixelX, y = OriginY + (r + 0.5) * PixelY.
type Meta struct {
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Bands   int     `json:"bands"`
	TileX   int     `json:"tile_x"`
	TileY   int     `json:"tile_y"`
	Dtype   Dtype   `json:"dtype"`
	NoData  float64 `json:"no_data"`
	OriginX float64 `json:"origin_x"`
	OriginY float64 `json:"origin_y"`
	PixelX  float64 `json:"pixel_x"` // ground units per pixel, +east
	PixelY  float64 `json:"pixel_y"` // ground units per pixel, +south (usually negative)
}

// BlocksX / BlocksY give the number of tiles along each axis.
func (m Meta) BlocksX() int     { return (m.Width + m.TileX - 1) / m.TileX }
func (m Meta) BlocksY() int     { return (m.Height + m.TileY - 1) / m.TileY }
func (m Meta) TotalBlocks() int { return m.BlocksX() * m.BlocksY() }

// BlockRect returns the pixel rectangle covered by a tile.
func (m Meta) BlockRect(br, bc int) (x0, y0, x1, y1 int) {
	x0 = bc * m.TileX
	y0 = br * m.TileY
	x1 = x0 + m.TileX
	y1 = y0 + m.TileY
	if x1 > m.Width {
		x1 = m.Width
	}
	if y1 > m.Height {
		y1 = m.Height
	}
	return
}

// LonLat returns the geographic longitude/latitude of a pixel center.
func (m Meta) LonLat(c, r int) (lon, lat float64) {
	return m.OriginX + (float64(c)+0.5)*m.PixelX,
		m.OriginY + (float64(r)+0.5)*m.PixelY
}

// Block holds one tile of one band in float64, padded to TileY*TileX.
// Valid marks pixels that exist and are not NoData.
type Block struct {
	Br, Bc int
	Data   []float64
	Valid  []bool
}

func blockName(band, br, bc int) string {
	return fmt.Sprintf("b%d_r%05d_c%05d.raw", band, br, bc)
}

// IOStats counts physical block traffic.
type IOStats struct {
	BlocksRead    uint64
	BlocksWritten uint64
}

// Reader opens an existing dataset for tiled reads.
type Reader struct {
	Dir  string
	Meta Meta
	Stat IOStats
}

func Open(dir string) (*Reader, error) {
	b, err := os.ReadFile(filepath.Join(dir, "metadata.json"))
	if err != nil {
		return nil, err
	}
	var m Meta
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if m.TileX <= 0 || m.TileY <= 0 || m.Bands <= 0 || m.Width <= 0 || m.Height <= 0 {
		return nil, fmt.Errorf("invalid metadata in %s", dir)
	}
	return &Reader{Dir: dir, Meta: m}, nil
}

// ReadBlock loads one tile. A missing file yields an all-invalid block.
func (r *Reader) ReadBlock(band, br, bc int) (*Block, error) {
	m := r.Meta
	x0, y0, x1, y1 := m.BlockRect(br, bc)
	blk := &Block{Br: br, Bc: bc,
		Data:  make([]float64, m.TileY*m.TileX),
		Valid: make([]bool, m.TileY*m.TileX)}
	path := filepath.Join(r.Dir, blockName(band, br, bc))
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return blk, nil
	}
	if err != nil {
		return nil, err
	}
	need := m.TileY * m.TileX * m.Dtype.Size()
	if len(raw) < need {
		return nil, fmt.Errorf("%s: truncated block file (have %d bytes, need %d)", path, len(raw), need)
	}
	r.Stat.BlocksRead++
	dec := decodeFunc(m.Dtype)
	tx := m.TileX
	for yy := y0; yy < y1; yy++ {
		for xx := x0; xx < x1; xx++ {
			off := ((yy-y0)*tx + (xx - x0)) * m.Dtype.Size()
			v := dec(raw[off:])
			idx := (yy-y0)*tx + (xx - x0)
			if v == m.NoData || (m.Dtype.IsFloat() && isNaN(v)) {
				continue
			}
			blk.Data[idx] = v
			blk.Valid[idx] = true
		}
	}
	return blk, nil
}

// Writer creates (or overwrites) a dataset.
type Writer struct {
	Dir  string
	Meta Meta
	Stat IOStats
}

func Create(dir string, m Meta) (*Writer, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "metadata.json"), b, 0o644); err != nil {
		return nil, err
	}
	return &Writer{Dir: dir, Meta: m}, nil
}

// WriteBlock stores one tile using the canonical full-tile layout
// (TileY*TileX values, edge padding = NoData). Fully invalid blocks are
// removed so they remain sparse.
func (w *Writer) WriteBlock(band int, blk *Block) error {
	m := w.Meta
	x0, y0, x1, y1 := m.BlockRect(blk.Br, blk.Bc)
	enc := encodeFunc(m.Dtype)
	stride := m.TileX * m.Dtype.Size()
	buf := make([]byte, m.TileY*stride)
	// Prefill the entire buffer (edge padding included) with NoData.
	for i := 0; i < m.TileY*m.TileX; i++ {
		enc(buf[i*m.Dtype.Size():], m.NoData)
	}
	allInvalid := true
	for yy := y0; yy < y1; yy++ {
		for xx := x0; xx < x1; xx++ {
			li := (yy-y0)*m.TileX + (xx - x0)
			if !blk.Valid[li] {
				continue
			}
			allInvalid = false
			off := (yy-y0)*stride + (xx-x0)*m.Dtype.Size()
			enc(buf[off:], blk.Data[li])
		}
	}
	path := filepath.Join(w.Dir, blockName(band, blk.Br, blk.Bc))
	if allInvalid {
		err := os.Remove(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	w.Stat.BlocksWritten++
	return os.WriteFile(path, buf, 0o644)
}

// ReadBlock reads back a tile previously written (or missing => invalid).
func (w *Writer) ReadBlock(band, br, bc int) (*Block, error) {
	m := w.Meta
	x0, y0, x1, y1 := m.BlockRect(br, bc)
	blk := &Block{Br: br, Bc: bc,
		Data:  make([]float64, m.TileY*m.TileX),
		Valid: make([]bool, m.TileY*m.TileX)}
	path := filepath.Join(w.Dir, blockName(band, br, bc))
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return blk, nil
	}
	if err != nil {
		return nil, err
	}
	w.Stat.BlocksRead++
	dec := decodeFunc(m.Dtype)
	for yy := y0; yy < y1; yy++ {
		for xx := x0; xx < x1; xx++ {
			off := ((yy-y0)*m.TileX + (xx - x0)) * m.Dtype.Size()
			v := dec(raw[off:])
			idx := (yy-y0)*m.TileX + (xx - x0)
			if v == m.NoData || (m.Dtype.IsFloat() && isNaN(v)) {
				continue
			}
			blk.Data[idx] = v
			blk.Valid[idx] = true
		}
	}
	return blk, nil
}

func isNaN(v float64) bool { return v != v }
