package enablebanking

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"sync"
	"testing"
)

// testKeyOnce mémorise la paire RSA de test générée une seule fois pour toute
// la suite : rsa.GenerateKey(2048) coûte plusieurs dizaines de ms, la
// régénérer dans chaque sous-test ralentirait inutilement `go test`.
var (
	testKeyOnce sync.Once
	testKey     *rsa.PrivateKey
	testKeyPEM  string
)

func testPrivateKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	testKeyOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic("génération clé RSA de test: " + err.Error())
		}
		testKey = key
		der := x509.MarshalPKCS1PrivateKey(key)
		testKeyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der}))
	})
	return testKey
}

func testPrivateKeyPEM(t *testing.T) string {
	t.Helper()
	testPrivateKey(t)
	return testKeyPEM
}
