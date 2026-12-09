// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"fmt"
	"net/http"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

// TestIsDatabaseReady covers the StatefulSet readiness interpretation.
func TestIsDatabaseReady(t *testing.T) {
	cases := []struct {
		name string
		sts  *appsv1.StatefulSet
		want bool
	}{
		{"nil statefulset", nil, false},
		{"zero ready replicas", &appsv1.StatefulSet{Status: appsv1.StatefulSetStatus{ReadyReplicas: 0}}, false},
		{"one ready replica", &appsv1.StatefulSet{Status: appsv1.StatefulSetStatus{ReadyReplicas: 1}}, true},
		{"two ready replicas", &appsv1.StatefulSet{Status: appsv1.StatefulSetStatus{ReadyReplicas: 2}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isDatabaseReady(tc.sts); got != tc.want {
				t.Errorf("isDatabaseReady() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestIsDHIS2HTTPReady verifies which HTTP outcomes count as "webapp deployed".
// 200/302/301/401/403 are application-level responses (Flyway completed);
// transport errors, 404 and 5xx are not ready.
func TestIsDHIS2HTTPReady(t *testing.T) {
	cases := []struct {
		name       string
		statusCode int
		err        error
		want       bool
	}{
		{"connection refused", 0, fmt.Errorf("connection refused"), false},
		{"200 OK", http.StatusOK, nil, true},
		{"302 redirect to login", http.StatusFound, nil, true},
		{"301 moved", http.StatusMovedPermanently, nil, true},
		{"401 auth challenge", http.StatusUnauthorized, nil, true},
		{"403 forbidden", http.StatusForbidden, nil, true},
		{"404 webapp not deployed", http.StatusNotFound, nil, false},
		{"500 app failing", http.StatusInternalServerError, nil, false},
		{"503 unavailable", http.StatusServiceUnavailable, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isDHIS2HTTPReady(tc.statusCode, tc.err); got != tc.want {
				t.Errorf("isDHIS2HTTPReady(%d, %v) = %v, want %v", tc.statusCode, tc.err, got, tc.want)
			}
		})
	}
}

// TestDHIS2ProbeURL verifies the in-cluster service URL construction.
func TestDHIS2ProbeURL(t *testing.T) {
	instance := &dhis2v1alpha1.DHIS2Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "myinstance", Namespace: "customer-ns"},
	}
	want := "http://myinstance.customer-ns.svc.cluster.local:8080/api/system/info"
	if got := dhis2ProbeURL(instance); got != want {
		t.Errorf("dhis2ProbeURL() = %q, want %q", got, want)
	}
}

// TestNewCondition verifies condition construction for both states.
func TestNewCondition(t *testing.T) {
	c := newCondition(ConditionReady, true, "InstanceReady", "ok", 3)
	if c.Type != ConditionReady || c.Status != metav1.ConditionTrue || c.Reason != "InstanceReady" || c.ObservedGeneration != 3 {
		t.Errorf("unexpected true condition: %+v", c)
	}
	c = newCondition(ConditionDatabaseReady, false, "PostgreSQLNotReady", "not ready", 7)
	if c.Type != ConditionDatabaseReady || c.Status != metav1.ConditionFalse || c.ObservedGeneration != 7 {
		t.Errorf("unexpected false condition: %+v", c)
	}
}
