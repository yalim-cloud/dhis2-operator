# Shared Memory Configuration for DHIS2 PostgreSQL Instances

## Overview

This document describes how to configure shared memory for PostgreSQL containers in DHIS2 instances managed by the dhis2-operator. Shared memory configuration is essential for handling large analytics workloads that require significant amounts of shared memory.

## Problem Statement

PostgreSQL operations, especially those involving complex JSON functions and large analytics processing, can quickly exhaust the default 64MB shared memory allocation in Kubernetes containers. This leads to errors like:

```
ERROR: could not resize shared memory segment "/PostgreSQL.2709273670" to 1048576 bytes: No space left on device
```

## Solution

The dhis2-operator now supports configuring shared memory size through the custom resource definition. When specified, the operator automatically creates a memory-backed volume mounted at `/dev/shm` with the requested size.

## Configuration

To configure shared memory for a DHIS2 instance, add the `sharedMemory` field to the `resourceLimits.postgresql` section of your DHIS2Instance custom resource:

```yaml
apiVersion: dhis2.yalim.cloud/v1alpha1
kind: DHIS2Instance
metadata:
  name: example-instance
spec:
  instanceName: example
  dhis2Version: "2.40.7.1"
  # ... other configuration
  resourceLimits:
    postgresql:
      limits:
        cpu: "4"
        memory: "16Gi"
      requests:
        cpu: "2"
        memory: "8Gi"
      sharedMemory: "1Gi"  # Configure 1GB of shared memory
```

## Recommended Values

For DHIS2 instances with analytics workloads, we recommend the following shared memory sizes:

- Small instances (≤ 1000 tracked entities): 256Mi
- Medium instances (≤ 10000 tracked entities): 512Mi
- Large instances (> 10000 tracked entities): 1Gi or higher

## Technical Implementation

When the `sharedMemory` field is specified, the operator automatically:

1. Creates an `emptyDir` volume with `medium: Memory` 
2. Sets the `sizeLimit` to the specified value
3. Mounts the volume at `/dev/shm` in the PostgreSQL container

This approach leverages Kubernetes' built-in memory-backed volumes to provide the required shared memory without requiring privileged containers or hostPath mounts.

## Validation

The `sharedMemory` field accepts values in Kubernetes resource format (e.g., "128Mi", "512Mi", "1Gi", etc.). Invalid values will be rejected by the Kubernetes API server due to validation rules.

## Troubleshooting

If you continue to experience shared memory issues after configuration:

1. Verify the DHIS2Instance custom resource has the correct `sharedMemory` value
2. Check that the operator has been redeployed with the new configuration
3. Confirm the PostgreSQL pod has restarted after the configuration change
4. Examine the PostgreSQL pod's volume mounts to ensure the shared memory volume is present

You can check the shared memory configuration in a running pod with:

```bash
kubectl exec -n <namespace> <postgresql-pod-name> -- df -h /dev/shm
```

This should show the configured shared memory size.