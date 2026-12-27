// Package password hashes passwords with Argon2id.
package password

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/argon2"

	"github.com/homepage408/golang-microservices/pkg/apperror"
)

const (
	saltBytes = 16
	keyBytes  = 32
	// maxWait is how long a request queues for a free slot before it gets a
	// 503. Queueing longer only makes an overload worse.
	maxWait = time.Second
)

// Params is the cost of one hash.
type Params struct {
	MemoryKiB   uint32
	Iterations  uint32
	Parallelism uint8
}

// DefaultParams follow the OWASP recommendation for Argon2id.
var DefaultParams = Params{MemoryKiB: 19 * 1024, Iterations: 2, Parallelism: 1}

// Hasher creates and checks password hashes. It limits how many run at once,
// because each one needs a lot of memory.
type Hasher struct {
	params Params
	slots  chan struct{}
	dummy  string
}

// New returns a Hasher that runs at most maxConcurrent hashes at once.
func New(params Params, maxConcurrent int) *Hasher {
	h := &Hasher{params: params, slots: make(chan struct{}, maxConcurrent)}
	// The key is random, so no password matches it.
	h.dummy = encode(params, randomBytes(saltBytes), randomBytes(keyBytes))
	return h
}

// Dummy returns a hash that matches no password. Checking it for unknown
// accounts takes as long as checking a real one.
func (h *Hasher) Dummy() string { return h.dummy }

// Hash returns the hash of a password in PHC format.
func (h *Hasher) Hash(ctx context.Context, password string) (string, error) {
	release, err := h.acquire(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	salt := randomBytes(saltBytes)
	return encode(h.params, salt, derive(password, salt, h.params, keyBytes)), nil
}

// Verify reports whether password matches the hash, and whether the hash
// should be renewed because it was made with other parameters.
func (h *Hasher) Verify(ctx context.Context, password, encoded string) (match, outdated bool, err error) {
	params, salt, key, err := decode(encoded)
	if err != nil {
		return false, false, err
	}
	release, err := h.acquire(ctx)
	if err != nil {
		return false, false, err
	}
	defer release()
	got := derive(password, salt, params, uint32(len(key))) //nolint:gosec // decode checks the length
	return subtle.ConstantTimeCompare(got, key) == 1, params != h.params, nil
}

func (h *Hasher) acquire(ctx context.Context) (release func(), err error) {
	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	select {
	case h.slots <- struct{}{}:
		return func() { <-h.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, apperror.Wrap(apperror.ServiceUnavailable, errors.New("too many password hashes in progress"))
	}
}

func derive(password string, salt []byte, p Params, length uint32) []byte {
	return argon2.IDKey([]byte(password), salt, p.Iterations, p.MemoryKiB, p.Parallelism, length)
}

// randomBytes relies on crypto/rand.Read never returning an error.
func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

const format = "$argon2id$v=%d$m=%d,t=%d,p=%d$%s"

func encode(p Params, salt, key []byte) string {
	b64 := base64.RawStdEncoding
	return fmt.Sprintf(format, argon2.Version, p.MemoryKiB, p.Iterations, p.Parallelism,
		b64.EncodeToString(salt)+"$"+b64.EncodeToString(key))
}

var errMalformed = errors.New("malformed password hash")

func decode(encoded string) (p Params, salt, key []byte, err error) {
	var version int
	var rest string
	if _, err := fmt.Sscanf(encoded, format, &version, &p.MemoryKiB, &p.Iterations, &p.Parallelism, &rest); err != nil {
		return Params{}, nil, nil, errMalformed
	}
	if version != argon2.Version || p.MemoryKiB == 0 || p.Iterations == 0 || p.Parallelism == 0 {
		return Params{}, nil, nil, errMalformed
	}
	for i, r := range rest {
		if r != '$' {
			continue
		}
		var saltErr, keyErr error
		salt, saltErr = base64.RawStdEncoding.DecodeString(rest[:i])
		key, keyErr = base64.RawStdEncoding.DecodeString(rest[i+1:])
		if saltErr != nil || keyErr != nil || len(salt) < 8 || len(key) < 16 || len(key) > 64 {
			break
		}
		return p, salt, key, nil
	}
	return Params{}, nil, nil, errMalformed
}
