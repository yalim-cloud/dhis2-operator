// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"strings"
	"testing"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

// TestGetDHIS2Config_AnalyticsTablesLogged guards against analytics data loss:
// DHIS2 defaults analytics.table.unlogged to 'on', which
// creates UNLOGGED analytics tables that PostgreSQL truncates to zero rows
// during crash recovery after an unclean shutdown (e.g. a hard node reboot).
// Dashboards then show no data while raw data values and metadata remain.
// The generated dhis.conf must always pin the tables to logged ('off').
func TestGetDHIS2Config_AnalyticsTablesLogged(t *testing.T) {
	r := &DHIS2InstanceReconciler{}

	config := r.getDHIS2Config(&dhis2v1alpha1.DHIS2Instance{})

	if !strings.Contains(config, "analytics.table.unlogged = off") {
		t.Errorf("expected dhis.conf to set 'analytics.table.unlogged = off', got:\n%s", config)
	}
	if strings.Contains(config, "analytics.table.unlogged = on") {
		t.Errorf("dhis.conf must not enable unlogged analytics tables")
	}

	// Existing keys must remain intact (no regression in the template).
	for _, key := range []string{
		"connection.url = jdbc:postgresql://${POSTGRES_HOST}/${DATABASE_NAME}",
		"redis.enabled = on",
		"analytics.cache.expiration = 3600",
		"system.sql_view_write_enabled = true",
	} {
		if !strings.Contains(config, key) {
			t.Errorf("expected dhis.conf to contain %q, got:\n%s", key, config)
		}
	}
}
