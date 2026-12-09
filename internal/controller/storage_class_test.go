// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import "testing"

func TestStorageClassFromEnv(t *testing.T) {
	cases := []struct {
		name     string
		val      string
		set      bool
		fallback string
		want     string
	}{
		{"unset uses fallback", "", false, "my-block-class", "my-block-class"},
		{"empty uses fallback", "", true, "my-block-class", "my-block-class"},
		{"blank uses fallback", "   ", true, "my-block-class", "my-block-class"},
		{"override", "my-rwo-class", true, "my-block-class", "my-rwo-class"},
		{"override trimmed", "  my-rwo-class  ", true, "my-block-class", "my-rwo-class"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv("TEST_STORAGE_CLASS", tc.val)
			}
			if got := storageClassFromEnv("TEST_STORAGE_CLASS", tc.fallback); got != tc.want {
				t.Errorf("storageClassFromEnv() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDefaultStorageClasses(t *testing.T) {
	// With no env overrides the defaults must stay empty so the operator is
	// storage-backend agnostic and PVCs resolve to the cluster default.
	if defaultDataStorageClass != "" {
		t.Errorf("defaultDataStorageClass = %q, want empty", defaultDataStorageClass)
	}
	if defaultDBStorageClass != "" {
		t.Errorf("defaultDBStorageClass = %q, want empty", defaultDBStorageClass)
	}
	if defaultRedisStorageClass != "" {
		t.Errorf("defaultRedisStorageClass = %q, want empty", defaultRedisStorageClass)
	}
}

func TestStorageClassNamePtr(t *testing.T) {
	if got := storageClassNamePtr(""); got != nil {
		t.Errorf("storageClassNamePtr(\"\") = %v, want nil (cluster default applies)", *got)
	}
	got := storageClassNamePtr("my-rwx-class")
	if got == nil || *got != "my-rwx-class" {
		t.Errorf("storageClassNamePtr(\"my-rwx-class\") = %v, want pointer to my-rwx-class", got)
	}
}
