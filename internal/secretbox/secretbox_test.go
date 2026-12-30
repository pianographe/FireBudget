package secretbox

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"testing"
)

func testKeyHex(t *testing.T) string {
	t.Helper()
	raw := make([]byte, KeySize)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("génération clé de test: %v", err)
	}
	return hex.EncodeToString(raw)
}

func TestNewFromHex_WrongLength(t *testing.T) {
	if _, err := NewFromHex("deadbeef"); err == nil {
		t.Fatal("clé trop courte : erreur attendue, got nil")
	}
}

func TestNewFromHex_InvalidHex(t *testing.T) {
	if _, err := NewFromHex("pas-du-hex-du-tout-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"); err == nil {
		t.Fatal("hex invalide : erreur attendue, got nil")
	}
}

func TestSealOpen_RoundTrip(t *testing.T) {
	box, err := NewFromHex(testKeyHex(t))
	if err != nil {
		t.Fatalf("NewFromHex: %v", err)
	}

	plaintext := []byte("session-id-secret-enable-banking")
	ciphertext, err := box.Seal(plaintext)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	got, err := box.Open(ciphertext)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Errorf("round-trip = %q, want %q", got, plaintext)
	}
}

func TestSeal_DifferentNoncesEachCall(t *testing.T) {
	box, err := NewFromHex(testKeyHex(t))
	if err != nil {
		t.Fatalf("NewFromHex: %v", err)
	}
	plaintext := []byte("même contenu")

	c1, err := box.Seal(plaintext)
	if err != nil {
		t.Fatalf("Seal 1: %v", err)
	}
	c2, err := box.Seal(plaintext)
	if err != nil {
		t.Fatalf("Seal 2: %v", err)
	}
	if bytes.Equal(c1, c2) {
		t.Error("deux Seal du même plaintext produisent le même ciphertext (nonce réutilisé ?)")
	}
}

func TestOpen_TamperedCiphertext_Fails(t *testing.T) {
	box, err := NewFromHex(testKeyHex(t))
	if err != nil {
		t.Fatalf("NewFromHex: %v", err)
	}
	ciphertext, err := box.Seal([]byte("donnée sensible"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	tampered := make([]byte, len(ciphertext))
	copy(tampered, ciphertext)
	tampered[len(tampered)-1] ^= 0xFF // flip le dernier octet (tag Poly1305)

	if _, err := box.Open(tampered); err == nil {
		t.Fatal("ciphertext falsifié accepté, want erreur")
	}
}

func TestOpen_TooShort_Fails(t *testing.T) {
	box, err := NewFromHex(testKeyHex(t))
	if err != nil {
		t.Fatalf("NewFromHex: %v", err)
	}
	if _, err := box.Open([]byte("trop court")); err == nil {
		t.Fatal("ciphertext trop court accepté, want erreur")
	}
}

func TestOpen_WrongKey_Fails(t *testing.T) {
	box1, err := NewFromHex(testKeyHex(t))
	if err != nil {
		t.Fatalf("NewFromHex: %v", err)
	}
	box2, err := NewFromHex(testKeyHex(t))
	if err != nil {
		t.Fatalf("NewFromHex: %v", err)
	}

	ciphertext, err := box1.Seal([]byte("secret"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if _, err := box2.Open(ciphertext); err == nil {
		t.Fatal("déchiffrement avec la mauvaise clé accepté, want erreur")
	}
}
