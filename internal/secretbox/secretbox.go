// Package secretbox chiffre au repos les données sensibles de fire (V1 :
// eb_connections.eb_session_id_enc) avec NaCl secretbox
// (golang.org/x/crypto/nacl/secretbox, XSalsa20-Poly1305 authentifié).
//
// Format du ciphertext produit par Seal : nonce (24 octets, aléatoire) ||
// secretbox.Seal(...). Open exige ce même préfixe — falsifier ou tronquer le
// nonce ou le corps chiffré fait échouer l'authentification (Poly1305) et
// Open renvoie une erreur, jamais un déchiffrement partiel.
package secretbox

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"

	"golang.org/x/crypto/nacl/secretbox"
)

// KeySize est la taille attendue de la clé, en octets (32 = 256 bits, exigence
// NaCl secretbox). fire_secretbox_key est un hex de 64 caractères = 32 octets.
const KeySize = 32

// nonceSize est la taille du nonce XSalsa20 utilisé par secretbox (24 octets).
const nonceSize = 24

// Box chiffre/déchiffre avec une clé fixée, décodée une fois depuis le hex de
// FIRE_SECRETBOX_KEY_FILE au démarrage.
type Box struct {
	key [KeySize]byte
}

// NewFromHex décode keyHex (attendu : 64 caractères hex = 32 octets) et
// construit un Box. Erreur si la longueur décodée est différente de KeySize —
// jamais de clé tronquée ou complétée silencieusement.
func NewFromHex(keyHex string) (*Box, error) {
	raw, err := hex.DecodeString(keyHex)
	if err != nil {
		return nil, fmt.Errorf("clé secretbox: décodage hex: %w", err)
	}
	if len(raw) != KeySize {
		return nil, fmt.Errorf("clé secretbox: longueur %d octets, attendu %d", len(raw), KeySize)
	}
	b := &Box{}
	copy(b.key[:], raw)
	return b, nil
}

// Seal chiffre plaintext et renvoie nonce||ciphertext. Un nonce aléatoire
// différent est généré à chaque appel (crypto/rand) — jamais de réutilisation
// de nonce, qui casserait la confidentialité de XSalsa20.
func (b *Box) Seal(plaintext []byte) ([]byte, error) {
	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, fmt.Errorf("génération nonce: %w", err)
	}
	out := make([]byte, 0, nonceSize+len(plaintext)+secretbox.Overhead)
	out = append(out, nonce[:]...)
	out = secretbox.Seal(out, plaintext, &nonce, &b.key)
	return out, nil
}

// ErrInvalidCiphertext est renvoyée par Open si le ciphertext est trop court
// pour contenir un nonce, ou si l'authentification Poly1305 échoue (données
// falsifiées, tronquées, ou chiffrées avec une autre clé).
var ErrInvalidCiphertext = errors.New("secretbox: ciphertext invalide ou falsifié")

// Open déchiffre un ciphertext produit par Seal. Renvoie ErrInvalidCiphertext
// si le nonce est absent (données trop courtes) ou si l'authentification
// échoue — jamais de déchiffrement partiel silencieux.
func (b *Box) Open(ciphertext []byte) ([]byte, error) {
	if len(ciphertext) < nonceSize {
		return nil, ErrInvalidCiphertext
	}
	var nonce [nonceSize]byte
	copy(nonce[:], ciphertext[:nonceSize])
	plaintext, ok := secretbox.Open(nil, ciphertext[nonceSize:], &nonce, &b.key)
	if !ok {
		return nil, ErrInvalidCiphertext
	}
	return plaintext, nil
}
