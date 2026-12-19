package ops

import (
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf16"
)

// cfbMagic is the header signature of [MS-CFB] section 2.2.
var cfbMagic = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

// Special sector numbers of [MS-CFB] section 2.1.
const (
	maxRegSect = 0xFFFFFFFA
	endOfChain = 0xFFFFFFFE
	noStream   = 0xFFFFFFFF
)

var errCFB = errors.New("damaged OLE compound file")

// cfb is an OLE compound file ([MS-CFB]) read far enough to name the streams at its root and read their first
// bytes. Every chain and tree is walked with a bound, so a damaged or hostile file ends in errCFB, not a loop.
type cfb struct {
	data       []byte
	shift      uint
	fat        []uint32
	miniFat    []uint32
	dir        []dirEntry
	ministream []byte
}

type dirEntry struct {
	name               string
	kind               byte
	left, right, child uint32
	start              uint32
	size               uint64
}

func openCFB(data []byte) (*cfb, error) {
	// [MS-CFB] section 2.2: the 512-byte header.
	if len(data) < 512 || string(data[:8]) != string(cfbMagic) {
		return nil, errCFB
	}
	le := binary.LittleEndian
	major, shift, miniShift := le.Uint16(data[0x1A:]), le.Uint16(data[0x1E:]), le.Uint16(data[0x20:])
	if le.Uint16(data[0x1C:]) != 0xFFFE || miniShift != 6 ||
		!(major == 3 && shift == 9 || major == 4 && shift == 12) || le.Uint32(data[0x38:]) != 4096 {
		return nil, errCFB
	}
	c := &cfb{data: data, shift: uint(shift)}
	sectors := (len(data) - 1) >> c.shift // sectors after the header, the last one possibly short
	if sectors < 1 {
		return nil, errCFB
	}
	perSector := 1 << c.shift / 4
	// [MS-CFB] section 2.5: the DIFAT is 109 entries in the header, then a chain of DIFAT sectors whose last entry
	// points to the next one.
	nFat := int(le.Uint32(data[0x2C:]))
	if nFat < 1 || nFat > sectors {
		return nil, errCFB
	}
	locs := make([]uint32, 0, nFat)
	for i := 0; i < 109 && len(locs) < nFat; i++ {
		locs = append(locs, le.Uint32(data[0x4C+4*i:]))
	}
	next, seen := le.Uint32(data[0x44:]), map[uint32]bool{}
	for len(locs) < nFat {
		s, err := c.sector(next)
		if err != nil || seen[next] {
			return nil, errCFB
		}
		seen[next] = true
		for i := 0; i < perSector-1 && len(locs) < nFat; i++ {
			locs = append(locs, le.Uint32(s[4*i:]))
		}
		next = le.Uint32(s[4*(perSector-1):])
	}
	c.fat = make([]uint32, 0, nFat*perSector)
	for _, l := range locs {
		s, err := c.sector(l)
		if err != nil {
			return nil, errCFB
		}
		for i := 0; i < perSector; i++ {
			c.fat = append(c.fat, le.Uint32(s[4*i:]))
		}
	}
	// [MS-CFB] section 2.6: the directory is a chain of 128-byte entries; entry 0 is the root storage.
	dir, err := c.chain(le.Uint32(data[0x30:]), -1)
	if err != nil {
		return nil, err
	}
	for off := 0; off+128 <= len(dir); off += 128 {
		e := dir[off : off+128]
		n := int(le.Uint16(e[0x40:]))
		if n > 64 || n%2 != 0 {
			return nil, errCFB
		}
		u := make([]uint16, 0, n/2)
		for i := 0; i+1 < n; i += 2 {
			if v := le.Uint16(e[i:]); v != 0 {
				u = append(u, v)
			}
		}
		c.dir = append(c.dir, dirEntry{
			name: string(utf16.Decode(u)), kind: e[0x42],
			left: le.Uint32(e[0x44:]), right: le.Uint32(e[0x48:]), child: le.Uint32(e[0x4C:]),
			start: le.Uint32(e[0x74:]), size: le.Uint64(e[0x78:]),
		})
	}
	if len(c.dir) == 0 || c.dir[0].kind != 5 {
		return nil, errCFB
	}
	if major == 3 {
		// [MS-CFB] section 2.6.3: version 3 files may leave garbage in the high 32 bits of the size.
		for i := range c.dir {
			c.dir[i].size &= 0xFFFFFFFF
		}
	}
	// [MS-CFB] section 2.4: the mini FAT, and the mini stream held by the root entry.
	if first := le.Uint32(data[0x3C:]); first != endOfChain && le.Uint32(data[0x40:]) > 0 {
		mf, err := c.chain(first, -1)
		if err != nil {
			return nil, err
		}
		for i := 0; i+4 <= len(mf); i += 4 {
			c.miniFat = append(c.miniFat, le.Uint32(mf[i:]))
		}
		if c.dir[0].size > uint64(len(data)) {
			return nil, errCFB
		}
		if c.ministream, err = c.chain(c.dir[0].start, int(c.dir[0].size)); err != nil {
			return nil, err
		}
	}
	// Every stream's chain ends, without a loop, after enough sectors for its size.
	for _, e := range c.dir {
		if e.kind != 2 || e.size == 0 {
			continue
		}
		table, unit := c.fat, uint64(1)<<c.shift
		if e.size < 4096 {
			table, unit = c.miniFat, 64
		}
		if e.size > uint64(len(data)) || !chainEnds(table, e.start, (e.size+unit-1)/unit) {
			return nil, errCFB
		}
	}
	return c, nil
}

// chainEnds tells whether a chain of an allocation table runs at least want links from start before it ends,
// visiting no entry twice.
func chainEnds(table []uint32, start uint32, want uint64) bool {
	n := uint64(0)
	for s := start; s != endOfChain; s = table[s] {
		if int(s) >= len(table) || n > uint64(len(table)) {
			return false
		}
		n++
	}
	return n >= want
}

func (c *cfb) sector(n uint32) ([]byte, error) {
	if n > maxRegSect {
		return nil, errCFB
	}
	off := (int(n) + 1) << c.shift
	end := off + 1<<c.shift
	if end > len(c.data) {
		return nil, errCFB
	}
	return c.data[off:end], nil
}

// chain reads the sectors of a FAT chain, up to want bytes (all of it when want is negative).
func (c *cfb) chain(start uint32, want int) ([]byte, error) {
	var out []byte
	seen := make(map[uint32]bool)
	for n := start; n != endOfChain; {
		if want >= 0 && len(out) >= want {
			break
		}
		if seen[n] || int(n) >= len(c.fat) {
			return nil, errCFB
		}
		seen[n] = true
		s, err := c.sector(n)
		if err != nil {
			return nil, err
		}
		out = append(out, s...)
		n = c.fat[n]
	}
	if want >= 0 {
		if len(out) < want {
			return nil, errCFB
		}
		out = out[:want]
	}
	return out, nil
}

// miniChain reads a stream kept in the mini stream, 64-byte sectors chained by the mini FAT.
func (c *cfb) miniChain(start uint32, want int) ([]byte, error) {
	var out []byte
	seen := make(map[uint32]bool)
	for n := start; n != endOfChain && len(out) < want; {
		if seen[n] || int(n) >= len(c.miniFat) {
			return nil, errCFB
		}
		seen[n] = true
		off := int(n) * 64
		if off+64 > len(c.ministream) {
			return nil, errCFB
		}
		out = append(out, c.ministream[off:off+64]...)
		n = c.miniFat[n]
	}
	if len(out) < want {
		return nil, errCFB
	}
	return out[:want], nil
}

// rootStreams are the streams directly in the root storage, by name; [MS-CFB] section 2.6.4 keeps a storage's
// children in a tree under its child entry, linked by left and right.
func (c *cfb) rootStreams() map[string]int {
	out := map[string]int{}
	seen := map[uint32]bool{}
	var walk func(id uint32)
	walk = func(id uint32) {
		if id == noStream || int(id) >= len(c.dir) || seen[id] {
			return
		}
		seen[id] = true
		e := c.dir[id]
		if e.kind == 2 {
			out[strings.ToUpper(e.name)] = int(id)
		}
		walk(e.left)
		walk(e.right)
	}
	walk(c.dir[0].child)
	return out
}

// stream reads the first n bytes of a root stream (fewer when it is shorter); ok is false when there is no such
// stream.
func (c *cfb) stream(name string, n int) (b []byte, ok bool, err error) {
	id, ok := c.rootStreams()[strings.ToUpper(name)]
	if !ok {
		return nil, false, nil
	}
	e := c.dir[id]
	if e.size > uint64(len(c.data)) {
		return nil, true, errCFB
	}
	want := min(n, int(e.size))
	if e.size < 4096 {
		b, err = c.miniChain(e.start, want)
	} else {
		b, err = c.chain(e.start, want)
	}
	return b, true, err
}
