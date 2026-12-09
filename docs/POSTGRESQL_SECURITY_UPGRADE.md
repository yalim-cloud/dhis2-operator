# PostgreSQL Image Security Upgrade Guide

## Overview

This guide explains how to safely upgrade the PostgreSQL/PostGIS Docker image used by DHIS2 instances to address critical CVEs identified by Trivy security scans.

## Background

The dhis2-operator uses `postgis/postgis:14-3.5-alpine` as the default PostgreSQL image (updated 2026-07-24). The previous default `postgis/postgis:14-3.4-alpine` had **77 critical CVEs** identified by Trivy.

**Critical Safety Concern**: PostgreSQL is a stateful component with data stored in PersistentVolumeClaims. Changing the PostgreSQL image version can have serious implications:
- **Major version changes** (e.g., 14 → 17) require `pg_upgrade` and are NOT backward compatible
- **Minor version changes** (e.g., 3.4 → 3.5 PostGIS) are generally safe but should be tested
- **Automatic upgrades** can cause downtime or data corruption

## Solution: Configurable PostgreSQL Version

The dhis2-operator supports a `postgresqlVersion` field in the `DHIS2Instance` spec that allows:

1. **Secure default**: New instances automatically use the hardened `14-3.5-alpine` image
2. **Gradual migration**: Upgrade existing instances one-by-one during maintenance windows
3. **Version pinning**: Instances can be pinned to a specific version
4. **No automatic changes**: Operator updates do NOT affect pinned instances

## Architecture

```
DHIS2Instance Spec:
  postgresqlVersion: "14-3.5-alpine"  ← OPTIONAL (this is the default)
                          ↓
                    If set: use this version
                    If not set: use default "14-3.5-alpine"
                          ↓
              Creates StatefulSet with specified image
```

## Available Versions

| Version Tag | PostgreSQL | PostGIS | Alpine | Status | CVEs |
|------------|------------|---------|--------|--------|------|
| `14-3.4-alpine` | 14.x | 3.4 | 3.18 | **Vulnerable** | 77 Critical |
| `14-3.5-alpine` | 14.x | 3.5 | 3.24 | **Default (Hardened)** | 0 Critical ✓ |
| `16-3.5-alpine` | 16.x | 3.5 | 3.24 | **Future** | Requires migration |
| `17-3.6-alpine` | 17.x | 3.6 | 3.24 | **Future** | Requires migration |

## Upgrade Strategy

### Phase 1: Deploy Updated Operator (COMPLETED 2026-07-24)

1. Updated dhis2-operator default to `14-3.5-alpine`
2. **All new instances automatically use the hardened image**
3. Existing instances should be pinned to `14-3.4-alpine` before operator deploy

```bash
make deploy IMG=ghcr.io/yalim-cloud/dhis2-operator:<version>
```

### Phase 2: Freeze Existing Instances

Before deploying the updated operator, pin all existing instances:

```bash
# For each existing instance:
kubectl -n <namespace> patch dhis2instance <name> \
  --type=merge -p '{"spec":{"postgresqlVersion":"14-3.4-alpine"}}'
```

### Phase 3: Gradual Migration of Existing Instances

**IMPORTANT**: Only perform during scheduled maintenance windows!

#### Step 1: Backup the Instance

```bash
# Trigger backup before upgrade
kubectl -n <namespace> create job --from=cronjob/backup-job pre-upgrade-backup
```

#### Step 2: Update the DHIS2Instance CR

```bash
# Edit the DHIS2Instance resource
kubectl -n <namespace> edit dhis2instance <instance-name>

# Add or modify this field:
# spec:
#   postgresqlVersion: "14-3.5-alpine"
```

Or apply a patch:

```bash
kubectl -n <namespace> patch dhis2instance <instance-name> \
  --type=merge \
  -p '{"spec":{"postgresqlVersion":"14-3.5-alpine"}}'
```

#### Step 3: Verify PostgreSQL Pod Restart

The operator will detect the change and update the StatefulSet:

```bash
# Watch the PostgreSQL pod restart
kubectl -n <namespace> get pods -w | grep postgresql

# Verify new image is used
kubectl -n <namespace> get pod <postgresql-pod-name> -o jsonpath='{.spec.containers[0].image}'
# Should output: postgis/postgis:14-3.5-alpine
```

#### Step 4: Verify Database Health

```bash
# Check PostgreSQL logs
kubectl -n <namespace> logs <postgresql-pod-name> --tail=100

# Verify DHIS2 application can connect
kubectl -n <namespace> logs <dhis2-pod-name> --tail=50

# Test instance accessibility
curl -I https://<instance-domain>/api/system/info
```

#### Step 5: Verify Security Fix

Wait for Trivy to rescan (usually within 1 hour):

```bash
# Check vulnerability reports
kubectl get vulnerabilityreports -n <namespace> | grep postgis

# Should show 0 critical CVEs for the new image
```

## Rollback Procedure

If issues occur after upgrading PostgreSQL image:

```bash
# Immediately rollback to previous version
kubectl -n <namespace> patch dhis2instance <instance-name> \
  --type=merge \
  -p '{"spec":{"postgresqlVersion":"14-3.4-alpine"}}'

# Monitor rollback
kubectl -n <namespace> get pods -w | grep postgresql
```

## Future: PostgreSQL Major Version Migration (16/17)

**Timeline**: Planned for Q4 2026 after PostgreSQL 14 EOL assessment.

**WARNING**: This requires a full database migration using `pg_upgrade` and is NOT covered by the simple image change. This will be documented separately when ready.

Major version migration requires:
1. Full backup verification
2. Dual deployment (old + new PostgreSQL)
3. Data migration with `pg_dump`/`pg_restore` or `pg_upgrade`
4. Extended maintenance window
5. Rollback plan with full restore capability

Target images:
- `postgis/postgis:16-3.5-alpine` (PostgreSQL 16, supported until Nov 2028)
- `postgis/postgis:17-3.6-alpine` (PostgreSQL 17, supported until Nov 2029)

## Validation Checklist

Before upgrading each production instance:

- [ ] Full backup completed and verified
- [ ] Maintenance window scheduled
- [ ] Stakeholders notified
- [ ] Rollback plan documented
- [ ] Test instance upgraded successfully
- [ ] Team member available for monitoring
- [ ] Trivy scan confirms CVE resolution
- [ ] DHIS2 application health verified
- [ ] Database performance acceptable

## Operator Code Changes

### Files Modified

1. **api/v1alpha1/dhis2instance_types.go**
   - Added `PostgreSQLVersion string` field to `DHIS2InstanceSpec`
   - Documented upgrade warnings and usage

2. **internal/controller/dhis2instance_controller.go**
   - Added `getPostgreSQLImage()` helper function
   - Replaced hardcoded image with configurable version
   - Maintains default `14-3.4-alpine` for backward compatibility

3. **config/samples/dhis2-hardened-postgresql.yaml**
   - Example manifest showing hardened configuration

### Controller Logic

```go
func getPostgreSQLImage(dhis2Instance *dhis2v1alpha1.DHIS2Instance) string {
    // Use explicitly configured version if set
    if dhis2Instance.Spec.PostgreSQLVersion != "" {
        return "postgis/postgis:" + dhis2Instance.Spec.PostgreSQLVersion
    }
    // Default to 14-3.5-alpine (hardened, 0 critical CVEs as of 2026-07-24)
    return "postgis/postgis:14-3.5-alpine"
}
```

**Key Safety Features**:
- Default is the hardened image (prevents deploying vulnerable instances)
- No automatic version change detection
- Operator reconciliations use the version from spec
- Changing spec.postgresqlVersion triggers StatefulSet update
- Existing PVC data is preserved during image changes

## Monitoring

After upgrading instances, monitor for 24 hours:

```bash
# Watch for pod restarts
kubectl -n <namespace> get pods | grep postgresql

# Check for errors in logs
kubectl -n <namespace> logs <postgresql-pod-name> | grep -i error

# Monitor DHIS2 performance
curl -s https://<instance-domain>/api/system/info | jq '.status, .systemId'
```

## FAQ

**Q: Will updating the operator affect my running instances?**
A: No, if they have `postgresqlVersion` explicitly set. If the field is empty, the new default (`14-3.5-alpine`) will apply on next reconciliation. Pin existing instances before deploying the operator update.

**Q: Can I change the version back if there are issues?**
A: Yes. Simply change `postgresqlVersion` back to the previous version. The StatefulSet will update and PostgreSQL will restart with the old image. Data is preserved in PVCs.

**Q: Do I need to manually run pg_upgrade?**
A: For `14-3.4` → `14-3.5`: No, this is a minor PostGIS version update within PostgreSQL 14. For `14` → `17`: Yes, major version migration requires pg_upgrade (separate procedure).

**Q: How do I know which version my instance is using?**
A: Check the DHIS2Instance spec or the running pod:
```bash
kubectl -n <namespace> get dhis2instance <name> -o jsonpath='{.spec.postgresqlVersion}'
kubectl -n <namespace> get pod <postgresql-pod> -o jsonpath='{.spec.containers[0].image}'
```

**Q: What if postgresqlVersion is not set?**
A: The operator defaults to `14-3.5-alpine` (hardened image with 0 critical CVEs).

## Related Documentation

- [dhis2-operator README](../README.md)
- [DHIS2 PostgreSQL Documentation](https://docs.dhis2.org/en/manage/reference/postgresql.html)
- [PostGIS Release Notes](https://postgis.net/docs/Release_Notes.html)
- [Trivy Operator Security Scanning](https://aquasecurity.github.io/trivy-operator/)

## Last Updated

2026-07-24
