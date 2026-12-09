// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

package controller

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v2"
)

// TestRBACConfiguration verifies that the RBAC YAML files contain the required permissions
func TestRBACConfiguration(t *testing.T) {
	// Get the project root directory
	_, filename, _, _ := runtime.Caller(0)
	projectRoot := filepath.Join(filepath.Dir(filename), "..", "..")

	// Test the main rbac.yaml file
	t.Run("MainRBACFile", func(t *testing.T) {
		rbacFile := filepath.Join(projectRoot, "config", "rbac", "role.yaml")
		testRBACFile(t, rbacFile)
	})
}

func testRBACFile(t *testing.T, filename string) {
	// Read the RBAC file
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatalf("Failed to read %s: %v", filename, err)
	}

	// Parse the YAML content
	content := string(data)

	// Check that it contains other critical permissions
	requiredPermissions := []string{
		"configmaps",
		"persistentvolumeclaims",
		"services",
		"deployments",
		"dhis2instances",
		"ingresses",
		"storageclasses",
	}

	missingPermissions := []string{}
	for _, perm := range requiredPermissions {
		if !strings.Contains(content, perm) {
			missingPermissions = append(missingPermissions, perm)
		}
	}

	if len(missingPermissions) > 0 {
		t.Errorf("%s is missing permissions: %v", filename, missingPermissions)
	}

	// Parse YAML to verify structure
	var doc map[string]interface{}

	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		t.Fatalf("Failed to parse YAML in %s: %v", filename, err)
	}

	// Check if this is a ClusterRole document
	if kind, ok := doc["kind"]; !ok || kind != "ClusterRole" {
		t.Errorf("%s is not a ClusterRole", filename)
		return
	}

	// Get the name of the ClusterRole
	var roleName string
	if metadata, ok := doc["metadata"].(map[interface{}]interface{}); ok {
		if name, ok := metadata["name"].(string); ok {
			roleName = name
		}
	}

	// Check if this is the manager role
	if roleName != "manager-role" {
		t.Errorf("%s has incorrect role name. Expected 'manager-role', got '%s'", filename, roleName)
	}

	// Verify it has rules
	if rules, ok := doc["rules"].([]interface{}); ok {
		foundStorageClasses := false

		// Check each rule
		for _, rule := range rules {
			if ruleMap, ok := rule.(map[interface{}]interface{}); ok {
				// Check resources
				if resources, ok := ruleMap["resources"].([]interface{}); ok {
					for _, resource := range resources {
						if resourceStr, ok := resource.(string); ok && resourceStr == "storageclasses" {
							foundStorageClasses = true

							// Check verbs
							if verbs, ok := ruleMap["verbs"].([]interface{}); ok {
								hasGet := false
								hasList := false
								for _, verb := range verbs {
									if verbStr, ok := verb.(string); ok {
										switch verbStr {
										case "get":
											hasGet = true
										case "list":
											hasList = true
										}
									}
								}
								if !hasGet {
									t.Errorf("%s ClusterRole '%s' has 'storageclasses' resource but missing 'get' verb", filename, roleName)
								}
								if !hasList {
									t.Errorf("%s ClusterRole '%s' has 'storageclasses' resource but missing 'list' verb", filename, roleName)
								}
							}
						}
					}
				}
			}
		}

		if !foundStorageClasses {
			t.Errorf("%s is missing 'storageclasses' permission in manager ClusterRole", filename)
		}
	} else {
		t.Errorf("%s ClusterRole missing rules", filename)
	}
}
