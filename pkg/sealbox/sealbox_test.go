package sealbox

import (
	"bytes"
	"errors"
	"testing"
)

// fakeSecret - заведомо ненастоящий ключ API в формате Redmine.
const fakeSecret = "0123456789abcdef0123456789abcdef01234567"

func newBox(t *testing.T, fill byte) *Box {
	t.Helper()
	box, err := New(bytes.Repeat([]byte{fill}, KeySize))
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}
	return box
}

func TestSealOpen(t *testing.T) {
	box := newBox(t, 1)
	secret := []byte(fakeSecret)

	sealed, err := box.Seal(secret, "i25s0001")
	if err != nil {
		t.Fatalf("Seal() returned error: %v", err)
	}
	if bytes.Contains(sealed, secret) {
		t.Fatal("sealed data contains the plaintext")
	}

	got, err := box.Open(sealed, "i25s0001")
	if err != nil {
		t.Fatalf("Open() returned error: %v", err)
	}
	if !bytes.Equal(got, secret) {
		t.Errorf("Open() = %q, want %q", got, secret)
	}

	again, _ := box.Seal(secret, "i25s0001")
	if bytes.Equal(again, sealed) {
		t.Error("two seals of the same secret are equal, nonce is not random")
	}
}

// TestOpenRejects - чужой владелец, чужой ключ, порча и чужой формат не открываются.
func TestOpenRejects(t *testing.T) {
	box := newBox(t, 1)
	sealed, err := box.Seal([]byte(fakeSecret), "i25s0001")
	if err != nil {
		t.Fatalf("Seal() returned error: %v", err)
	}

	tampered := bytes.Clone(sealed)
	tampered[len(tampered)-1] ^= 0xff
	otherVersion := bytes.Clone(sealed)
	otherVersion[0] = 2

	for _, tc := range []struct {
		name   string
		box    *Box
		sealed []byte
		owner  string
	}{
		{"чужой владелец", box, sealed, "i25s0002"},
		{"чужой ключ", newBox(t, 2), sealed, "i25s0001"},
		{"порча", box, tampered, "i25s0001"},
		{"другая версия", box, otherVersion, "i25s0001"},
		{"обрезано", box, sealed[:10], "i25s0001"},
		{"пусто", box, nil, "i25s0001"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.box.Open(tc.sealed, tc.owner); !errors.Is(err, ErrOpen) {
				t.Errorf("Open() error = %v, want ErrOpen", err)
			}
		})
	}
}

func TestNewRejectsKeyLength(t *testing.T) {
	for _, n := range []int{0, 16, 31, 33} {
		if _, err := New(make([]byte, n)); err == nil {
			t.Errorf("New() with %d-byte key returned no error", n)
		}
	}
}
