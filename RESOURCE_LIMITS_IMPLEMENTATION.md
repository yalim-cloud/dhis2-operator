# DHIS2 Operator Resource Limits Implementation

## Overview

This document describes the implementation of per-instance resource limits in the DHIS2 Operator. The implementation ensures that DHIS2 instances are created with appropriate CPU, memory, and storage limits based on the resource profile set on each instance.

## Changes Made

### 1. CRD Updates

Updated the DHIS2Instance CRD to include resource limits validation schemas for all components:
- DHIS2
- PostgreSQL
- Redis

The CRD now includes validation patterns for CPU, memory, and storage values to ensure they conform to Kubernetes resource quantity formats.

### 2. Controller Implementation

Modified the DHIS2Instance controller to parse and apply resource limits from the custom resource spec:

#### Helper Functions
- `applyResourceLimits`: Applies CPU and memory requests/limits to container specifications
- `applyStorageLimits`: Applies storage limits to PersistentVolumeClaims

#### Component Reconciliation
- **DHIS2 Deployment**: Applies resource limits to the DHIS2 container and storage limits to the DHIS2 PVC. Auto-calculates `JAVA_OPTS` from the DHIS2 memory limit using a tiered strategy: for small containers (≤1Gi) reserves a fixed 200MB for non-heap, for larger containers (>1Gi) reserves 25% for non-heap. Xms is set to 50% of Xmx to allow the JVM to start with a smaller heap and grow on demand, avoiding the significant startup delay caused by pre-allocating gigabytes of memory upfront. Includes G1GC with 200ms max pause target and UseStringDeduplication for DHIS2's string-heavy data. Also includes `-XX:+ExitOnOutOfMemoryError` so a heap-exhausted JVM exits immediately and Kubernetes restarts the pod, instead of leaving a zombie pod that passes readiness checks while unable to serve traffic. Falls back to Xmx=2048m/Xms=1024m if no limit is set. User-specified `JAVA_OPTS` in the CRD env takes precedence. Container environment variables are part of the deployment equality check (`isEqualEnvVars`), so changes to `spec.env` in the CR propagate to the running deployment via a rolling update.
- **PostgreSQL Deployment**: Applies resource limits to the PostgreSQL container and storage limits to the PostgreSQL PVC
- **Redis Deployment**: Applies resource limits to the Redis container and storage limits to the Redis PVC. Uses `Recreate` deployment strategy (same as DHIS2) to avoid Multi-Attach errors with ReadWriteOnce volumes during rollouts. Also generates a `redis.conf` ConfigMap with `maxmemory` set to 75% of the Redis memory limit and `maxmemory-policy allkeys-lru` to prevent OOM-related write failures.

### 3. Error Handling

Implemented proper error handling for:
- Invalid resource limit values
- Failed resource limit application
- Logging of resource limit enforcement

### 4. Validation

Added validation patterns to the CRD for:
- CPU values (e.g., "200m", "1000m")
- Memory values (e.g., "512Mi", "1Gi")
- Storage values (e.g., "5Gi", "10Gi")

## Usage

The DHIS2 Operator now supports the following resource limits structure in the DHIS2Instance custom resource:

```yaml
spec:
  resourceLimits:
    dhis2:
      requests:
        cpu: "200m"
        memory: "512Mi"
      limits:
        cpu: "1000m"
        memory: "1Gi"
      storage: "5Gi"
    postgresql:
      requests:
        cpu: "200m"
        memory: "256Mi"
      limits:
        cpu: "500m"
        memory: "512Mi"
      storage: "5Gi"
    redis:
      requests:
        cpu: "100m"
        memory: "128Mi"
      limits:
        cpu: "200m"
        memory: "256Mi"
      storage: "200Mi"
```

## Testing

Created test resources and scripts to verify:
- Resource limits are correctly applied to deployments
- Storage limits are correctly applied to PVCs
- Error handling works properly
- Validation prevents invalid resource limit values

## Benefits

This implementation provides:
- Per-instance resource enforcement for DHIS2 instances
- Proper isolation of resources between different resource profiles
- Validation to prevent invalid resource configurations
- Comprehensive error handling and logging