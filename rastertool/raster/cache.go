package raster

import (
	"container/list"
	"errors"
	"os"
	"path/filepath"
)

var errReadOnly = errors.New("cache is backed by a read-only store")

// BlockReader serves tiles.
type BlockReader interface {
	ReadBlock(band, br, bc int) (*Block, error)
	MetaInfo() Meta
}

// BlockWriter persists tiles.
type BlockWriter interface {
	WriteBlock(band int, b *Block) error
	MetaInfo() Meta
}

// BlockStore both serves and persists tiles (scratch datasets, writers).
type BlockStore interface {
	BlockReader
	BlockWriter
}

func (r *Reader) MetaInfo() Meta { return r.Meta }
func (w *Writer) MetaInfo() Meta { return w.Meta }

// ScratchStore is a temporary single-band dataset under a working directory.
type ScratchStore struct {
	Dir  string
	M    Meta
	Stat IOStats
}

func NewScratch(parent string, m Meta) (*ScratchStore, error) {
	dir, err := os.MkdirTemp(parent, "scratch-")
	if err != nil {
		return nil, err
	}
	m.Bands = 1
	return &ScratchStore{Dir: dir, M: m}, nil
}

func (s *ScratchStore) MetaInfo() Meta { return s.M }

func (s *ScratchStore) ReadBlock(band, br, bc int) (*Block, error) {
	m := s.M
	x0, y0, x1, y1 := m.BlockRect(br, bc)
	blk := &Block{Br: br, Bc: bc,
		Data: make([]float64, m.TileY*m.TileX), Valid: make([]bool, m.TileY*m.TileX)}
	path := filepath.Join(s.Dir, blockName(0, br, bc))
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return blk, nil
	}
	if err != nil {
		return nil, err
	}
	s.Stat.BlocksRead++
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

func (s *ScratchStore) WriteBlock(band int, blk *Block) error {
	m := s.M
	x0, y0, x1, y1 := m.BlockRect(blk.Br, blk.Bc)
	enc := encodeFunc(m.Dtype)
	stride := m.TileX * m.Dtype.Size()
	buf := make([]byte, m.TileY*stride)
	for i := 0; i < m.TileY*m.TileX; i++ {
		enc(buf[i*m.Dtype.Size():], m.NoData)
	}
	for yy := y0; yy < y1; yy++ {
		for xx := x0; xx < x1; xx++ {
			li := (yy-y0)*m.TileX + (xx - x0)
			off := (yy-y0)*stride + (xx-x0)*m.Dtype.Size()
			if blk.Valid[li] {
				enc(buf[off:], blk.Data[li])
			}
		}
	}
	s.Stat.BlocksWritten++
	return os.WriteFile(filepath.Join(s.Dir, blockName(0, blk.Br, blk.Bc)), buf, 0o644)
}

func (s *ScratchStore) Remove() { _ = os.RemoveAll(s.Dir) }

// cacheKey identifies a tile of a store.
type cacheKey struct {
	band, br, bc int
}

type cacheEntry struct {
	key   cacheKey
	block *Block
	dirty bool
}

// Cache is an LRU tile cache in front of a BlockReader. When the underlying
// store also implements BlockWriter, dirty evictions are written back, so
// algorithms can treat it as an in-memory window over data much larger than
// RAM; a read-only store makes Put/Flush return an error.
type Cache struct {
	store   BlockReader
	writer  BlockWriter // nil when the store is read-only
	cap     int
	ll      *list.List
	items   map[cacheKey]*list.Element
	reads   uint64 // cache hits + misses served to callers
	misses  uint64
	evicted uint64
}

func NewCache(store BlockReader, capacity int) *Cache {
	if capacity < 9 {
		capacity = 9 // at least a 3x3 halo neighborhood
	}
	c := &Cache{store: store, cap: capacity, ll: list.New(),
		items: make(map[cacheKey]*list.Element)}
	if bw, ok := store.(BlockWriter); ok {
		c.writer = bw
	}
	return c
}

// Writable reports whether Put/Flush are supported.
func (c *Cache) Writable() bool { return c.writer != nil }

func (c *Cache) Get(band, br, bc int) (*Block, error) {
	k := cacheKey{band, br, bc}
	if el, ok := c.items[k]; ok {
		c.ll.MoveToFront(el)
		c.reads++
		return el.Value.(*cacheEntry).block, nil
	}
	blk, err := c.store.ReadBlock(band, br, bc)
	if err != nil {
		return nil, err
	}
	c.misses++
	c.reads++
	el := c.ll.PushFront(&cacheEntry{key: k, block: blk})
	c.items[k] = el
	for c.ll.Len() > c.cap {
		oldest := c.ll.Back()
		ent := oldest.Value.(*cacheEntry)
		if ent.dirty {
			if err := c.writer.WriteBlock(ent.key.band, ent.block); err != nil {
				return nil, err
			}
		}
		c.evicted++
		c.ll.Remove(oldest)
		delete(c.items, ent.key)
	}
	return blk, nil
}

// Put registers a modified block and marks it dirty.
func (c *Cache) Put(band int, blk *Block) error {
	if c.writer == nil {
		return errReadOnly
	}
	k := cacheKey{band, blk.Br, blk.Bc}
	if el, ok := c.items[k]; ok {
		ent := el.Value.(*cacheEntry)
		ent.block = blk
		ent.dirty = true
		c.ll.MoveToFront(el)
		return nil
	}
	el := c.ll.PushFront(&cacheEntry{key: k, block: blk, dirty: true})
	c.items[k] = el
	for c.ll.Len() > c.cap {
		oldest := c.ll.Back()
		ent := oldest.Value.(*cacheEntry)
		if ent.dirty {
			if err := c.writer.WriteBlock(ent.key.band, ent.block); err != nil {
				return err
			}
		}
		c.evicted++
		c.ll.Remove(oldest)
		delete(c.items, ent.key)
	}
	return nil
}

// Flush writes back every dirty tile.
func (c *Cache) Flush() error {
	if c.writer == nil {
		return nil
	}
	for el := c.ll.Back(); el != nil; el = el.Prev() {
		ent := el.Value.(*cacheEntry)
		if ent.dirty {
			if err := c.writer.WriteBlock(ent.key.band, ent.block); err != nil {
				return err
			}
			ent.dirty = false
		}
	}
	return nil
}

func (c *Cache) Misses() uint64 { return c.misses }
func (c *Cache) Reads() uint64  { return c.reads }

// Window is a pixel-rectangle view assembled from (possibly cross-tile)
// cached blocks. OffsetX/OffsetY give the position of the window relative to
// the full raster; out-of-raster pixels are invalid.
type Window struct {
	Cache        *Cache
	Band         int
	Meta         Meta
	OX, OY, W, H int
}

// NewWindow builds a window whose top-left pixel is (ox, oy).
func NewWindow(c *Cache, band, ox, oy, w, h int) *Window {
	return &Window{Cache: c, Band: band, Meta: c.store.MetaInfo(), OX: ox, OY: oy, W: w, H: h}
}

// At returns the value and validity at window-local coordinate (x, y).
func (win *Window) At(x, y int) (float64, bool) {
	c, r := win.OX+x, win.OY+y
	m := win.Meta
	if c < 0 || r < 0 || c >= m.Width || r >= m.Height {
		return 0, false
	}
	br, bc := r/m.TileY, c/m.TileX
	blk, err := win.Cache.Get(win.Band, br, bc)
	if err != nil {
		panic(err)
	}
	ly, lx := r-br*m.TileY, c-bc*m.TileX
	idx := ly*m.TileX + lx
	return blk.Data[idx], blk.Valid[idx]
}

// Set writes through the cache at window-local coordinate (x, y).
func (win *Window) Set(x, y int, v float64, valid bool) {
	c, r := win.OX+x, win.OY+y
	m := win.Meta
	if c < 0 || r < 0 || c >= m.Width || r >= m.Height {
		return
	}
	br, bc := r/m.TileY, c/m.TileX
	blk, err := win.Cache.Get(win.Band, br, bc)
	if err != nil {
		panic(err)
	}
	ly, lx := r-br*m.TileY, c-bc*m.TileX
	idx := ly*m.TileX + lx
	blk.Data[idx], blk.Valid[idx] = v, valid
	if err := win.Cache.Put(win.Band, blk); err != nil {
		panic(err)
	}
}
