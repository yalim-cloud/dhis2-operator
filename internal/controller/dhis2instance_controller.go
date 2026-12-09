// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // embedded IANA zone db so LoadLocation works on distroless nodes

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
	"github.com/yalim-cloud/dhis2-operator/internal/utils"
)

// defaultExcludedNodes lists nodes that should never host critical DHIS2
// workloads (e.g. nodes with limited power backup or lower SLA guarantees).
// Configured via the EXCLUDED_NODES environment variable (comma-separated
// hostnames); empty by default so the operator is cluster-agnostic.
var defaultExcludedNodes = nodesFromEnv("EXCLUDED_NODES")

// defaultPreferredStorageNodes lists the cluster's database/storage-tier
// nodes. PostgreSQL pods are biased toward these nodes (soft constraint,
// weight 80) so they co-locate with their storage volume target, minimising
// cross-node network storage traffic. Configured via the
// PREFERRED_STORAGE_NODES environment variable (comma-separated hostnames);
// empty by default. If the storage tier is unavailable, scheduling falls
// back to any non-excluded node.
var defaultPreferredStorageNodes = nodesFromEnv("PREFERRED_STORAGE_NODES")

// nodesFromEnv parses a comma-separated node list from an environment
// variable, trimming whitespace and dropping empty entries.
func nodesFromEnv(key string) []string {
	var nodes []string
	for _, n := range strings.Split(os.Getenv(key), ",") {
		if n = strings.TrimSpace(n); n != "" {
			nodes = append(nodes, n)
		}
	}
	return nodes
}

// Default storage classes used when a DHIS2Instance does not specify one.
// Empty by default so the operator is storage-backend agnostic: PVCs then
// resolve to the cluster's default storage class. Set these environment
// variables (or storageClass per volume in the CR) to match your storage
// backend. The DHIS2 data volume needs a ReadWriteMany (RWX) class for
// multi-replica deployments and concurrent backup access.
var (
	defaultDataStorageClass  = storageClassFromEnv("DEFAULT_DATA_STORAGE_CLASS", "")
	defaultDBStorageClass    = storageClassFromEnv("DEFAULT_DB_STORAGE_CLASS", "")
	defaultRedisStorageClass = storageClassFromEnv("DEFAULT_REDIS_STORAGE_CLASS", "")
)

// storageClassFromEnv reads a storage class name from an environment
// variable, falling back to the provided default when unset or blank.
func storageClassFromEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// storageClassNamePtr returns a pointer suitable for PVC StorageClassName.
// An empty name yields nil, which lets Kubernetes apply the cluster's
// default storage class (an explicit "" would disable provisioning).
func storageClassNamePtr(name string) *string {
	if name == "" {
		return nil
	}
	return &name
}

// DHIS2InstanceReconciler reconciles a DHIS2Instance object
type DHIS2InstanceReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	// DHIS2Probe performs the HTTP readiness probe against a DHIS2 instance
	// service URL and returns the HTTP status code. Overridable in tests;
	// defaults to defaultDHIS2Probe when nil.
	DHIS2Probe func(url string) (int, error)
}

// +kubebuilder:rbac:groups=dhis2.yalim.cloud,resources=dhis2instances,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=dhis2.yalim.cloud,resources=dhis2instances/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=dhis2.yalim.cloud,resources=dhis2instances/finalizers,verbs=update
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps,resources=statefulsets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=core,resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=core,resources=services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=core,resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=core,resources=configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=networking.k8s.io,resources=ingresses,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=storage.k8s.io,resources=storageclasses,verbs=get;list;watch

// generateRandomPassword generates a secure random password of specified length
func generateRandomPassword(length int) (string, error) {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#$%^&*()_+-=[]{}|;:,.<>?"

	if length < 4 {
		return "", fmt.Errorf("password length must be at least 4 characters")
	}

	// Create a slice to hold the password characters
	password := make([]byte, length)

	// Generate at least one character from each required type
	// At least one uppercase letter (indices 26-51 in charset)
	idx, err := rand.Int(rand.Reader, big.NewInt(26))
	if err != nil {
		return "", err
	}
	password[0] = charset[idx.Int64()+26]

	// At least one lowercase letter (indices 0-25 in charset)
	idx, err = rand.Int(rand.Reader, big.NewInt(26))
	if err != nil {
		return "", err
	}
	password[1] = charset[idx.Int64()]

	// At least one digit (indices 52-61 in charset)
	idx, err = rand.Int(rand.Reader, big.NewInt(10))
	if err != nil {
		return "", err
	}
	password[2] = charset[idx.Int64()+52]

	// At least one special character (indices 62-87 in charset; 26 specials)
	idx, err = rand.Int(rand.Reader, big.NewInt(26))
	if err != nil {
		return "", err
	}
	password[3] = charset[idx.Int64()+62]

	// Fill the rest with random characters from the full charset
	for i := 4; i < length; i++ {
		idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(charset))))
		if err != nil {
			return "", err
		}
		password[i] = charset[idx.Int64()]
	}

	// Shuffle the password to avoid predictable patterns
	for i := range password {
		j, err := rand.Int(rand.Reader, big.NewInt(int64(len(password))))
		if err != nil {
			return "", err
		}
		password[i], password[j.Int64()] = password[j.Int64()], password[i]
	}

	return string(password), nil
}

func (r *DHIS2InstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	dhis2Instance := &dhis2v1alpha1.DHIS2Instance{}
	err := r.Get(ctx, req.NamespacedName, dhis2Instance)
	if err != nil {
		if errors.IsNotFound(err) {
			log.Info("DHIS2Instance resource not found. Ignoring since object must be deleted")
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get DHIS2Instance")
		return ctrl.Result{}, err
	}

	if err := r.reconcilePostgreSQL(ctx, dhis2Instance); err != nil {
		return ctrl.Result{}, err
	}

	if err := r.reconcileRedis(ctx, dhis2Instance); err != nil {
		return ctrl.Result{}, err
	}

	if err := r.reconcileDHIS2(ctx, dhis2Instance); err != nil {
		return ctrl.Result{}, err
	}

	if err := r.reconcileIngress(ctx, dhis2Instance); err != nil {
		return ctrl.Result{}, err
	}

	// Publish readiness conditions (DatabaseReady, DHIS2Ready, Ready) so that
	// external orchestrators (e.g. a metadata package installer)
	// can detect when the instance is safe to configure via the DHIS2 API.
	return r.reconcileStatusConditions(ctx, dhis2Instance)
}

func (r *DHIS2InstanceReconciler) reconcileIngress(ctx context.Context, dhis2Instance *dhis2v1alpha1.DHIS2Instance) error {
	log := logf.FromContext(ctx)

	// Add debug logs here
	log.Info("Reconciling Ingress", "InstanceName", dhis2Instance.Spec.InstanceName, "CustomDomain", dhis2Instance.Spec.CustomDomain)

	// Use a shared ingress name for all instances in the namespace
	sharedIngressName := "dhis2-shared-ingress"

	// Clean up any old individual ingress resources
	oldIngressName := dhis2Instance.Name + "-ingress"
	oldIngress := &networkingv1.Ingress{}
	err := r.Get(ctx, types.NamespacedName{Name: oldIngressName, Namespace: dhis2Instance.Namespace}, oldIngress)
	if err == nil {
		// Old ingress exists, delete it
		log.Info("Deleting old individual ingress", "name", oldIngressName)
		if err := r.Delete(ctx, oldIngress); err != nil {
			log.Error(err, "Failed to delete old individual ingress", "name", oldIngressName)
		}
	} else if !errors.IsNotFound(err) {
		// Some other error occurred
		log.Error(err, "Failed to check for old individual ingress", "name", oldIngressName)
	}

	// Clean up a legacy shared ingress if one is configured. Operators
	// migrating from an older shared-ingress name set
	// LEGACY_SHARED_INGRESS_NAME so the stale object is removed once the
	// new shared ingress owns the hosts. Empty (default) skips this.
	oldSharedIngressName := os.Getenv("LEGACY_SHARED_INGRESS_NAME")
	if oldSharedIngressName != "" && sharedIngressName != oldSharedIngressName {
		oldSharedIngress := &networkingv1.Ingress{}
		err = r.Get(ctx, types.NamespacedName{Name: oldSharedIngressName, Namespace: dhis2Instance.Namespace}, oldSharedIngress)
		if err == nil {
			// Old shared ingress exists, delete it
			log.Info("Deleting old shared ingress", "name", oldSharedIngressName)
			if err := r.Delete(ctx, oldSharedIngress); err != nil {
				log.Error(err, "Failed to delete old shared ingress", "name", oldSharedIngressName)
			}
		} else if !errors.IsNotFound(err) {
			// Some other error occurred
			log.Error(err, "Failed to check for old shared ingress", "name", oldSharedIngressName)
		}
	}

	// Get all DHIS2 instances in the namespace to build complete ingress rules
	dhis2InstanceList := &dhis2v1alpha1.DHIS2InstanceList{}
	if err := r.List(ctx, dhis2InstanceList, client.InNamespace(dhis2Instance.Namespace)); err != nil {
		log.Error(err, "failed to list DHIS2Instances for ingress reconciliation")
		return err
	}

	// Build rules for all instances
	ingressClassName := "nginx"
	pathType := networkingv1.PathTypePrefix
	var allRules []networkingv1.IngressRule

	// Track all hosts to ensure uniqueness
	allHosts := make(map[string]bool)

	defaultDomain := os.Getenv("DEFAULT_DOMAIN")
	if defaultDomain == "" {
		defaultDomain = "yalim.cloud" // fallback to default
	}

	// Cluster-wide host ownership map: the nginx admission webhook rejects
	// duplicate host+path across ALL namespaces, but the in-namespace dedupe
	// below cannot see other namespaces. Skip hosts already claimed by an
	// instance elsewhere (duplicate instanceName) instead of failing forever.
	hostOwners, err := r.clusterHostOwners(ctx, defaultDomain)
	if err != nil {
		log.Error(err, "failed to build cluster-wide host ownership map; continuing without cross-namespace collision guard")
		hostOwners = nil
	}

	for _, instance := range dhis2InstanceList.Items {
		// Skip instances that are being deleted
		if instance.DeletionTimestamp != nil {
			continue
		}

		// Construct hostnames for this instance
		instanceHosts := []string{instance.Spec.InstanceName + "." + defaultDomain}
		if instance.Spec.CustomDomain != "" {
			// Guard: only emit a host + TLS entry for a structurally valid FQDN.
			// An invalid customDomain (bare label or non-public TLD) makes
			// cert-manager create a Certificate that can never become Ready and
			// raises CertManagerCertNotReady. Skip it so one bad value cannot
			// break certificate issuance for the whole namespace's shared ingress.
			if utils.IsValidCustomDomain(instance.Spec.CustomDomain) {
				instanceHosts = append(instanceHosts, instance.Spec.CustomDomain)
			} else {
				log.Info("Skipping invalid customDomain; it is not a valid public FQDN, so no ingress host/TLS entry will be created",
					"instance", instance.Name,
					"customDomain", instance.Spec.CustomDomain)
			}
		}

		// Add rules for this instance
		instanceKey := instance.Namespace + "/" + instance.Name
		for _, host := range instanceHosts {
			// Skip if we've already added this host
			if allHosts[host] {
				continue
			}
			// Skip hosts owned by an instance in another namespace: the nginx
			// admission webhook would reject the whole shared ingress otherwise.
			if owner, taken := hostOwners[host]; taken && owner != instanceKey {
				log.Info("Skipping ingress host owned by another instance (duplicate instanceName); rename spec.instanceName to resolve",
					"host", host, "instance", instanceKey, "owner", owner)
				continue
			}
			allHosts[host] = true

			// Determine the backend service based on maintenance mode
			// If maintenance mode is enabled and this is a custom domain, route to maintenance service
			backendServiceName := instance.Name
			backendServicePort := int32(8080)

			if instance.Spec.MaintenanceMode && instance.Spec.CustomDomain != "" && host == instance.Spec.CustomDomain {
				// Route custom domain to maintenance service when maintenance mode is enabled
				backendServiceName = instance.Name + "-maintenance"
				log.Info("Maintenance mode enabled, routing custom domain to maintenance service",
					"instance", instance.Name,
					"customDomain", host,
					"maintenanceService", backendServiceName)
			}

			allRules = append(allRules, networkingv1.IngressRule{
				Host: host,
				IngressRuleValue: networkingv1.IngressRuleValue{
					HTTP: &networkingv1.HTTPIngressRuleValue{
						Paths: []networkingv1.HTTPIngressPath{
							{
								Path:     "/",
								PathType: &pathType,
								Backend: networkingv1.IngressBackend{
									Service: &networkingv1.IngressServiceBackend{
										Name: backendServiceName,
										Port: networkingv1.ServiceBackendPort{
											Number: backendServicePort,
										},
									},
								},
							},
						},
					},
				},
			})
		}
	}

	// Create or update the shared ingress
	// Configured for large DHIS2 databases with long-running analytics queries and large file downloads
	// Timeouts and body size are configurable per instance via IngressConfig

	// Get timeout and body size values from IngressConfig or use defaults
	proxyConnectTimeout := "1800" // Default: 30 minutes
	proxySendTimeout := "1800"
	proxyReadTimeout := "1800"
	proxyBodySize := "1g" // Default: 1GB

	if dhis2Instance.Spec.IngressConfig != nil {
		if dhis2Instance.Spec.IngressConfig.ProxyConnectTimeout > 0 {
			proxyConnectTimeout = fmt.Sprintf("%d", dhis2Instance.Spec.IngressConfig.ProxyConnectTimeout)
		}
		if dhis2Instance.Spec.IngressConfig.ProxySendTimeout > 0 {
			proxySendTimeout = fmt.Sprintf("%d", dhis2Instance.Spec.IngressConfig.ProxySendTimeout)
		}
		if dhis2Instance.Spec.IngressConfig.ProxyReadTimeout > 0 {
			proxyReadTimeout = fmt.Sprintf("%d", dhis2Instance.Spec.IngressConfig.ProxyReadTimeout)
		}
		if dhis2Instance.Spec.IngressConfig.ProxyBodySize != "" {
			proxyBodySize = dhis2Instance.Spec.IngressConfig.ProxyBodySize
		}
	}

	sharedIngress := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			Name:      sharedIngressName,
			Namespace: dhis2Instance.Namespace,
			Annotations: map[string]string{
				"cert-manager.io/cluster-issuer":                             "letsencrypt-prod",
				"nginx.ingress.kubernetes.io/proxy-connect-timeout":          proxyConnectTimeout,
				"nginx.ingress.kubernetes.io/proxy-send-timeout":             proxySendTimeout,
				"nginx.ingress.kubernetes.io/proxy-read-timeout":             proxyReadTimeout,
				"nginx.ingress.kubernetes.io/proxy-body-size":                proxyBodySize,
				"nginx.ingress.kubernetes.io/proxy-buffer-size":              "256k", // Larger buffer for big responses
				"nginx.ingress.kubernetes.io/proxy-buffers-number":           "8",    // More buffers for parallel data
				"nginx.ingress.kubernetes.io/client-body-buffer-size":        "256k", // Larger client buffer
				"nginx.ingress.kubernetes.io/upstream-keepalive-connections": "64",   // More keepalive connections
				"nginx.ingress.kubernetes.io/upstream-keepalive-timeout":     "120",  // Longer keepalive
			},
		},
		Spec: networkingv1.IngressSpec{
			IngressClassName: &ingressClassName,
			Rules:            allRules,
		},
	}

	// Collect all unique hosts for TLS configuration.
	// Hosts under DEFAULT_DOMAIN share one wildcard certificate; custom domains
	// each get their own certificate.
	wildcardSecret := wildcardTLSSecretName(defaultDomain)
	var defaultDomainHosts []string
	var customDomainHosts []string

	for host := range allHosts {
		if strings.HasSuffix(host, "."+defaultDomain) || host == defaultDomain {
			defaultDomainHosts = append(defaultDomainHosts, host)
		} else {
			customDomainHosts = append(customDomainHosts, host)
		}
	}

	// Add TLS configuration based on domain types
	tlsConfigs := make([]networkingv1.IngressTLS, 0, 2)

	// Add the wildcard certificate for hosts under the default domain
	if len(defaultDomainHosts) > 0 {
		tlsConfigs = append(tlsConfigs, networkingv1.IngressTLS{
			Hosts:      defaultDomainHosts,
			SecretName: wildcardSecret,
		})
	}

	// Add individual certificate for each custom domain
	// This creates a separate certificate for each custom domain to avoid wildcard limitations
	for _, host := range customDomainHosts {
		tlsConfigs = append(tlsConfigs, networkingv1.IngressTLS{
			Hosts:      []string{host},
			SecretName: host + "-tls", // Unique secret name for each custom domain
		})
	}

	sharedIngress.Spec.TLS = tlsConfigs
	// Set owner reference to the current instance (this ensures the ingress gets cleaned up when the instance is deleted)
	if err := ctrl.SetControllerReference(dhis2Instance, sharedIngress, r.Scheme); err != nil {
		return err
	}

	// Create or Update Ingress
	foundIngress := &networkingv1.Ingress{}
	err = r.Get(ctx, types.NamespacedName{Name: sharedIngress.Name, Namespace: sharedIngress.Namespace}, foundIngress)
	if err != nil && errors.IsNotFound(err) {
		log.Info("Creating a new shared Ingress")
		err = r.Create(ctx, sharedIngress)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		// Update the existing ingress
		foundIngress.Spec = sharedIngress.Spec
		foundIngress.Annotations = sharedIngress.Annotations
		err = r.Update(ctx, foundIngress)
		if err != nil {
			return err
		}
	}

	return nil
}

// clusterHostOwners builds a cluster-wide map of ingress host -> owning
// instance key ("namespace/name") for all DHIS2Instances, using the same
// hostname scheme as reconcileIngress (instanceName.defaultDomain plus a
// structurally valid customDomain). Instances being deleted are excluded.
// The nginx admission webhook enforces host uniqueness across ALL namespaces,
// so this map lets reconcileIngress skip hosts already claimed elsewhere
// instead of repeatedly failing the whole shared ingress creation.
func (r *DHIS2InstanceReconciler) clusterHostOwners(ctx context.Context, defaultDomain string) (map[string]string, error) {
	list := &dhis2v1alpha1.DHIS2InstanceList{}
	if err := r.List(ctx, list); err != nil {
		return nil, err
	}

	owners := make(map[string]string, len(list.Items))
	for i := range list.Items {
		inst := &list.Items[i]
		if inst.DeletionTimestamp != nil {
			continue
		}
		key := inst.Namespace + "/" + inst.Name
		if inst.Spec.InstanceName != "" {
			owners[inst.Spec.InstanceName+"."+defaultDomain] = key
		}
		if inst.Spec.CustomDomain != "" && utils.IsValidCustomDomain(inst.Spec.CustomDomain) {
			owners[inst.Spec.CustomDomain] = key
		}
	}
	return owners, nil
}

func (r *DHIS2InstanceReconciler) getDHIS2Config(dhis2Instance *dhis2v1alpha1.DHIS2Instance) string {
	config := `connection.dialect = org.hibernate.dialect.PostgreSQLDialect
connection.driver_class = org.postgresql.Driver
connection.url = jdbc:postgresql://${POSTGRES_HOST}/${DATABASE_NAME}
connection.username = ${DHIS2_USER}
connection.password = ${DHIS2_PASSWORD}

# Redis Configuration for cache invalidation and shared data store
redis.enabled = on
redis.cache.invalidation.enabled = on
redis.host = ${REDIS_HOST}
redis.port = 6379
# redis.password = PASSWORD (Optional, only if enabled on Redis server)
# redis.use.ssl = true (Optional, only if enabled on Redis server)

# Optional, defaults to 2 minutes
leader.time.to.live.minutes = 4

# Analytics performance settings
analytics.cache.expiration = 3600
system.sql_view_write_enabled = true

# Keep analytics tables crash-safe: DHIS2 defaults this to 'on', which creates
# UNLOGGED tables that PostgreSQL silently truncates during crash recovery
# (e.g. after an unclean node reboot), leaving dashboards empty while raw
# data remains. 'off' creates permanent (WAL-logged) analytics tables.
analytics.table.unlogged = off`

	// Add ClickHouse configuration if enabled
	if dhis2Instance.Spec.ClickHouseConfig != nil && dhis2Instance.Spec.ClickHouseConfig.Enabled {
		clickHouseConfig := dhis2Instance.Spec.ClickHouseConfig
		port := 8123
		if clickHouseConfig.Port > 0 {
			port = clickHouseConfig.Port
		}
		config += fmt.Sprintf(`

# ClickHouse Analytics Database Configuration
analytics.database.type = clickhouse
analytics.database.connection.url = jdbc:clickhouse://%s:%d/%s
analytics.database.connection.username = %s
analytics.database.connection.password = ${CLICKHOUSE_PASSWORD}`,
			clickHouseConfig.Hostname,
			port,
			clickHouseConfig.Database,
			clickHouseConfig.Username)
	}

	return config
}

func (r *DHIS2InstanceReconciler) reconcileDHIS2(ctx context.Context, dhis2Instance *dhis2v1alpha1.DHIS2Instance) error {
	log := logf.FromContext(ctx)

	// The init containers are the ones that stream the schema dump during a fresh
	// provision, so they get an explicit resource shape instead of the previous
	// resources: {} (BestEffort). See postgres_bootstrap.go.
	bootstrapProfile := bootstrapProfileFromEnv()

	// Validate storage class exists
	validatedStorageClass, err := r.validateStorageClass(ctx, dhis2Instance.Spec.DataVolume.StorageClass)
	if err != nil {
		log.Error(err, "Invalid storage class for DHIS2 data volume", "storageClass", dhis2Instance.Spec.DataVolume.StorageClass)
		// We'll continue anyway but log the error
	} else {
		// Update the instance with the validated storage class if it was empty or different
		if validatedStorageClass != dhis2Instance.Spec.DataVolume.StorageClass {
			dhis2Instance.Spec.DataVolume.StorageClass = validatedStorageClass
		}
	}

	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dhis2Instance.Name + "-config",
			Namespace: dhis2Instance.Namespace,
		},
		Data: map[string]string{
			"dhis.conf": r.getDHIS2Config(dhis2Instance),
		},
	}

	if err := ctrl.SetControllerReference(dhis2Instance, configMap, r.Scheme); err != nil {
		return err
	}

	foundConfigMap := &corev1.ConfigMap{}
	err = r.Get(ctx, types.NamespacedName{Name: configMap.Name, Namespace: configMap.Namespace}, foundConfigMap)
	if err != nil && errors.IsNotFound(err) {
		log.Info("Creating a new DHIS2 configmap")
		err = r.Create(ctx, configMap)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		foundConfigMap.Data = configMap.Data
		err = r.Update(ctx, foundConfigMap)
		if err != nil {
			return err
		}
	}

	// Determine the number of replicas (default to 1 if not specified)
	// If the instance is stopped, set replicas to 0
	replicas := int32(1)
	if dhis2Instance.Spec.Stopped {
		replicas = int32(0)
		log.Info("Instance is stopped, scaling DHIS2 deployment to 0 replicas")
	} else if dhis2Instance.Spec.Replicas != nil && *dhis2Instance.Spec.Replicas > 0 {
		replicas = *dhis2Instance.Spec.Replicas
	}

	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dhis2Instance.Name,
			Namespace: dhis2Instance.Namespace,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app": dhis2Instance.Name,
				},
			},
			// Use Recreate strategy to avoid issues with ReadWriteOnce volumes
			// This ensures the old pod is terminated before the new one starts
			Strategy: appsv1.DeploymentStrategy{
				Type: appsv1.RecreateDeploymentStrategyType,
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						"app": dhis2Instance.Name,
					},
				},
				Spec: corev1.PodSpec{
					// Apply node affinity from SchedulingConfig or use defaults,
					// plus same-datacenter co-location pod affinity (unless the
					// instance is explicitly pinned or colocation is disabled).
					Affinity: r.buildInstanceAffinity(dhis2Instance, r.buildNodeAffinity(dhis2Instance.Spec.SchedulingConfig, defaultExcludedNodes)),
					// Apply nodeSelector from SchedulingConfig if specified
					NodeSelector: r.buildNodeSelector(dhis2Instance.Spec.SchedulingConfig),
					InitContainers: []corev1.Container{
						// Wait for PostgreSQL to be ready before starting DHIS2
						// This prevents DHIS2 from failing due to database not being available
						{
							Name:  "wait-for-postgresql",
							Image: "postgres:14-alpine",
							Command: []string{"sh", "-c", `
echo "Waiting for PostgreSQL at $POSTGRES_HOST:5432..."
max_attempts=60
attempt=0
while [ $attempt -lt $max_attempts ]; do
  if pg_isready -h "$POSTGRES_HOST" -p 5432 -U "$POSTGRES_USER" -q; then
    echo "PostgreSQL is ready!"
    exit 0
  fi
  attempt=$((attempt + 1))
  echo "Attempt $attempt/$max_attempts: PostgreSQL is not ready yet. Waiting 5 seconds..."
  sleep 5
done
echo "ERROR: PostgreSQL did not become ready within 5 minutes"
exit 1
`},
							Env: []corev1.EnvVar{
								{
									Name:  "POSTGRES_HOST",
									Value: dhis2Instance.Name + "-postgresql",
								},
								{
									Name:  "POSTGRES_USER",
									Value: dhis2Instance.Spec.DB.Username,
								},
							},
							Resources: auxInitContainerResources(bootstrapProfile),
						},
						// Init database: detect corrupted Flyway state and fast-load schema dumps.
						// Path A: Fast init (empty DB + compatible schema dump) -> load dump (~4 min)
						// Path B: Safety net (tables exist + no Flyway history) -> reset DB, then fast init or Flyway fallback
						// Path C: Normal restart (Flyway history exists) -> do nothing
						// The script lives in fast_init.go so the provenance guard and the paths stay
						// in one place; without a dump mounted it degrades to "Flyway from scratch".
						{
							Name:    "init-database",
							Image:   getPostgreSQLImage(dhis2Instance),
							Command: []string{"sh", "-c", guardedInitDatabaseScript},
							Env: []corev1.EnvVar{
								{
									Name:  "POSTGRES_HOST",
									Value: dhis2Instance.Name + "-postgresql",
								},
								{
									Name:  "POSTGRES_USER",
									Value: dhis2Instance.Spec.DB.Username,
								},
								{
									Name:  "DATABASE_NAME",
									Value: dhis2Instance.Spec.DB.Database,
								},
								{
									Name:  "DHIS2_VERSION",
									Value: dhis2Instance.Spec.DHIS2Version,
								},
								{
									Name: "PGPASSWORD",
									ValueFrom: &corev1.EnvVarSource{
										SecretKeyRef: &corev1.SecretKeySelector{
											LocalObjectReference: corev1.LocalObjectReference{
												Name: dhis2Instance.Name + "-db-secret",
											},
											Key: "password",
										},
									},
								},
							},
							Resources: dbInitContainerResources(bootstrapProfile),
						},
						{
							Name:    "fix-permissions",
							Image:   "busybox",
							Command: []string{"sh", "-c", "chmod -R 777 /home/dhis || true"},
							VolumeMounts: []corev1.VolumeMount{{
								Name:      "dhis2-data",
								MountPath: "/home/dhis",
							}},
							Resources: auxInitContainerResources(bootstrapProfile),
						},
					},
					Containers: []corev1.Container{{
						Image: "dhis2/core:" + dhis2Instance.Spec.DHIS2Version,
						Name:  "dhis2",
						Env:   r.getEnv(dhis2Instance),
						Ports: []corev1.ContainerPort{{
							ContainerPort: 8080,
							Name:          "http",
						}},
						// StartupProbe: allows up to 30 minutes for initial Flyway migration
						// on fresh databases. TCP check on 8080 — Tomcat binds the port early
						// even while the webapp context is still initializing.
						StartupProbe: &corev1.Probe{
							ProbeHandler: corev1.ProbeHandler{
								TCPSocket: &corev1.TCPSocketAction{
									Port: intstr.FromInt(8080),
								},
							},
							InitialDelaySeconds: 30,
							PeriodSeconds:       10,
							TimeoutSeconds:      5,
							FailureThreshold:    180, // 180 * 10s = 30 minutes for initial Flyway migration
						},
						VolumeMounts: []corev1.VolumeMount{{
							Name:      "dhis2-data",
							MountPath: "/home/dhis",
						}, {
							Name:      "dhis2-config",
							MountPath: "/home/dhis/dhis.conf",
							SubPath:   "dhis.conf",
						}},
					}},
					Volumes: []corev1.Volume{{
						Name: "dhis2-data",
						VolumeSource: corev1.VolumeSource{
							PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
								ClaimName: dhis2Instance.Name + "-data",
							},
						},
					}, {
						Name: "dhis2-config",
						VolumeSource: corev1.VolumeSource{
							ConfigMap: &corev1.ConfigMapVolumeSource{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: dhis2Instance.Name + "-config",
								},
							},
						},
					}},
				},
			},
		},
	}

	// Conditionally mount the schema-dumps PVC if it exists AND is seeded in this namespace.
	// The operator auto-provisions and seeds this PVC for new namespaces so that
	// fast-init (Path A) works automatically for portal-created instances.
	schemaDumpsPVC := &corev1.PersistentVolumeClaim{}
	if err := r.Get(ctx, types.NamespacedName{Name: "dhis2-schema-dumps", Namespace: dhis2Instance.Namespace}, schemaDumpsPVC); err == nil {
		// PVC exists — check if it's seeded (has dumps)
		if schemaDumpsPVC.Labels["dhis2.yalim.cloud/seeded"] == labelTrue {
			// Seeded — wire the dump PVC in and gate the load on provenance. See
			// fast_init.go for why an unguarded dump can brick an instance.
			enableFastInit(deployment, dhis2Instance, bootstrapProfile)
		} else {
			// PVC exists but not yet seeded — trigger seeding (non-blocking)
			_ = r.ensureSchemaDumpsSeeded(ctx, log, dhis2Instance.Namespace)
		}
	} else if errors.IsNotFound(err) {
		// PVC doesn't exist — create it and trigger seeding (non-blocking)
		_ = r.ensureSchemaDumpsSeeded(ctx, log, dhis2Instance.Namespace)
	}

	// Apply resource limits to DHIS2 container if specified
	if dhis2Instance.Spec.ResourceLimits != nil && dhis2Instance.Spec.ResourceLimits.DHIS2 != nil {
		if err := r.applyResourceLimits(&deployment.Spec.Template.Spec.Containers[0], dhis2Instance.Spec.ResourceLimits.DHIS2, dhis2Instance.Spec.ResourceRequestRatios); err != nil {
			log.Error(err, "Failed to apply resource limits to DHIS2 container")
			// Return the error to retry reconciliation
			return err
		}
		log.Info("Applied resource limits to DHIS2 container", "limits", dhis2Instance.Spec.ResourceLimits.DHIS2)
	}

	if err := ctrl.SetControllerReference(dhis2Instance, deployment, r.Scheme); err != nil {
		return err
	}

	found := &appsv1.Deployment{}
	err = r.Get(ctx, types.NamespacedName{Name: deployment.Name, Namespace: deployment.Namespace}, found)
	if err != nil && errors.IsNotFound(err) {
		log.Info("Creating a new DHIS2 deployment")
		err = r.Create(ctx, deployment)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		// Init scripts are one-shot and install-time only: an existing deployment keeps
		// the script it was created with, so an operator upgrade cannot roll every
		// instance for a change that only matters against a fresh database. Deployments
		// that predate the provenance gate still adopt it once, and the
		// dhis2.yalim.cloud/refresh-init-scripts annotation forces adoption on demand.
		if !initScriptsRefreshRequested(dhis2Instance) {
			preserveInitScripts(found, deployment)
		}

		// Reconciliation guard: skip non-critical updates during initial Flyway migration.
		// If the deployment has pods that are initializing or recently started (< 30 min),
		// avoid updating the spec which would trigger a rolling restart and corrupt Flyway.
		// EXCEPTION: Allow adding the fast-init wiring (dump volume, build resolver). An
		// instance that needs the provenance guard is by definition still initializing,
		// so the guard would never reach it without this whitelist.
		if r.isDHIS2Initializing(ctx, found) && !needsFastInitUpdate(found, deployment) {
			log.Info("DHIS2 is in initial startup phase (Flyway migration). Skipping deployment update to avoid disruption.")
		} else if !isEqualDeployment(found, deployment) {
			found.Spec = deployment.Spec
			err = r.Update(ctx, found)
			if err != nil {
				return err
			}
			log.Info("Updated DHIS2 deployment")
		}
	}

	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dhis2Instance.Name,
			Namespace: dhis2Instance.Namespace,
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{
				"app": dhis2Instance.Name,
			},
			Ports: []corev1.ServicePort{{
				Port: 8080,
			}},
		},
	}

	if err := ctrl.SetControllerReference(dhis2Instance, service, r.Scheme); err != nil {
		return err
	}

	foundService := &corev1.Service{}
	err = r.Get(ctx, types.NamespacedName{Name: service.Name, Namespace: service.Namespace}, foundService)
	if err != nil && errors.IsNotFound(err) {
		log.Info("Creating a new DHIS2 service")
		err = r.Create(ctx, service)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		foundService.Spec.Ports = service.Spec.Ports
		foundService.Spec.Selector = service.Spec.Selector
		err = r.Update(ctx, foundService)
		if err != nil {
			return err
		}
	}

	// DHIS2 data volume - requires RWX storage for backup jobs mounting the
	// same volume and for multi-replica DHIS2 pods.
	dhis2StorageClass := defaultDataStorageClass
	if dhis2Instance.Spec.DataVolume.StorageClass != "" {
		dhis2StorageClass = dhis2Instance.Spec.DataVolume.StorageClass
	}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dhis2Instance.Name + "-data",
			Namespace: dhis2Instance.Namespace,
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{
				corev1.ReadWriteMany,
			},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: resource.MustParse(dhis2Instance.Spec.DataVolume.Size),
				},
			},
			StorageClassName: storageClassNamePtr(dhis2StorageClass),
		},
	}

	// Apply storage limits to DHIS2 PVC if specified
	if dhis2Instance.Spec.ResourceLimits != nil && dhis2Instance.Spec.ResourceLimits.DHIS2 != nil {
		if err := r.applyStorageLimits(pvc, dhis2Instance.Spec.ResourceLimits.DHIS2.Storage); err != nil {
			log.Error(err, "Failed to apply storage limits to DHIS2 PVC")
			// Return the error to retry reconciliation
			return err
		}
		log.Info("Applied storage limits to DHIS2 PVC", "storage", dhis2Instance.Spec.ResourceLimits.DHIS2.Storage)
	}

	if err := ctrl.SetControllerReference(dhis2Instance, pvc, r.Scheme); err != nil {
		return err
	}

	foundPVC := &corev1.PersistentVolumeClaim{}
	err = r.Get(ctx, types.NamespacedName{Name: pvc.Name, Namespace: pvc.Namespace}, foundPVC)
	if err != nil && errors.IsNotFound(err) {
		log.Info("Creating a new DHIS2 PVC")
		err = r.Create(ctx, pvc)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	return nil
}

func (r *DHIS2InstanceReconciler) getEnv(dhis2Instance *dhis2v1alpha1.DHIS2Instance) []corev1.EnvVar {
	env := make([]corev1.EnvVar, 0, len(dhis2Instance.Spec.Env)+7)

	// Check if user has already specified JAVA_OPTS in the CRD env
	hasJavaOpts := false
	hasTZ := false
	for _, e := range dhis2Instance.Spec.Env {
		env = append(env, corev1.EnvVar{
			Name:  e.Name,
			Value: e.Value,
		})
		if e.Name == "JAVA_OPTS" {
			hasJavaOpts = true
		}
		if e.Name == "TZ" {
			hasTZ = true
		}
	}

	// spec.timezone: inject TZ so the container OS (and the JVM, which falls
	// back to TZ when user.timezone is unset) uses the requested zone. A TZ
	// explicitly provided in spec.env wins. Empty spec.timezone = no injection,
	// so existing instances keep their UTC default and are never rolled.
	if tz := resolvedTimezone(dhis2Instance); tz != "" && !hasTZ {
		env = append(env, corev1.EnvVar{
			Name:  "TZ",
			Value: tz,
		})
	}

	// Auto-calculate JAVA_OPTS from DHIS2 memory limit if not explicitly set
	// Xmx = 75% of memory limit, Xms = 50% of Xmx (grow on demand for fast startup)
	// Uses G1GC with 200ms max pause target for responsive page loads
	if !hasJavaOpts {
		javaOpts := r.calculateJavaOpts(dhis2Instance)
		if javaOpts != "" {
			env = append(env, corev1.EnvVar{
				Name:  "JAVA_OPTS",
				Value: javaOpts,
			})
		}
	}

	env = append(env, corev1.EnvVar{
		Name:  "DHIS2_HOME",
		Value: "/home/dhis",
	})

	env = append(env, corev1.EnvVar{
		Name:  "POSTGRES_HOST",
		Value: dhis2Instance.Name + "-postgresql",
	})

	env = append(env, corev1.EnvVar{
		Name:  "DATABASE_NAME",
		Value: dhis2Instance.Spec.DB.Database,
	})

	env = append(env, corev1.EnvVar{
		Name:  "DHIS2_USER",
		Value: dhis2Instance.Spec.DB.Username,
	})

	env = append(env, corev1.EnvVar{
		Name: "DHIS2_PASSWORD",
		ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: dhis2Instance.Name + "-db-secret",
				},
				Key: "password",
			},
		},
	})

	// Always add Redis host environment variable since we always deploy Redis now
	env = append(env, corev1.EnvVar{
		Name:  "REDIS_HOST",
		Value: dhis2Instance.Name + "-redis",
	})

	// Add ClickHouse password environment variable if ClickHouse is enabled
	if dhis2Instance.Spec.ClickHouseConfig != nil && dhis2Instance.Spec.ClickHouseConfig.Enabled {
		if dhis2Instance.Spec.ClickHouseConfig.SecretName != "" {
			env = append(env, corev1.EnvVar{
				Name: "CLICKHOUSE_PASSWORD",
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: dhis2Instance.Spec.ClickHouseConfig.SecretName,
						},
						Key: "password",
					},
				},
			})
		}
	}

	return env
}

// resolvedTimezone validates spec.timezone against the embedded IANA zone
// database. It returns the zone name when set and loadable, and an empty
// string (meaning "keep the UTC default, inject nothing") when unset, blank,
// or invalid. Invalid values are logged so a typo cannot silently mislabel
// server timestamps.
func resolvedTimezone(dhis2Instance *dhis2v1alpha1.DHIS2Instance) string {
	tz := strings.TrimSpace(dhis2Instance.Spec.Timezone)
	if tz == "" {
		return ""
	}
	if _, err := time.LoadLocation(tz); err != nil {
		logf.Log.WithName("dhis2instance").Error(err, "Ignoring invalid spec.timezone (not an IANA zone name); keeping UTC default",
			"instance", dhis2Instance.Name, "timezone", tz)
		return ""
	}
	return tz
}

// calculateJavaOpts computes JVM heap settings based on the DHIS2 container memory limit.
// The DHIS2 memory limit is already a fraction of the total instance budget (DHIS2 + PostgreSQL + Redis),
// so we maximize heap usage within the container's allocation.
//
// Strategy:
//   - For small containers (<=1Gi): reserve a fixed 200MB for non-heap (metaspace, thread stacks, native).
//     This keeps the heap as large as possible on constrained plans.
//   - For larger containers (>1Gi): reserve 25% for non-heap, giving ample headroom.
//   - Xms = 50% of Xmx: allow the JVM to start with a smaller heap and grow as needed,
//     avoiding the significant startup delay caused by pre-allocating the entire heap.
//
// If no memory limit is set, defaults to -Xmx2048m -Xms1024m.
// Always uses G1GC with 200ms max pause target for responsive page loads.
// UseStringDeduplication reduces memory footprint for DHIS2's string-heavy data model.
// ExitOnOutOfMemoryError makes the JVM exit on the first OOM so Kubernetes restarts the pod
// instead of leaving it as a zombie that keeps passing readiness checks while hanging.
// When spec.timezone is set, -Duser.timezone is appended (see resolvedTimezone).
func (r *DHIS2InstanceReconciler) calculateJavaOpts(dhis2Instance *dhis2v1alpha1.DHIS2Instance) string {
	xmxMB := 2048 // default 2g
	xmsMB := 1024 // default 1g (50% of Xmx for faster startup)

	if dhis2Instance.Spec.ResourceLimits != nil && dhis2Instance.Spec.ResourceLimits.DHIS2 != nil {
		if dhis2Instance.Spec.ResourceLimits.DHIS2.Limits != nil && dhis2Instance.Spec.ResourceLimits.DHIS2.Limits.Memory != "" {
			memLimit := resource.MustParse(dhis2Instance.Spec.ResourceLimits.DHIS2.Limits.Memory)
			memMB := int(memLimit.Value() / (1024 * 1024))

			// Reserve memory for JVM non-heap: metaspace (~128-256MB), thread stacks, native memory.
			// For small containers (<=1Gi), reserve a fixed 200MB to keep heap usable.
			// For larger containers (>1Gi), use 25% which gives ample non-heap headroom.
			reserveMB := 200
			if memMB > 1024 {
				reserveMB = memMB * 25 / 100
			}

			xmxMB = memMB - reserveMB
			// Ensure minimum viable heap for DHIS2
			if xmxMB < 256 {
				xmxMB = 256
			}
			// Xms = 50% of Xmx: let JVM start with a smaller heap and grow on demand,
			// avoiding the heavy cost of pre-allocating + zeroing gigabytes at startup.
			xmsMB = xmxMB / 2
			if xmsMB < 256 {
				xmsMB = 256
			}
		}
	}

	javaOpts := fmt.Sprintf("-Xmx%dm -Xms%dm -XX:+UseG1GC -XX:MaxGCPauseMillis=200 -XX:+UseStringDeduplication -XX:+ExitOnOutOfMemoryError", xmxMB, xmsMB)

	// Pin the JVM default zone explicitly when spec.timezone is set, instead of
	// relying on the JDK's TZ env fallback, so logs and server-side timestamps
	// follow the instance timezone.
	if tz := resolvedTimezone(dhis2Instance); tz != "" {
		javaOpts += " -Duser.timezone=" + tz
	}

	return javaOpts
}

func (r *DHIS2InstanceReconciler) reconcileRedis(ctx context.Context, dhis2Instance *dhis2v1alpha1.DHIS2Instance) error {
	log := logf.FromContext(ctx)

	// Always reconcile Redis - create Redis resources by default
	// Only skip if explicitly specified to not use Redis

	// Validate storage class exists if Redis volume is specified
	if dhis2Instance.Spec.RedisVolume != nil {
		validatedStorageClass, err := r.validateStorageClass(ctx, dhis2Instance.Spec.RedisVolume.StorageClass)
		if err != nil {
			log.Error(err, "Invalid storage class for Redis data volume", "storageClass", dhis2Instance.Spec.RedisVolume.StorageClass)
			// We'll continue anyway but log the error
		} else {
			// Update the instance with the validated storage class if it was empty or different
			if validatedStorageClass != dhis2Instance.Spec.RedisVolume.StorageClass {
				dhis2Instance.Spec.RedisVolume.StorageClass = validatedStorageClass
			}
		}
	}

	// Create Redis PVC
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dhis2Instance.Name + "-redis-data",
			Namespace: dhis2Instance.Namespace,
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{
				corev1.ReadWriteOnce,
			},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: resource.MustParse("100Mi"), // Default Redis storage
				},
			},
			StorageClassName: storageClassNamePtr(defaultRedisStorageClass), // Single replica is sufficient for the caching layer
		},
	}

	// If RedisVolume is specified, use its configuration
	if dhis2Instance.Spec.RedisVolume != nil {
		pvc.Spec.Resources.Requests[corev1.ResourceStorage] = resource.MustParse(dhis2Instance.Spec.RedisVolume.Size)
		pvc.Spec.StorageClassName = storageClassNamePtr(dhis2Instance.Spec.RedisVolume.StorageClass)
	}

	// Apply storage limits to Redis PVC if specified
	if dhis2Instance.Spec.ResourceLimits != nil && dhis2Instance.Spec.ResourceLimits.Redis != nil {
		if err := r.applyStorageLimits(pvc, dhis2Instance.Spec.ResourceLimits.Redis.Storage); err != nil {
			log.Error(err, "Failed to apply storage limits to Redis PVC")
			// Return the error to retry reconciliation
			return err
		}
		log.Info("Applied storage limits to Redis PVC", "storage", dhis2Instance.Spec.ResourceLimits.Redis.Storage)
	}

	if err := ctrl.SetControllerReference(dhis2Instance, pvc, r.Scheme); err != nil {
		return err
	}

	foundPVC := &corev1.PersistentVolumeClaim{}
	err := r.Get(ctx, types.NamespacedName{Name: pvc.Name, Namespace: pvc.Namespace}, foundPVC)
	if err != nil && errors.IsNotFound(err) {
		log.Info("Creating a new Redis PVC")
		err = r.Create(ctx, pvc)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		// Update existing PVC if needed
		if !isEqualPVC(foundPVC, pvc) {
			foundPVC.Spec = pvc.Spec
			err = r.Update(ctx, foundPVC)
			if err != nil {
				return err
			}
			log.Info("Updated Redis PVC")
		}
	}

	// Create Redis configuration ConfigMap with maxmemory and eviction policy
	redisConfigMap := r.createRedisConfigMap(dhis2Instance)
	if err := ctrl.SetControllerReference(dhis2Instance, redisConfigMap, r.Scheme); err != nil {
		return err
	}

	foundRedisConfigMap := &corev1.ConfigMap{}
	err = r.Get(ctx, types.NamespacedName{Name: redisConfigMap.Name, Namespace: redisConfigMap.Namespace}, foundRedisConfigMap)
	if err != nil && errors.IsNotFound(err) {
		log.Info("Creating Redis config ConfigMap")
		err = r.Create(ctx, redisConfigMap)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		// Update existing ConfigMap if config changed
		if foundRedisConfigMap.Data["redis.conf"] != redisConfigMap.Data["redis.conf"] {
			foundRedisConfigMap.Data = redisConfigMap.Data
			err = r.Update(ctx, foundRedisConfigMap)
			if err != nil {
				return err
			}
			log.Info("Updated Redis config ConfigMap")
		}
	}

	// Create Redis deployment
	// Determine replicas - 0 if instance is stopped, otherwise 1
	redisReplicas := int32(1)
	if dhis2Instance.Spec.Stopped {
		redisReplicas = int32(0)
		log.Info("Instance is stopped, scaling Redis deployment to 0 replicas")
	}

	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dhis2Instance.Name + "-redis",
			Namespace: dhis2Instance.Namespace,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &redisReplicas,
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app": dhis2Instance.Name + "-redis",
				},
			},
			// Use Recreate strategy to avoid issues with ReadWriteOnce volumes
			// This ensures the old pod is terminated before the new one starts
			Strategy: appsv1.DeploymentStrategy{
				Type: appsv1.RecreateDeploymentStrategyType,
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						"app": dhis2Instance.Name + "-redis",
					},
				},
				Spec: corev1.PodSpec{
					// Apply node affinity: use SchedulingConfig if ApplyToRedis is true, otherwise default to excluding local workers
					Affinity: func() *corev1.Affinity {
						// Check if we should apply scheduling config to Redis
						if dhis2Instance.Spec.SchedulingConfig != nil {
							applyToRedis := dhis2Instance.Spec.SchedulingConfig.ApplyToRedis
							if applyToRedis == nil || *applyToRedis {
								return r.buildInstanceAffinity(dhis2Instance, r.buildNodeAffinity(dhis2Instance.Spec.SchedulingConfig, defaultExcludedNodes))
							}
						}
						// Default: exclude local nodes to enforce workload policy
						return r.buildInstanceAffinity(dhis2Instance, r.buildNodeAffinity(nil, defaultExcludedNodes))
					}(),
					// Apply nodeSelector if SchedulingConfig specifies it and ApplyToRedis is true
					NodeSelector: func() map[string]string {
						if dhis2Instance.Spec.SchedulingConfig != nil {
							applyToRedis := dhis2Instance.Spec.SchedulingConfig.ApplyToRedis
							if applyToRedis == nil || *applyToRedis {
								return r.buildNodeSelector(dhis2Instance.Spec.SchedulingConfig)
							}
						}
						return nil
					}(),
					Containers: []corev1.Container{{
						Image:   "redis:6",
						Name:    "redis",
						Command: []string{"redis-server", "/etc/redis/redis.conf"},
						Ports: []corev1.ContainerPort{{
							ContainerPort: 6379,
							Name:          "redis",
						}},
						VolumeMounts: []corev1.VolumeMount{
							{
								Name:      "redis-data",
								MountPath: "/data",
							},
							{
								Name:      "redis-config",
								MountPath: "/etc/redis",
							},
						},
					}},
					Volumes: []corev1.Volume{
						{
							Name: "redis-data",
							VolumeSource: corev1.VolumeSource{
								PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
									ClaimName: dhis2Instance.Name + "-redis-data",
								},
							},
						},
						{
							Name: "redis-config",
							VolumeSource: corev1.VolumeSource{
								ConfigMap: &corev1.ConfigMapVolumeSource{
									LocalObjectReference: corev1.LocalObjectReference{
										Name: dhis2Instance.Name + "-redis-config",
									},
								},
							},
						},
					},
				},
			},
		},
	}

	// Apply resource limits to Redis container if specified
	if dhis2Instance.Spec.ResourceLimits != nil && dhis2Instance.Spec.ResourceLimits.Redis != nil {
		if err := r.applyResourceLimits(&deployment.Spec.Template.Spec.Containers[0], dhis2Instance.Spec.ResourceLimits.Redis, dhis2Instance.Spec.ResourceRequestRatios); err != nil {
			log.Error(err, "Failed to apply resource limits to Redis container")
			// Return the error to retry reconciliation
			return err
		}
		log.Info("Applied resource limits to Redis container", "limits", dhis2Instance.Spec.ResourceLimits.Redis)
	}

	if err := ctrl.SetControllerReference(dhis2Instance, deployment, r.Scheme); err != nil {
		return err
	}

	found := &appsv1.Deployment{}
	err = r.Get(ctx, types.NamespacedName{Name: deployment.Name, Namespace: deployment.Namespace}, found)
	if err != nil && errors.IsNotFound(err) {
		log.Info("Creating a new Redis deployment")
		err = r.Create(ctx, deployment)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		// Update existing deployment if needed
		if !isEqualDeployment(found, deployment) {
			found.Spec = deployment.Spec
			err = r.Update(ctx, found)
			if err != nil {
				return err
			}
			log.Info("Updated Redis deployment")
		}
	}

	// Create Redis service
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dhis2Instance.Name + "-redis",
			Namespace: dhis2Instance.Namespace,
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{
				"app": dhis2Instance.Name + "-redis",
			},
			Ports: []corev1.ServicePort{{
				Port: 6379,
			}},
		},
	}

	if err := ctrl.SetControllerReference(dhis2Instance, service, r.Scheme); err != nil {
		return err
	}

	foundService := &corev1.Service{}
	err = r.Get(ctx, types.NamespacedName{Name: service.Name, Namespace: service.Namespace}, foundService)
	if err != nil && errors.IsNotFound(err) {
		log.Info("Creating a new Redis service")
		err = r.Create(ctx, service)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		// Update existing service if needed
		if !isEqualService(foundService, service) {
			foundService.Spec = service.Spec
			err = r.Update(ctx, foundService)
			if err != nil {
				return err
			}
			log.Info("Updated Redis service")
		}
	}

	return nil
}

// createRedisConfigMap creates a ConfigMap with Redis configuration
// It sets maxmemory to 75% of the memory limit and uses allkeys-lru eviction policy
// to prevent Redis from running out of memory and refusing writes
func (r *DHIS2InstanceReconciler) createRedisConfigMap(dhis2Instance *dhis2v1alpha1.DHIS2Instance) *corev1.ConfigMap {
	// Calculate maxmemory: 75% of the memory limit, or default to 512mb
	maxMemory := "512mb"
	if dhis2Instance.Spec.ResourceLimits != nil && dhis2Instance.Spec.ResourceLimits.Redis != nil {
		if dhis2Instance.Spec.ResourceLimits.Redis.Limits.Memory != "" {
			// Parse the memory limit and calculate 75%
			memLimit := resource.MustParse(dhis2Instance.Spec.ResourceLimits.Redis.Limits.Memory)
			memBytes := memLimit.Value()
			maxMemBytes := memBytes * 75 / 100
			// Convert to megabytes for Redis config
			maxMemMB := maxMemBytes / (1024 * 1024)
			if maxMemMB > 0 {
				maxMemory = fmt.Sprintf("%dmb", maxMemMB)
			}
		}
	}

	redisConf := fmt.Sprintf(`# Redis configuration for DHIS2 caching
# Auto-generated by dhis2-operator

# Memory management
maxmemory %s
maxmemory-policy allkeys-lru

# Persistence
dir /data
dbfilename dump.rdb
save 3600 1 300 100 60 10000

# Network
bind 0.0.0.0
protected-mode no
port 6379

# Logging
loglevel notice
`, maxMemory)

	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dhis2Instance.Name + "-redis-config",
			Namespace: dhis2Instance.Namespace,
		},
		Data: map[string]string{
			"redis.conf": redisConf,
		},
	}
}

// Helper function to compare PVCs
func isEqualPVC(existing, desired *corev1.PersistentVolumeClaim) bool {
	// Compare storage class
	if existing.Spec.StorageClassName == nil && desired.Spec.StorageClassName != nil {
		return false
	}
	if existing.Spec.StorageClassName != nil && desired.Spec.StorageClassName == nil {
		return false
	}
	if existing.Spec.StorageClassName != nil && desired.Spec.StorageClassName != nil &&
		*existing.Spec.StorageClassName != *desired.Spec.StorageClassName {
		return false
	}

	// Compare storage size
	existingSize := existing.Spec.Resources.Requests[corev1.ResourceStorage]
	desiredSize := desired.Spec.Resources.Requests[corev1.ResourceStorage]
	return existingSize.Cmp(desiredSize) == 0
}

// Helper function to compare resource requirements
func isEqualResources(existing, desired *corev1.ResourceRequirements) bool {
	// Compare requests
	if len(existing.Requests) != len(desired.Requests) {
		return false
	}
	for key, existingQty := range existing.Requests {
		desiredQty, exists := desired.Requests[key]
		if !exists || existingQty.Cmp(desiredQty) != 0 {
			return false
		}
	}

	// Compare limits
	if len(existing.Limits) != len(desired.Limits) {
		return false
	}
	for key, existingQty := range existing.Limits {
		desiredQty, exists := desired.Limits[key]
		if !exists || existingQty.Cmp(desiredQty) != 0 {
			return false
		}
	}

	return true
}

// Helper function to compare deployments
func isEqualDeployment(existing, desired *appsv1.Deployment) bool {
	// Compare deployment strategy
	if existing.Spec.Strategy.Type != desired.Spec.Strategy.Type {
		return false
	}

	// Compare replicas
	if (existing.Spec.Replicas == nil && desired.Spec.Replicas != nil) ||
		(existing.Spec.Replicas != nil && desired.Spec.Replicas == nil) {
		return false
	}
	if existing.Spec.Replicas != nil && desired.Spec.Replicas != nil &&
		*existing.Spec.Replicas != *desired.Spec.Replicas {
		return false
	}

	// Compare containers
	if len(existing.Spec.Template.Spec.Containers) != len(desired.Spec.Template.Spec.Containers) {
		return false
	}

	for i := range existing.Spec.Template.Spec.Containers {
		existingContainer := existing.Spec.Template.Spec.Containers[i]
		desiredContainer := desired.Spec.Template.Spec.Containers[i]

		if existingContainer.Image != desiredContainer.Image {
			return false
		}

		// Compare resource limits and requests
		if !isEqualResources(&existingContainer.Resources, &desiredContainer.Resources) {
			return false
		}

		// Compare ports
		if len(existingContainer.Ports) != len(desiredContainer.Ports) {
			return false
		}

		for j := range existingContainer.Ports {
			if existingContainer.Ports[j].ContainerPort != desiredContainer.Ports[j].ContainerPort {
				return false
			}
		}

		// Compare environment variables so CR env changes (e.g. JAVA_OPTS)
		// propagate to the running deployment instead of being silently ignored.
		if !isEqualEnvVars(existingContainer.Env, desiredContainer.Env) {
			return false
		}

		// Compare volume mounts
		if len(existingContainer.VolumeMounts) != len(desiredContainer.VolumeMounts) {
			return false
		}

		for j := range existingContainer.VolumeMounts {
			if existingContainer.VolumeMounts[j].Name != desiredContainer.VolumeMounts[j].Name ||
				existingContainer.VolumeMounts[j].MountPath != desiredContainer.VolumeMounts[j].MountPath {
				return false
			}
		}
	}

	// Compare init containers (image changes must trigger updates)
	if len(existing.Spec.Template.Spec.InitContainers) != len(desired.Spec.Template.Spec.InitContainers) {
		return false
	}
	for i := range existing.Spec.Template.Spec.InitContainers {
		if existing.Spec.Template.Spec.InitContainers[i].Image != desired.Spec.Template.Spec.InitContainers[i].Image {
			return false
		}
		if len(existing.Spec.Template.Spec.InitContainers[i].VolumeMounts) != len(desired.Spec.Template.Spec.InitContainers[i].VolumeMounts) {
			return false
		}
	}

	// Compare volumes
	if len(existing.Spec.Template.Spec.Volumes) != len(desired.Spec.Template.Spec.Volumes) {
		return false
	}

	for i := range existing.Spec.Template.Spec.Volumes {
		existingVolume := existing.Spec.Template.Spec.Volumes[i]
		desiredVolume := desired.Spec.Template.Spec.Volumes[i]

		if existingVolume.Name != desiredVolume.Name {
			return false
		}

		// Compare PVC sources
		if (existingVolume.PersistentVolumeClaim == nil && desiredVolume.PersistentVolumeClaim != nil) ||
			(existingVolume.PersistentVolumeClaim != nil && desiredVolume.PersistentVolumeClaim == nil) {
			return false
		}

		if existingVolume.PersistentVolumeClaim != nil && desiredVolume.PersistentVolumeClaim != nil &&
			existingVolume.PersistentVolumeClaim.ClaimName != desiredVolume.PersistentVolumeClaim.ClaimName {
			return false
		}
	}

	// Compare affinity
	if !isEqualAffinity(existing.Spec.Template.Spec.Affinity, desired.Spec.Template.Spec.Affinity) {
		return false
	}

	// Compare nodeSelector
	if !isEqualNodeSelector(existing.Spec.Template.Spec.NodeSelector, desired.Spec.Template.Spec.NodeSelector) {
		return false
	}

	return true
}

// isEqualEnvVars compares two container env var lists by name, ignoring order.
// Two env lists are equal when they contain the same names with the same values
// (and the same valueFrom presence), so reordering does not trigger a rollout.
func isEqualEnvVars(existing, desired []corev1.EnvVar) bool {
	if len(existing) != len(desired) {
		return false
	}

	existingByName := make(map[string]corev1.EnvVar, len(existing))
	for _, e := range existing {
		existingByName[e.Name] = e
	}

	for _, d := range desired {
		e, ok := existingByName[d.Name]
		if !ok {
			return false
		}
		if e.Value != d.Value {
			return false
		}
		if (e.ValueFrom == nil) != (d.ValueFrom == nil) {
			return false
		}
	}

	return true
}

// isDHIS2Initializing checks if the DHIS2 deployment is in its initial startup phase
// (Flyway migration running). Returns true if pods are initializing or recently started
// (< 30 minutes with 0 restarts), indicating Flyway may still be running.
func (r *DHIS2InstanceReconciler) isDHIS2Initializing(ctx context.Context, deployment *appsv1.Deployment) bool {
	// If deployment is scaled to 0, it's not initializing
	if deployment.Spec.Replicas != nil && *deployment.Spec.Replicas == 0 {
		return false
	}

	// List pods owned by this deployment
	podList := &corev1.PodList{}
	if err := r.List(ctx, podList, client.InNamespace(deployment.Namespace), client.MatchingLabels(deployment.Spec.Selector.MatchLabels)); err != nil {
		return false // If we can't list pods, don't block updates
	}

	for _, pod := range podList.Items {
		// Pod is in init phase (init containers still running)
		if pod.Status.Phase == corev1.PodPending {
			for _, cs := range pod.Status.InitContainerStatuses {
				// Skip error states (ErrImagePull, ImagePullBackOff, CrashLoopBackOff)
				// and PodInitializing (waiting for prior init containers).
				// These mean no Flyway is actively running.
				if cs.State.Waiting != nil {
					reason := cs.State.Waiting.Reason
					if reason == "ErrImagePull" || reason == "ImagePullBackOff" || reason == "CrashLoopBackOff" || reason == "PodInitializing" {
						continue
					}
					return true
				}
				if cs.State.Running != nil {
					return true
				}
			}
		}

		// Pod is running but recently started with 0 restarts (Flyway may be running)
		if pod.Status.Phase == corev1.PodRunning {
			for _, cs := range pod.Status.ContainerStatuses {
				if cs.Name == "dhis2" && cs.RestartCount == 0 {
					// Check if the container started less than 30 minutes ago
					if cs.State.Running != nil {
						startedAt := cs.State.Running.StartedAt.Time
						if time.Since(startedAt) < 30*time.Minute {
							return true
						}
					}
				}
			}
		}
	}

	return false
}

// Helper function to compare services
func isEqualService(existing, desired *corev1.Service) bool {
	// Compare selectors
	if len(existing.Spec.Selector) != len(desired.Spec.Selector) {
		return false
	}

	for key, value := range existing.Spec.Selector {
		if desiredValue, exists := desired.Spec.Selector[key]; !exists || desiredValue != value {
			return false
		}
	}

	// Compare ports
	if len(existing.Spec.Ports) != len(desired.Spec.Ports) {
		return false
	}

	for i := range existing.Spec.Ports {
		if existing.Spec.Ports[i].Port != desired.Spec.Ports[i].Port {
			return false
		}
	}

	return true
}

// isEqualAffinity compares two Affinity specs for equality
func isEqualAffinity(existing, desired *corev1.Affinity) bool {
	// Both nil
	if existing == nil && desired == nil {
		return true
	}
	// One is nil
	if existing == nil || desired == nil {
		return false
	}

	// Compare NodeAffinity
	if !isEqualNodeAffinity(existing.NodeAffinity, desired.NodeAffinity) {
		return false
	}

	// Compare PodAffinity (same-datacenter co-location terms)
	if !utils.IsEqualPodAffinity(existing.PodAffinity, desired.PodAffinity) {
		return false
	}

	return true
}

// isEqualNodeAffinity compares NodeAffinity specs
func isEqualNodeAffinity(existing, desired *corev1.NodeAffinity) bool {
	if existing == nil && desired == nil {
		return true
	}
	if existing == nil || desired == nil {
		return false
	}

	// Compare RequiredDuringSchedulingIgnoredDuringExecution
	existingRequired := existing.RequiredDuringSchedulingIgnoredDuringExecution
	desiredRequired := desired.RequiredDuringSchedulingIgnoredDuringExecution

	if existingRequired == nil && desiredRequired != nil {
		return false
	}
	if existingRequired != nil && desiredRequired == nil {
		return false
	}
	if existingRequired != nil && desiredRequired != nil {
		if len(existingRequired.NodeSelectorTerms) != len(desiredRequired.NodeSelectorTerms) {
			return false
		}
		// Deep compare node selector terms
		for i, existingTerm := range existingRequired.NodeSelectorTerms {
			desiredTerm := desiredRequired.NodeSelectorTerms[i]
			if !isEqualNodeSelectorTerm(existingTerm, desiredTerm) {
				return false
			}
		}
	}

	// Compare PreferredDuringSchedulingIgnoredDuringExecution
	if len(existing.PreferredDuringSchedulingIgnoredDuringExecution) != len(desired.PreferredDuringSchedulingIgnoredDuringExecution) {
		return false
	}

	return true
}

// isEqualNodeSelectorTerm compares two NodeSelectorTerms
func isEqualNodeSelectorTerm(existing, desired corev1.NodeSelectorTerm) bool {
	if len(existing.MatchExpressions) != len(desired.MatchExpressions) {
		return false
	}

	for i, existingExpr := range existing.MatchExpressions {
		desiredExpr := desired.MatchExpressions[i]
		if existingExpr.Key != desiredExpr.Key ||
			existingExpr.Operator != desiredExpr.Operator ||
			!equalStringSlices(existingExpr.Values, desiredExpr.Values) {
			return false
		}
	}

	return true
}

// isEqualNodeSelector compares two nodeSelector maps
func isEqualNodeSelector(existing, desired map[string]string) bool {
	if len(existing) != len(desired) {
		return false
	}
	for key, value := range existing {
		if desiredValue, exists := desired[key]; !exists || desiredValue != value {
			return false
		}
	}
	return true
}

// equalStringSlices compares two string slices for equality
func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (r *DHIS2InstanceReconciler) reconcilePostgreSQL(ctx context.Context, dhis2Instance *dhis2v1alpha1.DHIS2Instance) error {
	log := logf.FromContext(ctx)

	// Bootstrap profile: while the instance is loading its initial schema, the
	// PostgreSQL container runs with a temporarily raised CPU limit so the ~19k
	// index builds in the schema dump are not CFS-throttled to a small
	// CPU limit. It relaxes to the configured limits as soon as the DHIS2 API has answered.
	bootstrapProfile := bootstrapProfileFromEnv()
	bootstrapActive := postgresBootstrapActive(dhis2Instance, bootstrapProfile)
	if bootstrapActive {
		log.Info("PostgreSQL is running with the temporary bootstrap CPU profile",
			"cpuRequest", bootstrapProfile.PostgresCPURequest, "cpuLimit", bootstrapProfile.PostgresCPULimit)
	}

	// Default PostgreSQL storage class if not specified
	if dhis2Instance.Spec.DBVolume.StorageClass == "" {
		dhis2Instance.Spec.DBVolume.StorageClass = defaultDBStorageClass
		log.Info("No storage class specified for PostgreSQL, using default", "storageClass", defaultDBStorageClass)
	}

	// Validate storage class exists
	validatedStorageClass, err := r.validateStorageClass(ctx, dhis2Instance.Spec.DBVolume.StorageClass)
	if err != nil {
		log.Error(err, "Invalid storage class for PostgreSQL data volume", "storageClass", dhis2Instance.Spec.DBVolume.StorageClass)
		// We'll continue anyway but log the error
	} else {
		// Update the instance with the validated storage class if it was empty or different
		if validatedStorageClass != dhis2Instance.Spec.DBVolume.StorageClass {
			dhis2Instance.Spec.DBVolume.StorageClass = validatedStorageClass
		}
	}

	// Create a Secret to store the database password
	// Generate a random password if the secret doesn't exist
	password := ""
	foundSecret := &corev1.Secret{}
	secretErr := r.Get(ctx, types.NamespacedName{Name: dhis2Instance.Name + "-db-secret", Namespace: dhis2Instance.Namespace}, foundSecret)
	if secretErr != nil && errors.IsNotFound(secretErr) {
		// Secret doesn't exist, generate a new random password
		password, err = generateRandomPassword(20)
		if err != nil {
			return err
		}
	} else if secretErr != nil {
		return secretErr
	} else {
		// Secret exists, use the existing password
		password = string(foundSecret.Data["password"])
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dhis2Instance.Name + "-db-secret",
			Namespace: dhis2Instance.Namespace,
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			"password": []byte(password),
			"username": []byte(dhis2Instance.Spec.DB.Username),
			"database": []byte(dhis2Instance.Spec.DB.Database),
		},
	}

	if err := ctrl.SetControllerReference(dhis2Instance, secret, r.Scheme); err != nil {
		return err
	}

	// We already checked for the secret existence above, so we just need to create or update it
	if errors.IsNotFound(secretErr) {
		log.Info("Creating a new database secret")
		err = r.Create(ctx, secret)
		if err != nil {
			return err
		}
	} else if secretErr != nil {
		return secretErr
	} else {
		// Update existing secret if needed - check password, username, and database
		needUpdate := false
		if string(foundSecret.Data["password"]) != password {
			foundSecret.Data["password"] = []byte(password)
			needUpdate = true
		}
		// Always ensure username and database are present in the secret
		if string(foundSecret.Data["username"]) != dhis2Instance.Spec.DB.Username {
			foundSecret.Data["username"] = []byte(dhis2Instance.Spec.DB.Username)
			needUpdate = true
		}
		if string(foundSecret.Data["database"]) != dhis2Instance.Spec.DB.Database {
			foundSecret.Data["database"] = []byte(dhis2Instance.Spec.DB.Database)
			needUpdate = true
		}
		if needUpdate {
			err = r.Update(ctx, foundSecret)
			if err != nil {
				return err
			}
			log.Info("Updated database secret with password, username, and database")
		}
	}

	// Create PostgreSQL configuration ConfigMap
	postgresConfigMap := r.createPostgreSQLConfigMap(dhis2Instance, bootstrapActive, bootstrapProfile)
	if err := ctrl.SetControllerReference(dhis2Instance, postgresConfigMap, r.Scheme); err != nil {
		return err
	}

	foundConfigMap := &corev1.ConfigMap{}
	err = r.Get(ctx, types.NamespacedName{Name: postgresConfigMap.Name, Namespace: postgresConfigMap.Namespace}, foundConfigMap)
	if err != nil && errors.IsNotFound(err) {
		log.Info("Creating PostgreSQL config ConfigMap")
		err = r.Create(ctx, postgresConfigMap)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		// Update existing ConfigMap if needed
		foundConfigMap.Data = postgresConfigMap.Data
		err = r.Update(ctx, foundConfigMap)
		if err != nil {
			return err
		}
		log.Info("Updated PostgreSQL config ConfigMap")
	}

	// Create PostgreSQL StatefulSet
	statefulSet := r.createPostgreSQLStatefulSet(dhis2Instance)

	// Handle stopped state - scale PostgreSQL to 0 replicas if instance is stopped
	if dhis2Instance.Spec.Stopped {
		statefulSet.Spec.Replicas = int32Ptr(0)
		log.Info("Instance is stopped, scaling PostgreSQL StatefulSet to 0 replicas")
	}

	// Apply resource limits to PostgreSQL container if specified
	if dhis2Instance.Spec.ResourceLimits != nil && dhis2Instance.Spec.ResourceLimits.PostgreSQL != nil {
		if err := r.applyResourceLimits(&statefulSet.Spec.Template.Spec.Containers[0], dhis2Instance.Spec.ResourceLimits.PostgreSQL, dhis2Instance.Spec.ResourceRequestRatios); err != nil {
			log.Error(err, "Failed to apply resource limits to PostgreSQL container")
			return err
		}
		log.Info("Applied resource limits to PostgreSQL container", "limits", dhis2Instance.Spec.ResourceLimits.PostgreSQL)
	}

	// Raise CPU above the configured limits for the initial schema load only. Applied
	// after the configured limits so it wins, and only for CPU so the configured memory
	// shape is preserved.
	if bootstrapActive {
		if err := applyPostgresBootstrapProfile(&statefulSet.Spec.Template.Spec.Containers[0], bootstrapProfile); err != nil {
			log.Error(err, "Invalid bootstrap CPU values, falling back to configured limits PostgreSQL limits")
		}
	}

	// Add shared memory volume if configured
	if dhis2Instance.Spec.ResourceLimits != nil && dhis2Instance.Spec.ResourceLimits.PostgreSQL != nil && dhis2Instance.Spec.ResourceLimits.PostgreSQL.SharedMemory != "" {
		// Add volume mount to container
		statefulSet.Spec.Template.Spec.Containers[0].VolumeMounts = append(statefulSet.Spec.Template.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{
			Name:      "dshm",
			MountPath: "/dev/shm",
		})

		// Add volume to pod
		statefulSet.Spec.Template.Spec.Volumes = append(statefulSet.Spec.Template.Spec.Volumes, corev1.Volume{
			Name: "dshm",
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{
					Medium:    corev1.StorageMediumMemory,
					SizeLimit: &[]resource.Quantity{resource.MustParse(dhis2Instance.Spec.ResourceLimits.PostgreSQL.SharedMemory)}[0],
				},
			},
		})

		// Add init container to create pg_stat_tmp directory for stats_temp_directory
		// This prevents "stale statistics" errors by moving stats to RAM
		statefulSet.Spec.Template.Spec.InitContainers = append(statefulSet.Spec.Template.Spec.InitContainers, corev1.Container{
			Name:    "init-stats-dir",
			Image:   "busybox",
			Command: []string{"sh", "-c", "mkdir -p /dev/shm/pg_stat_tmp && chmod 1777 /dev/shm/pg_stat_tmp && chown 999:999 /dev/shm/pg_stat_tmp"},
			VolumeMounts: []corev1.VolumeMount{{
				Name:      "dshm",
				MountPath: "/dev/shm",
			}},
		})

		log.Info("Added shared memory volume to PostgreSQL container", "size", dhis2Instance.Spec.ResourceLimits.PostgreSQL.SharedMemory)
	} else {
		// Even without explicit SharedMemory config, add a default /dev/shm mount for stats_temp_directory
		// This prevents "stale statistics" errors during analytics by moving stats to RAM
		statefulSet.Spec.Template.Spec.Containers[0].VolumeMounts = append(statefulSet.Spec.Template.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{
			Name:      "dshm",
			MountPath: "/dev/shm",
		})

		// Add default 256Mi shared memory volume for stats collector
		statefulSet.Spec.Template.Spec.Volumes = append(statefulSet.Spec.Template.Spec.Volumes, corev1.Volume{
			Name: "dshm",
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{
					Medium:    corev1.StorageMediumMemory,
					SizeLimit: &[]resource.Quantity{resource.MustParse("256Mi")}[0],
				},
			},
		})

		// Add init container to create pg_stat_tmp directory
		statefulSet.Spec.Template.Spec.InitContainers = append(statefulSet.Spec.Template.Spec.InitContainers, corev1.Container{
			Name:    "init-stats-dir",
			Image:   "busybox",
			Command: []string{"sh", "-c", "mkdir -p /dev/shm/pg_stat_tmp && chmod 1777 /dev/shm/pg_stat_tmp && chown 999:999 /dev/shm/pg_stat_tmp"},
			VolumeMounts: []corev1.VolumeMount{{
				Name:      "dshm",
				MountPath: "/dev/shm",
			}},
		})

		log.Info("Added default shared memory volume (256Mi) for stats collector")
	}

	if err := ctrl.SetControllerReference(dhis2Instance, statefulSet, r.Scheme); err != nil {
		return err
	}

	// Clean up any existing Deployment (migration from Deployment to StatefulSet)
	existingDeployment := &appsv1.Deployment{}
	err = r.Get(ctx, types.NamespacedName{Name: dhis2Instance.Name + "-postgresql", Namespace: dhis2Instance.Namespace}, existingDeployment)
	if err == nil {
		// Deployment exists, delete it to migrate to StatefulSet
		log.Info("Migrating PostgreSQL from Deployment to StatefulSet, deleting old Deployment")
		if err := r.Delete(ctx, existingDeployment); err != nil {
			log.Error(err, "Failed to delete old PostgreSQL Deployment")
			return err
		}
	} else if !errors.IsNotFound(err) {
		return err
	}

	foundStatefulSet := &appsv1.StatefulSet{}
	err = r.Get(ctx, types.NamespacedName{Name: statefulSet.Name, Namespace: statefulSet.Namespace}, foundStatefulSet)
	if err != nil && errors.IsNotFound(err) {
		log.Info("Creating a new PostgreSQL StatefulSet")
		err = r.Create(ctx, statefulSet)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		foundStatefulSet.Spec.Replicas = statefulSet.Spec.Replicas
		foundStatefulSet.Spec.Template = statefulSet.Spec.Template
		err = r.Update(ctx, foundStatefulSet)
		if err != nil {
			return err
		}
	}

	// Create headless service for StatefulSet
	headlessService := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dhis2Instance.Name + "-postgresql",
			Namespace: dhis2Instance.Namespace,
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{
				"app": dhis2Instance.Name + "-postgresql",
			},
			Ports: []corev1.ServicePort{{
				Port: 5432,
				Name: "postgresql",
			}},
			ClusterIP: "None", // Headless service for StatefulSet
		},
	}

	if err := ctrl.SetControllerReference(dhis2Instance, headlessService, r.Scheme); err != nil {
		return err
	}

	foundService := &corev1.Service{}
	err = r.Get(ctx, types.NamespacedName{Name: headlessService.Name, Namespace: headlessService.Namespace}, foundService)
	if err != nil && errors.IsNotFound(err) {
		log.Info("Creating a new PostgreSQL headless service")
		err = r.Create(ctx, headlessService)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		foundService.Spec.Ports = headlessService.Spec.Ports
		foundService.Spec.Selector = headlessService.Spec.Selector
		// Update ClusterIP to make it headless if it wasn't before
		if foundService.Spec.ClusterIP != "None" {
			// Can't change ClusterIP of existing service, need to delete and recreate
			log.Info("Recreating PostgreSQL service as headless service")
			if err := r.Delete(ctx, foundService); err != nil {
				return err
			}
			err = r.Create(ctx, headlessService)
			if err != nil {
				return err
			}
		} else {
			err = r.Update(ctx, foundService)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// createPostgreSQLConfigMap creates a ConfigMap with PostgreSQL configuration.
// When bootstrap is true the load-window tuning from profile is folded in, so a
// brand-new instance gets it from its very first start.
func (r *DHIS2InstanceReconciler) createPostgreSQLConfigMap(dhis2Instance *dhis2v1alpha1.DHIS2Instance, bootstrap bool, profile BootstrapProfile) *corev1.ConfigMap {
	config := r.generatePostgreSQLConfig(dhis2Instance, bootstrap, profile)
	pgHbaConfig := r.generatePgHbaConfig()

	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dhis2Instance.Name + "-postgresql-config",
			Namespace: dhis2Instance.Namespace,
		},
		Data: map[string]string{
			"postgresql.conf": config,
			"pg_hba.conf":     pgHbaConfig,
		},
	}
}

// generatePostgreSQLConfig generates postgresql.conf content based on the instance configuration
func (r *DHIS2InstanceReconciler) generatePostgreSQLConfig(dhis2Instance *dhis2v1alpha1.DHIS2Instance, bootstrap bool, profile BootstrapProfile) string {
	// Default values optimized for DHIS2
	config := dhis2Instance.Spec.PostgresConfig

	var lines []string
	lines = append(lines, "# PostgreSQL configuration for DHIS2")
	lines = append(lines, "# Auto-generated by dhis2-operator")
	lines = append(lines, "")

	// JIT - important for PostgreSQL 12+ with DHIS2
	jit := "off"
	if config != nil && config.JIT != "" {
		jit = config.JIT
	}
	lines = append(lines, "jit = "+jit)

	// Max connections - default 100 is sufficient for most DHIS2 instances
	// and reduces memory overhead (each connection uses ~5-10MB)
	maxConnections := 100
	if config != nil && config.MaxConnections > 0 {
		maxConnections = config.MaxConnections
	}
	lines = append(lines, fmt.Sprintf("max_connections = %d", maxConnections))

	// Shared buffers - default to 128MB if not specified
	// This is PostgreSQL's default but being explicit helps with memory planning
	sharedBuffers := "128MB"
	if config != nil && config.SharedBuffers != "" {
		sharedBuffers = config.SharedBuffers
	}
	lines = append(lines, "shared_buffers = "+sharedBuffers)

	// Work mem - only set if specified
	if config != nil && config.WorkMem != "" {
		lines = append(lines, "work_mem = "+config.WorkMem)
	}

	// Maintenance work mem - only set if specified. During the bootstrap load
	// window it is raised, because the default 64MB forces the thousands of index
	// builds in a schema dump to spill and re-read constantly. A configured limit that
	// already asks for more keeps its own value.
	maintenanceWorkMem := ""
	if config != nil {
		maintenanceWorkMem = config.MaintenanceWorkMem
	}
	if bootstrap && bootstrapMemoryWins(profile.MaintenanceWorkMem, maintenanceWorkMem) {
		maintenanceWorkMem = profile.MaintenanceWorkMem
	}
	if maintenanceWorkMem != "" {
		lines = append(lines, "maintenance_work_mem = "+maintenanceWorkMem)
	}

	// Temp buffers - only set if specified
	if config != nil && config.TempBuffers != "" {
		lines = append(lines, "temp_buffers = "+config.TempBuffers)
	}

	// Effective cache size - only set if specified
	if config != nil && config.EffectiveCacheSize != "" {
		lines = append(lines, "effective_cache_size = "+config.EffectiveCacheSize)
	}

	// Checkpoint completion target
	checkpointTarget := "0.8"
	if config != nil && config.CheckpointCompletionTarget != "" {
		checkpointTarget = config.CheckpointCompletionTarget
	}
	lines = append(lines, "checkpoint_completion_target = "+checkpointTarget)

	// Synchronous commit
	syncCommit := "off"
	if config != nil && config.SynchronousCommit != "" {
		syncCommit = config.SynchronousCommit
	}
	lines = append(lines, "synchronous_commit = "+syncCommit)

	// WAL writer delay - only set if specified
	if config != nil && config.WalWriterDelay != "" {
		lines = append(lines, "wal_writer_delay = "+config.WalWriterDelay)
	}

	// Max WAL size - only set if specified
	if config != nil && config.MaxWalSize != "" {
		lines = append(lines, "max_wal_size = "+config.MaxWalSize)
	}

	// Min WAL size - only set if specified
	if config != nil && config.MinWalSize != "" {
		lines = append(lines, "min_wal_size = "+config.MinWalSize)
	}

	// Checkpoint timeout - only set if specified
	if config != nil && config.CheckpointTimeout != "" {
		lines = append(lines, "checkpoint_timeout = "+config.CheckpointTimeout)
	}

	// WAL buffers - only set if specified
	if config != nil && config.WalBuffers != "" {
		lines = append(lines, "wal_buffers = "+config.WalBuffers)
	}

	// Random page cost (SSD optimization)
	randomPageCost := "1.1"
	if config != nil && config.RandomPageCost != "" {
		randomPageCost = config.RandomPageCost
	}
	lines = append(lines, "random_page_cost = "+randomPageCost)

	// Timezone - only emitted when spec.timezone is set; an empty value keeps
	// the PostgreSQL built-in UTC default so existing instances are untouched.
	// PostgreSQL ships its own IANA zone database, so zone names resolve even
	// in slim images without system tzdata.
	if tz := resolvedTimezone(dhis2Instance); tz != "" {
		lines = append(lines, "")
		lines = append(lines, "# Instance timezone (spec.timezone)")
		lines = append(lines, fmt.Sprintf("timezone = '%s'", tz))
		lines = append(lines, fmt.Sprintf("log_timezone = '%s'", tz))
	}

	// Max locks per transaction - increased for analytics workloads
	maxLocks := 256
	if config != nil && config.MaxLocksPerTransaction > 0 {
		maxLocks = config.MaxLocksPerTransaction
	}
	lines = append(lines, fmt.Sprintf("max_locks_per_transaction = %d", maxLocks))

	// Track activity query size
	trackActivitySize := 8192
	if config != nil && config.TrackActivityQuerySize > 0 {
		trackActivitySize = config.TrackActivityQuerySize
	}
	lines = append(lines, fmt.Sprintf("track_activity_query_size = %d", trackActivitySize))

	// Timeout settings
	lines = append(lines, "")
	lines = append(lines, "# Timeout settings")

	// Statement timeout - default 0 (no timeout) for long-running analytics
	statementTimeout := "0"
	if config != nil && config.StatementTimeout != "" {
		statementTimeout = config.StatementTimeout
	}
	lines = append(lines, "statement_timeout = "+statementTimeout)

	// Lock timeout - default 0 (wait indefinitely)
	lockTimeout := "0"
	if config != nil && config.LockTimeout != "" {
		lockTimeout = config.LockTimeout
	}
	lines = append(lines, "lock_timeout = "+lockTimeout)

	// Idle in transaction session timeout - default 0 (disabled)
	idleInTransactionTimeout := "0"
	if config != nil && config.IdleInTransactionSessionTimeout != "" {
		idleInTransactionTimeout = config.IdleInTransactionSessionTimeout
	}
	lines = append(lines, "idle_in_transaction_session_timeout = "+idleInTransactionTimeout)

	// Parallel worker settings - reduced to prevent stats collector issues during analytics
	lines = append(lines, "")
	lines = append(lines, "# Parallel worker settings (reduced for analytics stability)")

	// Max parallel maintenance workers
	maxParallelMaintenance := 1
	if config != nil && config.MaxParallelMaintenanceWorkers > 0 {
		maxParallelMaintenance = config.MaxParallelMaintenanceWorkers
	}
	// The schema dump is essentially one long sequence of CREATE INDEX
	// statements; during the bootstrap window allow more parallel workers per
	// build so the raised CPU limit is actually used.
	if bootstrap && int(profile.MaxParallelMaintenanceWorkers) > maxParallelMaintenance {
		maxParallelMaintenance = int(profile.MaxParallelMaintenanceWorkers)
	}
	lines = append(lines, fmt.Sprintf("max_parallel_maintenance_workers = %d", maxParallelMaintenance))

	// Max parallel workers per gather
	maxParallelGather := 1
	if config != nil && config.MaxParallelWorkersPerGather > 0 {
		maxParallelGather = config.MaxParallelWorkersPerGather
	}
	lines = append(lines, fmt.Sprintf("max_parallel_workers_per_gather = %d", maxParallelGather))

	// Max parallel workers
	maxParallelWorkers := 2
	if config != nil && config.MaxParallelWorkers > 0 {
		maxParallelWorkers = config.MaxParallelWorkers
	}
	// The global pool must be at least as large as the per-build allowance, or
	// PostgreSQL silently caps the bootstrap bump back down again.
	if bootstrap && maxParallelWorkers < maxParallelMaintenance {
		maxParallelWorkers = maxParallelMaintenance
	}
	lines = append(lines, fmt.Sprintf("max_parallel_workers = %d", maxParallelWorkers))

	// Stats collector optimizations - fixes "stale statistics" issue during heavy analytics
	lines = append(lines, "")
	lines = append(lines, "# Stats collector optimizations (reduces load during analytics)")
	lines = append(lines, "track_io_timing = off")
	lines = append(lines, "track_functions = none")
	// Move stats temporary files to RAM-backed /dev/shm to avoid I/O bottleneck
	// This is crucial for preventing "stale statistics" errors during analytics
	lines = append(lines, "stats_temp_directory = '/dev/shm/pg_stat_tmp'")

	// Autovacuum tuning - reduce autovacuum activity during analytics
	lines = append(lines, "")
	lines = append(lines, "# Autovacuum tuning (reduces contention during analytics)")
	lines = append(lines, "autovacuum_max_workers = 2")
	lines = append(lines, "autovacuum_naptime = '1min'")
	lines = append(lines, "autovacuum_vacuum_cost_delay = '20ms'")
	lines = append(lines, "autovacuum_vacuum_cost_limit = 200")
	// Reduce logging noise from autovacuum
	lines = append(lines, "log_autovacuum_min_duration = 0")

	// Bootstrap load-window tuning. Only emitted while the instance is loading
	// its initial schema; it reverts on its own once ConditionDHIS2Ready is True
	// and the configured limits is applied again.
	if bootstrap {
		lines = append(lines, "")
		lines = append(lines, "# Schema-load bootstrap tuning (temporary - reverts once DHIS2 is ready)")
		lines = append(lines, fmt.Sprintf("effective_io_concurrency = %d", profile.EffectiveIOConcurrency))
	}

	// Listen on all addresses
	lines = append(lines, "")
	lines = append(lines, "# Network settings")
	lines = append(lines, "listen_addresses = '*'")

	return strings.Join(lines, "\n")
}

// generatePgHbaConfig generates pg_hba.conf content to allow pod network connections
func (r *DHIS2InstanceReconciler) generatePgHbaConfig() string {
	lines := make([]string, 0, 22)
	lines = append(lines, "# PostgreSQL Client Authentication Configuration")
	lines = append(lines, "# Auto-generated by dhis2-operator")
	lines = append(lines, "")
	lines = append(lines, "# TYPE  DATABASE        USER            ADDRESS                 METHOD")
	lines = append(lines, "")
	lines = append(lines, "# 'local' is for Unix domain socket connections only")
	lines = append(lines, "local   all             all                                     trust")
	lines = append(lines, "")
	lines = append(lines, "# IPv4 local connections:")
	lines = append(lines, "host    all             all             127.0.0.1/32            trust")
	lines = append(lines, "")
	lines = append(lines, "# IPv6 local connections:")
	lines = append(lines, "host    all             all             ::1/128                 trust")
	lines = append(lines, "")
	lines = append(lines, "# Allow connections from Kubernetes pod network (10.0.0.0/8)")
	lines = append(lines, "# This enables other pods in the cluster to connect to PostgreSQL")
	lines = append(lines, "host    all             all             10.0.0.0/8              md5")
	lines = append(lines, "")
	lines = append(lines, "# Allow replication connections from localhost")
	lines = append(lines, "local   replication     all                                     trust")
	lines = append(lines, "host    replication     all             127.0.0.1/32            trust")
	lines = append(lines, "host    replication     all             ::1/128                 trust")

	return strings.Join(lines, "\n")
}

// postgresContainerEnv builds the PostgreSQL container environment, adding
// TZ only when spec.timezone resolves to a valid IANA zone. The server-side
// timezone itself comes from the generated postgresql.conf; TZ aligns the
// container OS (log timestamps, client session display) with it.
func postgresContainerEnv(dhis2Instance *dhis2v1alpha1.DHIS2Instance) []corev1.EnvVar {
	env := []corev1.EnvVar{{
		Name:  "POSTGRES_DB",
		Value: dhis2Instance.Spec.DB.Database,
	}, {
		Name:  "POSTGRES_USER",
		Value: dhis2Instance.Spec.DB.Username,
	}, {
		Name: "POSTGRES_PASSWORD",
		ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: dhis2Instance.Name + "-db-secret",
				},
				Key: "password",
			},
		},
	}, {
		Name:  "PGDATA",
		Value: "/var/lib/postgresql/data/pgdata",
	}}
	if tz := resolvedTimezone(dhis2Instance); tz != "" {
		env = append(env, corev1.EnvVar{Name: "TZ", Value: tz})
	}
	return env
}

// createPostgreSQLStatefulSet creates a StatefulSet for PostgreSQL
func (r *DHIS2InstanceReconciler) createPostgreSQLStatefulSet(dhis2Instance *dhis2v1alpha1.DHIS2Instance) *appsv1.StatefulSet {
	// Determine node affinity based on SchedulingConfig
	// Default excluded nodes ensure local workers are never used for critical workloads
	var nodeAffinity *corev1.NodeAffinity
	var nodeSelector map[string]string

	if dhis2Instance.Spec.SchedulingConfig != nil {
		applyToPostgreSQL := dhis2Instance.Spec.SchedulingConfig.ApplyToPostgreSQL
		if applyToPostgreSQL == nil || *applyToPostgreSQL {
			nodeAffinity = r.buildNodeAffinity(dhis2Instance.Spec.SchedulingConfig, defaultExcludedNodes)
			nodeSelector = r.buildNodeSelector(dhis2Instance.Spec.SchedulingConfig)
		} else {
			nodeAffinity = r.buildNodeAffinity(nil, defaultExcludedNodes)
		}
	} else {
		nodeAffinity = r.buildNodeAffinity(nil, defaultExcludedNodes)
	}

	// Bias PostgreSQL toward the configured storage tier so the pod
	// co-locates with its network-attached volume target. Soft preference only.
	nodeAffinity = addPreferredStorageNodes(nodeAffinity, defaultPreferredStorageNodes)

	return &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dhis2Instance.Name + "-postgresql",
			Namespace: dhis2Instance.Namespace,
		},
		Spec: appsv1.StatefulSetSpec{
			ServiceName: dhis2Instance.Name + "-postgresql",
			Replicas:    int32Ptr(1),
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app": dhis2Instance.Name + "-postgresql",
				},
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						"app": dhis2Instance.Name + "-postgresql",
					},
				},
				Spec: corev1.PodSpec{
					// Apply node affinity from SchedulingConfig or use defaults,
					// plus same-datacenter co-location pod affinity so the
					// database stays in the datacenter of its DHIS2 app.
					Affinity:     r.buildInstanceAffinity(dhis2Instance, nodeAffinity),
					NodeSelector: nodeSelector,
					InitContainers: []corev1.Container{{
						Name:    "init-chown",
						Image:   "busybox",
						Command: []string{"sh", "-c", "chown -R 999:999 /var/lib/postgresql/data"},
						VolumeMounts: []corev1.VolumeMount{{
							Name:      "postgresql-data",
							MountPath: "/var/lib/postgresql/data",
						}},
					}},
					Containers: []corev1.Container{{
						Image: getPostgreSQLImage(dhis2Instance),
						Name:  "postgresql",
						Args:  []string{"-c", "config_file=/etc/postgresql/postgresql.conf", "-c", "hba_file=/etc/postgresql/pg_hba.conf"},
						Env:   postgresContainerEnv(dhis2Instance),
						Ports: []corev1.ContainerPort{{
							ContainerPort: 5432,
							Name:          "postgresql",
						}},
						VolumeMounts: []corev1.VolumeMount{{
							Name:      "postgresql-data",
							MountPath: "/var/lib/postgresql/data",
						}, {
							Name:      "postgresql-config",
							MountPath: "/etc/postgresql/postgresql.conf",
							SubPath:   "postgresql.conf",
						}, {
							Name:      "postgresql-config",
							MountPath: "/etc/postgresql/pg_hba.conf",
							SubPath:   "pg_hba.conf",
						}},
						// StartupProbe: TCP socket check on 5432 — postmaster binds the port
						// immediately when it starts, even while WAL crash recovery is running.
						// This lets the container be marked "started" quickly; readiness still
						// gates traffic via pg_isready until recovery completes. This avoids
						// noisy "rejecting connections" warnings and the 60-min ceiling that
						// would otherwise cause very large DBs to restart mid-recovery.
						StartupProbe: &corev1.Probe{
							ProbeHandler: corev1.ProbeHandler{
								TCPSocket: &corev1.TCPSocketAction{
									Port: intstr.FromInt(5432),
								},
							},
							InitialDelaySeconds: 10,
							PeriodSeconds:       10,
							TimeoutSeconds:      5,
							FailureThreshold:    60, // 60 * 10s = 10 minutes for postmaster to bind port 5432
						},
						// ReadinessProbe: pg_isready — removes pod from Service endpoints while
						// PG is in crash recovery ("rejecting connections"). Accepts traffic
						// only when PG is truly ready.
						ReadinessProbe: &corev1.Probe{
							ProbeHandler: corev1.ProbeHandler{
								Exec: &corev1.ExecAction{
									Command: []string{"pg_isready", "-U", dhis2Instance.Spec.DB.Username, "-d", dhis2Instance.Spec.DB.Database},
								},
							},
							InitialDelaySeconds: 5,
							PeriodSeconds:       5,
							TimeoutSeconds:      3,
							FailureThreshold:    3,
						},
						// LivenessProbe: TCP socket check — detects a dead postmaster without
						// killing a healthy one that is still replaying WAL. Using pg_isready
						// here would false-positive during recovery and trigger restart loops.
						LivenessProbe: &corev1.Probe{
							ProbeHandler: corev1.ProbeHandler{
								TCPSocket: &corev1.TCPSocketAction{
									Port: intstr.FromInt(5432),
								},
							},
							InitialDelaySeconds: 30,
							PeriodSeconds:       10,
							TimeoutSeconds:      5,
							FailureThreshold:    6, // 6 * 10s = 60s of socket failure before restart
						},
					}},
					Volumes: []corev1.Volume{{
						Name: "postgresql-config",
						VolumeSource: corev1.VolumeSource{
							ConfigMap: &corev1.ConfigMapVolumeSource{
								LocalObjectReference: corev1.LocalObjectReference{
									Name: dhis2Instance.Name + "-postgresql-config",
								},
							},
						},
					}},
				},
			},
			VolumeClaimTemplates: []corev1.PersistentVolumeClaim{{
				ObjectMeta: metav1.ObjectMeta{
					Name: "postgresql-data",
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{
						corev1.ReadWriteOnce,
					},
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceStorage: resource.MustParse(dhis2Instance.Spec.DBVolume.Size),
						},
					},
					StorageClassName: storageClassNamePtr(dhis2Instance.Spec.DBVolume.StorageClass),
				},
			}},
		},
	}
}

// wildcardTLSSecretName returns the TLS secret holding the wildcard certificate
// for hosts under defaultDomain: WILDCARD_TLS_SECRET when set, otherwise the
// domain with dots replaced by dashes plus "-wildcard-tls".
func wildcardTLSSecretName(defaultDomain string) string {
	if name := os.Getenv("WILDCARD_TLS_SECRET"); name != "" {
		return name
	}
	return strings.ReplaceAll(defaultDomain, ".", "-") + "-wildcard-tls"
}

// labelTrue is the string value Kubernetes labels and annotations use for true.
const labelTrue = "true"

func int32Ptr(i int32) *int32 { return &i }

// Helper function to apply resource limits to a container
func (r *DHIS2InstanceReconciler) applyResourceLimits(container *corev1.Container, componentLimits *dhis2v1alpha1.ComponentResourceLimits, ratioConfig *dhis2v1alpha1.RequestRatioConfig) error {
	if componentLimits == nil {
		return nil
	}

	// Apply explicit resource requests
	if componentLimits.Requests != nil {
		if container.Resources.Requests == nil {
			container.Resources.Requests = make(corev1.ResourceList)
		}

		if componentLimits.Requests.CPU != "" {
			cpuQuantity, err := resource.ParseQuantity(componentLimits.Requests.CPU)
			if err != nil {
				return fmt.Errorf("invalid CPU request value '%s': %w", componentLimits.Requests.CPU, err)
			}
			container.Resources.Requests[corev1.ResourceCPU] = cpuQuantity
		}

		if componentLimits.Requests.Memory != "" {
			memoryQuantity, err := resource.ParseQuantity(componentLimits.Requests.Memory)
			if err != nil {
				return fmt.Errorf("invalid memory request value '%s': %w", componentLimits.Requests.Memory, err)
			}
			container.Resources.Requests[corev1.ResourceMemory] = memoryQuantity
		}
	}

	// Apply resource limits
	if componentLimits.Limits != nil {
		if container.Resources.Limits == nil {
			container.Resources.Limits = make(corev1.ResourceList)
		}

		if componentLimits.Limits.CPU != "" {
			cpuQuantity, err := resource.ParseQuantity(componentLimits.Limits.CPU)
			if err != nil {
				return fmt.Errorf("invalid CPU limit value '%s': %w", componentLimits.Limits.CPU, err)
			}
			container.Resources.Limits[corev1.ResourceCPU] = cpuQuantity
		}

		if componentLimits.Limits.Memory != "" {
			memoryQuantity, err := resource.ParseQuantity(componentLimits.Limits.Memory)
			if err != nil {
				return fmt.Errorf("invalid memory limit value '%s': %w", componentLimits.Limits.Memory, err)
			}
			container.Resources.Limits[corev1.ResourceMemory] = memoryQuantity
		}
	}

	// Auto-calculate requests from limits when requests are not explicitly set
	if componentLimits.Limits != nil {
		cpuRatio, memRatio := utils.DefaultCPURequestRatio, utils.DefaultMemoryRequestRatio
		if ratioConfig != nil {
			if ratioConfig.CPURatio != "" {
				if v, err := strconv.ParseFloat(ratioConfig.CPURatio, 64); err == nil {
					cpuRatio = v
				}
			}
			if ratioConfig.MemoryRatio != "" {
				if v, err := strconv.ParseFloat(ratioConfig.MemoryRatio, 64); err == nil {
					memRatio = v
				}
			}
		}

		needCPU := (componentLimits.Requests == nil || componentLimits.Requests.CPU == "") && componentLimits.Limits.CPU != ""
		needMem := (componentLimits.Requests == nil || componentLimits.Requests.Memory == "") && componentLimits.Limits.Memory != ""

		if needCPU || needMem {
			calcCPU, calcMem := utils.CalculateRequestsFromLimits(
				componentLimits.Limits.CPU, componentLimits.Limits.Memory,
				cpuRatio, memRatio,
			)

			if container.Resources.Requests == nil {
				container.Resources.Requests = make(corev1.ResourceList)
			}

			if needCPU && calcCPU != "" {
				cpuQuantity, err := resource.ParseQuantity(calcCPU)
				if err != nil {
					return fmt.Errorf("invalid calculated CPU request value '%s': %w", calcCPU, err)
				}
				container.Resources.Requests[corev1.ResourceCPU] = cpuQuantity
			}

			if needMem && calcMem != "" {
				memQuantity, err := resource.ParseQuantity(calcMem)
				if err != nil {
					return fmt.Errorf("invalid calculated memory request value '%s': %w", calcMem, err)
				}
				container.Resources.Requests[corev1.ResourceMemory] = memQuantity
			}
		}
	}

	return nil
}

// Helper function to apply storage limits to a PVC
func (r *DHIS2InstanceReconciler) applyStorageLimits(pvc *corev1.PersistentVolumeClaim, storageLimit string) error {
	if storageLimit == "" {
		return nil
	}

	storageQuantity, err := resource.ParseQuantity(storageLimit)
	if err != nil {
		return fmt.Errorf("invalid storage limit value '%s': %w", storageLimit, err)
	}

	pvc.Spec.Resources.Requests[corev1.ResourceStorage] = storageQuantity
	return nil
}

// validateStorageClass checks if a storage class exists in the cluster.
// If the storage class is empty, it will use the cluster default storage class.
// If no default is found, it falls back to the configured default database
// storage class (DEFAULT_DB_STORAGE_CLASS; empty means the Kubernetes
// cluster default applies at PVC admission).
func (r *DHIS2InstanceReconciler) validateStorageClass(ctx context.Context, storageClassName string) (string, error) {
	fallbackStorageClass := defaultDBStorageClass

	// If no storage class is specified, detect from cluster or use fallback
	if storageClassName == "" {
		storageClassList := &storagev1.StorageClassList{}
		if err := r.List(ctx, storageClassList); err != nil {
			// Cannot list storage classes, use fallback
			return fallbackStorageClass, nil
		}

		// Provisioners that are not suitable for production workloads
		// local-path only runs on control-plane nodes and lacks replication
		unsuitableProvisioners := map[string]bool{
			"rancher.io/local-path": true,
		}

		// Find the annotated default storage class, skipping unsuitable provisioners
		for _, sc := range storageClassList.Items {
			if sc.Annotations["storageclass.kubernetes.io/is-default-class"] == labelTrue {
				if unsuitableProvisioners[sc.Provisioner] {
					continue
				}
				return sc.Name, nil
			}
		}

		// No default found, use fallback
		return fallbackStorageClass, nil
	}

	// Validate the specified storage class exists
	storageClass := &storagev1.StorageClass{}
	err := r.Get(ctx, types.NamespacedName{Name: storageClassName}, storageClass)
	if err != nil {
		if errors.IsNotFound(err) {
			return "", fmt.Errorf("storage class '%s' not found", storageClassName)
		}
		return "", fmt.Errorf("error checking storage class '%s': %w", storageClassName, err)
	}
	return storageClassName, nil
}

// buildNodeAffinity creates a NodeAffinity configuration based on SchedulingConfig
// This function handles allowedNodes, excludedNodes, and preferredNodes to build
// proper Kubernetes node affinity rules for pod scheduling.
func (r *DHIS2InstanceReconciler) buildNodeAffinity(schedulingConfig *dhis2v1alpha1.SchedulingConfig, defaultExcludedNodes []string) *corev1.NodeAffinity {
	if schedulingConfig == nil {
		// Return default affinity that excludes local workers and prefers nodes without disk pressure
		nodeAffinity := &corev1.NodeAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.PreferredSchedulingTerm{
				{
					Weight: 100,
					Preference: corev1.NodeSelectorTerm{
						MatchExpressions: []corev1.NodeSelectorRequirement{
							{
								Key:      "node.kubernetes.io/disk-pressure",
								Operator: corev1.NodeSelectorOpDoesNotExist,
							},
						},
					},
				},
			},
		}

		// Apply default excluded nodes if provided
		if len(defaultExcludedNodes) > 0 {
			nodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{
				NodeSelectorTerms: []corev1.NodeSelectorTerm{
					{
						MatchExpressions: []corev1.NodeSelectorRequirement{
							{
								Key:      "kubernetes.io/hostname",
								Operator: corev1.NodeSelectorOpNotIn,
								Values:   defaultExcludedNodes,
							},
						},
					},
				},
			}
		}

		return nodeAffinity
	}

	nodeAffinity := &corev1.NodeAffinity{}

	// Build required node selector terms
	var requiredExpressions []corev1.NodeSelectorRequirement

	// Add allowedNodes as a required constraint (must be scheduled on these nodes)
	if len(schedulingConfig.AllowedNodes) > 0 {
		requiredExpressions = append(requiredExpressions, corev1.NodeSelectorRequirement{
			Key:      "kubernetes.io/hostname",
			Operator: corev1.NodeSelectorOpIn,
			Values:   schedulingConfig.AllowedNodes,
		})
	}

	// Add excludedNodes as a required constraint (must NOT be scheduled on these nodes)
	excludedNodes := schedulingConfig.ExcludedNodes
	if len(excludedNodes) == 0 && len(defaultExcludedNodes) > 0 {
		excludedNodes = defaultExcludedNodes
	}
	if len(excludedNodes) > 0 {
		requiredExpressions = append(requiredExpressions, corev1.NodeSelectorRequirement{
			Key:      "kubernetes.io/hostname",
			Operator: corev1.NodeSelectorOpNotIn,
			Values:   excludedNodes,
		})
	}

	// Set required during scheduling if we have any required expressions
	if len(requiredExpressions) > 0 {
		nodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{
				{
					MatchExpressions: requiredExpressions,
				},
			},
		}
	}

	// Build preferred scheduling terms
	var preferredTerms []corev1.PreferredSchedulingTerm

	// Always prefer nodes without disk pressure
	preferredTerms = append(preferredTerms, corev1.PreferredSchedulingTerm{
		Weight: 100,
		Preference: corev1.NodeSelectorTerm{
			MatchExpressions: []corev1.NodeSelectorRequirement{
				{
					Key:      "node.kubernetes.io/disk-pressure",
					Operator: corev1.NodeSelectorOpDoesNotExist,
				},
			},
		},
	})

	// Add preferredNodes if specified
	if len(schedulingConfig.PreferredNodes) > 0 {
		weight := int32(50)
		if schedulingConfig.PreferredWeight > 0 {
			weight = schedulingConfig.PreferredWeight
		}
		preferredTerms = append(preferredTerms, corev1.PreferredSchedulingTerm{
			Weight: weight,
			Preference: corev1.NodeSelectorTerm{
				MatchExpressions: []corev1.NodeSelectorRequirement{
					{
						Key:      "kubernetes.io/hostname",
						Operator: corev1.NodeSelectorOpIn,
						Values:   schedulingConfig.PreferredNodes,
					},
				},
			},
		})
	}

	nodeAffinity.PreferredDuringSchedulingIgnoredDuringExecution = preferredTerms

	return nodeAffinity
}

// buildNodeSelector creates a nodeSelector map from SchedulingConfig
func (r *DHIS2InstanceReconciler) buildNodeSelector(schedulingConfig *dhis2v1alpha1.SchedulingConfig) map[string]string {
	if schedulingConfig == nil || len(schedulingConfig.NodeSelector) == 0 {
		return nil
	}
	return schedulingConfig.NodeSelector
}

// buildInstanceAffinity wraps a component's NodeAffinity into the full
// instance Affinity. On top of the node-level constraints it injects the
// same-datacenter co-location constraints (required pod affinity on
// topology.kubernetes.io/zone plus the zone-label node requirement) so that
// DHIS2, PostgreSQL and Redis all schedule in one datacenter, avoiding
// cross-datacenter latency. Co-location is skipped when it is disabled via
// SchedulingConfig.DisableColocation or when the instance pins its placement
// explicitly (allowedNodes/preferredNodes/nodeSelector), so well-placed
// pinned instances are never force-rolled.
func (r *DHIS2InstanceReconciler) buildInstanceAffinity(dhis2Instance *dhis2v1alpha1.DHIS2Instance, nodeAffinity *corev1.NodeAffinity) *corev1.Affinity {
	affinity := &corev1.Affinity{NodeAffinity: nodeAffinity}
	cfg := dhis2Instance.Spec.SchedulingConfig
	if utils.ColocationEnabled(cfg) && !utils.HasExplicitPlacement(cfg) {
		affinity.NodeAffinity = utils.RequireZoneLabel(nodeAffinity)
		affinity.PodAffinity = utils.BuildColocationPodAffinity(utils.InstanceAppLabels(dhis2Instance.Name))
	}
	return affinity
}

// addPreferredStorageNodes returns a NodeAffinity with an additional preferred
// scheduling term that biases PostgreSQL pods toward the cluster's
// storage-tier nodes (PREFERRED_STORAGE_NODES). The bias co-locates the pod
// with its network-attached storage volume target, minimising cross-node
// storage traffic.
//
// The added term is purely preferred (weight 80) so it never blocks scheduling
// when the storage tier is unavailable. If the caller already supplied a
// hostname-based preferred term (e.g. via SchedulingConfig.PreferredNodes), the
// existing term is left untouched to honour user intent.
func addPreferredStorageNodes(na *corev1.NodeAffinity, nodes []string) *corev1.NodeAffinity {
	if len(nodes) == 0 {
		return na
	}
	if na == nil {
		na = &corev1.NodeAffinity{}
	}
	// Don't override an existing user-managed hostname preference.
	for _, term := range na.PreferredDuringSchedulingIgnoredDuringExecution {
		for _, expr := range term.Preference.MatchExpressions {
			if expr.Key == "kubernetes.io/hostname" && expr.Operator == corev1.NodeSelectorOpIn {
				return na
			}
		}
	}
	na.PreferredDuringSchedulingIgnoredDuringExecution = append(
		na.PreferredDuringSchedulingIgnoredDuringExecution,
		corev1.PreferredSchedulingTerm{
			Weight: 80,
			Preference: corev1.NodeSelectorTerm{
				MatchExpressions: []corev1.NodeSelectorRequirement{
					{
						Key:      "kubernetes.io/hostname",
						Operator: corev1.NodeSelectorOpIn,
						Values:   nodes,
					},
				},
			},
		},
	)
	return na
}

// getPostgreSQLImage returns the PostGIS Docker image to use for PostgreSQL.
// If PostgreSQLVersion is explicitly set in the spec, it uses that version.
// Otherwise, it defaults to "14-3.5-alpine" (hardened image with 0 critical CVEs).
// This allows gradual migration: existing instances can pin their version via
// spec.postgresqlVersion, new instances automatically use the hardened image.
func getPostgreSQLImage(dhis2Instance *dhis2v1alpha1.DHIS2Instance) string {
	// Use explicitly configured version if set
	if dhis2Instance.Spec.PostgreSQLVersion != "" {
		return "postgis/postgis:" + dhis2Instance.Spec.PostgreSQLVersion
	}
	// Default to 14-3.5-alpine (hardened, 0 critical CVEs as of 2026-07-24)
	// Upgraded from 14-3.4-alpine which had 77 critical CVEs (Trivy scan)
	return "postgis/postgis:14-3.5-alpine"
}

// ensureSchemaDumpsSeeded creates and seeds the dhis2-schema-dumps PVC in the given
// namespace. It reads dump files from the operator's central PVC (mounted at /schema-dumps)
// and uses a ConfigMap + Job to transfer them to the namespace-local PVC.
// This is non-blocking: if seeding fails, the instance falls back to Flyway.
func (r *DHIS2InstanceReconciler) ensureSchemaDumpsSeeded(ctx context.Context, log logr.Logger, namespace string) error {
	const (
		pvcName          = "dhis2-schema-dumps"
		configMapName    = "dhis2-schema-dumps-seed"
		jobName          = "dhis2-schema-seed"
		centralMountPath = "/schema-dumps"
		seededLabel      = "dhis2.yalim.cloud/seeded"
	)

	// Step 1: Ensure the PVC exists
	pvc := &corev1.PersistentVolumeClaim{}
	if err := r.Get(ctx, types.NamespacedName{Name: pvcName, Namespace: namespace}, pvc); err != nil {
		if !errors.IsNotFound(err) {
			return err
		}
		// Create the PVC (RWX so seed jobs and instances can share it)
		pvc = &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name:      pvcName,
				Namespace: namespace,
				Labels: map[string]string{
					"app.kubernetes.io/managed-by": "dhis2-operator",
					"purpose":                      "schema-dumps",
				},
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
				StorageClassName: storageClassNamePtr(defaultDataStorageClass),
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceStorage: resource.MustParse("1Gi"),
					},
				},
			},
		}
		if err := r.Create(ctx, pvc); err != nil {
			log.Error(err, "Failed to create schema-dumps PVC", "namespace", namespace)
			return err
		}
		log.Info("Created schema-dumps PVC", "namespace", namespace)
	}

	// Step 2: If already seeded, nothing to do
	if pvc.Labels[seededLabel] == labelTrue {
		return nil
	}

	// Step 3: Check if seeding Job already exists/running
	existingJob := &batchv1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: jobName, Namespace: namespace}, existingJob); err == nil {
		// Job exists — check if completed
		if existingJob.Status.Succeeded > 0 {
			// Job completed — label PVC as seeded and clean up
			pvc.Labels[seededLabel] = labelTrue
			if err := r.Update(ctx, pvc); err != nil {
				return err
			}
			// Clean up Job and ConfigMap
			_ = r.Delete(ctx, existingJob, client.PropagationPolicy(metav1.DeletePropagationBackground))
			cm := &corev1.ConfigMap{}
			if err := r.Get(ctx, types.NamespacedName{Name: configMapName, Namespace: namespace}, cm); err == nil {
				_ = r.Delete(ctx, cm)
			}
			log.Info("Schema dumps seeded successfully", "namespace", namespace)
			return nil
		}
		// Job still running — wait
		log.Info("Schema seeding Job in progress", "namespace", namespace)
		return nil
	}

	// Step 4: Read dump files from central PVC (mounted in operator pod)
	entries, err := os.ReadDir(centralMountPath)
	if err != nil {
		log.Info("Central schema-dumps PVC not mounted or empty, skipping auto-seed", "path", centralMountPath)
		return nil // Not an error — operator may not have the PVC mounted yet
	}

	cmData := make(map[string][]byte)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		content, err := os.ReadFile(centralMountPath + "/" + entry.Name())
		if err != nil {
			log.Error(err, "Failed to read dump file", "file", entry.Name())
			continue
		}
		cmData[entry.Name()] = content
	}

	if len(cmData) == 0 {
		log.Info("No schema dumps found in central PVC, skipping auto-seed")
		return nil
	}

	// Step 5: Create ConfigMap with dump data
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      configMapName,
			Namespace: namespace,
			Labels:    map[string]string{"app.kubernetes.io/managed-by": "dhis2-operator"},
		},
		BinaryData: cmData,
	}
	if err := r.Create(ctx, cm); err != nil {
		if !errors.IsAlreadyExists(err) {
			log.Error(err, "Failed to create seed ConfigMap", "namespace", namespace)
			return err
		}
	}

	// Step 6: Create seeding Job
	backoffLimit := int32(3)
	ttl := int32(300) // Clean up 5 min after completion
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName,
			Namespace: namespace,
			Labels:    map[string]string{"app.kubernetes.io/managed-by": "dhis2-operator"},
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoffLimit,
			TTLSecondsAfterFinished: &ttl,
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{
						{
							Name:    "seed",
							Image:   "busybox:1.36",
							Command: []string{"sh", "-c", schemaSeedCommand},
							VolumeMounts: []corev1.VolumeMount{
								{Name: "seed-data", MountPath: "/seed-data", ReadOnly: true},
								{Name: "schema-dumps", MountPath: "/schema-dumps"},
							},
						},
					},
					Volumes: []corev1.Volume{
						{
							Name: "seed-data",
							VolumeSource: corev1.VolumeSource{
								ConfigMap: &corev1.ConfigMapVolumeSource{
									LocalObjectReference: corev1.LocalObjectReference{Name: configMapName},
								},
							},
						},
						{
							Name: "schema-dumps",
							VolumeSource: corev1.VolumeSource{
								PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
									ClaimName: pvcName,
								},
							},
						},
					},
				},
			},
		},
	}
	if err := r.Create(ctx, job); err != nil {
		if !errors.IsAlreadyExists(err) {
			log.Error(err, "Failed to create seeding Job", "namespace", namespace)
			return err
		}
	}
	log.Info("Created schema seeding Job", "namespace", namespace, "dumps", len(cmData))
	return nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *DHIS2InstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&dhis2v1alpha1.DHIS2Instance{}).
		Owns(&appsv1.Deployment{}).
		Owns(&appsv1.StatefulSet{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Secret{}).
		Owns(&corev1.ConfigMap{}).
		Named("dhis2instance").
		Complete(r)
}
