// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

// TestCalculateJavaOpts_IncludesExitOnOutOfMemoryError verifies that the
// auto-calculated JAVA_OPTS always carries -XX:+ExitOnOutOfMemoryError so an
// OOM'd JVM exits and Kubernetes restarts the pod instead of hanging as a
// zombie that keeps passing readiness checks.
func TestCalculateJavaOpts_IncludesExitOnOutOfMemoryError(t *testing.T) {
	r := &DHIS2InstanceReconciler{}

	// No resource limits -> defaults
	javaOpts := r.calculateJavaOpts(&dhis2v1alpha1.DHIS2Instance{})
	if !strings.Contains(javaOpts, "-XX:+ExitOnOutOfMemoryError") {
		t.Errorf("expected default JAVA_OPTS to contain -XX:+ExitOnOutOfMemoryError, got %q", javaOpts)
	}
	if !strings.Contains(javaOpts, "-Xmx2048m") || !strings.Contains(javaOpts, "-Xms1024m") {
		t.Errorf("expected default JAVA_OPTS to contain -Xmx2048m -Xms1024m, got %q", javaOpts)
	}

	// With a memory limit -> computed heap still carries the flag
	instance := &dhis2v1alpha1.DHIS2Instance{
		Spec: dhis2v1alpha1.DHIS2InstanceSpec{
			ResourceLimits: &dhis2v1alpha1.ResourceLimitsSpec{
				DHIS2: &dhis2v1alpha1.ComponentResourceLimits{
					Limits: &dhis2v1alpha1.CPUAndMem{Memory: "12Gi"},
				},
			},
		},
	}
	javaOpts = r.calculateJavaOpts(instance)
	if !strings.Contains(javaOpts, "-XX:+ExitOnOutOfMemoryError") {
		t.Errorf("expected computed JAVA_OPTS to contain -XX:+ExitOnOutOfMemoryError, got %q", javaOpts)
	}
	// 12Gi limit: 25% reserved -> Xmx=9216m, Xms=50% -> 4608m
	if !strings.Contains(javaOpts, "-Xmx9216m") || !strings.Contains(javaOpts, "-Xms4608m") {
		t.Errorf("expected computed JAVA_OPTS to contain -Xmx9216m -Xms4608m, got %q", javaOpts)
	}
}

// TestIsEqualEnvVars verifies order-insensitive env comparison used by
// isEqualDeployment so CR env changes (e.g. JAVA_OPTS) propagate to the
// running deployment instead of being silently ignored.
func TestIsEqualEnvVars(t *testing.T) {
	a := []corev1.EnvVar{
		{Name: "WAIT_FOR_DB_CONTAINER", Value: "postgres"},
		{Name: "JAVA_OPTS", Value: "-Xmx8g"},
	}

	// Identical lists are equal
	if !isEqualEnvVars(a, []corev1.EnvVar{
		{Name: "WAIT_FOR_DB_CONTAINER", Value: "postgres"},
		{Name: "JAVA_OPTS", Value: "-Xmx8g"},
	}) {
		t.Error("expected identical env lists to be equal")
	}

	// Reordered lists are equal (no spurious rollout)
	if !isEqualEnvVars(a, []corev1.EnvVar{
		{Name: "JAVA_OPTS", Value: "-Xmx8g"},
		{Name: "WAIT_FOR_DB_CONTAINER", Value: "postgres"},
	}) {
		t.Error("expected reordered env lists to be equal")
	}

	// Changed value must be detected (e.g. JAVA_OPTS update)
	if isEqualEnvVars(a, []corev1.EnvVar{
		{Name: "WAIT_FOR_DB_CONTAINER", Value: "postgres"},
		{Name: "JAVA_OPTS", Value: "-Xmx8g -XX:+ExitOnOutOfMemoryError"},
	}) {
		t.Error("expected changed env value to be detected as different")
	}

	// Different length must be detected
	if isEqualEnvVars(a, a[:1]) {
		t.Error("expected different env list lengths to be detected")
	}

	// valueFrom presence change must be detected
	fromField := corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}
	if isEqualEnvVars(a, []corev1.EnvVar{
		{Name: "WAIT_FOR_DB_CONTAINER", Value: "postgres"},
		{Name: "JAVA_OPTS", Value: "-Xmx8g", ValueFrom: &fromField},
	}) {
		t.Error("expected valueFrom presence change to be detected")
	}
}
