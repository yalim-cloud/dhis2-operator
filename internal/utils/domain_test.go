// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package utils

import (
	"strings"
	"testing"
)

func TestIsValidCustomDomain(t *testing.T) {
	tests := []struct {
		name   string
		domain string
		want   bool
	}{
		// Valid, publicly issuable domains
		{"standard subdomain", "app.example.com", true},
		{"apex domain", "example.com", true},
		{"short tld", "example.ci", true},
		{"hyphenated labels", "my-app.my-domain.org", true},
		{"default domain host", "my-dhis2.example.com", true},
		{"yalim cloud host", "demo.yalim.cloud", true},
		{"uppercase tolerated", "App.Example.COM", true},

		// Invalid: no TLD / bare label (caused a production incident)
		{"bare label", "myinstance", false},
		{"bare label localhost", "localhost", false},

		// Invalid: numeric or single-char TLD
		{"numeric tld", "host.123", false},
		{"single char tld", "host.c", false},

		// Invalid: empty / malformed
		{"empty", "", false},
		{"leading dot", ".example.com", false},
		{"trailing dot", "example.com.", false},
		{"double dot", "example..com", false},
		{"only dot", ".", false},

		// Invalid: label rules (RFC 1123)
		{"label starts with hyphen", "-bad.example.com", false},
		{"label ends with hyphen", "bad-.example.com", false},
		{"underscore in label", "bad_host.example.com", false},
		{"space in label", "bad host.example.com", false},
		{"label too long", strings.Repeat("a", 64) + ".com", false},

		// Invalid: overall length
		{"domain too long", strings.Repeat("a.", 130) + "com", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsValidCustomDomain(tt.domain); got != tt.want {
				t.Errorf("IsValidCustomDomain(%q) = %v, want %v", tt.domain, got, tt.want)
			}
		})
	}
}

// TestIsValidCustomDomain_KnownIncidentValues locks in the two kinds of
// production values that caused CertManagerCertNotReady alerts on 2026-08-01.
func TestIsValidCustomDomain_KnownIncidentValues(t *testing.T) {
	if IsValidCustomDomain("myinstance") {
		t.Error("bare label 'myinstance' must be rejected (caused secret-name collision)")
	}
	// "myhost.dhis2" has a TLD containing a digit ("dhis2"); real public
	// TLDs are alphabetic, so the structural validator rejects it too.
	if IsValidCustomDomain("myhost.dhis2") {
		t.Error("'myhost.dhis2' must be rejected (TLD 'dhis2' is not a valid public suffix)")
	}
}
