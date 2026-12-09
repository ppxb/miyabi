package pan

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"strings"
)

// NewDeviceID returns a 32-character hex device identity derived from random
// bytes, falling back to zeros when the system source fails.
func NewDeviceID() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return strings.Repeat("0", 32)
	}
	sum := md5.Sum(raw)
	return hex.EncodeToString(sum[:])
}
