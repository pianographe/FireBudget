package enablebanking

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const testAppID = "00000000-0000-4000-8000-000000000001"

func TestTokenSource_Token_HeaderAndClaims(t *testing.T) {
	ts, err := newTokenSource(testAppID, testPrivateKeyPEM(t))
	if err != nil {
		t.Fatalf("newTokenSource: %v", err)
	}
	fixedNow := time.Date(2026, 8, 3, 10, 0, 0, 0, time.UTC)
	ts.nowFunc = func() time.Time { return fixedNow }

	tok, err := ts.Token()
	if err != nil {
		t.Fatalf("Token: %v", err)
	}

	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT mal formé : %d parties, want 3", len(parts))
	}

	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("décodage header: %v", err)
	}
	var header jwtHeader
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	if header.Typ != "JWT" {
		t.Errorf("header.typ = %q, want JWT", header.Typ)
	}
	if header.Alg != "RS256" {
		t.Errorf("header.alg = %q, want RS256", header.Alg)
	}
	if header.Kid != testAppID {
		t.Errorf("header.kid = %q, want %q (app_id)", header.Kid, testAppID)
	}

	claimsJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("décodage claims: %v", err)
	}
	var claims jwtClaims
	if err := json.Unmarshal(claimsJSON, &claims); err != nil {
		t.Fatalf("unmarshal claims: %v", err)
	}
	if claims.Iss != "enablebanking.com" {
		t.Errorf("claims.iss = %q, want enablebanking.com", claims.Iss)
	}
	if claims.Aud != "api.enablebanking.com" {
		t.Errorf("claims.aud = %q, want api.enablebanking.com", claims.Aud)
	}
	if claims.Iat != fixedNow.Unix() {
		t.Errorf("claims.iat = %d, want %d", claims.Iat, fixedNow.Unix())
	}
	wantExp := fixedNow.Add(time.Hour).Unix()
	if claims.Exp != wantExp {
		t.Errorf("claims.exp = %d, want %d (iat+3600)", claims.Exp, wantExp)
	}

	// La signature doit être vérifiable avec la clé publique correspondante.
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("décodage signature: %v", err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	pub := &testPrivateKey(t).PublicKey
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		t.Errorf("signature RS256 invalide: %v", err)
	}
}

func TestTokenSource_Token_CachedWhileFresh(t *testing.T) {
	ts, err := newTokenSource(testAppID, testPrivateKeyPEM(t))
	if err != nil {
		t.Fatalf("newTokenSource: %v", err)
	}
	now := time.Date(2026, 8, 3, 10, 0, 0, 0, time.UTC)
	ts.nowFunc = func() time.Time { return now }

	tok1, err := ts.Token()
	if err != nil {
		t.Fatalf("Token 1: %v", err)
	}
	// 10 min plus tard, encore largement dans la fenêtre de fraîcheur (< T-5min).
	now = now.Add(10 * time.Minute)
	tok2, err := ts.Token()
	if err != nil {
		t.Fatalf("Token 2: %v", err)
	}
	if tok1 != tok2 {
		t.Error("token régénéré alors qu'il est encore frais (< T-5min), want cache réutilisé")
	}
}

func TestTokenSource_Token_RegeneratedAtT5MinBeforeExpiry(t *testing.T) {
	ts, err := newTokenSource(testAppID, testPrivateKeyPEM(t))
	if err != nil {
		t.Fatalf("newTokenSource: %v", err)
	}
	now := time.Date(2026, 8, 3, 10, 0, 0, 0, time.UTC)
	ts.nowFunc = func() time.Time { return now }

	tok1, err := ts.Token()
	if err != nil {
		t.Fatalf("Token 1: %v", err)
	}
	// exp = now+1h ; on avance à exp-4min (dans la fenêtre de régénération T-5min).
	now = now.Add(56 * time.Minute)
	tok2, err := ts.Token()
	if err != nil {
		t.Fatalf("Token 2: %v", err)
	}
	if tok1 == tok2 {
		t.Error("token non régénéré à T-4min de l'expiration (< T-5min), want régénération")
	}
}
