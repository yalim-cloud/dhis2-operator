// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package utils

import (
	"testing"

	corev1 "k8s.io/api/core/v1"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

func TestInstanceAppLabels(t *testing.T) {
	got := InstanceAppLabels("test-instance")
	want := []string{"test-instance", "test-instance-postgresql", "test-instance-redis"}
	if len(got) != len(want) {
		t.Fatalf("expected %d labels, got %d", len(want), len(got))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("label %d: expected %q, got %q", i, want[i], got[i])
		}
	}
}

func TestColocationEnabled(t *testing.T) {
	if !ColocationEnabled(nil) {
		t.Error("expected colocation enabled for nil config (default on)")
	}
	if !ColocationEnabled(&dhis2v1alpha1.SchedulingConfig{}) {
		t.Error("expected colocation enabled when DisableColocation is false")
	}
	if ColocationEnabled(&dhis2v1alpha1.SchedulingConfig{DisableColocation: true}) {
		t.Error("expected colocation disabled when DisableColocation is true")
	}
}

func TestHasExplicitPlacement(t *testing.T) {
	cases := []struct {
		name string
		cfg  *dhis2v1alpha1.SchedulingConfig
		want bool
	}{
		{"nil config", nil, false},
		{"empty config", &dhis2v1alpha1.SchedulingConfig{}, false},
		{"only excluded nodes", &dhis2v1alpha1.SchedulingConfig{ExcludedNodes: []string{"node-a"}}, false},
		{"allowed nodes", &dhis2v1alpha1.SchedulingConfig{AllowedNodes: []string{"storage-0"}}, true},
		{"preferred nodes", &dhis2v1alpha1.SchedulingConfig{PreferredNodes: []string{"storage-0"}}, true},
		{"node selector", &dhis2v1alpha1.SchedulingConfig{NodeSelector: map[string]string{"zone": "zone-a"}}, true},
	}
	for _, tc := range cases {
		if got := HasExplicitPlacement(tc.cfg); got != tc.want {
			t.Errorf("%s: expected %v, got %v", tc.name, tc.want, got)
		}
	}
}

func TestBuildColocationPodAffinity(t *testing.T) {
	pa := BuildColocationPodAffinity(InstanceAppLabels("dev-instance"))
	if pa == nil {
		t.Fatal("expected non-nil PodAffinity")
	}
	terms := pa.RequiredDuringSchedulingIgnoredDuringExecution
	if len(terms) != 1 {
		t.Fatalf("expected 1 required term, got %d", len(terms))
	}
	if terms[0].TopologyKey != ColocationTopologyKey {
		t.Errorf("expected topology key %q, got %q", ColocationTopologyKey, terms[0].TopologyKey)
	}
	sel := terms[0].LabelSelector
	if sel == nil || len(sel.MatchExpressions) != 1 {
		t.Fatal("expected a single matchExpression on the label selector")
	}
	expr := sel.MatchExpressions[0]
	if expr.Key != "app" || expr.Operator != "In" {
		t.Errorf("expected app In expression, got %s %s", expr.Key, expr.Operator)
	}
	if len(expr.Values) != 3 {
		t.Errorf("expected 3 app label values, got %v", expr.Values)
	}
}

func TestRequireZoneLabel(t *testing.T) {
	// nil input allocates a NodeAffinity with the zone requirement.
	na := RequireZoneLabel(nil)
	if na == nil || na.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		t.Fatal("expected non-nil NodeAffinity with required terms")
	}
	terms := na.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if len(terms) != 1 || len(terms[0].MatchExpressions) != 1 {
		t.Fatalf("expected 1 term with 1 expression, got %+v", terms)
	}
	if terms[0].MatchExpressions[0].Key != ColocationTopologyKey ||
		terms[0].MatchExpressions[0].Operator != corev1.NodeSelectorOpExists {
		t.Errorf("expected zone Exists expression, got %+v", terms[0].MatchExpressions[0])
	}

	// Existing required terms keep their expressions and gain the zone one.
	base := &corev1.NodeAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{
				{
					MatchExpressions: []corev1.NodeSelectorRequirement{
						{Key: "kubernetes.io/hostname", Operator: corev1.NodeSelectorOpNotIn, Values: []string{"node-a"}},
					},
				},
			},
		},
	}
	got := RequireZoneLabel(base)
	terms = got.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if len(terms) != 1 || len(terms[0].MatchExpressions) != 2 {
		t.Fatalf("expected 1 term with 2 expressions, got %+v", terms)
	}
}

func TestIsEqualPodAffinity(t *testing.T) {
	a := BuildColocationPodAffinity(InstanceAppLabels("x"))
	b := BuildColocationPodAffinity(InstanceAppLabels("x"))
	if !IsEqualPodAffinity(a, b) {
		t.Error("expected identical colocation affinities to be equal")
	}
	if !IsEqualPodAffinity(nil, nil) {
		t.Error("expected two nil affinities to be equal")
	}
	if IsEqualPodAffinity(nil, b) {
		t.Error("expected nil vs non-nil to differ")
	}
	other := BuildColocationPodAffinity(InstanceAppLabels("y"))
	if IsEqualPodAffinity(a, other) {
		t.Error("expected different label values to differ")
	}
}
