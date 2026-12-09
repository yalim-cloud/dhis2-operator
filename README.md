# dhis2-operator

[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)
[![Test](https://github.com/yalim-cloud/dhis2-operator/actions/workflows/test.yml/badge.svg)](https://github.com/yalim-cloud/dhis2-operator/actions/workflows/test.yml)

A Kubernetes operator for deploying and managing [DHIS2](https://dhis2.org) instances with PostgreSQL and Redis, by [YaLIM](https://yalim.org) — created by [Romain-Rolland Tohouri](https://github.com/romyt).

> YaLIM runs this operator in production to power its managed DHIS2 hosting
> platform. It is open source under Apache-2.0 — see [LICENSE](LICENSE) and
> [NOTICE](NOTICE). Contributions welcome: [CONTRIBUTING.md](CONTRIBUTING.md).

## Description

The DHIS2 operator automates the deployment and lifecycle management of DHIS2 health information system instances on Kubernetes. It manages:

- **DHIS2 Application**: Deployed as a Deployment with configurable replicas for horizontal scaling
- **PostgreSQL Database**: Deployed as a StatefulSet with performance tuning options
- **Redis Cache**: Optional Redis deployment for cluster cache invalidation
- **Ingress**: Automatic ingress configuration with TLS support
- **Storage**: RWX shared storage for DHIS2 data, block storage for PostgreSQL — bring your own storage classes

## Horizontal Scaling

The DHIS2 operator supports horizontal scaling of DHIS2 application pods. This is enabled by using ReadWriteMany (RWX) storage for the DHIS2 data volume, which allows multiple pods to share the same persistent storage.

### Configuring Replicas

To scale your DHIS2 instance, specify the `replicas` field in your DHIS2Instance custom resource:

```yaml
apiVersion: dhis2.yalim.cloud/v1alpha1
kind: DHIS2Instance
metadata:
  name: my-dhis2
  namespace: my-namespace
spec:
  replicas: 2  # Number of DHIS2 application pods
  dhis2Version: "2.40.7.1"
  # ... other configuration
```

You can also scale dynamically using kubectl:

```bash
kubectl patch dhis2instance -n my-namespace my-dhis2 --type=merge -p '{"spec":{"replicas":3}}'
```

### Requirements for Horizontal Scaling

1. **RWX Storage**: The DHIS2 data volume must use a storage class that supports ReadWriteMany (RWX) access mode. See [Choosing a Storage Backend](#choosing-a-storage-backend) to configure yours.

2. **Redis**: For proper session sharing across replicas, Redis should be enabled.

3. **Load Balancing**: The Kubernetes Service automatically load-balances traffic across all replicas.

### Benefits

- **High Availability**: Multiple replicas ensure the application remains available if one pod fails
- **Improved Performance**: Load is distributed across multiple pods
- **Zero-Downtime Backups**: Backup jobs can mount the RWX volume while the application is running
- **Rolling Updates**: Updates can be performed without downtime

## Storage Architecture

The DHIS2 operator uses different storage strategies for different components:

| Component | Storage Class | Access Mode | Reason |
|-----------|--------------|-------------|--------|
| DHIS2 Data | `your-rwx-storage-class` | ReadWriteMany (RWX) | Enables horizontal scaling and concurrent backup access |
| PostgreSQL | `your-rwo-storage-class` | ReadWriteOnce (RWO) | Block I/O for database durability and performance |
| Redis | `your-rwo-storage-class` | ReadWriteOnce (RWO) | Single instance, performance optimized |

This architecture ensures:
- DHIS2 application can scale horizontally
- Backup jobs can run without stopping the application
- Database performance is optimized with block storage

### Choosing a Storage Backend

The operator is **storage-backend agnostic**: it provisions standard Kubernetes
PVCs, so any CSI driver works as long as the access modes match (RWX for DHIS2
data, RWO for PostgreSQL/Redis). For production, prefer a replicated block
storage class for PostgreSQL and a low-latency RWX class for DHIS2 data.

Two ways to select your backend:

1. **Per instance** — set `storageClass` on each volume in the DHIS2Instance CR
   (takes precedence over operator defaults):

   ```yaml
   spec:
     dataVolume:
       storageClass: your-rwx-storage-class   # any RWX-capable class
       size: 20Gi
     dbVolume:
       storageClass: your-rwo-storage-class   # any RWO block class
       size: 50Gi
     redisVolume:
       storageClass: your-rwo-storage-class
       size: 2Gi
   ```

2. **Operator-wide defaults** — set `DEFAULT_DATA_STORAGE_CLASS`,
   `DEFAULT_DB_STORAGE_CLASS`, and `DEFAULT_REDIS_STORAGE_CLASS` on the manager
   container (see [Operator Configuration](#operator-configuration-environment-variables)).

When no class is configured anywhere, PVCs resolve to the cluster's annotated
default storage class (the operator skips unsuitable provisioners such as
`rancher.io/local-path` during auto-detection). Specified storage classes are
validated to exist before PVC creation. See
[STORAGE_CLASS_VALIDATION.md](STORAGE_CLASS_VALIDATION.md) for the full rules.

## Deployment Strategy

The DHIS2 operator uses the **Recreate** deployment strategy for DHIS2 application pods. This strategy:

- Terminates the old pod before creating a new one
- Prevents issues with ReadWriteOnce (RWO) volumes where only one pod can mount the volume at a time
- Avoids pod evictions during rolling updates when volumes cannot be shared
- Ensures clean transitions during updates and scaling operations

This is particularly important when using storage backends that don't support ReadWriteMany (RWX) access or when experiencing node disk pressure, as it prevents the deployment from getting stuck with pods in pending or evicted states.

**Trade-offs:**
- Brief downtime during updates (pod terminates before new pod starts)
- For zero-downtime deployments, use horizontal scaling with multiple replicas

### Node Affinity for Disk Pressure Prevention

The operator automatically configures pod affinity rules to avoid scheduling pods on nodes experiencing disk pressure. This helps prevent pod evictions and ensures stable operation:

- **Weight: 100** preference for nodes without `node.kubernetes.io/disk-pressure` taint
- Applied to all components: DHIS2 application, PostgreSQL, and Redis
- Uses soft affinity (PreferredDuringSchedulingIgnoredDuringExecution) to allow scheduling if no preferred nodes are available

This automatic protection helps maintain application stability even when some nodes experience temporary disk pressure.

## Pod Scheduling Configuration

The DHIS2 operator supports flexible pod scheduling constraints to ensure pods are scheduled on appropriate nodes. This is particularly important for:

- **Multi-datacenter deployments**: Ensuring pods are co-located with network storage endpoints
- **Network optimization**: Avoiding cross-datacenter latency for storage-dependent workloads
- **Resource isolation**: Excluding specific nodes from workload placement

### Configuring Scheduling Constraints

Specify the `schedulingConfig` section in your DHIS2Instance custom resource:

```yaml
spec:
  # ... other configuration
  schedulingConfig:
    # Required: Only schedule on these specific nodes
    allowedNodes:
      - "worker-0"
      - "worker-1"
      - "worker-2"
    
    # Optional: Never schedule on these nodes
    excludedNodes:
      - "edge-node-0"
      - "edge-node-1"
    
    # Optional: Prefer these nodes when available
    preferredNodes:
      - "storage-0"
      - "storage-1"
    preferredWeight: 80  # 1-100, higher = stronger preference
    
    # Optional: Simple label-based node selection
    nodeSelector:
      topology.kubernetes.io/zone: "zone-a"
    
    # Apply constraints to all components (default: true)
    applyToPostgreSQL: true
    applyToRedis: true

    # Optional: disable default same-datacenter co-location (default: false)
    disableColocation: false
```

### Same-Datacenter Co-location (default ON)

All components of a DHIS2Instance (DHIS2 app, PostgreSQL, Redis) are
scheduled in the **same datacenter** by default. The operator injects:

- A **required PodAffinity** on `topology.kubernetes.io/zone` matching the
  instance's component labels (`app In [<name>, <name>-postgresql,
  <name>-redis]`), so every component joins the zone of its siblings.
- A **required node requirement** `topology.kubernetes.io/zone Exists`, so
  the first component can only anchor on a zone-labelled node (nodes without
  the zone label are excluded from co-located scheduling).

This prevents the cross-datacenter app<->database split that makes DHIS2
queries 10-30x slower. PostgreSQL keeps its soft preference (weight 80) for
the configured storage-tier nodes (`PREFERRED_STORAGE_NODES`); when it
anchors there, DHIS2 and Redis follow into the same zone.

Co-location is **skipped** (no affinity drift, no forced rollout) when:

- `schedulingConfig.disableColocation: true`, or
- the instance pins its placement explicitly (`allowedNodes`,
  `preferredNodes` or `nodeSelector`) — a pinned instance keeps its exact
  affinity.

### Scheduling Options

| Parameter | Type | Description |
|-----------|------|-------------|
| `allowedNodes` | []string | List of node hostnames where pods CAN be scheduled (required constraint) |
| `excludedNodes` | []string | List of node hostnames where pods should NOT be scheduled |
| `preferredNodes` | []string | List of preferred node hostnames (soft constraint) |
| `preferredWeight` | int32 | Weight for preferred scheduling (1-100, default: 50) |
| `nodeSelector` | map[string]string | Label-based node selection |
| `applyToPostgreSQL` | *bool | Apply constraints to PostgreSQL pods (default: true) |
| `applyToRedis` | *bool | Apply constraints to Redis pods (default: true) |
| `disableColocation` | bool | Disable default same-datacenter co-location of all components (default: false) |

### Example: Network Storage Co-location

When your RWX storage is served over the network, pods should be scheduled in
the same datacenter as the storage endpoint to avoid cross-datacenter mount
timeouts:

```bash
# If the storage endpoint runs on worker-2, co-locate the instance's pods there
kubectl patch dhis2instance -n my-namespace my-dhis2 --type=merge \
  -p '{"spec":{"schedulingConfig":{"allowedNodes":["worker-0","worker-1","worker-2"]}}}'
```

### Default Behavior

By default (without `schedulingConfig`):
- **All components**: Co-located in one datacenter via required zone pod affinity
- **DHIS2**: Prefers nodes without disk pressure
- **PostgreSQL/Redis**: Exclude the nodes listed in `EXCLUDED_NODES` (if set) and prefer nodes without disk pressure

### Troubleshooting Network Storage Mount Issues

If pods fail with storage mount timeouts:

1. **Locate the storage endpoint**: check which node your storage provider's
   server pods run on (see your storage provider's documentation).

2. **Check pod scheduling**:
   ```bash
   kubectl describe pod <pod-name> -n <namespace> | grep -A5 "Node:"
   ```

3. **Apply scheduling constraint** to co-locate pods with the storage endpoint:
   ```bash
   kubectl patch dhis2instance -n <namespace> <instance> --type=merge \
     -p '{"spec":{"schedulingConfig":{"allowedNodes":["<storage-node>"]}}}'
   ```

4. **Check storage server health** and restart it if unresponsive, following
   your storage provider's operational guidance.

## Redis Configuration

The DHIS2 operator supports Redis configuration for cache invalidation and shared data store in cluster setups. When Redis is enabled, it handles shared user sessions, application cache, and cluster node leadership.

To enable Redis, specify the `redisVolume` parameter in your DHIS2Instance custom resource:

```yaml
spec:
  # ... other configuration
  redisVolume:
    storageClass: "standard"
    size: "5Gi"
  env:
    - name: "JAVA_OPTS"
      value: "-Xmx4g -Xms2g"
    - name: "WAIT_FOR_DB_CONTAINER"
      value: "postgres"
```
When Redis is enabled, the operator automatically configures the following properties in the dhis.conf file:

- `redis.enabled = on`
- `redis.cache.invalidation.enabled = on`
- `redis.host` - Set to the Redis service name
- `redis.port` - Set to 6379 (default Redis port)

Additionally, for cluster setups, the operator configures:

- `leader.time.to.live.minutes` - Set to 4 minutes (can be adjusted as needed)

The operator also pins analytics tables to be crash-safe:

- `analytics.table.unlogged = off` - Overrides the DHIS2 default of `on`. With
  the default, DHIS2 creates **UNLOGGED** analytics tables, which PostgreSQL
  silently truncates to zero rows during crash recovery after an unclean
  shutdown (e.g. a hard node reboot). Dashboards then show "no data" while raw
  data values and metadata remain intact. Setting `off` creates permanent
  (WAL-logged) analytics tables at a small cost to analytics generation speed.

For optimum performance in cluster mode, ensure that Redis keyspace events for generic commands and expired events are enabled. This can be done by adding the following line to your Redis configuration:

```
notify-keyspace-events Egx
```

## Instance Timezone Configuration

Each DHIS2Instance can run in its own server timezone via `spec.timezone` (IANA zone name). This is useful for tenants whose data entry, logs, and analytics "day" boundaries must follow local time (e.g. `Europe/Berlin` for UTC+1).

```yaml
spec:
  instanceName: becedchad-instance
  dhis2Version: "2.41.5.1"
  timezone: "Europe/Berlin"   # default: empty = UTC
  # ... other configuration
```

When `spec.timezone` is set to a valid IANA zone, the operator:

- Injects `TZ=<zone>` into the DHIS2 container environment (a `TZ` explicitly provided in `spec.env` wins).
- Appends `-Duser.timezone=<zone>` to the auto-calculated `JAVA_OPTS`, pinning the JVM default zone. If you supply your own `JAVA_OPTS` in `spec.env`, add the flag yourself; the injected `TZ` env var remains as a fallback.
- Injects `TZ=<zone>` into the PostgreSQL container and emits `timezone`/`log_timezone` in the generated `postgresql.conf`.

Behavior notes:

- **Default is UTC and empty means "do nothing"**: instances without `spec.timezone` get no injected env or config, so existing instances are never rolled or altered by this feature.
- **Validation**: the value is checked against the embedded IANA zone database (`time/tzdata`). An invalid name is logged and ignored (UTC default) rather than applied; the CRD additionally enforces an IANA-shaped pattern and a 64-char limit.
- **Rolling change**: setting, changing, or clearing `spec.timezone` modifies the DHIS2 Deployment and PostgreSQL StatefulSet pod templates, so both roll. Plan it as a short maintenance window.
- **No data rewrite**: DHIS2 stores event/data dates as date-or-text values and PostgreSQL keeps absolute instants in `timestamptz` columns. Changing the timezone only affects how future timestamps are stamped and displayed — stored data is never rewritten.

## Shared Memory Configuration

The DHIS2 operator supports configuring shared memory for PostgreSQL containers to handle large analytics workloads. This is particularly useful for DHIS2 instances with extensive analytics processing requirements.

To configure shared memory, specify the `sharedMemory` parameter in the `resourceLimits.postgresql` section of your DHIS2Instance custom resource:

```yaml
spec:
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

When configured, the operator will automatically create a memory-backed volume mounted at `/dev/shm` with the specified size. This helps prevent "No space left on device" errors during intensive PostgreSQL operations like analytics processing.

## Ingress Configuration

The DHIS2 operator supports configurable ingress timeout and body size settings for handling long-running analytics queries and large file transfers. This is particularly important for large DHIS2 instances with complex analytics reports.

To configure ingress settings, specify the `ingressConfig` section in your DHIS2Instance custom resource:

```yaml
spec:
  # ... other configuration
  ingressConfig:
    proxyConnectTimeout: 7200   # 2 hours (in seconds)
    proxySendTimeout: 7200      # 2 hours (in seconds)
    proxyReadTimeout: 7200      # 2 hours (in seconds)
    proxyBodySize: "1g"         # 1GB max upload/download
```

### Configuration Options

| Parameter | Default | Description |
|-----------|---------|-------------|
| `proxyConnectTimeout` | 1800 (30 min) | Timeout in seconds for establishing a connection to the upstream server |
| `proxySendTimeout` | 1800 (30 min) | Timeout in seconds for transmitting a request to the upstream server |
| `proxyReadTimeout` | 1800 (30 min) | Timeout in seconds for reading a response from the upstream server |
| `proxyBodySize` | "1g" | Maximum allowed size of the client request body (e.g., "500m", "1g", "2g") |

### Common Timeout Values

| Use Case | Recommended Timeout | Seconds |
|----------|---------------------|--------|
| Standard DHIS2 | 30 minutes | 1800 |
| Large analytics reports | 2 hours | 7200 |
| Very large databases (500GB+) | 10 hours | 36000 |

### Example: Configure for Long Analytics Queries

For large databases requiring extended analytics processing:

```bash
kubectl patch dhis2instance -n my-namespace my-dhis2 --type=merge \
  -p '{"spec":{"ingressConfig":{"proxyConnectTimeout":36000,"proxySendTimeout":36000,"proxyReadTimeout":36000,"proxyBodySize":"1g"}}}'
```

### Important Notes

1. **CDN or proxy limits**: A CDN or reverse proxy in front of the ingress may enforce its own timeout (for example, ~100s on some free CDN plans). For longer requests, raise or bypass that limit.

2. **Default Behavior**: Instances without `ingressConfig` use the default 30-minute (1800s) timeout, which is sufficient for most DHIS2 deployments.

3. **Verification**: After updating, verify the ingress annotations:
   ```bash
   kubectl get ingress dhis2-shared-ingress -n <namespace> -o jsonpath='{.metadata.annotations}' | jq .
   ```

## PostgreSQL Performance Tuning

The DHIS2 operator supports fine-tuning PostgreSQL server configuration for optimal DHIS2 performance. These settings are applied via a ConfigMap mounted as `postgresql.conf` in the PostgreSQL StatefulSet.

To configure PostgreSQL tuning parameters, specify the `postgresConfig` section in your DHIS2Instance custom resource:

```yaml
spec:
  # ... other configuration
  postgresConfig:
    jit: "off"                        # Disable JIT for PostgreSQL 12+ (important for DHIS2)
    maxConnections: 200                # Maximum number of connections
    sharedBuffers: "3GB"              # Memory for caching (40% of total RAM recommended)
    workMem: "24MB"                   # Memory for sort/hash operations per connection
    maintenanceWorkMem: "1GB"         # Memory for maintenance operations
    tempBuffers: "16MB"               # Buffers for temporary tables
    effectiveCacheSize: "8GB"         # Estimate of available memory for disk caching
    checkpointCompletionTarget: "0.8" # Memory used for WAL buffering
    synchronousCommit: "off"          # Better performance for write-heavy systems
    walWriterDelay: "10s"             # Delay between WAL write operations
    randomPageCost: "1.1"             # SSD optimization (use 4.0 for HDD)
    maxLocksPerTransaction: 96        # Object locks per transaction
    trackActivityQuerySize: 8192      # Bytes for tracking query strings
```

### Important Tuning Notes

1. **JIT Compilation**: Set `jit: "off"` for PostgreSQL 12+ as it causes significant slowdowns on DHIS2 Program Indicator queries.

2. **Memory Settings**: The `sharedBuffers` should be approximately 40% of the total memory dedicated to PostgreSQL. The `effectiveCacheSize` should include `sharedBuffers` plus available OS cache.

3. **SSD Optimization**: Set `randomPageCost: "1.1"` for SSDs, keep the default `4.0` for traditional HDDs.

4. **Synchronous Commit**: Setting `synchronousCommit: "off"` improves performance significantly but introduces a small window where committed transactions might be lost after a crash.

### Stats Collector Optimizations (Automatic)

The operator automatically applies the following settings to prevent "stale statistics" errors during analytics:

- **`stats_temp_directory = '/dev/shm/pg_stat_tmp'`**: Moves statistics files to RAM-backed storage, eliminating I/O bottleneck during heavy analytics
- **`track_io_timing = off`**: Reduces stats collector overhead
- **`track_functions = none`**: Disables function tracking to reduce load

A dedicated init container creates the `/dev/shm/pg_stat_tmp` directory with proper permissions.

### Autovacuum Tuning (Automatic)

The operator configures autovacuum to reduce contention during analytics workloads:

- **`autovacuum_max_workers = 2`**: Limits concurrent autovacuum processes
- **`autovacuum_naptime = '1min'`**: Interval between autovacuum runs
- **`autovacuum_vacuum_cost_delay = '20ms'`**: Throttles vacuum I/O
- **`autovacuum_vacuum_cost_limit = 200`**: Limits vacuum work before sleeping

For detailed explanations of each parameter, see the [DHIS2 PostgreSQL Tuning Guide](https://docs.dhis2.org/en/manage/reference/postgresql.html#install_postgresql_performance_tuning).

## Maintenance and Monitoring

### Instance Stop/Start

The DHIS2 operator supports stopping and starting instances to temporarily pause compute resource usage while preserving all data and configuration. When an instance is stopped:

- All components (DHIS2, PostgreSQL, Redis) are scaled to 0 replicas
- Persistent volumes (data, database, Redis) are retained
- Ingress configuration remains but routes to unavailable backend
- Instance can be started again at any time

**Use Cases:**
- Temporarily pausing development/staging instances to save resources
- Scheduled downtime for maintenance windows
- Cost optimization during off-hours or weekends

**To stop an instance:**

```bash
kubectl patch dhis2instance -n <namespace> <instance-name> --type=merge -p '{"spec":{"stopped":true}}'
```

**To start a stopped instance:**

```bash
kubectl patch dhis2instance -n <namespace> <instance-name> --type=merge -p '{"spec":{"stopped":false}}'
```

**Check instance status:**

```bash
kubectl get dhis2instance -n <namespace> <instance-name> -o jsonpath='{.spec.stopped}'
```

**Example YAML configuration:**

```yaml
apiVersion: dhis2.yalim.cloud/v1alpha1
kind: DHIS2Instance
metadata:
  name: my-dhis2
  namespace: my-namespace
spec:
  stopped: true  # Instance is stopped, all components scaled to 0
  dhis2Version: "2.40.7.1"
  # ... other configuration
```

**Note:** When an instance is stopped, the `replicas` field is ignored. When started again, the instance will use the configured `replicas` value (default: 1).

### Automatic Pod Cleanup

To prevent namespace clutter from evicted and failed pods, run a periodic
cleanup (e.g. a CronJob in your cluster):

```bash
# Remove evicted pods immediately
kubectl get pods -A --field-selector=status.status=Failed -o json \
  | jq -r '.items[] | select(.status.reason=="Evicted") | "kubectl delete pod -n \(.metadata.namespace) \(.metadata.name)"' | sh
```

A sensible policy: remove evicted pods immediately, failed pods older than
1 hour, and report nodes experiencing disk pressure.

### Disk Pressure Monitoring

The operator includes built-in protection against disk pressure:

1. **Pod Affinity**: Pods prefer nodes without disk pressure
2. **Automatic Cleanup**: CronJob removes evicted pods
3. **Manual Script**: Available for on-demand cleanup

**Check current disk pressure:**
```bash
kubectl get nodes -o json | jq -r '.items[] | select(.status.conditions[] | select(.type=="DiskPressure" and .status=="True")) | .metadata.name'
```

## PostgreSQL StatefulSet Architecture

The DHIS2 operator deploys PostgreSQL as a **StatefulSet** instead of a Deployment, providing the following production-ready features:

- **Stable Network Identity**: Each PostgreSQL pod gets a predictable hostname that persists across restarts
- **Ordered Deployment**: Ensures consistent startup and shutdown behavior
- **Persistent Storage**: VolumeClaimTemplates ensure data persists across pod recreation
- **Headless Service**: Provides direct pod-to-pod communication for PostgreSQL

This architecture is recommended for production database workloads and ensures data consistency and reliability.

### Large Database Recovery

For large databases (30GB+), the operator uses a **probe split** that tolerates arbitrarily long WAL crash recovery without restart loops or noisy "rejecting connections" warnings:

- **StartupProbe**: `tcpSocket` on port `5432`, 10s initial delay, 10s period, failureThreshold=60 (10 minutes for `postmaster` to bind the listening socket). Succeeds as soon as `postmaster` comes up — *even while WAL replay is still running* — which lets Kubernetes mark the container `Started`.
- **LivenessProbe**: `tcpSocket` on port `5432`, 30s initial delay, 10s period, failureThreshold=6 (~60s to detect a dead `postmaster`). Uses a TCP check so it will **not** kill a healthy pod that is still replaying WAL (a common cause of infinite restart loops with `pg_isready`-based liveness).
- **ReadinessProbe**: `pg_isready`, 5s period, failureThreshold=3. This is what actually gates traffic to the pod — the Service endpoint stays empty until PostgreSQL finishes recovery and accepts real connections.

**Why this design**: During WAL crash recovery, `pg_isready` returns exit code 1 (`rejecting connections`) because the postmaster is up but not yet ready. Using `pg_isready` for startup/liveness would either cap recovery at an arbitrary deadline (previous 60-minute ceiling) or fire false liveness failures once startup succeeded. The TCP-based startup/liveness probes decouple *process health* from *connection readiness*, so:

- Recovery of **any duration** is tolerated (no artificial deadline).
- Traffic is still correctly withheld until PostgreSQL fully accepts connections (readiness).
- The pod is still restarted quickly if `postmaster` actually crashes (liveness).

No manual intervention is required for very large databases.

## Startup Order and Dependency Management

The DHIS2 operator ensures proper startup order between components using Kubernetes init containers. This prevents DHIS2 from failing due to PostgreSQL not being ready.

### Wait-for-PostgreSQL Init Container

Every DHIS2 deployment includes a `wait-for-postgresql` init container that:

1. **Checks PostgreSQL availability** using `pg_isready` command (same check used by PostgreSQL's readiness probe)
2. **Retries up to 60 times** with 5-second intervals (5 minutes total timeout)
3. **Only allows DHIS2 to start** once PostgreSQL is accepting connections

This is particularly important for:
- **New instance creation**: PostgreSQL takes time to initialize the database
- **Instance restart after stop**: PostgreSQL may need time to recover after being scaled back up
- **Node failures**: When pods are rescheduled, PostgreSQL may take time to become ready

### Startup Sequence

1. **PostgreSQL StatefulSet** is created first (includes init containers for ownership and stats directory setup)
2. **Redis Deployment** is created next
3. **DHIS2 Deployment** is created with init containers:
   - `wait-for-postgresql`: Waits for PostgreSQL to be ready
   - `fix-permissions`: Sets proper permissions on data volume
4. **Ingress** is created last for external access

This ordered deployment with wait mechanisms ensures reliable instance creation without manual intervention.

## Operator Configuration (Environment Variables)

The operator manager container accepts these environment variables:

| Variable | Default | Description |
|----------|---------|-------------|
| `DEFAULT_DOMAIN` | `yalim.cloud` | Base domain for instance ingress hosts when no `customDomain` is set. Set this to your own domain. |
| `WILDCARD_TLS_SECRET` | `<DEFAULT_DOMAIN with dots as dashes>-wildcard-tls` | TLS secret holding a wildcard certificate for `*.<DEFAULT_DOMAIN>`. Hosts under the default domain share it; custom domains get their own certificate. |
| `EXCLUDED_NODES` | (empty) | Comma-separated node hostnames that must never host instance workloads (e.g. low-SLA edge nodes). |
| `PREFERRED_STORAGE_NODES` | (empty) | Comma-separated node hostnames forming your storage tier; PostgreSQL pods get a soft (weight 80) preference for them. |
| `LEGACY_SHARED_INGRESS_NAME` | (empty) | Name of a legacy shared Ingress to clean up after migrating to the current shared-ingress naming. Empty disables the cleanup. |
| `DEFAULT_DATA_STORAGE_CLASS` | (empty) | Default RWX storage class for DHIS2 data volumes when the CR does not specify one. Empty resolves to the cluster default storage class. |
| `DEFAULT_DB_STORAGE_CLASS` | (empty) | Default RWO storage class for PostgreSQL; also the fallback when no cluster default storage class is detected. |
| `DEFAULT_REDIS_STORAGE_CLASS` | (empty) | Default RWO storage class for Redis when the CR does not specify one. |

Example manager patch:

```yaml
# config/manager/manager.yaml (or your kustomize overlay)
env:
  - name: DEFAULT_DOMAIN
    value: "dhis2.example.org"
  - name: EXCLUDED_NODES
    value: "edge-node-0,edge-node-1"
  - name: PREFERRED_STORAGE_NODES
    value: "storage-0,storage-1"
  - name: DEFAULT_DATA_STORAGE_CLASS
    value: "your-rwx-storage-class"
  - name: DEFAULT_DB_STORAGE_CLASS
    value: "your-rwo-storage-class"
  - name: DEFAULT_REDIS_STORAGE_CLASS
    value: "your-rwo-storage-class"
```

## Getting Started

### Prerequisites
- go version v1.24.0+
- docker version 17.03+.
- kubectl version v1.11.3+.
- Access to a Kubernetes v1.11.3+ cluster.

### To Deploy on the cluster

**Quick install (released bundle, pinned to a version):**

```sh
kubectl apply -f https://github.com/yalim-cloud/dhis2-operator/releases/latest/download/install.yaml
```

Each [release](https://github.com/yalim-cloud/dhis2-operator/releases) attaches an
`install.yaml` whose image is pinned to that release's tag. Replace `latest/download`
with `download/<tag>` to install a specific version. The `dist/install.yaml` committed
in the repo tracks `:latest` and is meant for development.

**Or build and push your own image:**

```sh
make docker-build docker-push IMG=<some-registry>/dhis2-operator:tag
```

Release images are built from this repository by GitHub Actions and published to
`ghcr.io/yalim-cloud/dhis2-operator` (multi-arch amd64/arm64), tagged with the release
version (for example `v0.1.0`) and `latest`. Deploy one with
`make deploy IMG=ghcr.io/yalim-cloud/dhis2-operator:<version>`, or build your own.

**Install the CRDs into the cluster:**

```sh
make install
```

**Deploy the Manager to the cluster with the image specified by `IMG`:**

```sh
make deploy IMG=<some-registry>/dhis2-operator:tag
```

> **NOTE**: If you encounter RBAC errors, you may need to grant yourself cluster-admin
privileges or be logged in as admin.

**Create instances of your solution**
You can apply the samples (examples) from the config/sample:

```sh
kubectl apply -k config/samples/
```

>**NOTE**: Ensure that the samples has default values to test it out.

### To Uninstall
**Delete the instances (CRs) from the cluster:**

```sh
kubectl delete -k config/samples/
```

**Delete the APIs(CRDs) from the cluster:**

```sh
make uninstall
```

**UnDeploy the controller from the cluster:**

```sh
make undeploy
```

### Optional: schema dumps (fast init)

By default the operator runs without any extra volume, and new instances run the
standard Flyway migrations on first start. To let new instances load a
pre-generated schema dump instead (about a minute, up to 2 to 3 minutes on DHIS2 2.43, instead of about 20 minutes):

1. Set an RWX storage class in `config/schema-dumps/pvc.yaml` and apply it with
   `kubectl apply -f config/schema-dumps/pvc.yaml`.
2. Uncomment the `components: - ../schema-dumps` lines in `config/default/kustomization.yaml`
   and redeploy.
3. Capture a dump with `scripts/capture-schema-dump.sh`.

## RBAC Configuration

The dhis2-operator requires specific RBAC permissions to function properly. When making changes to RBAC configurations, always apply them using kustomize to ensure proper naming:

```sh
kubectl apply -k config/default
```

This ensures that the `namePrefix: dhis2-operator-` defined in `config/default/kustomization.yaml` is properly applied to all resources, including ClusterRoles and ClusterRoleBindings.

## Project Distribution

Following the options to release and provide this solution to the users.

### By providing a bundle with all YAML files

1. Build the installer for the image built and published in the registry:

```sh
make build-installer IMG=<some-registry>/dhis2-operator:tag
```

**NOTE:** The makefile target mentioned above generates an 'install.yaml'
file in the dist directory. This file contains all the resources built
with Kustomize, which are necessary to install this project without its
dependencies.

2. Using the installer

Users can just run 'kubectl apply -f <URL for YAML BUNDLE>' to install
the project, i.e.:

```sh
kubectl apply -f https://raw.githubusercontent.com/yalim-cloud/dhis2-operator/<tag or branch>/dist/install.yaml
```

### By providing a Helm Chart

1. Build the chart using the optional helm plugin

```sh
kubebuilder edit --plugins=helm/v1-alpha
```

2. See that a chart was generated under 'dist/chart', and users
can obtain this solution from there.

**NOTE:** If you change the project, you need to update the Helm Chart
using the same command above to sync the latest changes. Furthermore,
if you create webhooks, you need to use the above command with
the '--force' flag and manually ensure that any custom configuration
previously added to 'dist/chart/values.yaml' or 'dist/chart/manager/manager.yaml'
is manually re-applied afterwards.

## Managed hosting

Don't want to run Kubernetes yourself? [yalim.cloud](https://yalim.cloud) runs DHIS2
on this operator as a managed service, with backups, monitoring, upgrades and
support included.

## Contributing

Contributions are welcome! Please read [CONTRIBUTING.md](CONTRIBUTING.md) for
the DCO sign-off requirement, development workflow, and code conventions.
Participation is governed by our [Code of Conduct](CODE_OF_CONDUCT.md).

**NOTE:** Run `make help` for more information on all potential `make` targets

More information can be found via the [Kubebuilder Documentation](https://book.kubebuilder.io/introduction.html)

## License

Copyright 2025-2026 YaLIM LLC (Virginia, USA). Created by Romain-Rolland Tohouri.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License. See [LICENSE](LICENSE) and [NOTICE](NOTICE)
for the full text.