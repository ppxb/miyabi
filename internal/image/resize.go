package image

import (
	"bytes"

	"github.com/disintegration/imaging"
)

// Thumbnail scales body down to width, preserving the aspect ratio, and
// re-encodes it as JPEG. resized reports whether body was replaced by a smaller
// JPEG; decodable reports whether body is an image at all.
func Thumbnail(body []byte, width int) ([]byte, bool, bool) {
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
