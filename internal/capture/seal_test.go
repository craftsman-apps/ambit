package capture

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"testing"
)

func keyPair(t *testing.T) *ecdh.PrivateKey {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

var where = Where{Window: "cw-7f3a", SubjectHash: "0123456789abcdef0123456789abcdef", Step: "00f067aa0ba902b7", Part: "answer"}

func TestSealRoundTrip(t *testing.T) {
	k := keyPair(t)
	plain := []byte(`{"role":"assistant","content":"The refund for order 1182 was approved."}`)
	sealed, err := Seal(k.PublicKey(), where, plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("refund")) {
		t.Fatal("the sealed text holds the plain text")
	}
	got, err := Open(k, where, sealed)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("Open = %q, %v", got, err)
	}
}

func TestSealFailsOnChange(t *testing.T) {
	k := keyPair(t)
	sealed, err := Seal(k.PublicKey(), where, []byte("quarterly numbers"))
	if err != nil {
		t.Fatal(err)
	}
	flip := func(i int) []byte { c := bytes.Clone(sealed); c[i] ^= 1; return c }
	other := func(f func(*Where)) Where { w := where; f(&w); return w }
	for name, tc := range map[string]struct {
		key    *ecdh.PrivateKey
		where  Where
		sealed []byte
	}{
		"changed ciphertext byte": {k, where, flip(len(sealed) - 20)},
		"changed tag byte":        {k, where, flip(len(sealed) - 1)},
		"changed ephemeral key":   {k, where, flip(5)},
		"changed nonce":           {k, where, flip(1 + pubLen + 2)},
		"other window":            {k, other(func(w *Where) { w.Window = "cw-0000" }), sealed},
		"other subject":           {k, other(func(w *Where) { w.SubjectHash = "ffffffffffffffffffffffffffffffff" }), sealed},
		"other step":              {k, other(func(w *Where) { w.Step = "0000000000000000" }), sealed},
		"other part":              {k, other(func(w *Where) { w.Part = "result" }), sealed},
		"other message":           {k, other(func(w *Where) { w.Message = "aa" }), sealed},
		"wrong key":               {keyPair(t), where, sealed},
		"too short":               {k, where, sealed[:20]},
	} {
		if _, err := Open(tc.key, tc.where, tc.sealed); err == nil {
			t.Errorf("%s: Open succeeded", name)
		}
	}
}

func TestSealAssociatedDataIsNotAmbiguous(t *testing.T) {
	k := keyPair(t)
	a := Where{Window: "ab", SubjectHash: "c"}
	b := Where{Window: "a", SubjectHash: "bc"}
	sealed, _ := Seal(k.PublicKey(), a, []byte("x"))
	if _, err := Open(k, b, sealed); err == nil {
		t.Fatal("fields moved across a boundary still open")
	}
}

func TestSealUsesAFreshKeyForEachText(t *testing.T) {
	k := keyPair(t)
	a, _ := Seal(k.PublicKey(), where, []byte("same text"))
	b, _ := Seal(k.PublicKey(), where, []byte("same text"))
	if bytes.Equal(a[1:1+pubLen], b[1:1+pubLen]) {
		t.Fatal("two texts share an ephemeral key")
	}
	if bytes.Equal(a, b) {
		t.Fatal("two seals of one text are equal")
	}
}

func TestSealRefusesNoKey(t *testing.T) {
	if _, err := Seal(nil, where, []byte("x")); err == nil {
		t.Fatal("Seal without a key succeeded")
	}
}
