package actors

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestIsPlaceholderAvatar(t *testing.T) {
	if !isPlaceholderAvatar(imageSource{ref: "https://example.invalid/nowprinting.gif"}, nil) {
		t.Fatal("nowprinting URL not detected")
	}
	// The original assets are not tracked as fixtures, so pin their hashes and
	// exercise the lookup with bytes of our own.
	for _, sum := range []string{
		"bfbfca4ddd493082b2dec9919fac67ede1da8483b0c38d617ef3e828ed83bf12",
		"fda71b4588a369235dde57cdb4e34023fd30001e97e16f0f5ed6471e99f95811",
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

func TestNormalizeMergesWhitespaceAndCase(t *testing.T) {
	cases := map[string]string{
		" 七ツ森 りり ": "七ツ森りり",
		"七ツ森りり":    "七ツ森りり",
		"ABC":      "abc",
		"　全角 空 白":  "全角空白",
	}
	for in, want := range cases {
		if got := normalizeName(in); got != want {
			t.Fatalf("normalizeName(%q)=%q want %q", in, got, want)
		}
	}
}
