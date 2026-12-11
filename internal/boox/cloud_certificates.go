package boox

import (
	"crypto/aes"
	"crypto/md5"
	"encoding/hex"
)

// The BOOX Library's third-party cloud accounts (WebDAV, Dropbox, ...) refuse
// to start until the data host answers
// GET /api/certificates/findByNameWithKey?name=cloudStorageV2. The answer is
// {"cert","key"}: cert is the hex of AES/ECB/PKCS5 over a provider list, keyed
// with MD5(key). The firmware caches the first list it decrypts.
//
// Alexandria answers with an empty provider list, so no request reaches BOOX
// and no BOOX application key is handed out: every provider then uses the
// firmware's built-in defaults, which is all WebDAV needs. Accounts that rely
// on BOOX's own app keys from this list (for example Google Drive's client
// information) may not work.
const (
	cloudCertificatesPath = "/api/certificates/findByNameWithKey"
	cloudCertificatesKey  = "alexandria-cloud-storage"
	cloudProviderList     = `{"certificates":[]}`
)

// cloudCertificates is the reply for a certificate name, or false for names
// Alexandria doesn't answer.
func cloudCertificates(name string) (map[string]string, bool) {
	if name != "cloudStorageV2" && name != "cloudStorage" {
		return nil, false
	}
	return map[string]string{"cert": aesECBHex(cloudCertificatesKey, cloudProviderList), "key": cloudCertificatesKey}, true
}

// aesECBHex mirrors the firmware's AESEncryptUtils.encrypt: AES-128 with
// key MD5(key), ECB mode, PKCS#5 padding, lowercase hex.
func aesECBHex(key, plain string) string {
	k := md5.Sum([]byte(key))
	block, _ := aes.NewCipher(k[:])
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	data := []byte(plain)
	for i := 0; i < pad; i++ {
		data = append(data, byte(pad))
	}
	out := make([]byte, len(data))
	for i := 0; i < len(data); i += aes.BlockSize {
		block.Encrypt(out[i:i+aes.BlockSize], data[i:i+aes.BlockSize])
	}
	return hex.EncodeToString(out)
}
