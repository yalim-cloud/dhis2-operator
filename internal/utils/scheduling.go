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
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

// ColocationTopologyKey is the node label identifying a datacenter/zone.
// Nodes carrying the label participate in co-located scheduling; nodes
// without it are excluded by RequireZoneLabel.
const ColocationTopologyKey = "topology.kubernetes.io/zone"

// InstanceAppLabels returns the `app` label values carried by every pod of a
// DHIS2Instance: the DHIS2 deployment, the PostgreSQL StatefulSet and the
// Redis deployment. Unlike ManagedApplication (single shared label), each
// dhis2-operator component uses its own label, so co-location must match all
// three.
func InstanceAppLabels(instanceName string) []string {
	return []string{
		instanceName,
		instanceName + "-postgresql",
		instanceName + "-redis",
	}
}

// ColocationEnabled reports whether same-datacenter co-location should be
// applied for an instance. It is ON by default and can be switched off via
// SchedulingConfig.DisableColocation.
func ColocationEnabled(cfg *dhis2v1alpha1.SchedulingConfig) bool {
	return cfg == nil || !cfg.DisableColocation
}

// HasExplicitPlacement reports whether the scheduling config pins pods to
// specific nodes (allowed/preferred nodes or a nodeSelector). When present,
// the default same-datacenter co-location affinity is skipped to respect the
// explicit placement (and to avoid forcing a disruptive rollout of
// well-placed instances).
func HasExplicitPlacement(cfg *dhis2v1alpha1.SchedulingConfig) bool {
	if cfg == nil {
		return false
	}
	return len(cfg.AllowedNodes) > 0 || len(cfg.PreferredNodes) > 0 || len(cfg.NodeSelector) > 0
}

// BuildColocationPodAffinity returns a required PodAffinity that forces a pod
// into the same datacenter (zone) as the other pods of its instance. The
// term matches every component `app` label of the instance (see
// InstanceAppLabels) so a single term co-locates DHIS2, PostgreSQL and Redis.
//
// Semantics: while no instance pods exist yet the term is vacuously
// satisfied, so the first component schedules freely (PostgreSQL remains
// biased toward the storage tier); every subsequent component must join its
// zone. This prevents the cross-datacenter app<->database split that makes
// DHIS2 queries 10-30x slower.
func BuildColocationPodAffinity(appLabels []string) *corev1.PodAffinity {
	return &corev1.PodAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{
			{
				LabelSelector: &metav1.LabelSelector{
					MatchExpressions: []metav1.LabelSelectorRequirement{
						{
							Key:      "app",
							Operator: metav1.LabelSelectorOpIn,
							Values:   appLabels,
						},
					},
				},
				TopologyKey: ColocationTopologyKey,
			},
		},
	}
}

// RequireZoneLabel merges a required `topology.kubernetes.io/zone Exists`
// expression into the NodeAffinity so pods can only anchor on zone-labelled
// nodes. Without it, a first pod landing on an unlabelled node would make the
// co-location term unsatisfiable for every later component (pending forever).
func RequireZoneLabel(na *corev1.NodeAffinity) *corev1.NodeAffinity {
	if na == nil {
		na = &corev1.NodeAffinity{}
	}
	zoneExpr := corev1.NodeSelectorRequirement{
		Key:      ColocationTopologyKey,
		Operator: corev1.NodeSelectorOpExists,
	}
	if na.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		na.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{{}},
		}
	}
	terms := na.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if len(terms) == 0 {
		terms = []corev1.NodeSelectorTerm{{}}
	}
	// Expressions inside one term are ANDed; duplicate the zone requirement
	// into every existing term so it combines correctly with user constraints.
	for i := range terms {
		terms[i].MatchExpressions = append(terms[i].MatchExpressions, zoneExpr)
	}
	na.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms = terms
	return na
}

// IsEqualPodAffinity compares two PodAffinity specs for drift detection.
// Only the required terms are compared (the operator never sets preferred
// pod-affinity terms).
func IsEqualPodAffinity(existing, desired *corev1.PodAffinity) bool {
	if existing == nil && desired == nil {
		return true
	}
	if existing == nil || desired == nil {
		return false
	}
	existingTerms := existing.RequiredDuringSchedulingIgnoredDuringExecution
	desiredTerms := desired.RequiredDuringSchedulingIgnoredDuringExecution
	if len(existingTerms) != len(desiredTerms) {
		return false
	}
	for i := range existingTerms {
		if existingTerms[i].TopologyKey != desiredTerms[i].TopologyKey {
			return false
		}
		if !equality.Semantic.DeepEqual(existingTerms[i].LabelSelector, desiredTerms[i].LabelSelector) {
			return false
		}
	}
	return true
}
