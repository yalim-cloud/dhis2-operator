// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"strings"
	"testing"
)

// TestGenerateRandomPassword_NoIndexOutOfRange guards against the
// special-character index bug: the charset has 26 specials (indices 62-87),
// so drawing 32 offsets from base 62 would index past the end of the string
// and panic the reconciler. Run many iterations since the draw is random.
func TestGenerateRandomPassword_NoIndexOutOfRange(t *testing.T) {
	const (
		lower  = "abcdefghijklmnopqrstuvwxyz"
		upper  = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
		digits = "0123456789"
	)

	for i := 0; i < 500; i++ {
		pw, err := generateRandomPassword(24)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(pw) != 24 {
			t.Fatalf("expected length 24, got %d", len(pw))
		}
		// Composition guarantees: at least one of each class
		if !strings.ContainsAny(pw, lower) {
			t.Errorf("password %q missing lowercase", pw)
		}
		if !strings.ContainsAny(pw, upper) {
			t.Errorf("password %q missing uppercase", pw)
		}
		if !strings.ContainsAny(pw, digits) {
			t.Errorf("password %q missing digit", pw)
		}
	}
}

// TestGenerateRandomPassword_MinLength rejects lengths below 4.
func TestGenerateRandomPassword_MinLength(t *testing.T) {
	if _, err := generateRandomPassword(3); err == nil {
		t.Error("expected error for length < 4")
	}
}
