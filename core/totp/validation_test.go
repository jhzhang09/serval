package totp

import (
	"testing"
	"time"
)

func TestCodeValidationRejectsInvalidParams(t *testing.T) {
	now := time.Unix(1700000000, 0)
	if _, err := CodeRaw([]byte("1234567890"), 32, 30, "SHA1", now); err == nil {
		t.Fatal("Digits=32 should return error instead of divide-by-zero panic")
	}
	if _, err := CodeRaw([]byte("1234567890"), 10, 30, "SHA1", now); err == nil {
		t.Fatal("Digits=10 should return error")
	}
	if _, err := CodeRaw([]byte("1234567890"), 6, -30, "SHA1", now); err == nil {
		t.Fatal("Period=-30 should return error")
	}
	if _, err := CodeRaw([]byte("1234567890"), 6, 86401, "SHA1", now); err == nil {
		t.Fatal("Period=86401 should return error")
	}
}
