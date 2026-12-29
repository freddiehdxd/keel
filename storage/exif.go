package storage

import "encoding/binary"

// exifOrientation reads the EXIF orientation of a JPEG: a number from 1 to 8
// that says how the saved pixels must be turned or mirrored to be upright.
// Phones save photos sideways and rely on it. It returns 1, "already
// upright", for anything it cannot read: other formats, a JPEG without EXIF,
// or damaged data. Every read is bounds-checked, because this runs on files
// from strangers.
func exifOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	// Walk the JPEG's segments until the EXIF one or the picture data.
	pos := 2
	for pos+4 <= len(data) {
		if data[pos] != 0xff {
			return 1
		}
		marker := data[pos+1]
		if marker == 0xda || marker == 0xd9 { // start of picture data, or end
			return 1
		}
		size := int(binary.BigEndian.Uint16(data[pos+2:]))
		if size < 2 || pos+2+size > len(data) {
			return 1
		}
		seg := data[pos+4 : pos+2+size]
		pos += 2 + size
		if marker != 0xe1 || len(seg) < 6 || string(seg[:6]) != "Exif\x00\x00" {
			continue
		}
		return tiffOrientation(seg[6:])
	}
	return 1
}

// tiffOrientation reads tag 0x0112 from the first directory of a TIFF block.
func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	if order.Uint16(t[2:]) != 42 {
		return 1
	}
	dir := int64(order.Uint32(t[4:]))
	if dir < 8 || dir+2 > int64(len(t)) {
		return 1
	}
	count := int64(order.Uint16(t[dir:]))
	for i := int64(0); i < count; i++ {
		entry := dir + 2 + i*12
		if entry+12 > int64(len(t)) {
			return 1
		}
		if order.Uint16(t[entry:]) != 0x0112 {
			continue
		}
		// Type 3 is a 16-bit number, stored in the entry itself.
		if order.Uint16(t[entry+2:]) != 3 || order.Uint32(t[entry+4:]) != 1 {
			return 1
		}
		if o := int(order.Uint16(t[entry+8:])); o >= 1 && o <= 8 {
			return o
		}
		return 1
	}
	return 1
}
