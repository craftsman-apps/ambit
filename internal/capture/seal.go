package capture

// Sealing (design 3.4): a text is encrypted to the public key of its window (and subject) so that ambit-capture, which holds public
// keys only, can write it and never read it back. Standard library only.
//
// Format of a sealed text: version (1 byte) | ephemeral public key (32) | nonce (12) | AES-256-GCM ciphertext and tag.
// Each text gets a fresh X25519 key pair, so no two texts share a key. The key comes from HKDF-SHA256 over the shared secret, with the
// two public keys as salt. The associated data binds the text to its window, subject, step and part: a row moved to another place
// does not open.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	sealVersion = 1
	sealInfo    = "ambit-capture seal v1"
	pubLen      = 32
	nonceLen    = 12
)

// Where names the place of one text; it is the associated data of its encryption.
type Where struct {
	Window      string
	SubjectHash string // hex of SubjectHash
	Step        string // span ID
	Part        string // prompt-message, answer, tool-calls, arguments, result
	// Message is the hash of a prompt message (empty for the other parts), so two messages of one step do not swap.
	Message string
	// Seq is the place of a prompt message in its prompt: a changed value (a row moved in the replay) does not open.
	Seq uint16
}

// aad is each field with its length, so ("ab","c") and ("a","bc") differ.
func (w Where) aad() []byte {
	var b []byte
	for _, f := range []string{w.Window, w.SubjectHash, w.Step, w.Part, w.Message} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(f)))
		b = append(b, f...)
	}
	return binary.BigEndian.AppendUint16(b, w.Seq)
}

// Seal encrypts plain to pub. It never reads the private key.
func Seal(pub *ecdh.PublicKey, w Where, plain []byte) ([]byte, error) {
	if pub == nil {
		return nil, errors.New("no public key")
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	secret, err := eph.ECDH(pub)
	if err != nil {
		return nil, err
	}
	aead, err := sealCipher(secret, eph.PublicKey().Bytes(), pub.Bytes())
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, 1+pubLen+nonceLen+len(plain)+aead.Overhead())
	out = append(out, sealVersion)
	out = append(out, eph.PublicKey().Bytes()...)
	nonce := make([]byte, nonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out = append(out, nonce...)
	return aead.Seal(out, nonce, plain, w.aad()), nil
}

// Open decrypts a sealed text with the private key. Only the console calls it (and the tests).
func Open(priv *ecdh.PrivateKey, w Where, sealed []byte) ([]byte, error) {
	if len(sealed) < 1+pubLen+nonceLen+16 || sealed[0] != sealVersion {
		return nil, errors.New("not a sealed text")
	}
	eph, err := ecdh.X25519().NewPublicKey(sealed[1 : 1+pubLen])
	if err != nil {
		return nil, err
	}
	secret, err := priv.ECDH(eph)
	if err != nil {
		return nil, err
	}
	aead, err := sealCipher(secret, sealed[1:1+pubLen], priv.PublicKey().Bytes())
	if err != nil {
		return nil, err
	}
	rest := sealed[1+pubLen:]
	plain, err := aead.Open(nil, rest[:nonceLen], rest[nonceLen:], w.aad())
	if err != nil {
		return nil, errors.New("cannot open: wrong key, or the text or its place changed")
	}
	return plain, nil
}

func sealCipher(secret, ephPub, recipientPub []byte) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, secret, append(append([]byte{}, ephPub...), recipientPub...), sealInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("hkdf: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
