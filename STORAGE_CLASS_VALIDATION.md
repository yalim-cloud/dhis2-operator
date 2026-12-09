# Storage Class Validation in DHIS2 Operator

## Purpose

This document describes the storage class validation functionality added to the DHIS2 operator to prevent issues with "failed to load storage class" errors.

## Problem

When creating new DHIS2 instances, users were encountering "failed to load storage class" errors. This was happening because:

1. Clients creating instances could pass storage class names that didn't exist in the cluster
2. No validation was performed to ensure storage classes existed before creating PVCs
3. No fallback to default storage classes was implemented

## Solution

Added storage class validation to the DHIS2 operator controller with the following features:

### 1. Storage Class Validation Function

A new `validateStorageClass` function was added that:

- Checks if a specified storage class exists in the cluster
- If no storage class is specified (empty string), finds and uses the default storage class
- Returns appropriate errors for non-existent storage classes
- Updates the instance spec with the validated storage class name

### 2. Integration Points

The validation is integrated into all three component reconcilers:

- `reconcileDHIS2` - Validates DHIS2 data volume storage class
- `reconcilePostgreSQL` - Validates PostgreSQL data volume storage class  
- `reconcileRedis` - Validates Redis data volume storage class (when Redis is enabled)

### 3. Default Storage Class Values

When no storage class is specified in the DHIS2Instance CR, the operator
resolves one in this order:

| Priority | Source | Notes |
|----------|--------|-------|
| 1 | `storageClass` in the CR volume | Always wins; validated to exist |
| 2 | Operator env defaults | `DEFAULT_DATA_STORAGE_CLASS` (DHIS2 data, RWX), `DEFAULT_DB_STORAGE_CLASS` (PostgreSQL, RWO), `DEFAULT_REDIS_STORAGE_CLASS` (Redis, RWO) |
| 3 | Cluster default storage class | Annotated `storageclass.kubernetes.io/is-default-class=true`, skipping unsuitable provisioners |
| 4 | Kubernetes admission default | PVC created with no class name; the cluster default applies |

Access modes required per component:

| Component   | Access Mode     | Rationale |
|-------------|-----------------|-----------|
| DHIS2 Data  | ReadWriteMany   | Required for backup jobs and multi-replica pods |
| PostgreSQL  | ReadWriteOnce   | Block storage for database durability and performance |
| Redis       | ReadWriteOnce   | Single replica is sufficient for caching layer |

The env defaults let a deployment standardise on its own storage backend
without editing every CR. They are empty by default, keeping the operator
storage-backend agnostic.

The `validateStorageClass` function uses a layered fallback approach:
1. If a storage class is specified, validate it exists in the cluster
2. If empty, look for the cluster's annotated default storage class (skipping unsuitable provisioners like `rancher.io/local-path`)
3. If no suitable annotated default is found, fall back to the configured database default (`DEFAULT_DB_STORAGE_CLASS`; empty means the Kubernetes cluster default applies at PVC admission)

**Unsuitable provisioner filtering**: The operator skips storage classes backed by `rancher.io/local-path` when auto-detecting the cluster default. This provisioner only runs on control-plane nodes and lacks replication, making it unsuitable for production workloads like PostgreSQL and Redis.

### 4. Error Handling

The validation function handles several error cases:

- Non-existent storage class: Returns error with clear message
- No default storage class available: Returns error when none found
- API errors: Wraps and returns underlying Kubernetes API errors

## RBAC Permissions

Added necessary RBAC permissions to access storage classes:
```
// +kubebuilder:rbac:groups=storage.k8s.io,resources=storageclasses,verbs=get;list;watch
```

## Testing

To prevent regression, ensure the following behaviors are maintained:

1. Valid storage class names should be accepted without error
2. Empty storage class names should use the default storage class when available
3. Invalid storage class names should produce appropriate error messages
4. Missing default storage classes should produce appropriate error messages

## Future Improvements

Consider adding:
1. More sophisticated storage class selection logic
2. Storage class compatibility checking
3. Enhanced error reporting with suggestions for valid storage classes