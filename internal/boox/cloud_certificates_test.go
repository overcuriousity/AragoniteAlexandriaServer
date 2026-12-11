package boox

import (
	"crypto/aes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

// decryptLikeFirmware mirrors AESEncryptUtils.decrypt: Cipher "AES" on Android
// is AES/ECB/PKCS5Padding, keyed with MD5(key); cert is hex.
func decryptLikeFirmware(t *testing.T, key, cert string) string {
	t.Helper()
	raw, err := hex.DecodeString(cert)
	if err != nil || len(raw) == 0 || len(raw)%aes.BlockSize != 0 {
		t.Fatalf("cert %q: %v", cert, err)
	}
	k := md5.Sum([]byte(key))
	block, _ := aes.NewCipher(k[:])
	out := make([]byte, len(raw))
	for i := 0; i < len(raw); i += aes.BlockSize {
		block.Decrypt(out[i:i+aes.BlockSize], raw[i:i+aes.BlockSize])
	}
	pad := int(out[len(out)-1])
	if pad < 1 || pad > aes.BlockSize {
		t.Fatalf("padding %d", pad)
	}
	return string(out[:len(out)-pad])
}

func TestCloudCertificatesKnownAnswer(t *testing.T) {
	// Cross-checked with: openssl enc -aes-128-ecb -K $(printf %s alexandria-cloud-storage | md5sum)
	if got := aesECBHex(cloudCertificatesKey, cloudProviderList); got != "e3f43d4313d00215e9aaec03359ba96a67d03d6e0a1dc14e5d843d70119e8f19" {
		t.Fatal(got)
	}
}

func TestDataHostAnswersCloudStorageCertificates(t *testing.T) {
	for _, name := range []string{"cloudStorageV2", "cloudStorage"} {
		w := httptest.NewRecorder()
		(Service{}).dataHost(w, httptest.NewRequest("GET", "/api/v1/boox/data/api/certificates/findByNameWithKey?name="+name, nil))
		var v struct{ Cert, Key string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Key == "" {
			t.Fatal(name, w.Code, w.Body.String())
		}
		var list struct {
			Certificates []json.RawMessage `json:"certificates"`
		}
		plain := decryptLikeFirmware(t, v.Key, v.Cert)
		if json.Unmarshal([]byte(plain), &list) != nil || list.Certificates == nil || len(list.Certificates) != 0 {
			t.Fatal(plain)
		}
	}
	for _, target := range []string{
		"/api/v1/boox/data/api/certificates/findByNameWithKey?name=calendar",
		"/api/v1/boox/data/api/certificates/findByNameWithKey",
		"/api/v1/boox/data/api/firmware/update",
	} {
		w := httptest.NewRecorder()
		(Service{}).dataHost(w, httptest.NewRequest("GET", target, nil))
		if w.Code != 404 {
			t.Fatal(target, w.Code)
		}
	}
	w := httptest.NewRecorder()
	(Service{}).dataHost(w, httptest.NewRequest("POST", "/api/v1/boox/data/api/certificates/findByNameWithKey?name=cloudStorageV2", nil))
	if w.Code != 404 {
		t.Fatal("POST", w.Code)
	}
}
