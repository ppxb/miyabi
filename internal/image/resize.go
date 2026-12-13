package image

import (
	"bytes"
	"encoding/binary"
	stdimage "image"

	"github.com/disintegration/imaging"
)

// Thumbnail returns the original for width zero or a fitting image. The two
// flags report whether the result was resized to JPEG and whether to cache it.
func Thumbnail(body []byte, width int) ([]byte, bool, bool) {
	config, format, err := stdimage.DecodeConfig(bytes.NewReader(body))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return body, false, false
	}
	// EXIF may swap the axes. Resolve the orientation when it could put a
	// seemingly narrow JPEG over the limit.
	if width <= 0 || config.Width <= width && (config.Height <= width || format != "jpeg" || !bytes.Contains(body, []byte("Exif"))) {
		return body, false, completeImage(body, format)
	}
	source, err := imaging.Decode(bytes.NewReader(body), imaging.AutoOrientation(true))
	if err != nil {
		return body, false, false
	}
	if source.Bounds().Dx() <= width {
		return body, false, true
	}
	resized := imaging.Resize(source, width, 0, imaging.Lanczos)
	var buffer bytes.Buffer
	if err := imaging.Encode(&buffer, resized, imaging.JPEG, imaging.JPEGQuality(85)); err != nil {
		return body, false, true
	}
	return buffer.Bytes(), true, true
}

// DecodeConfig accepts partial downloads. Check the trailer or declared size
// before caching original bytes without decoding the pixel stream.
func completeImage(body []byte, format string) bool {
	switch format {
	case "jpeg":
		return bytes.HasSuffix(body, []byte{0xff, 0xd9})
	case "png":
		return bytes.HasSuffix(body, []byte("\x00\x00\x00\x00IEND\xaeB\x60\x82"))
	case "gif":
		return bytes.HasSuffix(body, []byte{0x3b})
	case "webp":
		return len(body) >= 12 && uint64(binary.LittleEndian.Uint32(body[4:8]))+8 <= uint64(len(body))
	default:
		return true
	}
}
