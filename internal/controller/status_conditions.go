// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"context"
	"fmt"
	"net/http"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

// Condition types reported on DHIS2Instance.Status.Conditions.
// External orchestrators (a metadata package installer, monitoring)
// rely on these to know when an instance is safe to configure via the DHIS2 API.
const (
	// ConditionDatabaseReady is True when the PostgreSQL StatefulSet has at
	// least one ready replica.
	ConditionDatabaseReady = "DatabaseReady"

	// ConditionDHIS2Ready is True when the DHIS2 web application responds on
	// its service port, i.e. Tomcat is up and first-boot Flyway migrations
	// have completed.
	ConditionDHIS2Ready = "DHIS2Ready"

	// ConditionReady is the summary condition: True when both DatabaseReady
	// and DHIS2Ready are True.
	ConditionReady = "Ready"

	// ConditionPostgresBootstrapRelaxed is a one-way latch: it is set the first
	// time the DHIS2 API answers and is never set back to False. It exists because
	// the temporary bootstrap CPU profile is a PostgreSQL pod template mutation,
	// and applying or removing it restarts the database. See postgresBootstrapActive
	// for the loop that this breaks.
	ConditionPostgresBootstrapRelaxed = "PostgresBootstrapRelaxed"
)

// readinessRequeueInterval controls how often we re-probe an instance that is
// not yet Ready. DHIS2 first boot (Flyway) can take many minutes, so polling
// every 30s keeps status fresh without hammering the API.
const readinessRequeueInterval = 30 * time.Second

// dhis2ProbeTimeout bounds the HTTP readiness probe so a hung instance cannot
// stall the reconcile loop.
const dhis2ProbeTimeout = 5 * time.Second

// defaultDHIS2Probe performs an HTTP GET against the DHIS2 service and returns
// the HTTP status code. A transport-level error (connection refused, timeout)
// means Tomcat is not listening yet.
// msgInstanceStopped is the condition message for a stopped instance.
const msgInstanceStopped = "Instance is stopped (scaled to zero)"

// reasonInstanceStopped is the condition reason for a stopped instance.
const reasonInstanceStopped = "InstanceStopped"

func defaultDHIS2Probe(url string) (int, error) {
	client := &http.Client{
		Timeout: dhis2ProbeTimeout,
		// Do not follow redirects: a 302 to the login page is itself proof
		// that the web application is deployed and serving requests.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Get(url)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, nil
}

// isDatabaseReady reports whether the PostgreSQL StatefulSet has at least one
// ready replica.
func isDatabaseReady(sts *appsv1.StatefulSet) bool {
	if sts == nil {
		return false
	}
	return sts.Status.ReadyReplicas >= 1
}

// isDHIS2HTTPReady interprets the result of the readiness probe. Any
// application-level response (200 OK, 302 redirect to login, 401/403 auth
// challenge) proves the DHIS2 webapp is deployed and Flyway has completed.
// 404 (webapp not yet deployed) and 5xx (Tomcat up but app failing) are not
// ready, and neither is any transport error.
func isDHIS2HTTPReady(statusCode int, probeErr error) bool {
	if probeErr != nil {
		return false
	}
	switch statusCode {
	case http.StatusOK, http.StatusFound, http.StatusMovedPermanently,
		http.StatusUnauthorized, http.StatusForbidden:
		return true
	default:
		return false
	}
}

// dhis2ProbeURL builds the in-cluster URL of the DHIS2 service for an instance.
// The operator reaches the ClusterIP service directly; /api/system/info is the
// canonical liveness endpoint documented by DHIS2.
func dhis2ProbeURL(instance *dhis2v1alpha1.DHIS2Instance) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:8080/api/system/info", instance.Name, instance.Namespace)
}

// reconcileStatusConditions computes and persists the readiness conditions for
// the instance. It returns a requeue result while the instance is not yet
// Ready so that HTTP-level readiness (invisible to the informer cache) is
// eventually observed.
func (r *DHIS2InstanceReconciler) reconcileStatusConditions(ctx context.Context, instance *dhis2v1alpha1.DHIS2Instance) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var dbReady, dhis2Ready bool
	var dbReason, dbMessage, dhis2Reason, dhis2Message string

	if instance.Spec.Stopped {
		dbReason, dbMessage = reasonInstanceStopped, msgInstanceStopped
		dhis2Reason, dhis2Message = reasonInstanceStopped, msgInstanceStopped
	} else {
		// DatabaseReady: PostgreSQL StatefulSet has a ready replica
		sts := &appsv1.StatefulSet{}
		err := r.Get(ctx, types.NamespacedName{Name: instance.Name + "-postgresql", Namespace: instance.Namespace}, sts)
		switch {
		case err == nil && isDatabaseReady(sts):
			dbReady = true
			dbReason, dbMessage = "PostgreSQLReady", "PostgreSQL StatefulSet has ready replicas"
		case err == nil:
			dbReason, dbMessage = "PostgreSQLNotReady", "PostgreSQL StatefulSet has no ready replicas"
		case errors.IsNotFound(err):
			dbReason, dbMessage = "PostgreSQLNotFound", "PostgreSQL StatefulSet not created yet"
		default:
			return ctrl.Result{}, err
		}

		// DHIS2Ready: only probe once the database is up (DHIS2 cannot start without it)
		if dbReady {
			probe := r.DHIS2Probe
			if probe == nil {
				probe = defaultDHIS2Probe
			}
			statusCode, probeErr := probe(dhis2ProbeURL(instance))
			if isDHIS2HTTPReady(statusCode, probeErr) {
				dhis2Ready = true
				dhis2Reason = "APIResponding"
				dhis2Message = fmt.Sprintf("DHIS2 API responded with HTTP %d", statusCode)
			} else if probeErr != nil {
				dhis2Reason = "APINotResponding"
				dhis2Message = "DHIS2 API not reachable yet (Tomcat starting or Flyway migrations running)"
			} else {
				dhis2Reason = "APINotReady"
				dhis2Message = fmt.Sprintf("DHIS2 API returned HTTP %d (webapp still deploying)", statusCode)
			}
		} else {
			dhis2Reason, dhis2Message = "WaitingForDatabase", "Waiting for PostgreSQL to become ready"
		}
	}

	ready := dbReady && dhis2Ready
	readyReason := "InstanceReady"
	readyMessage := "DHIS2 instance is fully operational"
	if !ready {
		readyReason = "ComponentsNotReady"
		readyMessage = "One or more components are not ready"
		if instance.Spec.Stopped {
			readyReason = reasonInstanceStopped
			readyMessage = msgInstanceStopped
		}
	}

	// Latch the bootstrap relaxation the first time the API answers. Doing it here,
	// in the same status write that flips DHIS2Ready, guarantees the relaxation is
	// already persisted before the reconciler lowers the PostgreSQL CPU template and
	// restarts the pod - which is the event that would otherwise flip DHIS2Ready back
	// to False and re-arm the profile forever.
	changed := setBootstrapRelaxedLatch(&instance.Status.Conditions, dhis2Ready, instance.Generation)
	for _, c := range []metav1.Condition{
		newCondition(ConditionDatabaseReady, dbReady, dbReason, dbMessage, instance.Generation),
		newCondition(ConditionDHIS2Ready, dhis2Ready, dhis2Reason, dhis2Message, instance.Generation),
		newCondition(ConditionReady, ready, readyReason, readyMessage, instance.Generation),
	} {
		if meta.SetStatusCondition(&instance.Status.Conditions, c) {
			changed = true
		}
	}

	if changed {
		if err := r.Status().Update(ctx, instance); err != nil {
			if errors.IsConflict(err) {
				// Another reconcile updated the object; retry shortly
				return ctrl.Result{RequeueAfter: time.Second}, nil
			}
			log.Error(err, "Failed to update DHIS2Instance status conditions")
			return ctrl.Result{}, err
		}
		log.Info("Updated DHIS2Instance readiness conditions",
			"databaseReady", dbReady, "dhis2Ready", dhis2Ready, "ready", ready)
	}

	// Keep polling while not ready and not intentionally stopped: HTTP
	// readiness transitions generate no Kubernetes events to wake us up.
	if !ready && !instance.Spec.Stopped {
		return ctrl.Result{RequeueAfter: readinessRequeueInterval}, nil
	}
	return ctrl.Result{}, nil
}

// setBootstrapRelaxedLatch records the one-way PostgresBootstrapRelaxed condition
// once the DHIS2 API has answered, and reports whether the condition slice changed.
//
// It deliberately never writes the condition as False: a latch that can be cleared
// is just another name for the restart loop described on postgresBootstrapActive.
// Once written it survives every later transition of DHIS2Ready, which is what keeps
// the reconciler from raising the PostgreSQL CPU template again after the relaxation
// restart made the application briefly unresponsive.
func setBootstrapRelaxedLatch(conditions *[]metav1.Condition, dhis2Ready bool, generation int64) bool {
	if !dhis2Ready || meta.IsStatusConditionTrue(*conditions, ConditionPostgresBootstrapRelaxed) {
		return false
	}
	return meta.SetStatusCondition(conditions, metav1.Condition{
		Type:               ConditionPostgresBootstrapRelaxed,
		Status:             metav1.ConditionTrue,
		Reason:             "DHIS2AnsweredOnce",
		Message:            "The DHIS2 API answered at least once; the PostgreSQL bootstrap CPU profile will not re-arm",
		ObservedGeneration: generation,
	})
}

// newCondition builds a metav1.Condition from a boolean readiness result.
func newCondition(condType string, status bool, reason, message string, generation int64) metav1.Condition {
	condStatus := metav1.ConditionFalse
	if status {
		condStatus = metav1.ConditionTrue
	}
	return metav1.Condition{
		Type:               condType,
		Status:             condStatus,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: generation,
	}
}
