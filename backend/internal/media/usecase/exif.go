package usecase

import (
	"bytes"
	"encoding/binary"
)

// Reading and writing the EXIF Orientation (FR-8.7). A post's image keeps only this tag, so
// a photo taken sideways still shows upright where it is downloaded; everything else in its
// EXIF (GPS position, camera, times, thumbnails) is removed.

const tagOrientation = 0x0112

// jpegOrientation returns the Orientation of a JPEG's EXIF segment, or 1 (upright) when there
// is none or it cannot be read. It reads only the segment headers before the image data and
// checks every offset, so a malformed file gives 1, never a panic.
func jpegOrientation(jpg []byte) int {
	if len(jpg) < 4 || jpg[0] != 0xFF || jpg[1] != markerSOI {
		return 1
	}
	for i := 2; i+4 <= len(jpg); {
		if jpg[i] != 0xFF {
			return 1
		}
		marker := jpg[i+1]
		if marker == markerSOI || marker == markerTEM || isRST(marker) || marker == 0xFF {
			i += 2
			continue
		}
		if marker == markerSOS || marker == markerEOI {
			return 1
		}
		n := int(binary.BigEndian.Uint16(jpg[i+2:]))
		if n < 2 || i+2+n > len(jpg) {
			return 1
		}
		seg := jpg[i+4 : i+2+n]
		if marker == markerAPP1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 1
}

// tiffOrientation reads the Orientation from the first IFD of a TIFF header, or 1.
func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(t[:4]) {
	case "II*\x00":
		order = binary.LittleEndian
	case "MM\x00*":
		order = binary.BigEndian
	default:
		return 1
	}
	ifd := int(order.Uint32(t[4:]))
	if ifd < 8 || ifd+2 > len(t) {
		return 1
	}
	count := int(order.Uint16(t[ifd:]))
	for e := range count {
		at := ifd + 2 + 12*e
		if at+12 > len(t) {
			return 1
		}
		if order.Uint16(t[at:]) == tagOrientation && order.Uint16(t[at+2:]) == 3 && order.Uint32(t[at+4:]) == 1 {
			if v := int(order.Uint16(t[at+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// minimalTIFF is a little-endian TIFF header whose only IFD holds one entry: Orientation.
func minimalTIFF(orientation int) []byte {
	t := make([]byte, 0, 26)
	t = append(t, 'I', 'I', 0x2A, 0x00, 8, 0, 0, 0) // byte order, magic, IFD at 8
	t = binary.LittleEndian.AppendUint16(t, 1)      // one entry
	t = binary.LittleEndian.AppendUint16(t, tagOrientation)
	t = binary.LittleEndian.AppendUint16(t, 3)                   // SHORT
	t = binary.LittleEndian.AppendUint32(t, 1)                   // count
	t = binary.LittleEndian.AppendUint16(t, uint16(orientation)) //nolint:gosec // 2 to 8, checked by the callers
	t = append(t, 0, 0)                                          // the value field's unused half
	t = binary.LittleEndian.AppendUint32(t, 0)                   // no next IFD
	return t
}

// minimalJPEGExif is a JPEG APP1 segment holding only the Orientation.
func minimalJPEGExif(orientation int) []byte {
	payload := append([]byte("Exif\x00\x00"), minimalTIFF(orientation)...)
	seg := []byte{0xFF, markerAPP1}
	seg = binary.BigEndian.AppendUint16(seg, uint16(len(payload)+2)) //nolint:gosec // 34 bytes
	return append(seg, payload...)
}
