package truenas

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"strings"
)

// NormalizeSHA256 checks a SHA-256 in hex and returns it in lower case.
// An empty value is valid and means "no check".
func NormalizeSHA256(sum string) (string, error) {
	sum = strings.ToLower(strings.TrimSpace(sum))
	if sum == "" {
		return "", nil
	}
	if b, err := hex.DecodeString(sum); err != nil || len(b) != sha256.Size {
		return "", fmt.Errorf("the SHA-256 must have 64 hex characters")
	}
	return sum, nil
}

// SHA256Reader hashes the bytes that go through it. At the end of the
// stream, it compares the hash with the expected value. If they differ,
// it returns an error in place of io.EOF. The upload then stops before
// the middleware finishes the write. A hash check in the browser is not
// possible for a large file, because the browser can hash only a file
// that is fully in memory.
type SHA256Reader struct {
	r    io.Reader
	want string
	h    hash.Hash
	err  error
}

// NewSHA256Reader returns a reader that checks the stream against want.
// want must be a lower-case hex value from NormalizeSHA256. An empty want
// gives a reader that only passes the bytes through.
func NewSHA256Reader(r io.Reader, want string) *SHA256Reader {
	return &SHA256Reader{r: r, want: want, h: sha256.New()}
}

func (s *SHA256Reader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.h.Write(p[:n])
	if err == io.EOF && s.want != "" {
		if got := hex.EncodeToString(s.h.Sum(nil)); got != s.want {
			s.err = fmt.Errorf("the SHA-256 of the file is %s, not %s", got, s.want)
			return n, s.err
		}
	}
	return n, err
}

// Mismatch returns the hash error, or nil if the hash matched or the
// stream did not end.
func (s *SHA256Reader) Mismatch() error { return s.err }
