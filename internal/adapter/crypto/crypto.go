// Package crypto implements the hashing, randomness and clock ports.
package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

// Argon2 hashes passwords with argon2id, encoded in the standard PHC format
// so parameters can change later without breaking stored hashes.
type Argon2 struct{}

const (
	argonTime    = 2
	argonMemory  = 64 * 1024 // KiB
	argonThreads = 2
	argonKeyLen  = 32
	argonSaltLen = 16
)

func (Argon2) Hash(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// Verify does the full computation even for a malformed or empty hash, so a
// missing account costs the same time as a wrong password.
func (Argon2) Verify(password, encoded string) bool {
	var (
		version       int
		memory, iters uint32
		threads       uint8
		salt, want    []byte
		ok            = false
		parts         = strings.Split(encoded, "$")
	)
	if len(parts) == 6 && parts[1] == "argon2id" {
		_, err1 := fmt.Sscanf(parts[2], "v=%d", &version)
		_, err2 := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iters, &threads)
		s, err3 := base64.RawStdEncoding.DecodeString(parts[4])
		w, err4 := base64.RawStdEncoding.DecodeString(parts[5])
		if err1 == nil && err2 == nil && err3 == nil && err4 == nil &&
			version == argon2.Version && len(w) > 0 && threads > 0 && iters > 0 &&
			memory <= 1024*1024 && iters <= 16 {
			salt, want, ok = s, w, true
		}
	}
	if !ok {
		memory, iters, threads = argonMemory, argonTime, argonThreads
		salt, want = make([]byte, argonSaltLen), make([]byte, argonKeyLen)
	}
	got := argon2.IDKey([]byte(password), salt, iters, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1 && ok
}

// Secrets draws ids and tokens from the system's secure random source.
type Secrets struct{}

func random(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto: no randomness available: " + err.Error())
	}
	return b
}

// NewID returns 32 lowercase hex characters (128 random bits).
func (Secrets) NewID() string { return hex.EncodeToString(random(16)) }

// NewToken returns 43 URL-safe characters (256 random bits).
func (Secrets) NewToken() string { return base64.RawURLEncoding.EncodeToString(random(32)) }

func (Secrets) HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

type SystemClock struct{}

func (SystemClock) Now() time.Time { return time.Now() }
