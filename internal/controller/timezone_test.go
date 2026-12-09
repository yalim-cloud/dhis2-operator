// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"strings"
	"testing"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

func timezoneInstance(tz string) *dhis2v1alpha1.DHIS2Instance {
	inst := &dhis2v1alpha1.DHIS2Instance{}
	inst.Name = "test-instance"
	inst.Spec.Timezone = tz
	return inst
}

// TestResolvedTimezone verifies validation against the embedded IANA zone
// database: valid zones pass through (trimmed), empty stays empty (so
// existing instances keep the UTC default and are never rolled), and invalid
// names degrade to empty instead of silently mislabeling timestamps.
func TestResolvedTimezone(t *testing.T) {
	cases := []struct {
		name string
		spec string
		want string
	}{
		{"empty keeps UTC default", "", ""},
		{"whitespace only", "   ", ""},
		{"valid region/city", "Europe/Berlin", "Europe/Berlin"},
		{"valid UTC", "UTC", "UTC"},
		{"valid Etc zone with offset", "Etc/GMT+1", "Etc/GMT+1"},
		{"trimmed around valid zone", " Europe/Paris ", "Europe/Paris"},
		{"invalid zone name", "Mars/Olympus_Mons", ""},
		{"bogus string", "not-a-zone", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolvedTimezone(timezoneInstance(tc.spec)); got != tc.want {
				t.Errorf("resolvedTimezone(%q) = %q, want %q", tc.spec, got, tc.want)
			}
		})
	}
}

// TestGetEnv_Timezone verifies TZ injection into the DHIS2 container env:
// only when spec.timezone is valid, never duplicated over a user-provided
// TZ in spec.env, and never for instances without spec.timezone.
func TestGetEnv_Timezone(t *testing.T) {
	r := &DHIS2InstanceReconciler{}

	// Unset timezone: no TZ env var at all (existing instances untouched).
	for _, e := range r.getEnv(timezoneInstance("")) {
		if e.Name == "TZ" {
			t.Errorf("expected no TZ env when spec.timezone is empty, got %q", e.Value)
		}
	}

	// Valid timezone: TZ injected.
	found := ""
	for _, e := range r.getEnv(timezoneInstance("Europe/Berlin")) {
		if e.Name == "TZ" {
			found = e.Value
		}
	}
	if found != "Europe/Berlin" {
		t.Errorf("expected TZ=Europe/Berlin in env, got %q", found)
	}

	// Explicit TZ in spec.env wins: no second TZ entry added.
	inst := timezoneInstance("Europe/Berlin")
	inst.Spec.Env = []dhis2v1alpha1.Env{{Name: "TZ", Value: "Europe/Paris"}}
	tzCount := 0
	for _, e := range r.getEnv(inst) {
		if e.Name == "TZ" {
			tzCount++
			if e.Value != "Europe/Paris" {
				t.Errorf("expected user-provided TZ=Europe/Paris to win, got %q", e.Value)
			}
		}
	}
	if tzCount != 1 {
		t.Errorf("expected exactly one TZ env var, got %d", tzCount)
	}
}

// TestCalculateJavaOpts_Timezone verifies -Duser.timezone is appended only
// when a valid spec.timezone is set, and never overrides the heap flags.
func TestCalculateJavaOpts_Timezone(t *testing.T) {
	r := &DHIS2InstanceReconciler{}

	if opts := r.calculateJavaOpts(timezoneInstance("")); strings.Contains(opts, "-Duser.timezone") {
		t.Errorf("expected no -Duser.timezone when spec.timezone is empty, got %q", opts)
	}

	opts := r.calculateJavaOpts(timezoneInstance("Europe/Berlin"))
	if !strings.Contains(opts, "-Duser.timezone=Europe/Berlin") {
		t.Errorf("expected -Duser.timezone=Europe/Berlin, got %q", opts)
	}
	// Heap and safety flags must survive.
	for _, want := range []string{"-Xmx", "-XX:+UseG1GC", "-XX:+ExitOnOutOfMemoryError"} {
		if !strings.Contains(opts, want) {
			t.Errorf("expected JAVA_OPTS to keep %q, got %q", want, opts)
		}
	}

	// Invalid timezone must not leak a bogus -Duser.timezone into the JVM.
	if opts := r.calculateJavaOpts(timezoneInstance("Mars/Olympus_Mons")); strings.Contains(opts, "-Duser.timezone") {
		t.Errorf("invalid spec.timezone must be ignored, got %q", opts)
	}
}

// TestGeneratePostgreSQLConfig_Timezone verifies timezone/log_timezone lines
// appear in the generated config only when spec.timezone resolves.
func TestGeneratePostgreSQLConfig_Timezone(t *testing.T) {
	r := &DHIS2InstanceReconciler{}

	conf := r.generatePostgreSQLConfig(timezoneInstance(""), false, bootstrapProfileFromEnv())
	if strings.Contains(conf, "timezone") {
		t.Errorf("expected no timezone lines when spec.timezone is empty, got:\n%s", conf)
	}

	conf = r.generatePostgreSQLConfig(timezoneInstance("Europe/Berlin"), false, bootstrapProfileFromEnv())
	if !strings.Contains(conf, "timezone = 'Europe/Berlin'") || !strings.Contains(conf, "log_timezone = 'Europe/Berlin'") {
		t.Errorf("expected timezone and log_timezone lines, got:\n%s", conf)
	}
}

// TestPostgresContainerEnv_Timezone verifies TZ is added to the PostgreSQL
// container env only when spec.timezone resolves, keeping the base vars intact.
func TestPostgresContainerEnv_Timezone(t *testing.T) {
	inst := timezoneInstance("Europe/Berlin")

	env := postgresContainerEnv(timezoneInstance(""))
	for _, e := range env {
		if e.Name == "TZ" {
			t.Errorf("expected no TZ env when spec.timezone is empty")
		}
	}

	env = postgresContainerEnv(inst)
	tzFound := 0
	baseFound := 0
	for _, e := range env {
		switch e.Name {
		case "TZ":
			tzFound++
			if e.Value != "Europe/Berlin" {
				t.Errorf("expected TZ=Europe/Berlin, got %q", e.Value)
			}
		case "POSTGRES_DB", "POSTGRES_USER", "POSTGRES_PASSWORD", "PGDATA":
			baseFound++
		}
	}
	if tzFound != 1 {
		t.Errorf("expected exactly one TZ env var, got %d", tzFound)
	}
	if baseFound != 4 {
		t.Errorf("expected the 4 base postgres env vars to remain, got %d", baseFound)
	}
}
