package pcare

import (
	"errors"
	"strings"
	"testing"

	lzstring "github.com/daku10/go-lz-string"
)

func TestDecryptLZStringResponse(t *testing.T) {
	const plain = `{"noKartu":"0000000000001","nama":"PASIEN"}`
	compressed, err := lzstring.CompressToEncodedURIComponent(plain)
	if err != nil {
		t.Fatal(err)
	}
	encoded := encryptTestResponse(t, compressed, "cons", "secret", "123")
	got, err := decrypt(encoded, "cons", "secret", "123")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != plain {
		t.Fatalf("decrypted response = %q, want %q", got, plain)
	}
}

func TestDecompressRejectsOversizedLZString(t *testing.T) {
	const limit = 256
	compressed, err := lzstring.CompressToEncodedURIComponent(strings.Repeat("a", limit+1))
	if err != nil {
		t.Fatal(err)
	}
	_, err = decompressFromEncodedURIComponent(compressed, limit)
	if !errors.Is(err, errResponseTooLarge) {
		t.Fatalf("error = %v, want %v", err, errResponseTooLarge)
	}
}
