// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EDIT THIS FILE!  THIS IS SCAFFOLDING FOR YOU TO OWN!
// NOTE: json tags are required.  Any new fields you add must have json tags for the fields to be serialized.

// DHIS2InstanceSpec defines the desired state of DHIS2Instance
type DHIS2InstanceSpec struct {
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	InstanceName string `json:"instanceName"`

	// CustomDomain is an optional fully-qualified domain name for this instance.
	// It may be empty (the instance then uses the default domain). When set, it
	// must be a valid public domain (at least one dot and an alphabetic TLD),
	// otherwise Let's Encrypt cannot issue a certificate for it and the
	// resulting Certificate stays NotReady (CertManagerCertNotReady alert).
	// Bare labels (e.g. "myinstance") and non-public TLDs (e.g. "myhost.dhis2")
	// are rejected. The pattern therefore matches either an empty string or a
	// valid FQDN. (Whether the domain resolves in DNS is verified by
	// cert-manager/ACME at issuance time, not by this structural pattern.)
	// +optional
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^(([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z]{2,})?$`
	CustomDomain string `json:"customDomain,omitempty"`

	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	DHIS2Version string `json:"dhis2Version"`

	// +kubebuilder:validation:Required
	DB DB `json:"db"`

	// PostgreSQLVersion specifies the PostGIS/PostgreSQL Docker image version.
	// Example: "14-3.5-alpine", "16-3.5-alpine", "17-3.6-alpine"
	// Default: "14-3.5-alpine" (hardened image, 0 critical CVEs as of 2026-07-24)
	// IMPORTANT: Changing this on an existing instance will NOT trigger automatic migration.
	// Manual pg_upgrade is required for major version changes (e.g., 14 -> 17).
	// Only change this during planned maintenance windows.
	// +optional
	PostgreSQLVersion string `json:"postgresqlVersion,omitempty"`

	// +optional
	Env []Env `json:"env,omitempty"`

	// Timezone sets the server timezone for this instance as an IANA zone name
	// (e.g. "Europe/Berlin", "America/New_York"). When set, the operator injects
	// TZ and -Duser.timezone into the DHIS2 container, TZ into the PostgreSQL
	// container, and timezone/log_timezone into the generated postgresql.conf.
	// When empty (the default for every existing instance) nothing is injected
	// and the components keep their built-in UTC default. Changing this value
	// rolls the DHIS2 and PostgreSQL pods; stored data is never rewritten.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[A-Za-z][A-Za-z0-9+_-]*(/[A-Za-z0-9+_-]+)*$`
	Timezone string `json:"timezone,omitempty"`

	// +optional
	Resources Resources `json:"resources,omitempty"`

	// +kubebuilder:validation:Required
	DataVolume DataVolume `json:"dataVolume"`

	// +kubebuilder:validation:Required
	DBVolume DataVolume `json:"dbVolume"`

	// +optional
	RedisVolume *DataVolume `json:"redisVolume,omitempty"`

	// +optional
	ResourceLimits *ResourceLimitsSpec `json:"resourceLimits,omitempty"`

	// ResourceRequestRatios configures auto-calculation of resource requests from limits.
	// When requests are not explicitly set, they are computed as ratio * limit.
	// Default: CPU 50%, Memory 75%.
	// +optional
	ResourceRequestRatios *RequestRatioConfig `json:"resourceRequestRatios,omitempty"`

	// +optional
	PostgresConfig *PostgresConfig `json:"postgresConfig,omitempty"`

	// +optional
	ClickHouseConfig *ClickHouseConfig `json:"clickHouseConfig,omitempty"`

	// Replicas is the number of DHIS2 application pod replicas.
	// Requires a ReadWriteMany (RWX) storage class for the data volume
	// when replicas > 1.
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +optional
	Replicas *int32 `json:"replicas,omitempty"`

	// MaintenanceMode enables maintenance mode for this instance.
	// When enabled, the custom domain is redirected to a maintenance page
	// while the default domain (DEFAULT_DOMAIN) remains accessible for admin tasks.
	// +kubebuilder:default=false
	// +optional
	MaintenanceMode bool `json:"maintenanceMode,omitempty"`

	// Stopped indicates whether the instance is stopped.
	// When enabled, all components (DHIS2, PostgreSQL, Redis) are scaled to 0 replicas.
	// The instance retains all data and configuration but consumes no compute resources.
	// Use this to temporarily pause an instance while preserving its state.
	// +kubebuilder:default=false
	// +optional
	Stopped bool `json:"stopped,omitempty"`

	// IngressConfig defines ingress timeout and body size settings.
	// Useful for instances with long-running analytics queries or large file transfers.
	// +optional
	IngressConfig *IngressConfig `json:"ingressConfig,omitempty"`

	// SchedulingConfig defines pod scheduling constraints including node affinity.
	// Use this to ensure pods are scheduled on specific nodes (e.g., same datacenter as network storage).
	// +optional
	SchedulingConfig *SchedulingConfig `json:"schedulingConfig,omitempty"`
}

// DB defines the database connection parameters
type DB struct {
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Hostname string `json:"hostname"`

	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Username string `json:"username"`

	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Database string `json:"database"`
}

// Env defines an environment variable
type Env struct {
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Value string `json:"value"`
}

// Resources defines the resource limits for the DHIS2 instance
type Resources struct {
	// +optional
	Requests CPUAndMem `json:"requests,omitempty"`

	// +optional
	Limits CPUAndMem `json:"limits,omitempty"`
}

// DataVolume defines the data volume for the DHIS2 instance
type DataVolume struct {
	// +kubebuilder:validation:Required
	// +kubebuilder_validation:MinLength=1
	StorageClass string `json:"storageClass"`

	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Size string `json:"size"`
}

// DHIS2InstanceStatus defines the observed state of DHIS2Instance.
type DHIS2InstanceStatus struct {
	// INSERT ADDITIONAL STATUS FIELD - define observed state of cluster
	// Important: Run "make" to regenerate code after modifying this file

	// For Kubernetes API conventions, see:
	// https://github.com/kubernetes/community/blob/master/contributors/devel/sig-architecture/api-conventions.md#typical-status-properties

	// conditions represent the current state of the DHIS2Instance resource.
	// Each condition has a unique type and reflects the status of a specific aspect of the resource.
	//
	// Standard condition types include:
	// - "Available": the resource is fully functional
	// - "Progressing": the resource is being created or updated
	// - "Degraded": the resource failed to reach or maintain its desired state
	//
	// The status of each condition is one of True, False, or Unknown.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status

// DHIS2Instance is the Schema for the dhis2instances API
type DHIS2Instance struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty,omitzero"`

	// spec defines the desired state of DHIS2Instance
	// +required
	Spec DHIS2InstanceSpec `json:"spec"`

	// status defines the observed state of DHIS2Instance
	// +optional
	Status DHIS2InstanceStatus `json:"status,omitempty,omitzero"`
}

// +kubebuilder:object:root=true

// DHIS2InstanceList contains a list of DHIS2Instance
type DHIS2InstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DHIS2Instance `json:"items"`
}

func init() {
	SchemeBuilder.Register(&DHIS2Instance{}, &DHIS2InstanceList{})
}

// ResourceLimitsSpec defines resource limits for all components
type ResourceLimitsSpec struct {
	// +optional
	DHIS2 *ComponentResourceLimits `json:"dhis2,omitempty"`

	// +optional
	PostgreSQL *ComponentResourceLimits `json:"postgresql,omitempty"`

	// +optional
	Redis *ComponentResourceLimits `json:"redis,omitempty"`
}

// PostgresConfig defines PostgreSQL server configuration parameters for performance tuning
// These settings are applied via postgresql.conf
type PostgresConfig struct {
	// JIT compilation setting. Should be set to 'off' for PostgreSQL 12+ with DHIS2
	// as it causes significant slowdown on Program Indicator queries.
	// +kubebuilder:default="off"
	// +optional
	JIT string `json:"jit,omitempty"`

	// Maximum number of connections PostgreSQL will allow.
	// +kubebuilder:default=200
	// +optional
	MaxConnections int `json:"maxConnections,omitempty"`

	// Memory allocated for PostgreSQL caching (kernel shared memory).
	// Should be around 40% of total memory dedicated for PostgreSQL.
	// Example: "3GB"
	// +optional
	SharedBuffers string `json:"sharedBuffers,omitempty"`

	// Memory used for internal sort and hash operations (per connection, per query).
	// Essential for DHIS2 aggregation performance.
	// Example: "24MB"
	// +optional
	WorkMem string `json:"workMem,omitempty"`

	// Memory for maintenance operations (creating indexes, vacuum, foreign keys).
	// Increasing may improve analytics generation performance.
	// Example: "1GB"
	// +optional
	MaintenanceWorkMem string `json:"maintenanceWorkMem,omitempty"`

	// Maximum temporary buffers per database session for temporary tables.
	// Example: "16MB"
	// +optional
	TempBuffers string `json:"tempBuffers,omitempty"`

	// Estimate of memory available for disk caching by OS.
	// Should be inclusive of shared_buffers setting.
	// Example: "8GB"
	// +optional
	EffectiveCacheSize string `json:"effectiveCacheSize,omitempty"`

	// Memory used for buffering during WAL write process.
	// +kubebuilder:default="0.8"
	// +optional
	CheckpointCompletionTarget string `json:"checkpointCompletionTarget,omitempty"`

	// Whether transaction commits wait for WAL records to be written.
	// Setting to 'off' improves performance for write-heavy systems.
	// +kubebuilder:default="off"
	// +optional
	SynchronousCommit string `json:"synchronousCommit,omitempty"`

	// Delay between WAL write operations.
	// High value improves performance on write-heavy systems.
	// Example: "10s"
	// +optional
	WalWriterDelay string `json:"walWriterDelay,omitempty"`

	// Maximum size WAL can reach during automatic checkpoints.
	// Larger values help with write-intensive workloads like analytics.
	// Example: "4GB"
	// +optional
	MaxWalSize string `json:"maxWalSize,omitempty"`

	// Minimum size of WAL to recycle rather than delete.
	// Should be set to prevent frequent WAL file creation.
	// Example: "1GB"
	// +optional
	MinWalSize string `json:"minWalSize,omitempty"`

	// Maximum time between automatic WAL checkpoints.
	// Longer intervals reduce I/O but increase recovery time.
	// Example: "15min"
	// +optional
	CheckpointTimeout string `json:"checkpointTimeout,omitempty"`

	// Amount of shared memory for WAL buffering.
	// Auto-tuned by PostgreSQL if set to -1.
	// Example: "32MB"
	// +optional
	WalBuffers string `json:"walBuffers,omitempty"`

	// Cost estimate for non-sequential disk page fetch (SSD optimization).
	// Low value (1.1) for SSDs, default 4.0 for traditional disks.
	// +kubebuilder:default="1.1"
	// +optional
	RandomPageCost string `json:"randomPageCost,omitempty"`

	// Average number of object locks per transaction.
	// Increased to 256 to support analytics workloads that create many temp tables/indexes.
	// +kubebuilder:default=256
	// +optional
	MaxLocksPerTransaction int `json:"maxLocksPerTransaction,omitempty"`

	// Bytes reserved to track currently executing command per session.
	// +kubebuilder:default=8192
	// +optional
	TrackActivityQuerySize int `json:"trackActivityQuerySize,omitempty"`

	// Maximum time (in milliseconds) that a query can run before being cancelled.
	// Set to 0 to disable (no timeout). This is important for long-running analytics.
	// Example: "1800000" for 30 minutes, "0" for no timeout
	// +kubebuilder:default="0"
	// +optional
	StatementTimeout string `json:"statementTimeout,omitempty"`

	// Maximum time (in milliseconds) to wait for a lock before giving up.
	// Set to 0 to disable (wait indefinitely).
	// Example: "60000" for 1 minute, "0" for no timeout
	// +kubebuilder:default="0"
	// +optional
	LockTimeout string `json:"lockTimeout,omitempty"`

	// Maximum time (in milliseconds) that an idle transaction can remain open.
	// Set to 0 to disable. Helps prevent connection pool exhaustion.
	// Example: "300000" for 5 minutes
	// +kubebuilder:default="0"
	// +optional
	IdleInTransactionSessionTimeout string `json:"idleInTransactionSessionTimeout,omitempty"`

	// Maximum number of parallel workers for maintenance operations (CREATE INDEX, VACUUM).
	// Lower value prevents analytics from overwhelming the stats collector.
	// +kubebuilder:default=1
	// +optional
	MaxParallelMaintenanceWorkers int `json:"maxParallelMaintenanceWorkers,omitempty"`

	// Maximum number of parallel workers per query gather operation.
	// Lower value reduces parallel query overhead during analytics.
	// +kubebuilder:default=1
	// +optional
	MaxParallelWorkersPerGather int `json:"maxParallelWorkersPerGather,omitempty"`

	// Maximum number of total parallel workers available.
	// +kubebuilder:default=2
	// +optional
	MaxParallelWorkers int `json:"maxParallelWorkers,omitempty"`
}

// ComponentResourceLimits defines resource limits for a single component
type ComponentResourceLimits struct {
	// +optional
	Requests *CPUAndMem `json:"requests,omitempty"`

	// +optional
	Limits *CPUAndMem `json:"limits,omitempty"`

	// +optional
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?)([eEinumkKMGTP]*[-+]?[0-9]*)$`
	Storage string `json:"storage,omitempty"`

	// +optional
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?)([eEinumkKMGTP]*[-+]?[0-9]*)$`
	SharedMemory string `json:"sharedMemory,omitempty"`
}

// CPUAndMem defines CPU and memory resources
type CPUAndMem struct {
	// +optional
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?)([eEinumkKMGTP]*[-+]?[0-9]*)$`
	CPU string `json:"cpu,omitempty"`

	// +optional
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?)([eEinumkKMGTP]*[-+]?[0-9]*)$`
	Memory string `json:"memory,omitempty"`
}

// IngressConfig defines ingress timeout and body size settings for long-running analytics queries
type IngressConfig struct {
	// ProxyConnectTimeout is the timeout in seconds for establishing a connection to the upstream server.
	// Default: 1800 (30 minutes). For long analytics queries, consider 7200 (2 hours).
	// +kubebuilder:default=1800
	// +kubebuilder:validation:Minimum=1
	// +optional
	ProxyConnectTimeout int `json:"proxyConnectTimeout,omitempty"`

	// ProxySendTimeout is the timeout in seconds for transmitting a request to the upstream server.
	// Default: 1800 (30 minutes). For large data exports, consider 7200 (2 hours).
	// +kubebuilder:default=1800
	// +kubebuilder:validation:Minimum=1
	// +optional
	ProxySendTimeout int `json:"proxySendTimeout,omitempty"`

	// ProxyReadTimeout is the timeout in seconds for reading a response from the upstream server.
	// Default: 1800 (30 minutes). For long-running analytics, consider 7200 (2 hours).
	// +kubebuilder:default=1800
	// +kubebuilder:validation:Minimum=1
	// +optional
	ProxyReadTimeout int `json:"proxyReadTimeout,omitempty"`

	// ProxyBodySize is the maximum allowed size of the client request body.
	// Example: "1g" for 1GB, "500m" for 500MB. Default: "1g".
	// +kubebuilder:default="1g"
	// +optional
	ProxyBodySize string `json:"proxyBodySize,omitempty"`
}

// SchedulingConfig defines pod scheduling constraints for DHIS2 instance components
type SchedulingConfig struct {
	// NodeSelector is a map of key-value pairs that must match node labels.
	// Simple node selection - pods will only be scheduled on nodes with all specified labels.
	// Example: {"topology.kubernetes.io/zone": "zone-a"}
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// AllowedNodes is a list of node hostnames where pods can be scheduled.
	// This creates a requiredDuringSchedulingIgnoredDuringExecution node affinity.
	// Example: ["worker-0", "worker-1", "worker-2"]
	// +optional
	AllowedNodes []string `json:"allowedNodes,omitempty"`

	// ExcludedNodes is a list of node hostnames where pods should NOT be scheduled.
	// Useful for excluding nodes with high latency or limited connectivity.
	// Example: ["edge-node-0", "edge-node-1"]
	// +optional
	ExcludedNodes []string `json:"excludedNodes,omitempty"`

	// PreferredNodes is a list of node hostnames where pods should preferably be scheduled.
	// This creates a preferredDuringSchedulingIgnoredDuringExecution node affinity.
	// Example: ["storage-0", "storage-1"]
	// +optional
	PreferredNodes []string `json:"preferredNodes,omitempty"`

	// PreferredWeight is the weight for preferred node scheduling (1-100).
	// Higher values make the scheduler prefer these nodes more strongly.
	// +kubebuilder:default=50
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +optional
	PreferredWeight int32 `json:"preferredWeight,omitempty"`

	// ApplyToPostgreSQL determines if scheduling constraints also apply to PostgreSQL pods.
	// Default: true - ensures database is co-located with DHIS2 for optimal performance.
	// +kubebuilder:default=true
	// +optional
	ApplyToPostgreSQL *bool `json:"applyToPostgreSQL,omitempty"`

	// ApplyToRedis determines if scheduling constraints also apply to Redis pods.
	// Default: true - ensures Redis is co-located with DHIS2 for optimal performance.
	// +kubebuilder:default=true
	// +optional
	ApplyToRedis *bool `json:"applyToRedis,omitempty"`

	// DisableColocation turns off the default same-datacenter co-location of all
	// instance components (DHIS2, PostgreSQL, Redis). When enabled (default), the
	// operator injects a required pod affinity on topology.kubernetes.io/zone so
	// every component of the instance schedules in the same datacenter, avoiding
	// cross-datacenter latency. Instances with explicit placement (allowedNodes,
	// preferredNodes or nodeSelector) are never co-location-constrained.
	// +kubebuilder:default=false
	// +optional
	DisableColocation bool `json:"disableColocation,omitempty"`
}

// RequestRatioConfig defines the ratio used to calculate resource requests from limits.
// When requests are not explicitly set on a component, they are auto-calculated
// as ratio * limit. This ensures the Kubernetes scheduler has accurate data for placement.
type RequestRatioConfig struct {
	// CPURatio is the fraction of CPU limit to use as request (0.0-1.0, default: 0.50).
	// CPU is compressible, so a lower ratio avoids wasting allocatable capacity.
	// Example: "0.50" for 50%
	// +optional
	// +kubebuilder:validation:Pattern=`^(0(\.\d+)?|1(\.0+)?)$`
	CPURatio string `json:"cpuRatio,omitempty"`

	// MemoryRatio is the fraction of memory limit to use as request (0.0-1.0, default: 0.75).
	// Memory is incompressible, so a higher ratio ensures accurate scheduler placement.
	// Example: "0.75" for 75%
	// +optional
	// +kubebuilder:validation:Pattern=`^(0(\.\d+)?|1(\.0+)?)$`
	MemoryRatio string `json:"memoryRatio,omitempty"`
}

// ClickHouseConfig defines ClickHouse analytics database configuration (optional)
// When enabled, DHIS2 will use ClickHouse for analytics queries instead of PostgreSQL
type ClickHouseConfig struct {
	// Enabled indicates whether ClickHouse analytics is enabled
	// +kubebuilder:default=false
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// Hostname is the ClickHouse server hostname
	// Example: "clickhouse.analytics.svc.cluster.local"
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`
	// +optional
	Hostname string `json:"hostname,omitempty"`

	// Port is the ClickHouse HTTP port (default: 8123)
	// +kubebuilder:default=8123
	// +optional
	Port int `json:"port,omitempty"`

	// Database is the ClickHouse database name for analytics
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`
	// +optional
	Database string `json:"database,omitempty"`

	// Username is the ClickHouse username
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`
	// +optional
	Username string `json:"username,omitempty"`

	// SecretName is the name of the Kubernetes secret containing the ClickHouse password
	// The secret should have a key named "password"
	// +optional
	SecretName string `json:"secretName,omitempty"`
}
