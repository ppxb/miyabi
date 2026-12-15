package javdb

import "testing"

func TestJD2RegistrationSignatureGolden(t *testing.T) {
	body := []byte(`{"platform":"android","app_version":"official","app_version_number":"1.9.44"}`)
	canonical := jd2Canonical("POST", deviceRegistrationPath, "", body, 1784134914, "0123456789abcdefghijklmn", appKeyID)
	const wantCanonical = "JD2\nPOST\n/api/v2/devices\n\naadcd3048b21493b2dc194ff06e5add1cea71cf0c18a84faaf2176c3ba4d7cdb\n1784134914\n0123456789abcdefghijklmn\nzgderkluz0"
	if canonical != wantCanonical {
		t.Fatalf("canonical = %q, want %q", canonical, wantCanonical)
	}
	const wantSignature = "3b98dcf61b600e67ed2c1c2a98517262b0838d9929a8fb2861ff03d43a7244b7"
	if got := jd2Sign([]byte(appSigningKey), canonical); got != wantSignature {
		t.Fatalf("signature = %q, want %q", got, wantSignature)
	}
}

func TestJD2DeviceRequestSignatureGolden(t *testing.T) {
	query := "filter_by=%3At%3Am%3A%3A%3A%3A&limit=20&order_by=desc&page=1&sort_by=update"
	canonical := jd2Canonical("GET", "/api/v1/movies/tags", query, nil, 1784134914, "0123456789abcdefghijklmn", "device-1")
	const wantCanonical = "JD2\nGET\n/api/v1/movies/tags\nfilter_by=%3At%3Am%3A%3A%3A%3A&limit=20&order_by=desc&page=1&sort_by=update\ne3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n1784134914\n0123456789abcdefghijklmn\ndevice-1"
	if canonical != wantCanonical {
		t.Fatalf("canonical = %q, want %q", canonical, wantCanonical)
	}
	const wantSignature = "dac5f8513752312c916a2075e7bba65879cf0547b57a09b008524639234612bb"
	if got := jd2Sign([]byte("device-secret-1"), canonical); got != wantSignature {
		t.Fatalf("signature = %q, want %q", got, wantSignature)
	}
}

func TestNewNonceFormat(t *testing.T) {
	nonce, err := newNonce()
	if err != nil {
		t.Fatal(err)
	}
	if len(nonce) != appNonceLength {
		t.Fatalf("nonce length = %d, want %d", len(nonce), appNonceLength)
	}
	for _, char := range nonce {
		if !containsNonceChar(byte(char)) {
			t.Fatalf("nonce %q contains invalid character %q", nonce, char)
		}
	}
}

func containsNonceChar(char byte) bool {
	for i := 0; i < len(appNonceAlphabet); i++ {
		if appNonceAlphabet[i] == char {
			return true
		}
	}
	return false
}
