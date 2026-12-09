// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"testing"

	corev1 "k8s.io/api/core/v1"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

// setTestNodeDefaults installs neutral cluster-topology defaults for the
// duration of a test. The production values are env-driven (EXCLUDED_NODES,
// PREFERRED_STORAGE_NODES) and empty in the test environment.
func setTestNodeDefaults(t *testing.T) {
	t.Helper()
	oldExcluded, oldPreferred := defaultExcludedNodes, defaultPreferredStorageNodes
	defaultExcludedNodes = []string{"node-a", "node-b"}
	defaultPreferredStorageNodes = []string{"storage-0", "storage-1"}
	t.Cleanup(func() {
		defaultExcludedNodes, defaultPreferredStorageNodes = oldExcluded, oldPreferred
	})
}

// TestNodesFromEnv verifies the comma-separated env parsing: whitespace is
// trimmed, empty entries dropped, and an unset/empty variable yields nil.
func TestNodesFromEnv(t *testing.T) {
	cases := []struct {
		name string
		val  string
		want []string
	}{
		{"unset", "", nil},
		{"single", "node-a", []string{"node-a"}},
		{"list", "node-a,node-b", []string{"node-a", "node-b"}},
		{"whitespace and empties", " node-a , ,node-b,", []string{"node-a", "node-b"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEST_NODES", tc.val)
			got := nodesFromEnv("TEST_NODES")
			if len(got) != len(tc.want) {
				t.Fatalf("nodesFromEnv(%q) = %v, want %v", tc.val, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("nodesFromEnv(%q)[%d] = %q, want %q", tc.val, i, got[i], tc.want[i])
				}
			}
		})
	}
}

// TestBuildNodeAffinity_DefaultExcludesNodes verifies the default
// (nil SchedulingConfig) path keeps the configured excluded nodes off the
// required term.
func TestBuildNodeAffinity_DefaultExcludesNodes(t *testing.T) {
	setTestNodeDefaults(t)
	r := &DHIS2InstanceReconciler{}
	na := r.buildNodeAffinity(nil, defaultExcludedNodes)
	if na == nil {
		t.Fatal("expected non-nil NodeAffinity")
	}
	if na.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		t.Fatal("expected RequiredDuringSchedulingIgnoredDuringExecution to be set")
	}
	terms := na.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if len(terms) != 1 {
		t.Fatalf("expected 1 NodeSelectorTerm, got %d", len(terms))
	}
	found := false
	for _, expr := range terms[0].MatchExpressions {
		if expr.Key == corev1.LabelHostname && expr.Operator == corev1.NodeSelectorOpNotIn {
			found = true
			gotA, gotB := false, false
			for _, v := range expr.Values {
				if v == "node-a" {
					gotA = true
				}
				if v == "node-b" {
					gotB = true
				}
			}
			if !gotA || !gotB {
				t.Errorf("expected NotIn to contain node-a/node-b, got %v", expr.Values)
			}
		}
	}
	if !found {
		t.Error("expected hostname NotIn requirement excluding the configured nodes")
	}
}

// TestBuildNodeAffinity_NoDefaultsNoExclusion verifies that with no excluded
// nodes configured (the out-of-the-box default), no hostname NotIn term is
// injected.
func TestBuildNodeAffinity_NoDefaultsNoExclusion(t *testing.T) {
	r := &DHIS2InstanceReconciler{}
	na := r.buildNodeAffinity(nil, nil)
	if na != nil && na.RequiredDuringSchedulingIgnoredDuringExecution != nil {
		for _, term := range na.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms {
			for _, expr := range term.MatchExpressions {
				if expr.Key == corev1.LabelHostname && expr.Operator == corev1.NodeSelectorOpNotIn {
					t.Errorf("unexpected hostname exclusion with empty defaults: %v", expr.Values)
				}
			}
		}
	}
}

// TestAddPreferredStorageNodes_AppendsTerm verifies that the helper appends a
// preferred (weight 80) term biasing scheduling to the storage tier.
func TestAddPreferredStorageNodes_AppendsTerm(t *testing.T) {
	setTestNodeDefaults(t)
	r := &DHIS2InstanceReconciler{}
	base := r.buildNodeAffinity(nil, defaultExcludedNodes)
	got := addPreferredStorageNodes(base, defaultPreferredStorageNodes)

	if got == nil {
		t.Fatal("expected non-nil result")
	}
	// Original disk-pressure preferred term + new hostname preferred term.
	if len(got.PreferredDuringSchedulingIgnoredDuringExecution) != 2 {
		t.Fatalf("expected 2 preferred terms, got %d", len(got.PreferredDuringSchedulingIgnoredDuringExecution))
	}

	hostnameTerm := got.PreferredDuringSchedulingIgnoredDuringExecution[1]
	if hostnameTerm.Weight != 80 {
		t.Errorf("expected weight 80, got %d", hostnameTerm.Weight)
	}
	if len(hostnameTerm.Preference.MatchExpressions) != 1 {
		t.Fatalf("expected 1 expression, got %d", len(hostnameTerm.Preference.MatchExpressions))
	}
	expr := hostnameTerm.Preference.MatchExpressions[0]
	if expr.Key != corev1.LabelHostname {
		t.Errorf("expected key kubernetes.io/hostname, got %s", expr.Key)
	}
	if expr.Operator != corev1.NodeSelectorOpIn {
		t.Errorf("expected operator In, got %s", expr.Operator)
	}
	got0, got1 := false, false
	for _, v := range expr.Values {
		if v == "storage-0" {
			got0 = true
		}
		if v == "storage-1" {
			got1 = true
		}
	}
	if !got0 || !got1 {
		t.Errorf("expected storage-0/1 in preferred values, got %v", expr.Values)
	}
}

// TestAddPreferredStorageNodes_NilInput handles a nil base affinity.
func TestAddPreferredStorageNodes_NilInput(t *testing.T) {
	setTestNodeDefaults(t)
	got := addPreferredStorageNodes(nil, defaultPreferredStorageNodes)
	if got == nil {
		t.Fatal("expected non-nil NodeAffinity, got nil")
	}
	if len(got.PreferredDuringSchedulingIgnoredDuringExecution) != 1 {
		t.Fatalf("expected 1 preferred term, got %d", len(got.PreferredDuringSchedulingIgnoredDuringExecution))
	}
}

// TestAddPreferredStorageNodes_EmptyNodesNoOp verifies no term is added when
// the storage-tier node list is empty.
func TestAddPreferredStorageNodes_EmptyNodesNoOp(t *testing.T) {
	setTestNodeDefaults(t)
	r := &DHIS2InstanceReconciler{}
	base := r.buildNodeAffinity(nil, defaultExcludedNodes)
	originalLen := len(base.PreferredDuringSchedulingIgnoredDuringExecution)

	got := addPreferredStorageNodes(base, nil)
	if len(got.PreferredDuringSchedulingIgnoredDuringExecution) != originalLen {
		t.Errorf("expected unchanged preferred terms count, got %d (was %d)",
			len(got.PreferredDuringSchedulingIgnoredDuringExecution), originalLen)
	}
}

// TestAddPreferredStorageNodes_RespectsUserPreference ensures we do not
// override a user-supplied PreferredNodes hostname term.
func TestAddPreferredStorageNodes_RespectsUserPreference(t *testing.T) {
	setTestNodeDefaults(t)
	r := &DHIS2InstanceReconciler{}
	cfg := &dhis2v1alpha1.SchedulingConfig{
		PreferredNodes:  []string{"custom-node-0"},
		PreferredWeight: 90,
	}
	base := r.buildNodeAffinity(cfg, defaultExcludedNodes)
	got := addPreferredStorageNodes(base, defaultPreferredStorageNodes)

	// User term must still be present and unchanged; storage-tier term must
	// not have been appended.
	hostnameTerms := 0
	for _, term := range got.PreferredDuringSchedulingIgnoredDuringExecution {
		for _, expr := range term.Preference.MatchExpressions {
			if expr.Key == corev1.LabelHostname && expr.Operator == corev1.NodeSelectorOpIn {
				hostnameTerms++
				if len(expr.Values) != 1 || expr.Values[0] != "custom-node-0" {
					t.Errorf("user preferred values were modified: %v", expr.Values)
				}
			}
		}
	}
	if hostnameTerms != 1 {
		t.Errorf("expected exactly 1 hostname-In preferred term (user-supplied), got %d", hostnameTerms)
	}
}

// TestBuildInstanceAffinity_DefaultColocation verifies that an unpinned
// instance gets the same-datacenter co-location constraints: required pod
// affinity on the zone topology key plus the zone-label node requirement.
func TestBuildInstanceAffinity_DefaultColocation(t *testing.T) {
	setTestNodeDefaults(t)
	r := &DHIS2InstanceReconciler{}
	inst := &dhis2v1alpha1.DHIS2Instance{}
	inst.Name = "test-instance"

	affinity := r.buildInstanceAffinity(inst, r.buildNodeAffinity(nil, defaultExcludedNodes))
	if affinity.PodAffinity == nil {
		t.Fatal("expected co-location PodAffinity for unpinned instance")
	}
	terms := affinity.PodAffinity.RequiredDuringSchedulingIgnoredDuringExecution
	if len(terms) != 1 || terms[0].TopologyKey != "topology.kubernetes.io/zone" {
		t.Fatalf("expected one zone pod-affinity term, got %+v", terms)
	}
	// Node affinity must gain the zone Exists requirement.
	required := affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution
	if required == nil {
		t.Fatal("expected required node affinity")
	}
	zoneFound := false
	for _, expr := range required.NodeSelectorTerms[0].MatchExpressions {
		if expr.Key == "topology.kubernetes.io/zone" && expr.Operator == corev1.NodeSelectorOpExists {
			zoneFound = true
		}
	}
	if !zoneFound {
		t.Error("expected zone Exists node requirement for colocation")
	}
}

// TestBuildInstanceAffinity_PinnedInstanceUntouched guards the pinned-instance
// case: an instance pinned via allowedNodes must keep exactly the legacy
// affinity shape (NodeAffinity only), so no drift is detected and no
// disruptive rollout is triggered.
func TestBuildInstanceAffinity_PinnedInstanceUntouched(t *testing.T) {
	setTestNodeDefaults(t)
	r := &DHIS2InstanceReconciler{}
	inst := &dhis2v1alpha1.DHIS2Instance{}
	inst.Name = "pinned-instance"
	inst.Spec.SchedulingConfig = &dhis2v1alpha1.SchedulingConfig{
		AllowedNodes: []string{"storage-0", "storage-1"},
	}

	nodeAffinity := r.buildNodeAffinity(inst.Spec.SchedulingConfig, defaultExcludedNodes)
	affinity := r.buildInstanceAffinity(inst, nodeAffinity)

	if affinity.PodAffinity != nil {
		t.Error("pinned instance must not get co-location PodAffinity")
	}
	// Drift check against the pre-colocation shape must report equality.
	legacy := &corev1.Affinity{NodeAffinity: r.buildNodeAffinity(inst.Spec.SchedulingConfig, defaultExcludedNodes)}
	if !isEqualAffinity(legacy, affinity) {
		t.Error("pinned instance affinity drifted from legacy shape; would force a rollout")
	}
}

// TestBuildInstanceAffinity_DisableColocation verifies the opt-out flag
// removes the co-location constraints while keeping node affinity.
func TestBuildInstanceAffinity_DisableColocation(t *testing.T) {
	setTestNodeDefaults(t)
	r := &DHIS2InstanceReconciler{}
	inst := &dhis2v1alpha1.DHIS2Instance{}
	inst.Name = "opt-out-instance"
	inst.Spec.SchedulingConfig = &dhis2v1alpha1.SchedulingConfig{DisableColocation: true}

	affinity := r.buildInstanceAffinity(inst, r.buildNodeAffinity(inst.Spec.SchedulingConfig, defaultExcludedNodes))
	if affinity.PodAffinity != nil {
		t.Error("DisableColocation=true must not inject PodAffinity")
	}
	if affinity.NodeAffinity == nil {
		t.Error("node affinity must still be applied when colocation is disabled")
	}
}
