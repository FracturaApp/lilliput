package lilliput

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
)

// EXIF handling.
//
// Throughout this file an "EXIF payload" is the TIFF-structured block that
// begins with a byte-order mark ("II*\x00" or "MM\x00*"), without the
// "Exif\x00\x00" prefix JPEG puts in front of it. That is the form PNG eXIf,
// WebP EXIF and AVIF Exif items carry.

const (
	exifTagOrientation = 0x0112
	exifTagGPSIFD      = 0x8825
	jpegExifPrefix     = "Exif\x00\x00"
	jpegMaxExifPayload = 0xFFFF - 2 - len(jpegExifPrefix)
)

// ExtractEXIF returns the EXIF payload carried by the image d was created
// from, or nil if there is none or the format cannot carry one. Supported
// sources are JPEG, PNG, WebP and AVIF.
func ExtractEXIF(d Decoder) []byte {
	if src, ok := d.(interface{ exif() []byte }); ok {
		return normalizeEXIF(src.exif())
	}
	return nil
}

// normalizeEXIF strips an optional "Exif\0\0" prefix and returns a copy of the
// payload if it starts with a valid TIFF header, nil otherwise.
func normalizeEXIF(p []byte) []byte {
	p = bytes.TrimPrefix(p, []byte(jpegExifPrefix))
	if _, ok := tiffByteOrder(p); !ok {
		return nil
	}
	return append([]byte(nil), p...)
}

func tiffByteOrder(p []byte) (binary.ByteOrder, bool) {
	if len(p) < 8 {
		return nil, false
	}
	switch {
	case p[0] == 'I' && p[1] == 'I' && p[2] == 42 && p[3] == 0:
		return binary.LittleEndian, true
	case p[0] == 'M' && p[1] == 'M' && p[2] == 0 && p[3] == 42:
		return binary.BigEndian, true
	}
	return nil, false
}

// jpegEXIF returns the payload of the first APP1 Exif segment.
func jpegEXIF(buf []byte) []byte {
	if len(buf) < 4 || buf[0] != 0xFF || buf[1] != 0xD8 {
		return nil
	}
	for off := 2; off+4 <= len(buf); {
		if buf[off] != 0xFF {
			return nil
		}
		marker := buf[off+1]
		if marker == 0xFF { // fill byte
			off++
			continue
		}
		if marker == 0xDA || marker == 0xD9 { // SOS / EOI: no more metadata
			return nil
		}
		if (marker >= 0xD0 && marker <= 0xD7) || marker == 0x01 { // standalone markers
			off += 2
			continue
		}
		segLen := int(binary.BigEndian.Uint16(buf[off+2:]))
		if segLen < 2 || off+2+segLen > len(buf) {
			return nil
		}
		seg := buf[off+4 : off+2+segLen]
		if marker == 0xE1 && bytes.HasPrefix(seg, []byte(jpegExifPrefix)) {
			return seg[len(jpegExifPrefix):]
		}
		off += 2 + segLen
	}
	return nil
}

// pngEXIF returns the payload of the eXIf chunk.
func pngEXIF(buf []byte) []byte {
	it, err := makePngChunkIter(buf)
	if err != nil {
		return nil
	}
	for it.next() {
		if string(it.chunkType()) != "eXIf" {
			continue
		}
		start := it.iterOffset + 8
		end := it.nextChunkOffset() - 4 // before the CRC
		if end < start || end > len(buf) {
			return nil
		}
		return buf[start:end]
	}
	return nil
}

// webpEXIF returns the payload of the EXIF chunk in a RIFF/WebP container.
func webpEXIF(buf []byte) []byte {
	if len(buf) < 12 || string(buf[0:4]) != "RIFF" || string(buf[8:12]) != "WEBP" {
		return nil
	}
	for off := 12; off+8 <= len(buf); {
		size := int(binary.LittleEndian.Uint32(buf[off+4:]))
		start := off + 8
		if size < 0 || start+size > len(buf) {
			return nil
		}
		if string(buf[off:off+4]) == "EXIF" {
			return buf[start : start+size]
		}
		off = start + size + size&1 // chunks are padded to even length
	}
	return nil
}

func (d *openCVDecoder) exif() []byte {
	switch d.Description() {
	case "JPEG":
		return jpegEXIF(d.buf)
	case "PNG":
		return pngEXIF(d.buf)
	}
	return nil
}

func (d *webpDecoder) exif() []byte {
	return webpEXIF(d.buf)
}

// tiffIFD describes one image file directory inside an EXIF payload.
type tiffIFD struct {
	offset  int // offset of the entry count
	entries int
}

func readIFD(p []byte, order binary.ByteOrder, offset int) (tiffIFD, bool) {
	if offset < 8 || offset+2 > len(p) {
		return tiffIFD{}, false
	}
	n := int(order.Uint16(p[offset:]))
	if offset+2+n*12+4 > len(p) {
		return tiffIFD{}, false
	}
	return tiffIFD{offset: offset, entries: n}, true
}

func (ifd tiffIFD) entry(i int) int { return ifd.offset + 2 + i*12 }

// tiffTypeSize returns the size in bytes of one value of a TIFF field type.
func tiffTypeSize(t uint16) int {
	switch t {
	case 1, 2, 6, 7: // BYTE, ASCII, SBYTE, UNDEFINED
		return 1
	case 3, 8: // SHORT, SSHORT
		return 2
	case 4, 9, 11, 13: // LONG, SLONG, FLOAT, IFD
		return 4
	case 5, 10, 12: // RATIONAL, SRATIONAL, DOUBLE
		return 8
	}
	return 0
}

// prepareEXIFForOutput returns a copy of payload ready to be written to an
// output image whose pixels have already been rotated to the normal
// orientation: the Orientation tag is reset to 1 (top-left), and if stripGPS
// is set the GPS directory is unlinked and its contents zeroed. Returns nil if
// the payload is malformed, since a payload that cannot be parsed cannot be
// made consistent with the output (or reliably scrubbed).
func prepareEXIFForOutput(payload []byte, stripGPS bool) []byte {
	p := normalizeEXIF(payload)
	order, ok := tiffByteOrder(p)
	if !ok {
		return nil
	}
	ifd0, ok := readIFD(p, order, int(order.Uint32(p[4:])))
	if !ok {
		return nil
	}

	for i := 0; i < ifd0.entries; i++ {
		e := ifd0.entry(i)
		if order.Uint16(p[e:]) == exifTagOrientation && order.Uint16(p[e+2:]) == 3 {
			order.PutUint16(p[e+8:], 1)
		}
	}

	if stripGPS {
		for i := 0; i < ifd0.entries; i++ {
			e := ifd0.entry(i)
			if order.Uint16(p[e:]) != exifTagGPSIFD {
				continue
			}
			if gps, ok := readIFD(p, order, int(order.Uint32(p[e+8:]))); ok {
				zeroIFD(p, order, gps)
			}
			// Unlink the entry: shift the remaining entries and the
			// next-IFD pointer up by one slot, then clear the freed slot.
			end := ifd0.entry(ifd0.entries) + 4
			copy(p[e:], p[e+12:end])
			clear(p[end-12 : end])
			ifd0.entries--
			order.PutUint16(p[ifd0.offset:], uint16(ifd0.entries))
			break
		}
	}
	return p
}

// zeroIFD clears a directory's out-of-line values and then its entries.
func zeroIFD(p []byte, order binary.ByteOrder, ifd tiffIFD) {
	for i := 0; i < ifd.entries; i++ {
		e := ifd.entry(i)
		size := tiffTypeSize(order.Uint16(p[e+2:])) * int(order.Uint32(p[e+4:]))
		if size > 4 {
			if off := int(order.Uint32(p[e+8:])); off >= 8 && off+size <= len(p) {
				clear(p[off : off+size])
			}
		}
	}
	clear(p[ifd.offset:ifd.entry(ifd.entries)])
}

// embedEXIFInJPEG inserts an APP1 Exif segment after SOI and any leading APP0
// segments (so it precedes any APP2 ICC profile). Payloads too large for one
// segment, or streams already carrying Exif, are left unchanged.
func embedEXIFInJPEG(buf []byte, n int, payload []byte) []byte {
	if n < 0 || n > cap(buf) {
		return nil
	}
	buf = buf[:n]
	if len(payload) == 0 || len(payload) > jpegMaxExifPayload || n < 4 || buf[0] != 0xFF || buf[1] != 0xD8 {
		return buf
	}
	if jpegEXIF(buf) != nil {
		return buf
	}
	insertAt := 2
	for off := 2; off+4 <= n && buf[off] == 0xFF && buf[off+1] == 0xE0; {
		segLen := int(binary.BigEndian.Uint16(buf[off+2:]))
		if segLen < 2 || off+2+segLen > n {
			return buf
		}
		off += 2 + segLen
		insertAt = off
	}
	seg := make([]byte, 0, 4+len(jpegExifPrefix)+len(payload))
	seg = append(seg, 0xFF, 0xE1)
	seg = binary.BigEndian.AppendUint16(seg, uint16(2+len(jpegExifPrefix)+len(payload)))
	seg = append(seg, jpegExifPrefix...)
	seg = append(seg, payload...)
	return insertSpan(buf, n, insertAt, seg)
}

// embedEXIFInPNG inserts an eXIf chunk directly after IHDR, unless the stream
// already carries one.
func embedEXIFInPNG(buf []byte, n int, payload []byte) []byte {
	if n < 0 || n > cap(buf) {
		return nil
	}
	buf = buf[:n]
	if len(payload) == 0 || len(payload) > 0x7FFFFFFF || pngEXIF(buf) != nil {
		return buf
	}
	it, err := makePngChunkIter(buf)
	if err != nil || !it.next() || string(it.chunkType()) != "IHDR" {
		return buf
	}
	insertAt := it.nextChunkOffset()
	if insertAt > n {
		return buf
	}
	chunk := make([]byte, 0, len(payload)+pngChunkAllFieldsLen)
	chunk = binary.BigEndian.AppendUint32(chunk, uint32(len(payload)))
	chunk = append(chunk, "eXIf"...)
	chunk = append(chunk, payload...)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
	return insertSpan(buf, n, insertAt, chunk)
}
