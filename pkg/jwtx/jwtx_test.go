package jwtx

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	issuer   = "https://auth.test"
	audience = "api"
	userID   = "01941f29-7c00-7000-8000-000000000001"
)

type testKey struct {
	private *rsa.PrivateKey
	// Both are base64-encoded PEM.
	privatePEM, publicPEM string
	rawPublicPEM          []byte
}

func newKey(t *testing.T, bits int) testKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	rawPublic := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public})
	return testKey{
		private:      key,
		privatePEM:   base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})),
		publicPEM:    base64.StdEncoding.EncodeToString(rawPublic),
		rawPublicPEM: rawPublic,
	}
}

func TestSignAndVerifyDuringKeyRotation(t *testing.T) {
	t.Parallel()
	previous, current := newKey(t, 2048), newKey(t, 2048)
	verifier, err := NewVerifier(map[string]string{"k1": previous.publicPEM, "k2": current.publicPEM}, issuer, audience)
	if err != nil {
		t.Fatal(err)
	}
	for id, key := range map[string]testKey{"k1": previous, "k2": current} {
		signer, err := NewSigner(key.privatePEM, id, issuer, audience, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		token, ttl, err := signer.Sign(userID, "organizer")
		if err != nil || ttl != 15*time.Minute {
			t.Fatalf("Sign() ttl = %s, error = %v", ttl, err)
		}
		got, err := verifier.Verify(token)
		if want := (User{userID, "organizer"}); err != nil || got != want {
			t.Errorf("Verify() = %+v, %v, want %+v", got, err, want)
		}
	}
}

func TestVerifyRejects(t *testing.T) {
	t.Parallel()
	key, other := newKey(t, 2048), newKey(t, 2048)
	verifier, err := NewVerifier(map[string]string{"k1": key.publicPEM}, issuer, audience)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	valid := jwt.MapClaims{
		"iss": issuer, "aud": audience, "sub": userID, "role": "user",
		"iat": now.Unix(), "exp": now.Add(time.Minute).Unix(),
	}
	sign := func(method jwt.SigningMethod, signingKey any, kid string, change jwt.MapClaims) string {
		c := maps.Clone(valid)
		for k, v := range change {
			if v == nil {
				delete(c, k)
			} else {
				c[k] = v
			}
		}
		token := jwt.NewWithClaims(method, c)
		if kid != "" {
			token.Header["kid"] = kid
		}
		s, err := token.SignedString(signingKey)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	rs256 := func(change jwt.MapClaims) string { return sign(jwt.SigningMethodRS256, key.private, "k1", change) }

	good := rs256(nil)
	if _, err := verifier.Verify(good); err != nil {
		t.Fatalf("the baseline token is rejected: %v", err)
	}
	if _, err := verifier.Verify(rs256(jwt.MapClaims{"exp": now.Add(-20 * time.Second).Unix()})); err != nil {
		t.Errorf("clock skew of 20 seconds is rejected: %v", err)
	}

	parts := strings.Split(good, ".")
	for name, token := range map[string]string{
		"empty":            "",
		"garbage":          "a.b.c",
		"expired":          rs256(jwt.MapClaims{"exp": now.Add(-time.Minute).Unix()}),
		"no expiry":        rs256(jwt.MapClaims{"exp": nil}),
		"issued in future": rs256(jwt.MapClaims{"iat": now.Add(time.Hour).Unix()}),
		"wrong issuer":     rs256(jwt.MapClaims{"iss": "https://evil.test"}),
		"wrong audience":   rs256(jwt.MapClaims{"aud": "other"}),
		"no subject":       rs256(jwt.MapClaims{"sub": nil}),
		"odd subject":      rs256(jwt.MapClaims{"sub": "1 OR 1=1"}),
		"no role":          rs256(jwt.MapClaims{"role": nil}),
		"other key":        sign(jwt.SigningMethodRS256, other.private, "k1", nil),
		"unknown kid":      sign(jwt.SigningMethodRS256, key.private, "k9", nil),
		"no kid":           sign(jwt.SigningMethodRS256, key.private, "", nil),
		"RS512":            sign(jwt.SigningMethodRS512, key.private, "k1", nil),
		"alg none":         sign(jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, "k1", nil),
		"HS256 public key": sign(jwt.SigningMethodHS256, key.rawPublicPEM, "k1", nil),
		"no signature":     parts[0] + "." + parts[1] + ".",
		"changed claims":   parts[0] + "." + strings.Split(rs256(jwt.MapClaims{"role": "admin"}), ".")[1] + "." + parts[2],
	} {
		if user, err := verifier.Verify(token); err == nil {
			t.Errorf("%s: accepted as %+v", name, user)
		}
	}
}

func TestWeakOrBrokenKeys(t *testing.T) {
	t.Parallel()
	good := newKey(t, 2048)
	for name, key := range map[string]string{"empty": "", "not base64": "%%%", "not PEM": "aGFsbG8=", "public key": good.publicPEM} {
		if _, err := NewSigner(key, "k1", issuer, audience, time.Minute); err == nil {
			t.Errorf("NewSigner accepted a key that is %s", name)
		}
	}
	if _, err := NewVerifier(map[string]string{"k1": "aGFsbG8="}, issuer, audience); err == nil {
		t.Error("NewVerifier accepted a broken key")
	}
	if _, err := NewVerifier(nil, issuer, audience); err == nil {
		t.Error("NewVerifier accepted no keys")
	}
}
