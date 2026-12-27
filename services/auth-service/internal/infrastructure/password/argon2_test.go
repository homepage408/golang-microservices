package password

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/homepage408/golang-microservices/pkg/apperror"
)

var cheap = Params{MemoryKiB: 64, Iterations: 1, Parallelism: 1}

func TestHashAndVerify(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := New(cheap, 2)

	hash, err := h.Hash(ctx, "benar sekali 123")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Errorf("hash = %s", hash)
	}
	if again, _ := h.Hash(ctx, "benar sekali 123"); again == hash {
		t.Error("two hashes of one password are equal, the salt is missing")
	}
	for password, want := range map[string]bool{"benar sekali 123": true, "Benar sekali 123": false, "benar sekali 123 ": false, "": false} {
		if match, outdated, err := h.Verify(ctx, password, hash); err != nil || match != want || outdated {
			t.Errorf("Verify(%q) = %v, %v, %v, want %v", password, match, outdated, err, want)
		}
	}
	if match, _, err := h.Verify(ctx, "", h.Dummy()); err != nil || match {
		t.Errorf("the dummy hash matches: %v, %v", match, err)
	}

	match, outdated, err := New(Params{MemoryKiB: 128, Iterations: 1, Parallelism: 1}, 1).Verify(ctx, "benar sekali 123", hash)
	if err != nil || !match || !outdated {
		t.Errorf("hash with old parameters: match %v, outdated %v, %v", match, outdated, err)
	}
}

// The reference value comes from the argon2 command line tool:
// printf password | argon2 somesalt -id -t 2 -k 65536 -p 1 -l 32 -e
func TestVerifyKnownHash(t *testing.T) {
	t.Parallel()
	const reference = "$argon2id$v=19$m=65536,t=2,p=1$c29tZXNhbHQ$CTFhFdXPJO1aFaMaO6Mm5c8y7cJHAph8ArZWb2GRPPc"
	match, _, err := New(cheap, 1).Verify(t.Context(), "password", reference)
	if err != nil || !match {
		t.Errorf("Verify() = %v, %v", match, err)
	}
}

func TestMalformedHashes(t *testing.T) {
	t.Parallel()
	h := New(cheap, 1)
	for _, hash := range []string{
		"", "plain", "$2a$10$abc", "$argon2id$v=19$m=64,t=1,p=1$", "$argon2id$v=19$m=64,t=1,p=1$c2FsdA$",
		"$argon2id$v=18$m=64,t=1,p=1$c29tZXNhbHQ$CTFhFdXPJO1aFaMaO6Mm5c8y7cJHAph8ArZWb2GRPPc",
		"$argon2id$v=19$m=64,t=0,p=1$c29tZXNhbHQ$CTFhFdXPJO1aFaMaO6Mm5c8y7cJHAph8ArZWb2GRPPc",
	} {
		if match, _, err := h.Verify(t.Context(), "", hash); err == nil || match {
			t.Errorf("Verify accepted %q", hash)
		}
	}
}

func TestConcurrencyLimit(t *testing.T) {
	t.Parallel()
	h := New(cheap, 1)
	h.slots <- struct{}{}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.Hash(canceled, "x"); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled request: %v", err)
	}
	_, err := h.Hash(t.Context(), "x")
	if got := apperror.From(err).Code; got != apperror.ServiceUnavailable {
		t.Errorf("full hasher: %v", err)
	}
	<-h.slots
	if _, err := h.Hash(t.Context(), "x"); err != nil {
		t.Errorf("free hasher: %v", err)
	}
}
