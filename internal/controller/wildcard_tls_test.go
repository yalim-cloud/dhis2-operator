// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import "testing"

func TestWildcardTLSSecretName(t *testing.T) {
	t.Setenv("WILDCARD_TLS_SECRET", "")
	if got := wildcardTLSSecretName("example.com"); got != "example-com-wildcard-tls" {
		t.Errorf("default name = %q, want example-com-wildcard-tls", got)
	}
	t.Setenv("WILDCARD_TLS_SECRET", "my-wildcard")
	if got := wildcardTLSSecretName("example.com"); got != "my-wildcard" {
		t.Errorf("override = %q, want my-wildcard", got)
	}
}
