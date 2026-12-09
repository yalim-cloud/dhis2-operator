// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

// newCollisionTestReconciler builds a DHIS2InstanceReconciler backed by a
// fake client carrying the given instances.
func newCollisionTestReconciler(t *testing.T, instances ...*dhis2v1alpha1.DHIS2Instance) *DHIS2InstanceReconciler {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := dhis2v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to register scheme: %v", err)
	}
	objs := make([]runtime.Object, 0, len(instances))
	for _, inst := range instances {
		objs = append(objs, inst)
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()
	return &DHIS2InstanceReconciler{Client: cl, Scheme: scheme}
}

func newInstance(namespace, name, instanceName, customDomain string) *dhis2v1alpha1.DHIS2Instance {
	return &dhis2v1alpha1.DHIS2Instance{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: dhis2v1alpha1.DHIS2InstanceSpec{
			InstanceName: instanceName,
			CustomDomain: customDomain,
		},
	}
}

// TestClusterHostOwners_MapsDefaultHost verifies every non-deleted instance
// contributes its instanceName.<domain> host to the ownership map.
func TestClusterHostOwners_MapsDefaultHost(t *testing.T) {
	r := newCollisionTestReconciler(t,
		newInstance("ns-a", "app1", "app1", ""),
		newInstance("ns-b", "app2", "app2", ""),
	)

	owners, err := r.clusterHostOwners(context.Background(), "example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := owners["app1.example.com"]; got != "ns-a/app1" {
		t.Errorf("owners[app1.example.com] = %q, want %q", got, "ns-a/app1")
	}
	if got := owners["app2.example.com"]; got != "ns-b/app2" {
		t.Errorf("owners[app2.example.com] = %q, want %q", got, "ns-b/app2")
	}
}

// TestClusterHostOwners_DuplicateHostDetected verifies that two instances in
// different namespaces claiming the same instanceName collide on the same
// host key, which is exactly what the nginx admission webhook rejects.
func TestClusterHostOwners_DuplicateHostDetected(t *testing.T) {
	r := newCollisionTestReconciler(t,
		newInstance("tubeda", "someinstance", "someinstance", ""),
		newInstance("tbd", "someinstance", "someinstance", ""),
	)

	owners, err := r.clusterHostOwners(context.Background(), "example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	owner, taken := owners["someinstance.example.com"]
	if !taken {
		t.Fatal("expected someinstance.example.com to be in ownership map")
	}
	// The map holds a single owner per host; whichever instance is not the
	// stored owner must skip this host in reconcileIngress, which is exactly
	// what prevents the admission-webhook rejection loop.
	if owner != "tubeda/someinstance" && owner != "tbd/someinstance" {
		t.Errorf("unexpected owner %q", owner)
	}
}

// TestClusterHostOwners_ValidCustomDomain verifies a structurally valid
// customDomain is tracked while an invalid one is ignored.
func TestClusterHostOwners_CustomDomainHandling(t *testing.T) {
	r := newCollisionTestReconciler(t,
		newInstance("ns-a", "app1", "app1", "dh.hospital.example.org"),
		newInstance("ns-b", "app2", "app2", "not-a-fqdn"),
	)

	owners, err := r.clusterHostOwners(context.Background(), "example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := owners["dh.hospital.example.org"]; got != "ns-a/app1" {
		t.Errorf("owners[dh.hospital.example.org] = %q, want %q", got, "ns-a/app1")
	}
	if _, found := owners["not-a-fqdn"]; found {
		t.Error("invalid customDomain must not appear in ownership map")
	}
}
