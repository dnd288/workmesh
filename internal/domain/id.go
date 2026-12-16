package domain

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync/atomic"
	"time"
)

var idSeq atomic.Uint64

// NewID generates a time-ordered unique identifier with the given prefix (e.g., "rm_...").
func NewID(prefix string) string {
	ms := uint64(time.Now().UTC().UnixMilli())
	seq := idSeq.Add(1) & 0xffff
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	return fmt.Sprintf("%s_%011x%04x%x", prefix, ms, seq, rnd[:])
}

// NowRFC3339 returns the current UTC timestamp formatted cleanly for SQLite text columns.
func NowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

// SHA256Hex returns the lowercase hex SHA-256 digest of s.
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// NewSecretToken generates a cryptographically random hex token for scoped attempt auth.
func NewSecretToken() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return "wm_" + hex.EncodeToString(b[:])
}
