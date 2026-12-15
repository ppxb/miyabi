package javdb

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// App API v2 signing uses the fixed app key shipped in libsecurity.so; the
// server derives the matching HMAC pads and checks the JD2 canonical string.
const (
	appKeyID               = "zgderkluz0"
	appSigningKey          = "e1184d85e8e82e466ecc6d6932462eeae0ef6856f15288222234d107b1f812b6"
	jd2Version             = "JD2"
	appNonceLength         = 24
	appNonceAlphabet       = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	deviceRegistrationPath = "/api/v2/devices"
)

func newNonce() (string, error) {
	raw := make([]byte, appNonceLength)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	for i := range raw {
		raw[i] = appNonceAlphabet[int(raw[i])%len(appNonceAlphabet)]
	}
	return string(raw), nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// jd2Canonical builds the newline-delimited payload covered by X-JD-Sign.
func jd2Canonical(method, path, query string, body []byte, timestamp int64, nonce, signerID string) string {
	return strings.Join([]string{
		jd2Version,
		strings.ToUpper(method),
		path,
		query,
		sha256Hex(body),
		strconv.FormatInt(timestamp, 10),
		nonce,
		signerID,
	}, "\n")
}

func jd2Sign(key []byte, canonical string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}
