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
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

// A freshly created DHIS2 instance spends almost all of its provisioning time
// inside the `init-database` init container, loading a schema dump that contains
// roughly 19,000 CREATE INDEX statements (DHIS2 2.42). That work is CPU-bound
// inside the *PostgreSQL* container, so it is capped by the instance's CPU
// limit. With a small limit such as 100 millicores, we measured 399 s
// of CFS throttling for every 71 s of actual CPU time - about 85 minutes for a
// restore that needs a few minutes of CPU.
//
// The bootstrap profile lifts that cap for the duration of the initial load only
// and then relaxes back to the configured limit, so a small Postgres does not
// permanently occupy cores it was not sized for. Two further problems are fixed at
// the same time: the `init-database` container used to carry no resource
// requests at all, which made it BestEffort and left it with almost no CFS
// shares on a busy node, and index builds ran on the default 64 MB
// maintenance_work_mem with a single parallel worker.
//
// Every knob is env-overridable so operators can tune it without a code change.

// Environment variable names for the bootstrap profile.
const (
	envBootstrapDisabled           = "POSTGRES_BOOTSTRAP_DISABLED"
	envBootstrapCPULimit           = "POSTGRES_BOOTSTRAP_CPU_LIMIT"
	envBootstrapCPURequest         = "POSTGRES_BOOTSTRAP_CPU_REQUEST"
	envBootstrapMaxAge             = "POSTGRES_BOOTSTRAP_MAX_AGE"
	envBootstrapMaintenanceWorkMem = "POSTGRES_BOOTSTRAP_MAINTENANCE_WORK_MEM"
	envBootstrapParallelMaint      = "POSTGRES_BOOTSTRAP_MAX_PARALLEL_MAINTENANCE_WORKERS"
	envBootstrapEffectiveIOConc    = "POSTGRES_BOOTSTRAP_EFFECTIVE_IO_CONCURRENCY"
	envDBInitCPURequest            = "DB_INIT_CPU_REQUEST"
	envDBInitCPULimit              = "DB_INIT_CPU_LIMIT"
	envDBInitMemoryRequest         = "DB_INIT_MEMORY_REQUEST"
	envDBInitMemoryLimit           = "DB_INIT_MEMORY_LIMIT"
	envInitCPURequest              = "INIT_CONTAINER_CPU_REQUEST"
	envInitCPULimit                = "INIT_CONTAINER_CPU_LIMIT"
	envInitMemoryRequest           = "INIT_CONTAINER_MEMORY_REQUEST"
	envInitMemoryLimit             = "INIT_CONTAINER_MEMORY_LIMIT"
)

// Default profile values. The CPU request stays well below the limit because CPU
// is compressible: an inflated request would block scheduling on the heavily
// subscribed worker nodes (82% of allocatable already requested) while buying no
// extra throughput, whereas the limit is what removes the CFS throttle.
const (
	defaultBootstrapCPULimit           = "2000m"
	defaultBootstrapCPURequest         = "500m"
	defaultBootstrapMaxAge             = "3h"
	defaultBootstrapMaintenanceWorkMem = "512MB"
	defaultBootstrapParallelMaint      = 2
	defaultBootstrapEffectiveIOConc    = 200

	// defaultDBInitCPURequest matches the DHIS2 container's own CPU request, so
	// raising it over the init container's request does not increase the pod's
	// effective request (Kubernetes takes max(init containers) vs
	// sum(app containers)). The bootstrap therefore costs no extra schedulable
	// capacity for the app pod.
	defaultDBInitCPURequest    = "250m"
	defaultDBInitCPULimit      = "1000m"
	defaultDBInitMemoryRequest = "256Mi"
	defaultDBInitMemoryLimit   = "512Mi"

	defaultInitCPURequest    = "10m"
	defaultInitCPULimit      = "200m"
	defaultInitMemoryRequest = "32Mi"
	defaultInitMemoryLimit   = "64Mi"
)

// BootstrapProfile is the temporary, elevated resource shape applied to a
// newly created instance's PostgreSQL container plus the resource shape given
// to the database-related init containers.
type BootstrapProfile struct {
	// Disabled turns the whole feature off. Postgres then always runs at its
	// configured limits and init containers keep their explicit (still non-zero) sizing.
	Disabled bool

	// PostgreSQL CPU during the initial schema load only. Memory is deliberately
	// not touched: the configured memory shape already fits the restore, and
	// memory is incompressible.
	PostgresCPULimit   string
	PostgresCPURequest string

	// MaxAge is the ceiling on how long an instance may stay in bootstrap. It
	// doubles as the upgrade safety valve: any instance older than this is
	// provisioned at its configured limits, so deploying this feature cannot retroactively
	// inflate or restart the existing fleet.
	MaxAge time.Duration

	// Load-window PostgreSQL tuning, applied only while bootstrap is active.
	MaintenanceWorkMem            string
	MaxParallelMaintenanceWorkers int32
	EffectiveIOConcurrency        int32

	// init-database container resources.
	DBInitCPURequest    string
	DBInitCPULimit      string
	DBInitMemoryRequest string
	DBInitMemoryLimit   string

	// Remaining init containers (wait-for-postgresql, fix-permissions).
	InitCPURequest    string
	InitCPULimit      string
	InitMemoryRequest string
	InitMemoryLimit   string
}

// bootstrapProfileFromEnv reads the profile, falling back to the defaults above.
// Unparseable or empty values fall back silently rather than failing the
// reconcile, because a misconfigured operator flag must not stop provisioning.
func bootstrapProfileFromEnv() BootstrapProfile {
	p := BootstrapProfile{
		Disabled:                      strings.EqualFold(os.Getenv(envBootstrapDisabled), "true"),
		PostgresCPULimit:              envOr(envBootstrapCPULimit, defaultBootstrapCPULimit),
		PostgresCPURequest:            envOr(envBootstrapCPURequest, defaultBootstrapCPURequest),
		MaintenanceWorkMem:            envOr(envBootstrapMaintenanceWorkMem, defaultBootstrapMaintenanceWorkMem),
		MaxParallelMaintenanceWorkers: envInt32Or(envBootstrapParallelMaint, defaultBootstrapParallelMaint),
		EffectiveIOConcurrency:        envInt32Or(envBootstrapEffectiveIOConc, defaultBootstrapEffectiveIOConc),
		DBInitCPURequest:              envOr(envDBInitCPURequest, defaultDBInitCPURequest),
		DBInitCPULimit:                envOr(envDBInitCPULimit, defaultDBInitCPULimit),
		DBInitMemoryRequest:           envOr(envDBInitMemoryRequest, defaultDBInitMemoryRequest),
		DBInitMemoryLimit:             envOr(envDBInitMemoryLimit, defaultDBInitMemoryLimit),
		InitCPURequest:                envOr(envInitCPURequest, defaultInitCPURequest),
		InitCPULimit:                  envOr(envInitCPULimit, defaultInitCPULimit),
		InitMemoryRequest:             envOr(envInitMemoryRequest, defaultInitMemoryRequest),
		InitMemoryLimit:               envOr(envInitMemoryLimit, defaultInitMemoryLimit),
	}

	maxAge, err := time.ParseDuration(envOr(envBootstrapMaxAge, defaultBootstrapMaxAge))
	if err != nil || maxAge <= 0 {
		maxAge, _ = time.ParseDuration(defaultBootstrapMaxAge)
	}
	p.MaxAge = maxAge
	return p
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt32Or(key string, fallback int32) int32 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil || n < 0 {
		return fallback
	}
	return int32(n)
}

// postgresBootstrapActive reports whether the instance's PostgreSQL container
// should run with the elevated bootstrap profile.
//
// Bootstrap requires all of:
//   - the feature is enabled and the instance is not intentionally stopped;
//   - the instance has never been Ready, recorded as ConditionPostgresBootstrapRelaxed.
//     This is the latch, and it is what makes the decision safe;
//   - ConditionDHIS2Ready is not True, which stays as the fast path so an instance
//     is never left holding elevated CPU between the API answering and the latch
//     being written;
//   - the instance is younger than the bootstrap ceiling, which bounds a stuck
//     instance and keeps pre-existing instances untouched.
//
// Why the latch exists instead of reading ConditionDHIS2Ready directly: the profile
// is a *pod template* mutation, so applying or removing it restarts the PostgreSQL
// pod. Gating that mutation on DHIS2Ready creates a loop - Ready=true removes the
// profile, the resulting restart takes the database away, DHIS2 stops answering,
// Ready=false re-arms the profile, the template changes again, the pod restarts,
// and so on every ~30s forever. It was observed in production on a fresh 2.43
// instance: the StatefulSet reached generation 50 and the database never stayed up
// long enough to serve. A template must never be driven by a signal the template
// change itself perturbs, so the first time the DHIS2 API answers the relaxation is
// latched in status and can never re-arm, whatever DHIS2Ready does afterwards.
//
// The cost of the latch is exactly one database restart per new instance, when the
// configured CPU is restored. Before the latch, the same restart happened but then
// looped.
func postgresBootstrapActive(instance *dhis2v1alpha1.DHIS2Instance, profile BootstrapProfile) bool {
	if profile.Disabled || instance.Spec.Stopped {
		return false
	}
	if meta.IsStatusConditionTrue(instance.Status.Conditions, ConditionPostgresBootstrapRelaxed) {
		return false
	}
	if meta.IsStatusConditionTrue(instance.Status.Conditions, ConditionDHIS2Ready) {
		return false
	}
	return time.Since(instance.CreationTimestamp.Time) <= profile.MaxAge
}

// applyPostgresBootstrapProfile overrides only the CPU shape of an already
// normally sized PostgreSQL container. It runs after applyResourceLimits so the
// bootstrap values win, and it deliberately preserves the configured memory
// request and limit.
func applyPostgresBootstrapProfile(container *corev1.Container, profile BootstrapProfile) error {
	cpuLimit, err := resource.ParseQuantity(profile.PostgresCPULimit)
	if err != nil {
		return fmt.Errorf("invalid %s value %q: %w", envBootstrapCPULimit, profile.PostgresCPULimit, err)
	}
	cpuRequest, err := resource.ParseQuantity(profile.PostgresCPURequest)
	if err != nil {
		return fmt.Errorf("invalid %s value %q: %w", envBootstrapCPURequest, profile.PostgresCPURequest, err)
	}

	// Never shrink configured limits that are already generous - a large instance may legitimately ask for more CPU than the bootstrap ceiling.
	if container.Resources.Limits == nil {
		container.Resources.Limits = corev1.ResourceList{}
	}
	if container.Resources.Requests == nil {
		container.Resources.Requests = corev1.ResourceList{}
	}
	if current, ok := container.Resources.Limits[corev1.ResourceCPU]; !ok || cpuLimit.Cmp(current) > 0 {
		container.Resources.Limits[corev1.ResourceCPU] = cpuLimit
	}
	if current, ok := container.Resources.Requests[corev1.ResourceCPU]; !ok || cpuRequest.Cmp(current) > 0 {
		container.Resources.Requests[corev1.ResourceCPU] = cpuRequest
	}
	return nil
}

// pgMemoryUnits are the suffixes PostgreSQL accepts for memory settings, longest
// first so "MB" is matched before "B". Note these are PostgreSQL units, not
// Kubernetes quantity units: resource.ParseQuantity would reject "512MB".
var pgMemoryUnits = []struct {
	suffix     string
	multiplier int64
}{
	{"TB", 1024 * 1024 * 1024 * 1024},
	{"TI", 1024 * 1024 * 1024 * 1024},
	{"GB", 1024 * 1024 * 1024},
	{"GI", 1024 * 1024 * 1024},
	{"MB", 1024 * 1024},
	{"MI", 1024 * 1024},
	{"KB", 1024},
	{"KI", 1024},
	{"B", 1},
}

// parsePostgresMemory converts a PostgreSQL memory setting ("512MB", "2GB",
// "65536") into a byte count.
func parsePostgresMemory(value string) (int64, bool) {
	s := strings.TrimSpace(strings.ToUpper(value))
	if s == "" {
		return 0, false
	}
	multiplier := int64(1)
	number := s
	for _, u := range pgMemoryUnits {
		if strings.HasSuffix(s, u.suffix) {
			number = strings.TrimSpace(strings.TrimSuffix(s, u.suffix))
			multiplier = u.multiplier
			break
		}
	}
	f, err := strconv.ParseFloat(number, 64)
	if err != nil || f < 0 {
		return 0, false
	}
	return int64(f * float64(multiplier)), true
}

// bootstrapMemoryWins reports whether a bootstrap memory setting may replace the
// configured value. It only ever raises: an unset configured value is filled in, a
// configured value already at least as large is kept, and a configured value we cannot parse
// is left alone because we cannot prove it is smaller.
func bootstrapMemoryWins(bootstrapValue, planValue string) bool {
	if bootstrapValue == "" {
		return false
	}
	if planValue == "" {
		return true
	}
	b, ok := parsePostgresMemory(bootstrapValue)
	if !ok {
		return false
	}
	p, ok := parsePostgresMemory(planValue)
	if !ok {
		return false
	}
	return b > p
}

// initContainerResources builds the resource requirements for one init container
// from a cpu/memory request+limit quad. Empty or unparseable values are skipped
// rather than failing the reconcile, so a bad operator flag degrades to the
// previous BestEffort behaviour instead of blocking provisioning.
func initContainerResources(cpuRequest, cpuLimit, memRequest, memLimit string) corev1.ResourceRequirements {
	req := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{},
		Limits:   corev1.ResourceList{},
	}
	add := func(list corev1.ResourceList, name corev1.ResourceName, value string) {
		if value == "" {
			return
		}
		if q, err := resource.ParseQuantity(value); err == nil {
			list[name] = q
		}
	}
	add(req.Requests, corev1.ResourceCPU, cpuRequest)
	add(req.Requests, corev1.ResourceMemory, memRequest)
	add(req.Limits, corev1.ResourceCPU, cpuLimit)
	add(req.Limits, corev1.ResourceMemory, memLimit)
	if len(req.Requests) == 0 {
		req.Requests = nil
	}
	if len(req.Limits) == 0 {
		req.Limits = nil
	}
	return req
}

// dbInitContainerResources sizes the `init-database` container, which is the one
// that streams the schema dump. It is a psql client plus gunzip, so it needs
// enough CPU to keep the server fed without competing with it.
func dbInitContainerResources(profile BootstrapProfile) corev1.ResourceRequirements {
	return initContainerResources(
		profile.DBInitCPURequest, profile.DBInitCPULimit,
		profile.DBInitMemoryRequest, profile.DBInitMemoryLimit,
	)
}

// auxInitContainerResources sizes the lightweight init containers
// (`wait-for-postgresql`, `fix-permissions`) so they are no longer BestEffort.
func auxInitContainerResources(profile BootstrapProfile) corev1.ResourceRequirements {
	return initContainerResources(
		profile.InitCPURequest, profile.InitCPULimit,
		profile.InitMemoryRequest, profile.InitMemoryLimit,
	)
}
