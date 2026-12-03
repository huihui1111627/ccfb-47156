package engine

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"rastertool/raster"
)

// intPager is the int32 analogue of pager for Strahler order slots.
type intPager struct {
	dir      string
	m        raster.Meta
	width    int
	capPages int
	pages    map[uint64]*intPage
	recency  []uint64
	dirty    map[uint64]bool
}

type intPage struct {
	key  uint64
	data []int32
}

func newIntPager(parent, prefix string, m raster.Meta, width, capPages int) (*intPager, error) {
	dir, err := os.MkdirTemp(parent, prefix+"-")
	if err != nil {
		return nil, err
	}
	if capPages < 4 {
		capPages = 4
	}
	return &intPager{dir: dir, m: m, width: width, capPages: capPages,
		pages: map[uint64]*intPage{}, dirty: map[uint64]bool{}}, nil
}

func (p *intPager) remove() { _ = os.RemoveAll(p.dir) }

func (p *intPager) key(br, bc int) uint64 {
	return uint64(br)<<32 | uint64(uint32(bc))
}

func (p *intPager) path(k uint64) string {
	br, bc := int(k>>32), int(uint32(k))
	return filepath.Join(p.dir, tileName(br, bc))
}

func (p *intPager) cellBase(c, r int) (*intPage, int, error) {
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

func (p *intPager) loadPage(k uint64) (*intPage, error) {
	n := p.m.TileX * p.m.TileY * p.width
	data := make([]int32, n)
	raw, err := os.ReadFile(p.path(k))
	if err == nil {
		for i := range data {
			data[i] = int32(binary.LittleEndian.Uint32(raw[i*4:]))
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	pg := &intPage{key: k, data: data}
	p.pages[k] = pg
	if len(p.recency) >= p.capPages {
		if err := p.evict(); err != nil {
			return nil, err
		}
	}
	p.recency = append(p.recency, k)
	return pg, nil
}

func (p *intPager) touch(k uint64) {
	for i, x := range p.recency {
		if x == k {
			p.recency = append(p.recency[:i], p.recency[i+1:]...)
			break
		}
	}
	p.recency = append(p.recency, k)
}
func (p *intPager) markDirty(c, r int) {
	br, bc := r/p.m.TileY, c/p.m.TileX
	p.dirty[p.key(br, bc)] = true
}

func (p *intPager) evict() error {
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

func (p *intPager) writePage(k uint64) error {
	pg := p.pages[k]
	raw := make([]byte, len(pg.data)*4)
	for i, v := range pg.data {
		binary.LittleEndian.PutUint32(raw[i*4:], uint32(v))
	}
	return os.WriteFile(p.path(k), raw, 0o644)
}

func (p *intPager) flush() error {
	for k := range p.dirty {
		if !p.dirty[k] {
			continue
		}
		pg, ok := p.pages[k]
		if !ok {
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

func (p *intPager) writePageK(k uint64, pg *intPage) error {
	raw := make([]byte, len(pg.data)*4)
	for i, v := range pg.data {
		binary.LittleEndian.PutUint32(raw[i*4:], uint32(v))
	}
	return os.WriteFile(p.path(k), raw, 0o644)
}
