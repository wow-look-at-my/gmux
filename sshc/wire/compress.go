// compress.go holds zlibLevel.

package wire

import (
	"bytes"
	"compress/zlib"
	"errors"
	"slices"
)

// zlibLevel is the level OpenSSH uses.
const zlibLevel = 6

// deflater compresses the payloads of one direction.
type deflater struct {
	out bytes.Buffer
	zip *zlib.Writer
}

func newDeflater() *deflater {
	d := &deflater{}
	// The level is a valid one, so there is no error.
	d.zip, _ = zlib.NewWriterLevel(&d.out, zlibLevel)
	return d
}

func (d *deflater) process(payload []byte) ([]byte, error) {
	d.out.Reset()
	if _, err := d.zip.Write(payload); err != nil {
		return nil, err
	}
	if err := d.zip.Flush(); err != nil {
		return nil, err
	}
	return d.out.Bytes(), nil
}

// inflateWindow is how far back a match can reach.
const inflateWindow = 32 * 1024

var (
	errInflate = errors.New("ssh: invalid compressed data")
	// errMore says that the rest of a symbol is in a later packet.
	errMore = errors.New("ssh: compressed data ends early")
)

// inflatePart is what the next bits of the stream are.
type inflatePart int

const (
	partHeader inflatePart = iota
	partBlock
	partStored
	partCodes
)

// inflater expands the payloads of one direction. It gives all that the bytes
// so far hold, down to the last whole symbol.
type inflater struct {
	bits bitReader
	part inflatePart
	last bool
	// stored is how much of a stored block is left.
	stored  int
	lengths huffman
	offsets huffman
	// out ends with the newest output, and has a window of older output before it.
	out []byte
}

func (z *inflater) process(payload []byte) ([]byte, error) {
	z.bits.add(payload)
	if len(z.out) > 4*inflateWindow {
		z.out = slices.Delete(z.out, 0, len(z.out)-inflateWindow)
	}
	from := len(z.out)
	for {
		// A step that lacks bits leaves the reader as it was.
		before := z.bits
		err := z.step()
		if len(z.out)-from > maxPacket {
			return nil, errors.New("ssh: packet too large after decompression")
		}
		if errors.Is(err, errMore) {
			z.bits = before
			return z.out[from:], nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// step reads one header, one stored piece or one symbol.
func (z *inflater) step() error {
	switch z.part {
	case partHeader:
		header, ok := z.bits.take(16)
		if !ok {
			return errMore
		}
		method, flags := header&0xff, header>>8
		// The method is deflate with no preset dictionary.
		if (method<<8|flags)%31 != 0 || method&0xf != 8 || method>>4 > 7 || flags&0x20 != 0 {
			return errInflate
		}
		z.part = partBlock
		return nil
	case partBlock:
		return z.block()
	case partStored:
		return z.copyStored()
	default:
		return z.symbol()
	}
}

// block reads the header of a block, with its codes.
func (z *inflater) block() error {
	if z.last {
		return errors.New("ssh: compressed data after its end")
	}
	header, ok := z.bits.take(3)
	if !ok {
		return errMore
	}
	switch header >> 1 {
	case 0:
		z.bits.align()
		size, ok := z.bits.take(32)
		if !ok {
			return errMore
		}
		if uint16(size) != ^uint16(size>>16) {
			return errInflate
		}
		z.stored, z.part = int(uint16(size)), partStored
	case 1:
		z.lengths, z.offsets, z.part = fixedLengths, fixedOffsets, partCodes
	case 2:
		if err := z.dynamic(); err != nil {
			return err
		}
		z.part = partCodes
	default:
		return errInflate
	}
	z.last = header&1 == 1
	return nil
}

func (z *inflater) copyStored() error {
	if z.stored == 0 {
		z.part = partBlock
		return nil
	}
	b, ok := z.bits.take(8)
	if !ok {
		return errMore
	}
	z.out = append(z.out, byte(b))
	z.stored--
	return nil
}

// The base values and the extra bits of the length and offset symbols, by RFC 1951.
var (
	lengthBase  = [29]uint16{3, 4, 5, 6, 7, 8, 9, 10, 11, 13, 15, 17, 19, 23, 27, 31, 35, 43, 51, 59, 67, 83, 99, 115, 131, 163, 195, 227, 258}
	lengthExtra = [29]uint8{0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 0}
	offsetBase  = [30]uint16{
		1, 2, 3, 4, 5, 7, 9, 13, 17, 25, 33, 49, 65, 97, 129, 193, 257, 385, 513, 769,
		1025, 1537, 2049, 3073, 4097, 6145, 8193, 12289, 16385, 24577,
	}
	offsetExtra = [30]uint8{0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7, 8, 8, 9, 9, 10, 10, 11, 11, 12, 12, 13, 13}
)

const endOfBlock = 256

// symbol reads one literal, one match or the end of the block.
func (z *inflater) symbol() error {
	sym, err := z.lengths.read(&z.bits)
	if err != nil {
		return err
	}
	switch {
	case sym < endOfBlock:
		z.out = append(z.out, byte(sym))
		return nil
	case sym == endOfBlock:
		z.part = partBlock
		return nil
	case sym-endOfBlock-1 >= len(lengthBase):
		return errInflate
	}
	extra, ok := z.bits.take(uint(lengthExtra[sym-endOfBlock-1]))
	if !ok {
		return errMore
	}
	length := int(lengthBase[sym-endOfBlock-1]) + int(extra)
	if sym, err = z.offsets.read(&z.bits); err != nil {
		return err
	}
	if sym >= len(offsetBase) {
		return errInflate
	}
	if extra, ok = z.bits.take(uint(offsetExtra[sym])); !ok {
		return errMore
	}
	offset := int(offsetBase[sym]) + int(extra)
	if offset > len(z.out) {
		return errInflate
	}
	// A match can overlap itself, so it goes a byte at a time.
	for range length {
		z.out = append(z.out, z.out[len(z.out)-offset])
	}
	return nil
}
