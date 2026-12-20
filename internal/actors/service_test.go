package actors

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestIsPlaceholderAvatar(t *testing.T) {
	for _, ref := range []string{
		"https://example.invalid/nowprinting.gif",
		"https://example.invalid/Content/S/nowprinting.png?t=1",
		"https://example.invalid/now_printing.jpg",
		"https://example.invalid/no-printing.png",
		"https://example.invalid/no%20printing.png",
		"https://pics.dmm.co.jp/mono/actjpgs/printing.jpg",
	} {
		if !isPlaceholderAvatar(imageSource{ref: ref}, nil) {
			t.Fatalf("placeholder URL %q not detected", ref)
		}
	}
	for _, ref := range []string{
		"https://pics.dmm.co.jp/mono/actjpgs/kawakita_saika.jpg",
		"https://www.minnano-av.com/p_actress_125_125/021/192120.jpg?newav",
	} {
		if isPlaceholderAvatar(imageSource{ref: ref}, nil) {
			t.Fatalf("real URL %q detected as a placeholder", ref)
		}
	}
	// The original assets are not tracked as fixtures, so pin their hashes and
	// exercise the lookup with bytes of our own.
	for _, sum := range []string{
		"bfbfca4ddd493082b2dec9919fac67ede1da8483b0c38d617ef3e828ed83bf12",
		"fda71b4588a369235dde57cdb4e34023fd30001e97e16f0f5ed6471e99f95811",
		"efea457c7fc0fae1eb0ec93f4f719189e38b0679cac47c11b829740d9b5675d8",
	} {
		if !placeholderAvatarHashes[sum] {
			t.Fatalf("known placeholder hash %s is not registered", sum)
		}
	}
	data := []byte("gfriends placeholder fixture")
	sum := sha256.Sum256(data)
	key := hex.EncodeToString(sum[:])
	if isPlaceholderAvatar(imageSource{provider: "gfriends", ref: "Content/x.jpg"}, data) {
		t.Fatal("unknown image was detected as a placeholder")
	}
	placeholderAvatarHashes[key] = true
	t.Cleanup(func() { delete(placeholderAvatarHashes, key) })
	if !isPlaceholderAvatar(imageSource{provider: "gfriends", ref: "Content/x.jpg"}, data) {
		t.Fatal("registered placeholder hash not detected")
	}
	if isPlaceholderAvatar(imageSource{ref: "https://example.invalid/real.jpg"}, []byte("\xff\xd8\xff\xe0real")) {
		t.Fatal("a real image was detected as a placeholder")
	}
}
