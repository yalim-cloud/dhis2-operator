// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package utils

import "strings"

// IsValidCustomDomain reports whether domain is a syntactically valid,
// fully-qualified domain name suitable for issuing a public TLS certificate.
//
// Let's Encrypt (ACME) rejects identifiers that do not end with a valid public
// suffix (TLD). A user-supplied customDomain such as "myinstance" (bare label) or
// "myhost.dhis2" (non-public TLD) produces a Certificate that can never
// become Ready and raises a CertManagerCertNotReady alert. This check enforces
// the minimal structural rules so such values are rejected before they reach
// cert-manager:
//
//   - at least two labels separated by a dot (i.e. a TLD is present)
//   - every label is 1-63 chars of [a-z0-9-], not starting/ending with a hyphen
//   - the final label (TLD) is alphabetic and at least 2 chars
//
// It is intentionally a structural check, not a DNS lookup; whether the domain
// actually resolves is verified separately (e.g. by the portal before enabling
// a custom domain).
func IsValidCustomDomain(domain string) bool {
	if domain == "" {
		return false
	}
	if len(domain) > 253 {
		return false
	}
	if strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return false
	}

	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false // bare label such as "myinstance" has no TLD
	}

	for _, label := range labels {
		if !isValidDNSLabel(label) {
			return false
		}
	}

	// The TLD must be alphabetic (no digits/hyphens) and at least 2 chars.
	// Real public TLDs (.com, .cloud, .ci, .org) are alphabetic, so this
	// rejects values such as "myhost.dhis2" (TLD "dhis2" has a digit) and
	// "host.123". Non-public but alphabetic TLDs are caught by the DNS
	// pre-check rather than this structural validator.
	tld := labels[len(labels)-1]
	if len(tld) < 2 {
		return false
	}
	for _, r := range tld {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

// isValidDNSLabel validates a single DNS label per RFC 1123.
func isValidDNSLabel(label string) bool {
	n := len(label)
	if n == 0 || n > 63 {
		return false
	}
	if label[0] == '-' || label[n-1] == '-' {
		return false
	}
	for i := 0; i < n; i++ {
		c := label[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}
