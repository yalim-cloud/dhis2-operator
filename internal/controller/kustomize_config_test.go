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

// TestKustomizeConfiguration verifies that the kustomize configuration is correct
func TestKustomizeConfiguration(t *testing.T) {
	// Get the project root directory
	_, filename, _, _ := runtime.Caller(0)
	projectRoot := filepath.Join(filepath.Dir(filename), "..", "..")

	// Test the default kustomization.yaml file
	t.Run("DefaultKustomizationFile", func(t *testing.T) {
		kustomizationFile := filepath.Join(projectRoot, "config", "default", "kustomization.yaml")
		testDefaultKustomizationFile(t, kustomizationFile)
	})

	// Test the rbac kustomization.yaml file
	t.Run("RBACKustomizationFile", func(t *testing.T) {
		kustomizationFile := filepath.Join(projectRoot, "config", "rbac", "kustomization.yaml")
		testRBACKustomizationFile(t, kustomizationFile)
	})
}

func testDefaultKustomizationFile(t *testing.T, filename string) {
	// Read the kustomization file
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatalf("Failed to read %s: %v", filename, err)
	}

	// Parse the YAML content
	var doc map[string]interface{}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("Failed to parse YAML in %s: %v", filename, err)
	}

	// Check that it has the correct namePrefix
	if namePrefix, ok := doc["namePrefix"].(string); !ok || namePrefix != "dhis2-operator-" {
		t.Errorf("%s has incorrect namePrefix. Expected 'dhis2-operator-', got '%s'", filename, namePrefix)
	}

	// Check that it includes the rbac resources
	if resources, ok := doc["resources"].([]interface{}); ok {
		foundRbac := false
		for _, resource := range resources {
			if resourceStr, ok := resource.(string); ok && resourceStr == "../rbac" {
				foundRbac = true
				break
			}
		}
		if !foundRbac {
			t.Errorf("%s is missing '../rbac' in resources", filename)
		}
	} else {
		t.Errorf("%s is missing resources", filename)
	}
}

func testRBACKustomizationFile(t *testing.T, filename string) {
	// Read the kustomization file
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatalf("Failed to read %s: %v", filename, err)
	}

	// Parse the YAML content
	content := string(data)

	// Check that it includes the role.yaml file
	if !strings.Contains(content, "role.yaml") {
		t.Errorf("%s is missing 'role.yaml'", filename)
	}

	// Check that it includes the role_binding.yaml file
	if !strings.Contains(content, "role_binding.yaml") {
		t.Errorf("%s is missing 'role_binding.yaml'", filename)
	}
}
