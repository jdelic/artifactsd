package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"
)

// TokenPrefixValue is the literal prefix on every management API token.
const TokenPrefixValue = "tok_"

// SharePrefixValue is the literal prefix on every share id (the unguessable
// capability in a /s/{share_id}/ URL, design/04 §6).
const SharePrefixValue = "shr_"

// UploadPrefixValue is the literal prefix on every large-upload session id (the
// unguessable capability in a PUT /api/v1/uploads/{upload_id} URL, design/07 §3).
const UploadPrefixValue = "upl_"

// UploadRequestPrefixValue is the literal prefix on every upload request id (the
// unguessable capability in a /r/{request_id} URL, design/15 §2).
const UploadRequestPrefixValue = "urq_"

// SubmissionPrefixValue is the prefix on every per-submission short id used as
// a folder name when use_submission_folders is set (design/15 §3).
const SubmissionPrefixValue = "sub_"

// tokenSecretBytes is the entropy of the random secret (256 bits, design/06 §1.1).
const tokenSecretBytes = 32

// shareSecretBytes is the entropy of a share id (128 bits is ample for an
// unguessable URL capability while keeping the id short).
const shareSecretBytes = 16

// uploadSecretBytes is the entropy of an upload session id (design/07 §3 wants
// at least 95 bits; 128 bits matches the share id capability).
const uploadSecretBytes = 16

// uploadRequestSecretBytes is the entropy of an upload request id (design/15
// §2: ≥16 base62 chars, ~95 bits).
const uploadRequestSecretBytes = 16

// submissionSecretBytes is the entropy of a per-submission short id (used as
// a folder name; 8 bytes / 64 bits is sufficient given it is local to one
// upload request's collection folder).
const submissionSecretBytes = 8

// prefixLen is how many leading characters are stored as token_prefix for
// display/lookup hinting (covers "tok_" + 8 secret chars).
const prefixLen = 12

// base62Alphabet is the digit set for token secrets.
const base62Alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// HashToken returns the lower-case hex sha256 of a token string. Bearer and API
// tokens are high-entropy, so a fast indexable hash is appropriate (design/06
// §1.1/§2) — argon2 is reserved for low-entropy passwords.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// EqualHash reports whether two hex digests are equal in constant time.
func EqualHash(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// VerifyToken reports whether a presented token matches a stored sha256 hex
// hash, in constant time.
func VerifyToken(token, storedHash string) bool {
	return EqualHash(HashToken(token), storedHash)
}

// GenerateToken mints a new management API token. It returns the full token
// (shown to the operator exactly once), its sha256 hash (to persist), and the
// display prefix. The secret carries 256 bits of CSPRNG entropy.
func GenerateToken() (token, hash, prefix string, err error) {
	secret, err := randomBase62(tokenSecretBytes)
	if err != nil {
		return "", "", "", err
	}
	token = TokenPrefixValue + secret
	return token, HashToken(token), TokenPrefix(token), nil
}

// GenerateShareID mints a new unguessable share id (design/04 §6). Possession of
// the id is the capability to reach the share, so it carries CSPRNG entropy and
// is never derived from the target.
func GenerateShareID() (string, error) {
	secret, err := randomBase62(shareSecretBytes)
	if err != nil {
		return "", err
	}
	return SharePrefixValue + secret, nil
}

// GenerateUploadID mints a new unguessable large-upload session id (design/07
// §3, decision D2). Possession of the id (via the upload_url) is the sole
// capability needed to stream bytes to it — no bearer token is checked.
func GenerateUploadID() (string, error) {
	secret, err := randomBase62(uploadSecretBytes)
	if err != nil {
		return "", err
	}
	return UploadPrefixValue + secret, nil
}

// GenerateUploadRequestID mints a new unguessable upload request id (design/15
// §2). Possession of the id (via the /r/{request_id} URL) is the capability —
// no bearer token is checked on the upload form.
func GenerateUploadRequestID() (string, error) {
	secret, err := randomBase62(uploadRequestSecretBytes)
	if err != nil {
		return "", err
	}
	return UploadRequestPrefixValue + secret, nil
}

// GenerateSubmissionID mints a short id for one submission within an upload
// request. Used as a folder name when use_submission_folders is set.
func GenerateSubmissionID() (string, error) {
	secret, err := randomBase62(submissionSecretBytes)
	if err != nil {
		return "", err
	}
	return SubmissionPrefixValue + secret, nil
}

// NormalizeBootstrapToken maps the operator-chosen bootstrap secret
// (ARTIFACTSD_BOOTSTRAP_TOKEN) to the tok_-prefixed form it is stored and
// looked up under. A secret that already carries the prefix is used as-is,
// so "tok_x" is stored as "tok_x", not "tok_tok_x".
func NormalizeBootstrapToken(token string) string {
	if strings.HasPrefix(token, TokenPrefixValue) {
		return token
	}
	return TokenPrefixValue + token
}

// PlaceholderBootstrapToken is the value the shipped examples used for
// ARTIFACTSD_BOOTSTRAP_TOKEN. It is public knowledge, so it must never be a
// working admin credential.
const PlaceholderBootstrapToken = "change-me"

// IsPlaceholderBootstrapToken reports whether token is the shipped
// placeholder, ignoring case, surrounding whitespace and a tok_ prefix.
func IsPlaceholderBootstrapToken(token string) bool {
	token = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(token)), TokenPrefixValue)
	return token == PlaceholderBootstrapToken
}

// TokenPrefix returns the leading prefixLen characters of a token for display.
func TokenPrefix(token string) string {
	if len(token) <= prefixLen {
		return token
	}
	return token[:prefixLen]
}

// randomBase62 returns a base62 string encoding nbytes of CSPRNG entropy.
func randomBase62(nbytes int) (string, error) {
	buf := make([]byte, nbytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("auth: reading entropy: %w", err)
	}
	n := new(big.Int).SetBytes(buf)
	if n.Sign() == 0 {
		return "0", nil
	}

	base := big.NewInt(62)
	mod := new(big.Int)
	var sb strings.Builder
	for n.Sign() > 0 {
		n.DivMod(n, base, mod)
		sb.WriteByte(base62Alphabet[mod.Int64()])
	}
	// Digits were emitted least-significant first; reverse for canonical order.
	return reverse(sb.String()), nil
}

func reverse(s string) string {
	b := []byte(s)
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}
