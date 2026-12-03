package engine

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"rastertool/raster"
)

// pager is a block-paged array with an LRU write-back window. Each logical
// page holds one tile's worth of cells times `width` values per cell. Only
// `capPages` pages are resident; evicted dirty pages are written to dir. This
// lets the streaming hydrology keep its working set in memory while the full
// per-cell state stays bounded and can exceed RAM.
type pager struct {
	dir      string
	m        raster.Meta
	width    int // values per cell (8 for direction slots)
	capPages int
	pages    map[uint64]*page
	recency  []uint64 // page keys, least recent first
	dirty    map[uint64]bool
}

type page struct {
	key  uint64
	data []float64
}

func newPager(parent, prefix string, m raster.Meta, width, capPages int) (*pager, error) {
	dir, err := os.MkdirTemp(parent, prefix+"-")
	if err != nil {
		return nil, err
	}
	if capPages < 4 {
		capPages = 4
	}
	return &pager{
		dir: dir, m: m, width: width, capPages: capPages,
		pages: map[uint64]*page{}, dirty: map[uint64]bool{},
	}, nil
}

func (p *pager) remove() { _ = os.RemoveAll(p.dir) }

func (p *pager) key(br, bc int) uint64 {
	return uint64(br)<<32 | uint64(uint32(bc))
}

func (p *pager) path(k uint64) string {
	br, bc := int(k>>32), int(uint32(k))
	return filepath.Join(p.dir, tileName(br, bc))
}

// cellBase returns the resident page and the per-cell offset inside it.
func (p *pager) cellBase(c, r int) (*page, int, error) {
	br, bc := r/p.m.TileY, c/p.m.TileX
	ly, lx := r%p.m.TileY, c%p.m.TileX
	k := p.key(br, bc)
	pg, ok := p.pages[k]
	if !ok {
		var err error
		pg, err = p.loadPage(k)
		if err != nil {
			return nil, 0, err
		}
	}
	p.touch(k)
	return pg, (ly*p.m.TileX + lx) * p.width, nil
}

func (p *pager) loadPage(k uint64) (*page, error) {
	n := p.m.TileX * p.m.TileY * p.width
	data := make([]float64, n)
	raw, err := os.ReadFile(p.path(k))
	if err == nil {
		for i := range data {
			data[i] = math.Float64frombits(binary.LittleEndian.Uint64(raw[i*8:]))
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	pg := &page{key: k, data: data}
	p.pages[k] = pg
	if len(p.recency) >= p.capPages {
		if err := p.evict(); err != nil {
			return nil, err
		}
	}
	p.recency = append(p.recency, k)
	return pg, nil
}

func (p *pager) touch(k uint64) {
	found := false
	for i, x := range p.recency {
		if x == k {
			p.recency = append(p.recency[:i], p.recency[i+1:]...)
			found = true
			break
		}
	}
	_ = found
	p.recency = append(p.recency, k)
}

func (p *pager) markDirty(c, r int) {
	br, bc := r/p.m.TileY, c/p.m.TileY
	p.dirty[p.key(br, bc)] = true
}

func (p *pager) evict() error {
	if len(p.recency) == 0 {
		return nil
	}
	victim := p.recency[0]
	p.recency = p.recency[1:]
	if p.dirty[victim] {
		if err := p.writePage(victim); err != nil {
			return err
		}
		delete(p.dirty, victim)
	}
	delete(p.pages, victim)
	return nil
}

func (p *pager) writePage(k uint64) error {
	pg := p.pages[k]
	raw := make([]byte, len(pg.data)*8)
	for i, v := range pg.data {
		binary.LittleEndian.PutUint64(raw[i*8:], math.Float64bits(v))
	}
	return os.WriteFile(p.path(k), raw, 0o644)
}

// flush writes back every resident dirty page.
func (p *pager) flush() error {
	for k := range p.dirty {
		if !p.dirty[k] {
			continue
		}
		pg, ok := p.pages[k]
		if !ok {
			// Already evicted and written back.
			delete(p.dirty, k)
			continue
		}
		if err := p.writePageK(k, pg); err != nil {
			return err
		}
		delete(p.dirty, k)
	}
	return nil
}

func (p *pager) writePageK(k uint64, pg *page) error {
	raw := make([]byte, len(pg.data)*8)
	for i, v := range pg.data {
		putFloat64Bytes(raw[i*8:], v)
	}
	return os.WriteFile(p.path(k), raw, 0o644)
}
