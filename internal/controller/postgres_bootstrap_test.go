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

package controller

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

// clearBootstrapEnv blanks every bootstrap knob so a developer's shell or the
// operator Deployment's env cannot leak into the asserted defaults.
func clearBootstrapEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		envBootstrapDisabled, envBootstrapCPULimit, envBootstrapCPURequest, envBootstrapMaxAge,
		envBootstrapMaintenanceWorkMem, envBootstrapParallelMaint, envBootstrapEffectiveIOConc,
		envDBInitCPURequest, envDBInitCPULimit, envDBInitMemoryRequest, envDBInitMemoryLimit,
		envInitCPURequest, envInitCPULimit, envInitMemoryRequest, envInitMemoryLimit,
	} {
		t.Setenv(key, "")
	}
}

// newBootstrapInstance returns an instance whose only relevant fields for the
// bootstrap predicate are its age and whether the DHIS2 API has answered.
func newBootstrapInstance(age time.Duration, dhis2Ready bool) *dhis2v1alpha1.DHIS2Instance {
	conditions := []metav1.Condition{}
	if dhis2Ready {
		conditions = append(conditions, metav1.Condition{
			Type:   ConditionDHIS2Ready,
			Status: metav1.ConditionTrue,
			Reason: "APIResponding",
		})
	}
	return &dhis2v1alpha1.DHIS2Instance{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "demo",
			Namespace:         "demo",
			CreationTimestamp: metav1.NewTime(time.Now().Add(-age)),
		},
		Status: dhis2v1alpha1.DHIS2InstanceStatus{Conditions: conditions},
	}
}

// TestBootstrapProfileFromEnvChecksTheDefaultsAreTheMeasuredOnes: the values
// here are what turns an 85 minute schema load into a few minutes, so a silent
// change to them would be a performance regression.
func TestBootstrapProfileFromEnvDefaults(t *testing.T) {
	clearBootstrapEnv(t)

	p := bootstrapProfileFromEnv()
	if p.Disabled {
		t.Error("bootstrap must be enabled by default")
	}
	if p.PostgresCPULimit != defaultBootstrapCPULimit || p.PostgresCPURequest != defaultBootstrapCPURequest {
		t.Errorf("postgres CPU shape = %s/%s, want %s/%s",
			p.PostgresCPURequest, p.PostgresCPULimit, defaultBootstrapCPURequest, defaultBootstrapCPULimit)
	}
	if p.MaxAge != 3*time.Hour {
		t.Errorf("MaxAge = %v, want 3h", p.MaxAge)
	}
	if p.MaintenanceWorkMem != defaultBootstrapMaintenanceWorkMem {
		t.Errorf("MaintenanceWorkMem = %q, want %q", p.MaintenanceWorkMem, defaultBootstrapMaintenanceWorkMem)
	}
	if p.MaxParallelMaintenanceWorkers != defaultBootstrapParallelMaint {
		t.Errorf("MaxParallelMaintenanceWorkers = %d, want %d", p.MaxParallelMaintenanceWorkers, defaultBootstrapParallelMaint)
	}
	if p.EffectiveIOConcurrency != defaultBootstrapEffectiveIOConc {
		t.Errorf("EffectiveIOConcurrency = %d, want %d", p.EffectiveIOConcurrency, defaultBootstrapEffectiveIOConc)
	}
	// The init-database request must not exceed the smallest typical DHIS2
	// container request (250m), otherwise the pod's effective request grows and the
	// bootstrap costs schedulable capacity.
	if rq := resource.MustParse(p.DBInitCPURequest); rq.Cmp(resource.MustParse("250m")) > 0 {
		t.Errorf("default DB init CPU request %s exceeds the 250m reference request; the pod's effective request would grow", rq.String())
	}
}

func TestBootstrapProfileFromEnvOverrides(t *testing.T) {
	t.Setenv(envBootstrapDisabled, "TRUE") // case-insensitive
	t.Setenv(envBootstrapCPULimit, "4")
	t.Setenv(envBootstrapMaxAge, "45m")
	t.Setenv(envBootstrapParallelMaint, "0")
	t.Setenv(envBootstrapEffectiveIOConc, "not-a-number") // falls back
	t.Setenv(envDBInitCPURequest, "300m")

	p := bootstrapProfileFromEnv()
	if !p.Disabled {
		t.Error("POSTGRES_BOOTSTRAP_DISABLED=TRUE must disable the profile")
	}
	if p.PostgresCPULimit != "4" {
		t.Errorf("PostgresCPULimit = %q, want %q", p.PostgresCPULimit, "4")
	}
	if p.MaxAge != 45*time.Minute {
		t.Errorf("MaxAge = %v, want 45m", p.MaxAge)
	}
	if p.MaxParallelMaintenanceWorkers != 0 {
		t.Errorf("explicit 0 workers must be honoured, got %d", p.MaxParallelMaintenanceWorkers)
	}
	if p.EffectiveIOConcurrency != defaultBootstrapEffectiveIOConc {
		t.Errorf("unparseable value must fall back to the default, got %d", p.EffectiveIOConcurrency)
	}
	if p.DBInitCPURequest != "300m" {
		t.Errorf("DBInitCPURequest = %q, want 300m", p.DBInitCPURequest)
	}

	// A non-positive or bogus max age must not disable the safety ceiling.
	t.Setenv(envBootstrapMaxAge, "0s")
	if got := bootstrapProfileFromEnv().MaxAge; got != 3*time.Hour {
		t.Errorf("MaxAge with 0s override = %v, want the 3h default", got)
	}
}

func TestPostgresBootstrapActive(t *testing.T) {
	clearBootstrapEnv(t)
	profile := bootstrapProfileFromEnv()

	cases := []struct {
		name     string
		instance *dhis2v1alpha1.DHIS2Instance
		want     bool
	}{
		{"fresh instance, api not answered", newBootstrapInstance(time.Minute, false), true},
		{"fresh instance, api already answered", newBootstrapInstance(time.Minute, true), false},
		{"mature instance, api not answered", newBootstrapInstance(4*time.Hour, false), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := postgresBootstrapActive(tc.instance, profile); got != tc.want {
				t.Errorf("postgresBootstrapActive() = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("stopped instance never bootstraps", func(t *testing.T) {
		inst := newBootstrapInstance(time.Minute, false)
		inst.Spec.Stopped = true
		if postgresBootstrapActive(inst, profile) {
			t.Error("a stopped instance must not hold the bootstrap profile")
		}
	})

	t.Run("disabled profile never bootstraps", func(t *testing.T) {
		off := profile
		off.Disabled = true
		if postgresBootstrapActive(newBootstrapInstance(time.Minute, false), off) {
			t.Error("POSTGRES_BOOTSTRAP_DISABLED must short-circuit the predicate")
		}
	})

	// The age ceiling is also the upgrade guard: every instance that already
	// exists when this feature ships is older than it, so deploying the new
	// operator cannot inflate or restart the existing fleet.
	t.Run("upgrade guard", func(t *testing.T) {
		for _, age := range []time.Duration{24 * time.Hour, 30 * 24 * time.Hour} {
			if postgresBootstrapActive(newBootstrapInstance(age, false), profile) {
				t.Errorf("instance aged %v must stay at its configured limits", age)
			}
		}
	})
}

// TestPostgresBootstrapRelatchIsImpossible covers the 2026-10-27 production loop.
// A fresh 2.43 instance reached StatefulSet generation 50 because the profile was
// decided from ConditionDHIS2Ready alone: relaxing the profile rewrites the pod
// template, the StatefulSet restarts PostgreSQL, the application stops answering,
// DHIS2Ready flips back to False, the profile re-arms, the template changes again.
// Every ~30s, forever, and the database never stayed up long enough to serve.
// The PostgresBootstrapRelaxed latch is what breaks that cycle.
func TestPostgresBootstrapRelatchIsImpossible(t *testing.T) {
	clearBootstrapEnv(t)
	profile := bootstrapProfileFromEnv()

	withLatch := func(dhis2Ready bool) *dhis2v1alpha1.DHIS2Instance {
		instance := newBootstrapInstance(time.Minute, dhis2Ready)
		meta.SetStatusCondition(&instance.Status.Conditions, metav1.Condition{
			Type:   ConditionPostgresBootstrapRelaxed,
			Status: metav1.ConditionTrue,
			Reason: "DHIS2AnsweredOnce",
		})
		return instance
	}

	// The exact flap the restart causes: ready, not ready, not ready, ready.
	t.Run("latched instance ignores DHIS2Ready flapping", func(t *testing.T) {
		for _, ready := range []bool{false, true, false, false, true} {
			if postgresBootstrapActive(withLatch(ready), profile) {
				t.Fatalf("DHIS2Ready=%v: a latched instance must never re-arm the bootstrap profile", ready)
			}
		}
	})

	t.Run("without the latch a fresh instance still bootstraps", func(t *testing.T) {
		// Guards against the latch being satisfied by the mere absence of the condition.
		if !postgresBootstrapActive(newBootstrapInstance(time.Minute, false), profile) {
			t.Fatal("an unlatched fresh instance must still get the bootstrap CPU")
		}
	})

	t.Run("latch does not resurrect an aged-out instance", func(t *testing.T) {
		instance := withLatch(false)
		instance.CreationTimestamp = metav1.NewTime(time.Now().Add(-4 * time.Hour))
		if postgresBootstrapActive(instance, profile) {
			t.Fatal("the age ceiling must still apply to latched instances")
		}
	})
}

func TestSetBootstrapRelaxedLatch(t *testing.T) {
	t.Run("records the latch on first readiness and never rewrites it", func(t *testing.T) {
		conditions := []metav1.Condition{}
		if setBootstrapRelaxedLatch(&conditions, false, 1) {
			t.Fatal("no change is expected before the API answers")
		}
		if got := meta.FindStatusCondition(conditions, ConditionPostgresBootstrapRelaxed); got != nil {
			t.Fatal("the latch must not be written while the API has not answered")
		}

		if !setBootstrapRelaxedLatch(&conditions, true, 2) {
			t.Fatal("the first ready observation must write the latch")
		}
		first := meta.FindStatusCondition(conditions, ConditionPostgresBootstrapRelaxed)
		if first == nil || first.Status != metav1.ConditionTrue || first.Reason != "DHIS2AnsweredOnce" {
			t.Fatalf("unexpected latch condition: %+v", first)
		}

		// Flapping afterwards must be a complete no-op, including the timestamp.
		for _, ready := range []bool{false, true, false} {
			if setBootstrapRelaxedLatch(&conditions, ready, 3) {
				t.Fatalf("latch must not change on a later DHIS2Ready=%v", ready)
			}
		}
		again := meta.FindStatusCondition(conditions, ConditionPostgresBootstrapRelaxed)
		if !again.LastTransitionTime.Equal(&first.LastTransitionTime) {
			t.Errorf("latch LastTransitionTime moved: %v -> %v", first.LastTransitionTime, again.LastTransitionTime)
		}
	})

	t.Run("a latch can never be set to False", func(t *testing.T) {
		conditions := []metav1.Condition{{
			Type:   ConditionPostgresBootstrapRelaxed,
			Status: metav1.ConditionTrue,
			Reason: "DHIS2AnsweredOnce",
		}}
		setBootstrapRelaxedLatch(&conditions, false, 9)
		if !meta.IsStatusConditionTrue(conditions, ConditionPostgresBootstrapRelaxed) {
			t.Fatal("an unready instance must not clear the latch, that is the loop")
		}
	})
}

func TestApplyPostgresBootstrapProfile(t *testing.T) {
	clearBootstrapEnv(t)
	profile := bootstrapProfileFromEnv()

	t.Run("raises cpu and keeps memory", func(t *testing.T) {
		container := corev1.Container{
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("50m"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("100m"),
					corev1.ResourceMemory: resource.MustParse("2Gi"),
				},
			},
		}
		if err := applyPostgresBootstrapProfile(&container, profile); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := container.Resources.Limits[corev1.ResourceCPU]; got.Cmp(resource.MustParse(defaultBootstrapCPULimit)) != 0 {
			t.Errorf("cpu limit = %s, want %s", got.String(), defaultBootstrapCPULimit)
		}
		if got := container.Resources.Requests[corev1.ResourceCPU]; got.Cmp(resource.MustParse(defaultBootstrapCPURequest)) != 0 {
			t.Errorf("cpu request = %s, want %s", got.String(), defaultBootstrapCPURequest)
		}
		if got := container.Resources.Limits[corev1.ResourceMemory]; got.Cmp(resource.MustParse("2Gi")) != 0 {
			t.Errorf("memory limit changed to %s; bootstrap must never touch memory", got.String())
		}
		if got := container.Resources.Requests[corev1.ResourceMemory]; got.Cmp(resource.MustParse("1Gi")) != 0 {
			t.Errorf("memory request changed to %s; bootstrap must never touch memory", got.String())
		}
	})

	t.Run("never shrinks a generous configured limits", func(t *testing.T) {
		container := corev1.Container{
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
			},
		}
		if err := applyPostgresBootstrapProfile(&container, profile); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := container.Resources.Limits[corev1.ResourceCPU]; got.Cmp(resource.MustParse("2")) != 0 {
			t.Errorf("cpu limit = %s, want the configured 2 core", got.String())
		}
	})

	t.Run("missing resource lists are created", func(t *testing.T) {
		container := corev1.Container{}
		if err := applyPostgresBootstrapProfile(&container, profile); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(container.Resources.Limits) != 1 || len(container.Resources.Requests) != 1 {
			t.Errorf("expected only cpu in limits/requests, got %v / %v", container.Resources.Limits, container.Resources.Requests)
		}
	})

	t.Run("invalid quantity is reported, not applied", func(t *testing.T) {
		bad := profile
		bad.PostgresCPULimit = "lots"
		container := corev1.Container{}
		if err := applyPostgresBootstrapProfile(&container, bad); err == nil {
			t.Fatal("expected an error for an unparseable cpu limit")
		}
		if len(container.Resources.Limits) != 0 {
			t.Error("a rejected profile must not have modified the container")
		}
	})
}

func TestInitContainerResources(t *testing.T) {
	clearBootstrapEnv(t)
	profile := bootstrapProfileFromEnv()

	t.Run("init-database is no longer best-effort", func(t *testing.T) {
		r := dbInitContainerResources(profile)
		for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
			if _, ok := r.Requests[name]; !ok {
				t.Errorf("init-database request missing %s", name)
			}
			if _, ok := r.Limits[name]; !ok {
				t.Errorf("init-database limit missing %s", name)
			}
		}
		if cpu := r.Requests[corev1.ResourceCPU]; cpu.IsZero() {
			t.Error("init-database must have a non-zero cpu request")
		}
		// A limit below the request would be rejected by the API server.
		if r.Limits.Cpu().Cmp(*r.Requests.Cpu()) < 0 {
			t.Error("init-database cpu limit must be >= its request")
		}
		if r.Limits.Memory().Cmp(*r.Requests.Memory()) < 0 {
			t.Error("init-database memory limit must be >= its request")
		}
	})

	t.Run("auxiliary init containers are sized too", func(t *testing.T) {
		r := auxInitContainerResources(profile)
		if r.Requests.Cpu().IsZero() || r.Limits.Memory().IsZero() {
			t.Errorf("wait-for-postgresql/fix-permissions must not be BestEffort, got %+v", r)
		}
	})

	t.Run("empty and unparseable values are skipped", func(t *testing.T) {
		r := initContainerResources("", "bogus", "64Mi", "")
		if _, ok := r.Requests[corev1.ResourceCPU]; ok {
			t.Error("empty cpu request must be skipped")
		}
		if _, ok := r.Limits[corev1.ResourceCPU]; ok {
			t.Error("unparseable cpu limit must be skipped")
		}
		if _, ok := r.Requests[corev1.ResourceMemory]; !ok {
			t.Error("valid memory request must be kept")
		}
		if r.Limits != nil {
			t.Errorf("an empty limit list must be nil so the container stays as before, got %v", r.Limits)
		}
	})

	t.Run("everything blank yields an empty requirements", func(t *testing.T) {
		r := initContainerResources("", "", "", "")
		if r.Requests != nil || r.Limits != nil {
			t.Errorf("expected nil maps, got %v / %v", r.Requests, r.Limits)
		}
	})
}

// TestBootstrapMemoryWins pins the "only ever raise" rule for PostgreSQL memory
// settings, which use PostgreSQL units ("512MB") rather than Kubernetes ones.
func TestBootstrapMemoryWins(t *testing.T) {
	cases := []struct {
		bootstrap, plan string
		want            bool
	}{
		{"512MB", "64MB", true},
		{"512MB", "", true},
		{"512MB", "2GB", false},
		{"512MB", "512MB", false},
		{"512MB", "256mb", true},
		{"512MB", "huge", false},
		{"", "64MB", false},
		{"65536", "1GB", false},
		{"1GB", "65536", true},
	}
	for _, tc := range cases {
		if got := bootstrapMemoryWins(tc.bootstrap, tc.plan); got != tc.want {
			t.Errorf("bootstrapMemoryWins(%q, %q) = %v, want %v", tc.bootstrap, tc.plan, got, tc.want)
		}
	}
}

// TestGeneratePostgreSQLConfigBootstrapWindow pins the two config behaviours the
// schema load depends on: the load-window overrides appear only while the
// bootstrap is active and disappear once the instance is on its configured limits.
func TestGeneratePostgreSQLConfigBootstrapWindow(t *testing.T) {
	clearBootstrapEnv(t)
	r := &DHIS2InstanceReconciler{}
	profile := bootstrapProfileFromEnv()
	instance := &dhis2v1alpha1.DHIS2Instance{
		Spec: dhis2v1alpha1.DHIS2InstanceSpec{
			PostgresConfig: &dhis2v1alpha1.PostgresConfig{
				MaintenanceWorkMem:            "64MB",
				MaxParallelMaintenanceWorkers: 1,
				MaxParallelWorkers:            2,
			},
		},
	}

	base := r.generatePostgreSQLConfig(instance, false, profile)
	if want := "maintenance_work_mem = 64MB"; !containsLine(base, want) {
		t.Errorf("plan-tier config missing %q:\n%s", want, base)
	}
	if containsLine(base, "effective_io_concurrency") {
		t.Error("effective_io_concurrency must only be set during the bootstrap window")
	}

	boosted := r.generatePostgreSQLConfig(instance, true, profile)
	if want := "maintenance_work_mem = " + defaultBootstrapMaintenanceWorkMem; !containsLine(boosted, want) {
		t.Errorf("bootstrap config missing %q:\n%s", want, boosted)
	}
	if want := "max_parallel_maintenance_workers = 2"; !containsLine(boosted, want) {
		t.Errorf("bootstrap config missing %q:\n%s", want, boosted)
	}
	if want := "effective_io_concurrency = 200"; !containsLine(boosted, want) {
		t.Errorf("bootstrap config missing %q:\n%s", want, boosted)
	}
	if want := "max_parallel_workers = 2"; !containsLine(boosted, want) {
		t.Errorf("bootstrap config missing %q:\n%s", want, boosted)
	}

	// The global worker pool must follow the per-build bump, otherwise the extra
	// maintenance workers are never actually launched.
	starved := instance.DeepCopy()
	starved.Spec.PostgresConfig.MaxParallelWorkers = 1
	starvedConfig := r.generatePostgreSQLConfig(starved, true, profile)
	if want := "max_parallel_workers = 2"; !containsLine(starvedConfig, want) {
		t.Errorf("bootstrap must raise max_parallel_workers to the maintenance count, missing %q:\n%s", want, starvedConfig)
	}
	if want := "max_parallel_workers = 1"; !containsLine(r.generatePostgreSQLConfig(starved, false, profile), want) {
		t.Error("outside the bootstrap window the configured max_parallel_workers must be untouched")
	}

	// A configured limit that already asks for more must not be lowered by bootstrap.
	rich := instance.DeepCopy()
	rich.Spec.PostgresConfig.MaintenanceWorkMem = "2GB"
	rich.Spec.PostgresConfig.MaxParallelMaintenanceWorkers = 4
	rich.Spec.PostgresConfig.MaxParallelWorkers = 8
	richConfig := r.generatePostgreSQLConfig(rich, true, profile)
	if want := "maintenance_work_mem = 2GB"; !containsLine(richConfig, want) {
		t.Errorf("bootstrap must not shrink a larger maintenance_work_mem, missing %q:\n%s", want, richConfig)
	}
	if want := "max_parallel_maintenance_workers = 4"; !containsLine(richConfig, want) {
		t.Errorf("bootstrap must not shrink a larger worker count, missing %q:\n%s", want, richConfig)
	}
}

// containsLine reports whether conf contains a configuration line set to want,
// or (when want carries no " = ") any line starting with the given setting name.
func containsLine(conf, want string) bool {
	for _, line := range strings.Split(conf, "\n") {
		line = strings.TrimSpace(line)
		if line == want || (want == "effective_io_concurrency" && strings.HasPrefix(line, want)) {
			return true
		}
	}
	return false
}
