// Copyright 2025-2026 The YaLIM Authors.
// SPDX-License-Identifier: Apache-2.0

/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

func TestGuardedScriptBranchesExist(t *testing.T) {
	// The deployment literal wires init-database to this exact constant. If anyone
	// reintroduces an unconditional load, these branches disappear with it.
	for _, marker := range []string{
		"REFUSED fast init", // dump newer than the image
		"SKIP fast init",    // provenance or build unknown
		"Normal restart",    // Path C
		fastInitBuildKey,    // the provenance key that makes the decision possible
		"$BUILD_FILE",       // the resolved build, written by resolve-dhis2-build
		"version_le \"$DUMP_BUILD\" \"$WAR_BUILD\"",
	} {
		if !strings.Contains(guardedInitDatabaseScript, marker) {
			t.Errorf("guardedInitDatabaseScript lost its %q branch", marker)
		}
	}
}

func TestDhis2AppImage(t *testing.T) {
	instance := &dhis2v1alpha1.DHIS2Instance{
		Spec: dhis2v1alpha1.DHIS2InstanceSpec{DHIS2Version: "2.42"},
	}
	if got := dhis2AppImage(instance); got != "dhis2/core:2.42" {
		t.Errorf("dhis2AppImage() = %q, want %q", got, "dhis2/core:2.42")
	}
}

func TestEnableFastInitWiring(t *testing.T) {
	deployment := &appsv1.Deployment{}
	deployment.Spec.Template.Spec.InitContainers = []corev1.Container{
		{Name: "wait-for-postgresql"},
		{Name: "init-database"},
		{Name: "fix-permissions"},
	}
	instance := &dhis2v1alpha1.DHIS2Instance{
		Spec: dhis2v1alpha1.DHIS2InstanceSpec{DHIS2Version: "2.42"},
	}

	enableFastInit(deployment, instance, bootstrapProfileFromEnv())

	order := make([]string, 0, len(deployment.Spec.Template.Spec.InitContainers))
	for _, c := range deployment.Spec.Template.Spec.InitContainers {
		order = append(order, c.Name)
	}
	want := []string{"wait-for-postgresql", "resolve-dhis2-build", "init-database", "fix-permissions"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("init container order = %v, want %v (the build must be resolved before the dump is judged)", order, want)
	}

	resolver := deployment.Spec.Template.Spec.InitContainers[1]
	if resolver.Image != "dhis2/core:2.42" {
		t.Errorf("resolver image = %q, want dhis2/core:2.42 (it must inspect the same WAR the app runs)", resolver.Image)
	}
	if len(resolver.Resources.Requests) == 0 {
		t.Error("resolver container is BestEffort; it must carry an init budget")
	}

	volumes := map[string]bool{}
	for _, v := range deployment.Spec.Template.Spec.Volumes {
		volumes[v.Name] = true
	}
	if !volumes[schemaDumpsVolume] || !volumes[dhis2BuildVolume] {
		t.Errorf("volumes = %v, want both %q and %q", volumes, schemaDumpsVolume, dhis2BuildVolume)
	}

	for _, c := range deployment.Spec.Template.Spec.InitContainers {
		if c.Name != initDatabaseContainerName {
			continue
		}
		mounts := map[string]bool{}
		for _, m := range c.VolumeMounts {
			mounts[m.Name] = true
		}
		if !mounts[schemaDumpsVolume] || !mounts[dhis2BuildVolume] {
			t.Errorf("init-database mounts = %v, want the dump and the build marker", mounts)
		}
	}
}

func TestEnableFastInitWithoutInitDatabaseIsNoop(t *testing.T) {
	deployment := &appsv1.Deployment{}
	deployment.Spec.Template.Spec.InitContainers = []corev1.Container{{Name: "wait-for-postgresql"}}

	enableFastInit(deployment, &dhis2v1alpha1.DHIS2Instance{}, bootstrapProfileFromEnv())

	if len(deployment.Spec.Template.Spec.Volumes) != 0 || len(deployment.Spec.Template.Spec.InitContainers) != 1 {
		t.Error("enableFastInit must leave a deployment without init-database untouched")
	}
}

func TestFastInitEnabled(t *testing.T) {
	if fastInitEnabled(nil) {
		t.Error("a missing PVC must not enable fast-init")
	}
	unseeded := &corev1.PersistentVolumeClaim{}
	unseeded.Labels = map[string]string{"dhis2.yalim.cloud/seeded": "false"}
	if fastInitEnabled(unseeded) {
		t.Error("an unseeded PVC must not enable fast-init")
	}
	seeded := &corev1.PersistentVolumeClaim{}
	seeded.Labels = map[string]string{"dhis2.yalim.cloud/seeded": "true"}
	if !fastInitEnabled(seeded) {
		t.Error("a seeded PVC must enable fast-init")
	}
}

func deploymentWithFastInit(withResolver, withBuildVolume bool) *appsv1.Deployment {
	d := &appsv1.Deployment{}
	if withResolver {
		d.Spec.Template.Spec.InitContainers = []corev1.Container{{Name: resolveBuildContainerName}}
	}
	if withBuildVolume {
		d.Spec.Template.Spec.Volumes = []corev1.Volume{{Name: dhis2BuildVolume}}
	}
	return d
}

func TestNeedsFastInitUpdate(t *testing.T) {
	cases := []struct {
		name    string
		current *appsv1.Deployment
		desired *appsv1.Deployment
		want    bool
	}{
		{"adds resolver and build volume", deploymentWithFastInit(false, false), deploymentWithFastInit(true, true), true},
		{"already wired", deploymentWithFastInit(true, true), deploymentWithFastInit(true, true), false},
		{"nothing to add", deploymentWithFastInit(false, false), deploymentWithFastInit(false, false), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := needsFastInitUpdate(tc.current, tc.desired); got != tc.want {
				t.Errorf("needsFastInitUpdate() = %v, want %v", got, tc.want)
			}
		})
	}
}

// writeFastInitStubBinaries puts a psql and a gunzip on the front of PATH so the
// init script can be executed for real on a machine with no cluster. The stub
// psql records, via $STUB_LOADED_FILE, whether a dump was actually streamed into
// the database - the single observable that distinguishes "loaded" from "refused".
func writeFastInitStubBinaries(t *testing.T, dir string) {
	t.Helper()

	psql := `#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    *information_schema.tables*) echo "${STUB_TABLE_COUNT:-0}"; exit 0 ;;
    *flyway_schema_history*)     echo "${STUB_FLYWAY_COUNT:-0}"; exit 0 ;;
  esac
done
cat >/dev/null 2>&1 || true
[ -n "$STUB_LOADED_FILE" ] && touch "$STUB_LOADED_FILE"
exit 0
`
	gunzip := `#!/bin/sh
echo "CREATE TABLE dummy (id int);"
exit 0
`
	for name, body := range map[string]string{"psql": psql, "gunzip": gunzip} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatalf("writing stub %s: %v", name, err)
		}
	}
}

// runInitDatabaseScriptWithDumps executes the real guarded script against a scratch
// directory holding exactly the given dump files (name -> provenance sidecar content,
// empty meaning no sidecar) plus an optional resolved image build. Those are the only
// inputs the Path A decision depends on.
func runInitDatabaseScriptWithDumps(t *testing.T, version string, dumps map[string]string, imageBuild string, flywayCount string) (string, bool) {
	t.Helper()

	bin := t.TempDir()
	writeFastInitStubBinaries(t, bin)

	dumpDir := t.TempDir()
	buildFile := filepath.Join(t.TempDir(), "build")
	loadedMarker := filepath.Join(t.TempDir(), "loaded")

	for name, provenance := range dumps {
		path := filepath.Join(dumpDir, name)
		if err := os.WriteFile(path, []byte("dump"), 0o644); err != nil {
			t.Fatal(err)
		}
		if provenance != "" {
			if err := os.WriteFile(path+dumpProvenanceSuffix, []byte(provenance), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if imageBuild != "" {
		if err := os.WriteFile(buildFile, []byte(imageBuild), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	env := []string{
		"PATH=" + bin + ":" + os.Getenv("PATH"),
		"SCHEMA_DUMP_DIR=" + dumpDir,
		"DHIS2_BUILD_FILE=" + buildFile,
		"STUB_LOADED_FILE=" + loadedMarker,
		"STUB_FLYWAY_COUNT=" + flywayCount,
		"DHIS2_VERSION=" + version,
		"POSTGRES_HOST=stub", "POSTGRES_USER=stub", "DATABASE_NAME=stub",
	}

	cmd := exec.Command("sh", "-c", guardedInitDatabaseScript)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()

	_, statErr := os.Stat(loadedMarker)
	return string(out), statErr == nil && err == nil
}

// runInitDatabaseScript runs the guarded script the way the gate tests describe it:
// a single release dump filed under the fixed 2.42 version.
func runInitDatabaseScript(t *testing.T, dumpFile string, provenance string, imageBuild string, flywayCount string) (string, bool) {
	t.Helper()

	dumps := map[string]string{}
	if dumpFile != "" {
		dumps["2.42"+dumpFile] = provenance
	}
	return runInitDatabaseScriptWithDumps(t, "2.42", dumps, imageBuild, flywayCount)
}

func TestGuardSkipsWhenImageBuildUnknown(t *testing.T) {
	out, loaded := runInitDatabaseScript(t, ".sql.gz", "source_build=2.42.6\n", "", "0")
	if loaded {
		t.Error("an unresolvable image build must never be paired with an unverified dump")
	}
	if !strings.Contains(out, "SKIP fast init") {
		t.Errorf("output = %s, want the skip explanation", out)
	}
}

func TestGuardSkipsWhenDumpHasNoProvenance(t *testing.T) {
	out, loaded := runInitDatabaseScript(t, ".sql.gz", "", "2.42.5.1", "0")
	if loaded {
		t.Error("a dump without provenance must not be loaded")
	}
	if !strings.Contains(out, "no provenance file") {
		t.Errorf("output = %s, want guidance to re-capture the dump", out)
	}
}

func TestGuardLoadsMatchingBuild(t *testing.T) {
	out, loaded := runInitDatabaseScript(t, ".sql.gz", "source_build=2.42.5.1\n", "2.42.5.1", "0")
	if !loaded {
		t.Errorf("output = %s, want the dump loaded", out)
	}
	if strings.Contains(out, "NOTE: image") {
		t.Error("identical builds should not warn about extra migrations")
	}
}

func TestGuardLoadsOlderDumpIntoNewerImage(t *testing.T) {
	out, loaded := runInitDatabaseScript(t, ".sql.gz", "source_build=2.42.5\n", "2.42.5.1", "0")
	if !loaded {
		t.Errorf("output = %s, want the older dump loaded", out)
	}
	if !strings.Contains(out, "NOTE: image 2.42.5.1 is newer than the dump 2.42.5") {
		t.Errorf("output = %s, want the Flyway-will-catch-up note", out)
	}
}

// TestGuardRefusesNewerDump is the regression test for the floating-tag
// mismatch: a 2.42 dump captured from 2.42.6 loaded into dhis2/core:2.42
// (build 2.42.5.1) left the webapp unable to ever start.
func TestGuardRefusesNewerDump(t *testing.T) {
	out, loaded := runInitDatabaseScript(t, ".sql.gz", "source_build=2.42.6\n", "2.42.5.1", "0")
	if loaded {
		t.Error("loading a dump newer than the image aborts Flyway validation on every later start")
	}
	if !strings.Contains(out, "REFUSED fast init") {
		t.Errorf("output = %s, want the refusal", out)
	}
}

// TestGuardPinnedPatchFindsReleaseDump is the regression test for a
// patch-pinned provisioning (2.43.2): spec.dhis2Version carried a patch, dumps are captured per
// release, and the exact-string lookup found nothing, so fast-init silently never ran.
func TestGuardPinnedPatchFindsReleaseDump(t *testing.T) {
	out, loaded := runInitDatabaseScriptWithDumps(t, "2.43.2",
		map[string]string{"2.43.sql.gz": "source_build=2.43.2\n"}, "2.43.2", "0")
	if !loaded {
		t.Errorf("output = %s, want the release dump loaded into the pinned patch image", out)
	}
	if strings.Contains(out, "No schema dump") {
		t.Errorf("output = %s, the major.minor fallback should have found the dump", out)
	}
}

// An exact-version dump is more specific than the release dump and must win. The
// release dump here is deliberately newer than the image, so picking it would show
// up as a refusal.
func TestGuardPrefersExactVersionDump(t *testing.T) {
	out, loaded := runInitDatabaseScriptWithDumps(t, "2.43.2", map[string]string{
		"2.43.2.sql.gz": "source_build=2.43.2\n",
		"2.43.sql.gz":   "source_build=2.43.9\n",
	}, "2.43.2", "0")
	if !loaded {
		t.Errorf("output = %s, want the exact-version dump preferred over the release dump", out)
	}
}

// The fallback must not smuggle in a dump newer than the image.
func TestGuardReleaseDumpFallbackStillRefuses(t *testing.T) {
	out, loaded := runInitDatabaseScriptWithDumps(t, "2.43.2",
		map[string]string{"2.43.sql.gz": "source_build=2.43.3\n"}, "2.43.2", "0")
	if loaded {
		t.Error("falling back to the release dump must not load a build newer than the image")
	}
	if !strings.Contains(out, "REFUSED fast init") {
		t.Errorf("output = %s, want the refusal", out)
	}
}

func TestGuardMissingDumpReportsBothLookupKeys(t *testing.T) {
	out, loaded := runInitDatabaseScriptWithDumps(t, "2.43.2",
		map[string]string{"2.41.sql.gz": "source_build=2.41.2\n"}, "2.43.2", "0")
	if loaded {
		t.Error("an unrelated release dump must not be loaded")
	}
	if !strings.Contains(out, "No schema dump for 2.43.2 (tried 2.43.2.sql.gz and 2.43.sql.gz)") {
		t.Errorf("output = %s, want both lookup keys reported", out)
	}
}

func TestGuardNormalRestartShortCircuits(t *testing.T) {
	out, loaded := runInitDatabaseScript(t, ".sql.gz", "source_build=2.42.6\n", "2.42.5.1", "812")
	if loaded {
		t.Error("a database with Flyway history must be left alone")
	}
	if !strings.Contains(out, "Normal restart") {
		t.Errorf("output = %s, want the normal-restart path", out)
	}
}

func TestGuardWithoutDumpFallsBackToFlyway(t *testing.T) {
	out, loaded := runInitDatabaseScript(t, "", "", "2.42.5.1", "0")
	if loaded {
		t.Error("nothing should be loaded when there is no dump")
	}
	if !strings.Contains(out, "No schema dump for 2.42") {
		t.Errorf("output = %s, want the Flyway fallback message", out)
	}
}

func TestResolveBuildScriptWritesBuild(t *testing.T) {
	webapps := t.TempDir()
	lib := filepath.Join(webapps, "ROOT", "WEB-INF", "lib")
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lib, "dhis-service-core-2.42.5.1.jar"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	buildFile := filepath.Join(t.TempDir(), "build")

	// The script hardcodes the in-image path, so the test runs the same logic
	// against the scratch tree by rewriting only that prefix.
	script := strings.ReplaceAll(resolveBuildScript, "/usr/local/tomcat/webapps/ROOT/WEB-INF/lib", lib)
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "DHIS2_BUILD_FILE="+buildFile)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("resolver failed: %v\n%s", err, out)
	}
	got, err := os.ReadFile(buildFile)
	if err != nil {
		t.Fatalf("build marker missing: %v\n%s", err, out)
	}
	if string(got) != "2.42.5.1" {
		t.Errorf("resolved build = %q, want 2.42.5.1", got)
	}
}

func TestResolveBuildScriptLeavesNoMarkerWhenUnreadable(t *testing.T) {
	buildFile := filepath.Join(t.TempDir(), "build")
	script := strings.ReplaceAll(resolveBuildScript,
		"/usr/local/tomcat/webapps/ROOT/WEB-INF/lib", filepath.Join(t.TempDir(), "missing"))
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "DHIS2_BUILD_FILE="+buildFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("resolver must not fail the pod: %v\n%s", err, out)
	}
	if _, err := os.Stat(buildFile); err == nil {
		t.Error("an unresolvable build must leave no marker so fast-init is refused")
	}
}

func TestVersionLeComparison(t *testing.T) {
	// Extract the helper the init script defines and exercise it directly.
	helper := guardedInitDatabaseScript
	start := strings.Index(helper, "version_le() {")
	end := strings.Index(helper, "meta_value() {")
	if start < 0 || end < start {
		t.Fatal("could not locate the version_le helper inside the init script")
	}
	helpers := helper[:end]

	cases := []struct {
		a, b string
		want bool
	}{
		{"2.42.5.1", "2.42.5.1", true},
		{"2.42.5", "2.42.5.1", true},
		{"2.42.5.1", "2.42.6", true},
		{"2.42.6", "2.42.5.1", false},
		{"2.43.0", "2.42.99", false},
		// Migration numbers are not build numbers: 2.42.54 sorts above 2.42.6.
		// This is exactly why the guard compares the builds recorded in the
		// provenance file instead of the highest applied migration.
		{"2.42.54", "2.42.6", false},
	}
	for _, tc := range cases {
		cmd := exec.Command("sh", "-c", helpers+"\nversion_le \""+tc.a+"\" \""+tc.b+"\"")
		err := cmd.Run()
		if got := err == nil; got != tc.want {
			t.Errorf("version_le(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// runSeedCommand rewrites the absolute paths of the seeding shell into temporary
// directories and runs it, so the glob semantics are judged by behaviour rather
// than by reading the string.
func runSeedCommand(t *testing.T, seedFiles map[string]string) (string, error) {
	t.Helper()

	seedDir := t.TempDir()
	targetDir := t.TempDir()
	for name, content := range seedFiles {
		if err := os.WriteFile(filepath.Join(seedDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	script := strings.NewReplacer(
		"/seed-data", seedDir,
		"/schema-dumps", targetDir,
	).Replace(schemaSeedCommand)
	out, err := exec.Command("sh", "-c", script).CombinedOutput()
	if err == nil && !strings.Contains(string(out), "Seeding complete") {
		t.Errorf("output = %q, want the completion marker the job's success depends on", out)
	}

	listed, err2 := os.ReadDir(targetDir)
	if err2 != nil {
		t.Fatal(err2)
	}
	copied := make([]string, 0, len(listed))
	for _, e := range listed {
		copied = append(copied, e.Name())
	}
	return strings.Join(copied, " "), err
}

func TestSchemaSeedCommandCopiesProvenance(t *testing.T) {
	dump := "2.42.sql.gz"
	meta := dump + dumpProvenanceSuffix

	t.Run("seeds the sidecar next to the dump", func(t *testing.T) {
		copied, err := runSeedCommand(t, map[string]string{
			dump:       "dump",
			meta:       "source_build=2.42.5.1\n",
			"notes.md": "not a dump",
		})
		if err != nil {
			t.Fatalf("seed command failed: %v", err)
		}
		if !strings.Contains(copied, dump) {
			t.Errorf("copied = %q, want the dump", copied)
		}
		// Without this the namespace holds an un-dateable dump, every fast-init is
		// refused, and nothing reports the regression except slow provisioning.
		if !strings.Contains(copied, meta) {
			t.Errorf("copied = %q, want the provenance sidecar %q", copied, meta)
		}
		if strings.Contains(copied, "notes.md") {
			t.Errorf("copied = %q, want only dump files", copied)
		}
	})

	t.Run("still succeeds when no sidecar exists yet", func(t *testing.T) {
		copied, err := runSeedCommand(t, map[string]string{dump: "dump"})
		if err != nil {
			t.Fatalf("an un-provenanced central PVC must not fail the seed job: %v", err)
		}
		if !strings.Contains(copied, dump) {
			t.Errorf("copied = %q, want the dump", copied)
		}
	})
}

// deploymentWithInitScript builds the minimal shape preserveInitScripts reads.
func deploymentWithInitScript(script string) *appsv1.Deployment {
	return &appsv1.Deployment{
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{Name: initDatabaseContainerName, Command: []string{"sh", "-c", script}},
					},
				},
			},
		},
	}
}

// TestPreserveInitScriptsKeepsExistingScript is the regression test for the
// fleet-wide restart wave: an already gated deployment keeps the script it was created
// with, so an operator upgrade carrying a revised script produces no pod-template diff
// and restarts nothing. Only instances provisioned afterwards pick up the change.
func TestPreserveInitScriptsKeepsExistingScript(t *testing.T) {
	current := deploymentWithInitScript("set -e\n" + provenanceGateMarker + "\nold script\n")
	desired := deploymentWithInitScript(guardedInitDatabaseScript)

	preserveInitScripts(current, desired)

	got := desired.Spec.Template.Spec.InitContainers[0].Command[2]
	if !strings.Contains(got, "old script") {
		t.Errorf("command = %q, want the running deployment's script preserved", got)
	}
}

// TestPreserveInitScriptsKeepsSentinelOnlyScript is the regression test for the
// detection bug that almost rolled the fleet: scripts deployed before
// provenanceGateMarker was added contain the refusal sentinel ("REFUSED fast init")
// but not the marker comment. Detection must accept either, otherwise every running
// instance is classified as "pre-gate legacy" and rewritten on the next reconcile.
func TestPreserveInitScriptsKeepsSentinelOnlyScript(t *testing.T) {
	// A real gated script from before the marker existed: has the refusal branch
	// but not the "# fast-init provenance gate v1" comment.
	legacyGated := "set -e\necho \"REFUSED fast init: ...\"\nexit 0\n"
	current := deploymentWithInitScript(legacyGated)
	desired := deploymentWithInitScript(guardedInitDatabaseScript)

	preserveInitScripts(current, desired)

	got := desired.Spec.Template.Spec.InitContainers[0].Command[2]
	if !strings.Contains(got, "REFUSED fast init") {
		t.Errorf("command = %q, want the sentinel-only script preserved (no fleet restart)", got)
	}
	if strings.Contains(got, provenanceGateMarker) {
		t.Errorf("command = %q, must not adopt the marker — the script is already gated", got)
	}
}

// A deployment from before the gate must still adopt it: the gate is a correctness
// upgrade, and freezing it would leave unguarded instances loading dumps blindly.
func TestPreserveInitScriptsAdoptsGateOnLegacyDeployment(t *testing.T) {
	current := deploymentWithInitScript("set -e\ngunzip -c dump.sql.gz | psql\n")
	desired := deploymentWithInitScript(guardedInitDatabaseScript)

	preserveInitScripts(current, desired)

	got := desired.Spec.Template.Spec.InitContainers[0].Command[2]
	if !strings.Contains(got, provenanceGateMarker) {
		t.Errorf("command = %q, want a legacy deployment to adopt the provenance gate", got)
	}
}

// Containers the running deployment does not have yet are new wiring: they must keep
// the operator's current script, because needsFastInitUpdate whitelists exactly this
// addition for instances that are still initializing.
func TestPreserveInitScriptsLeavesNewWiringAlone(t *testing.T) {
	current := deploymentWithInitScript("set -e\n" + provenanceGateMarker + "\nold script\n")
	desired := &appsv1.Deployment{Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{InitContainers: []corev1.Container{
		{Name: resolveBuildContainerName, Command: []string{"sh", "-c", resolveBuildScript}},
		{Name: initDatabaseContainerName, Command: []string{"sh", "-c", guardedInitDatabaseScript}},
	}}}}}

	preserveInitScripts(current, desired)

	initContainers := desired.Spec.Template.Spec.InitContainers
	if initContainers[0].Command[2] != resolveBuildScript {
		t.Error("a resolver the running deployment lacks must keep the operator's script")
	}
	if !strings.Contains(initContainers[1].Command[2], "old script") {
		t.Error("the existing gated init-database script must still be preserved")
	}
}

func TestInitScriptsRefreshRequested(t *testing.T) {
	instance := &dhis2v1alpha1.DHIS2Instance{}
	if initScriptsRefreshRequested(instance) {
		t.Error("an unannotated instance must not be forced to adopt a new script")
	}

	instance.Annotations = map[string]string{refreshInitScriptsAnnotation: "True"}
	if !initScriptsRefreshRequested(instance) {
		t.Error("the annotation opts a single instance into deliberate adoption")
	}
}
