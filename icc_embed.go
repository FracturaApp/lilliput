package lilliput

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
)

// The OpenCV JPEG and PNG encoders cannot write colour profiles, so an image
// tagged with e.g. Display P3 would silently come out untagged (and therefore
// be rendered as sRGB). These helpers splice the profile into the finished
// stream instead, mirroring how cICP is injected into PNG output.
//
// Both operate in place on buf[:n], using the spare capacity of buf, and never
// reallocate: the encoded image must stay inside the caller's destination
// buffer. If the profile does not fit, the image is returned unchanged.

const (
	jpegICCSignature   = "ICC_PROFILE\x00"
	jpegMaxSegmentData = 0xFFFF - 2 - len(jpegICCSignature) - 2 // length field, signature, seq/count
	jpegMaxICCSegments = 255
	pngICCPName        = "ICC Profile"
)

// insertSpan makes room for len(data) bytes at offset `at` in buf[:n] and
// copies data there. Returns buf[:n+len(data)], or buf[:n] if it won't fit.
func insertSpan(buf []byte, n, at int, data []byte) []byte {
	if at < 0 || at > n || n+len(data) > cap(buf) {
		return buf[:n]
	}
	out := buf[:n+len(data)]
	copy(out[at+len(data):], out[at:n])
	copy(out[at:], data)
	return out
}

// embedICCInPNG inserts an iCCP chunk directly after IHDR. If the stream
// already carries an iCCP chunk it is left alone.
func embedICCInPNG(buf []byte, n int, icc []byte) []byte {
	if n < 0 || n > cap(buf) {
		return nil
	}
	buf = buf[:n]
	if len(icc) == 0 || n < len(pngMagic)+pngChunkAllFieldsLen || !bytes.HasPrefix(buf[:n], pngMagic) {
		return buf[:n]
	}

	// Locate IHDR (required to be first) and check for an existing iCCP.
	it, err := makePngChunkIter(buf[:n])
	if err != nil {
		return buf[:n]
	}
	insertAt := -1
	for it.next() {
		typ := it.chunkType()
		switch string(typ) {
		case "IHDR":
			insertAt = it.nextChunkOffset()
		case "iCCP":
			return buf[:n]
		case "PLTE", "IDAT":
			// iCCP must precede these; nothing further to inspect.
			it.iterOffset = n
		}
		if it.iterOffset >= n {
			break
		}
	}
	if insertAt < 0 || insertAt > n {
		return buf[:n]
	}

	var body bytes.Buffer
	body.WriteString(pngICCPName)
	body.WriteByte(0) // name terminator
	body.WriteByte(0) // compression method: zlib
	zw, err := zlib.NewWriterLevel(&body, zlib.BestCompression)
	if err != nil {
		return buf[:n]
	}
	if _, err := zw.Write(icc); err != nil {
		return buf[:n]
	}
	if err := zw.Close(); err != nil {
		return buf[:n]
	}
	if body.Len() > 0x7FFFFFFF {
		return buf[:n]
	}

	chunk := make([]byte, 0, body.Len()+pngChunkAllFieldsLen)
	chunk = binary.BigEndian.AppendUint32(chunk, uint32(body.Len()))
	chunk = append(chunk, "iCCP"...)
	chunk = append(chunk, body.Bytes()...)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
	return insertSpan(buf, n, insertAt, chunk)
}

// embedICCInJPEG inserts the profile as one or more APP2 ICC_PROFILE segments
// after SOI and any leading APP0 (JFIF/JFXX) segments, which must come first.
// If the stream already carries an ICC_PROFILE segment it is left alone.
func embedICCInJPEG(buf []byte, n int, icc []byte) []byte {
	if n < 0 || n > cap(buf) {
		return nil
	}
	buf = buf[:n]
	if len(icc) == 0 || n < 4 || buf[0] != 0xFF || buf[1] != 0xD8 {
		return buf[:n]
	}
	segments := (len(icc) + jpegMaxSegmentData - 1) / jpegMaxSegmentData
	if segments > jpegMaxICCSegments {
		return buf[:n]
	}

	insertAt := 2
	for off := 2; off+4 <= n && buf[off] == 0xFF; {
		marker := buf[off+1]
		if marker < 0xE0 || marker > 0xEF {
			break // only scan the leading APPn block
		}
		segLen := int(binary.BigEndian.Uint16(buf[off+2:]))
		if segLen < 2 || off+2+segLen > n {
			return buf[:n]
		}
		if marker == 0xE2 && bytes.HasPrefix(buf[off+4:off+2+segLen], []byte(jpegICCSignature)) {
			return buf[:n]
		}
		off += 2 + segLen
		if marker == 0xE0 {
			insertAt = off
		}
	}

	out := make([]byte, 0, len(icc)+segments*(4+len(jpegICCSignature)+2))
	for i := 0; i < segments; i++ {
		start := i * jpegMaxSegmentData
		end := start + jpegMaxSegmentData
		if end > len(icc) {
			end = len(icc)
		}
		part := icc[start:end]
		out = append(out, 0xFF, 0xE2)
		out = binary.BigEndian.AppendUint16(out, uint16(2+len(jpegICCSignature)+2+len(part)))
		out = append(out, jpegICCSignature...)
		out = append(out, byte(i+1), byte(segments))
		out = append(out, part...)
	}
	return insertSpan(buf, n, insertAt, out)
}

// iccMatchesChannels reports whether the profile's data colour space (ICC
// header bytes 16-19) is appropriate for an image with the given number of
// channels: 'GRAY' for single-channel images, 'RGB ' for 3 or 4 channels.
func iccMatchesChannels(icc []byte, channels int) bool {
	if len(icc) < 20 {
		return false
	}
	switch string(icc[16:20]) {
	case "GRAY":
		return channels == 1
	case "RGB ":
		return channels == 3 || channels == 4
	}
	return false
}
