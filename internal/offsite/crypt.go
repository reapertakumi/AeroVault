package offsite

import (
	"bufio"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

// Encrypted objects: "AVE1", a 16-byte random nonce prefix, then the data in
// 64 KiB chunks, each sealed with XChaCha20-Poly1305. A chunk's nonce is the
// prefix and its number; the top bit marks the last chunk, so a file cut
// short or with chunks swapped or dropped fails to decrypt. The object name
// is bound in as additional data, so objects cannot be swapped either.

const (
	magic     = "AVE1"
	chunkSize = 64 << 10
	headLen   = 4 + 16
)

var ErrDecrypt = errors.New("cannot decrypt: wrong passphrase, or the data was damaged or tampered with")

// deriveKey turns the passphrase into the encryption key (argon2id).
func deriveKey(pass string, salt []byte) []byte {
	return argon2.IDKey([]byte(pass), salt, 3, 64*1024, 2, chacha20poly1305.KeySize)
}

// sealedSize is the encrypted size of n bytes.
func sealedSize(n int64) int64 {
	chunks := (n + chunkSize - 1) / chunkSize
	if chunks == 0 {
		chunks = 1
	}
	return headLen + n + chunks*chacha20poly1305.Overhead
}

func chunkNonce(prefix []byte, i uint64, last bool) []byte {
	n := make([]byte, chacha20poly1305.NonceSizeX)
	copy(n, prefix)
	if last {
		i |= 1 << 63
	}
	binary.BigEndian.PutUint64(n[16:], i)
	return n
}

// encReader encrypts src (exactly size bytes) as it is read.
type encReader struct {
	src  io.Reader
	left int64
	aead interface {
		Seal(dst, nonce, plain, ad []byte) []byte
	}
	ad     []byte
	prefix []byte
	i      uint64
	buf    []byte
	out    []byte
	done   bool
}

func newEncReader(key []byte, name string, src io.Reader, size int64) (*encReader, error) {
	a, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	p := make([]byte, 16)
	if _, err := rand.Read(p); err != nil {
		return nil, err
	}
	return &encReader{src: src, left: size, aead: a, ad: []byte(name), prefix: p,
		buf: make([]byte, chunkSize), out: append([]byte(magic), p...)}, nil
}

func (e *encReader) Read(p []byte) (int, error) {
	for len(e.out) == 0 {
		if e.done {
			return 0, io.EOF
		}
		n := int64(chunkSize)
		if e.left < n {
			n = e.left
		}
		if _, err := io.ReadFull(e.src, e.buf[:n]); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF // the file shrank while we read it
			}
			return 0, err
		}
		e.left -= n
		last := e.left == 0
		e.out = e.aead.Seal(e.out[:0], chunkNonce(e.prefix, e.i, last), e.buf[:n], e.ad)
		e.i++
		e.done = last
	}
	n := copy(p, e.out)
	e.out = e.out[n:]
	return n, nil
}

// decrypt copies the plaintext of an encrypted object to dst.
func decrypt(key []byte, name string, src io.Reader, dst io.Writer) (int64, error) {
	a, err := chacha20poly1305.NewX(key)
	if err != nil {
		return 0, err
	}
	br := bufio.NewReaderSize(src, 2*chunkSize)
	head := make([]byte, headLen)
	if _, err := io.ReadFull(br, head); err != nil || string(head[:4]) != magic {
		return 0, ErrDecrypt
	}
	prefix := head[4:]
	buf := make([]byte, chunkSize+chacha20poly1305.Overhead)
	var total int64
	for i := uint64(0); ; i++ {
		n, err := io.ReadFull(br, buf)
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return total, err
		}
		last := n < len(buf)
		if !last {
			if _, perr := br.Peek(1); perr != nil {
				last = true
			}
		}
		plain, oerr := a.Open(buf[:0], chunkNonce(prefix, i, last), buf[:n], []byte(name))
		if oerr != nil {
			return total, ErrDecrypt
		}
		if _, err := dst.Write(plain); err != nil {
			return total, err
		}
		total += int64(len(plain))
		if last {
			return total, nil
		}
	}
}
