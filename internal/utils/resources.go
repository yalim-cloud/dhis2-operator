// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package utils

import (
	"fmt"

	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	// DefaultMemoryRequestRatio is the default fraction of memory limit used as request.
	DefaultMemoryRequestRatio = 0.75

	// DefaultCPURequestRatio is the default fraction of CPU limit used as request.
	DefaultCPURequestRatio = 0.50
)

// CalculateRequestsFromLimits computes resource requests as a ratio of limits.
// cpuRatio and memRatio should be between 0.0 and 1.0.
// Returns empty strings for inputs that are empty or on parse error.
func CalculateRequestsFromLimits(cpuLimit, memLimit string, cpuRatio, memRatio float64) (cpuReq, memReq string) {
	if cpuLimit != "" {
		if q, err := resource.ParseQuantity(cpuLimit); err == nil {
			millis := q.MilliValue()
			calculated := int64(float64(millis) * cpuRatio)
			if calculated > 0 {
				cpuReq = fmt.Sprintf("%dm", calculated)
			}
		}
	}
	if memLimit != "" {
		if q, err := resource.ParseQuantity(memLimit); err == nil {
			bytes := q.Value()
			calculated := int64(float64(bytes) * memRatio)
			if calculated > 0 {
				memReq = fmt.Sprintf("%d", calculated)
			}
		}
	}
	return
}
