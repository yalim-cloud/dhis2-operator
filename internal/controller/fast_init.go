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
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	dhis2v1alpha1 "github.com/yalim-cloud/dhis2-operator/api/v1alpha1"
)

// Fast-init loads a pre-captured schema dump instead of letting Flyway build the
// database from scratch, which is what turned a ~52 minute first boot into ~4
// minutes. The dump is keyed by the DHIS2 *major* version ("2.42") while Flyway
// validates against the migrations inside the WAR, which are keyed by the exact
// *build* ("2.42.5.1"). Those two granularities do not line up, and the mismatch
// is fatal in one direction only:
//
//	image build  <  dump build  ->  "Detected applied migration not resolved
//	                                 locally: 2.42.53" and the webapp aborts
//	                                 every single start. HTTP 404 forever.
//	image build  >= dump build  ->  harmless; Flyway applies the extra
//	                                 migrations on first boot.
//
// This happens in practice: a 2.42 dump
// had been captured from an instance pinned to dhis2/core:2.42.6 (last migration
// 2.42.54) while provisioning pulls the floating dhis2/core:2.42 tag, which was
// then build 2.42.5.1 (last migration 2.42.52).
//
// So a dump must never be loaded unless we know, at boot time, which build it was
// captured from and which build the container is about to run. Neither side is
// known to the operator (the tag is floating), but the WAR itself carries the
// answer: the image ships an exploded application whose library names embed the
// build, e.g. WEB-INF/lib/dhis-service-core-2.42.5.1.jar. An init container using
// the same image as the application can therefore resolve the exact build before
// the database is touched, and the dump's provenance is recorded next to it by
// scripts/capture-schema-dump.sh.
//
// When the two cannot be compared - no dump metadata, no resolvable build - the
// guard refuses the dump and falls back to normal Flyway. Slower, always correct.

const (
	// dhis2BuildVolume is the emptyDir that carries the resolved build from the
	// resolver init container to init-database.
	dhis2BuildVolume = "dhis2-build"

	// dhis2BuildFile is written by the resolver only when it succeeded, so an
	// absent file means "unknown" and fast-init is refused.
	dhis2BuildFile = "/dhis2-build/build"

	// schemaDumpsVolume and schemaDumpsPath mirror the shared dump PVC mount used
	// by init-database.
	schemaDumpsVolume = "schema-dumps"
	schemaDumpsPath   = "/schema-dumps"

	// resolveBuildContainerName and initDatabaseContainerName are the init
	// containers involved in the fast-init decision.
	resolveBuildContainerName = "resolve-dhis2-build"
	initDatabaseContainerName = "init-database"

	// dumpProvenanceSuffix and fastInitBuildKey describe the sidecar file written
	// next to a dump by scripts/capture-schema-dump.sh.
	dumpProvenanceSuffix = ".meta"
	fastInitBuildKey     = "source_build"
)

// schemaSeedCommand is the seeding Job's shell. It has to copy the provenance
// sidecars along with the dumps: init-database refuses a dump it cannot date, so
// a namespace seeded with only *.sql.gz silently loses fast-init entirely.
const schemaSeedCommand = "cp /seed-data/*.sql.gz /schema-dumps/ 2>/dev/null; " +
	"cp /seed-data/*.sql.gz" + dumpProvenanceSuffix + " /schema-dumps/ 2>/dev/null; " +
	"ls /schema-dumps/*.sql.gz && echo 'Seeding complete'"

// resolveBuildScript runs inside the application image. It never fails the pod:
// if the build cannot be identified it simply leaves the marker file absent, and
// init-database then declines the dump.
const resolveBuildScript = `
LIB=/usr/local/tomcat/webapps/ROOT/WEB-INF/lib
JAR=$(ls "$LIB"/dhis-service-core-*.jar 2>/dev/null | head -1 || true)
BUILD=""
if [ -n "$JAR" ]; then
  BUILD=$(basename "$JAR" .jar | sed 's/^dhis-service-core-//')
fi
if [ -n "$BUILD" ]; then
  printf '%s' "$BUILD" > "${DHIS2_BUILD_FILE:-` + dhis2BuildFile + `}"
  echo "Resolved DHIS2 build for this image: $BUILD"
else
  echo "WARNING: could not read the DHIS2 build from $LIB/dhis-service-core-*.jar."
  echo "fast-init will be refused for this instance and Flyway will build the schema."
fi
`

// guardedInitDatabaseScript is the Path A/B/C detection used by init-database,
// with the dump-provenance gate added around the load. Path B (reset a database
// that has tables but no Flyway history) and Path C (history exists, nothing to
// do) are unchanged.
//
// The dump file is resolved rather than derived blindly: spec.dhis2Version may be a
// floating major ("2.43") or a pinned patch ("2.43.2"), while dumps are captured per
// DHIS2 release, so an exact-version file is preferred and the major.minor file is
// the fallback. Provenance is checked against whichever file wins, so resolution
// order cannot weaken the gate.
const guardedInitDatabaseScript = `
set -e
# fast-init provenance gate v1
DUMP_DIR="${SCHEMA_DUMP_DIR:-` + schemaDumpsPath + `}"
BUILD_FILE="${DHIS2_BUILD_FILE:-` + dhis2BuildFile + `}"
# Resolve the dump key. A pinned patch version must still find the release dump:
# capture-schema-dump.sh publishes <major>.<minor>.sql.gz, so 2.43.2 has to fall back
# to 2.43.sql.gz instead of silently skipping fast-init.
DUMP_KEY="${DHIS2_VERSION}"
MAJOR_KEY=$(printf '%s' "${DHIS2_VERSION}" | cut -d. -f1,2)
if [ ! -f "$DUMP_DIR/$DUMP_KEY.sql.gz" ] && [ -f "$DUMP_DIR/$MAJOR_KEY.sql.gz" ]; then
  DUMP_KEY="$MAJOR_KEY"
fi
SCHEMA_DUMP="$DUMP_DIR/$DUMP_KEY.sql.gz"
DUMP_META="${SCHEMA_DUMP}` + dumpProvenanceSuffix + `"

# version_le A B: true when dot-separated version A is not newer than B.
version_le() {
  awk -v a="$1" -v b="$2" 'BEGIN{
    n=split(a,A,"."); m=split(b,B,".");
    c=(n>m)?n:m;
    for(i=1;i<=c;i++){
      x=(i<=n)?A[i]+0:0; y=(i<=m)?B[i]+0:0;
      if(x<y) exit 0;
      if(x>y) exit 1;
    }
    exit 0
  }'
}

# meta_value KEY: first value for KEY=... in the dump provenance file.
meta_value() {
  sed -n "s/^$1=//p" "$DUMP_META" | head -1 | tr -d ' \t\r\n'
}

echo "=== DHIS2 Database Init (version: $DHIS2_VERSION) ==="
TABLE_COUNT=$(psql -h "$POSTGRES_HOST" -U "$POSTGRES_USER" -d "$DATABASE_NAME" -tAc "SELECT count(*) FROM information_schema.tables WHERE table_schema='public';" 2>/dev/null || echo "0")
FLYWAY_COUNT=$(psql -h "$POSTGRES_HOST" -U "$POSTGRES_USER" -d "$DATABASE_NAME" -tAc "SELECT count(*) FROM flyway_schema_history WHERE success=true;" 2>/dev/null || echo "0")

# Path C: Normal restart - Flyway history exists, do nothing
if [ "$FLYWAY_COUNT" -gt 0 ]; then
  echo "OK: Database has $FLYWAY_COUNT Flyway migrations. Normal restart."
  exit 0
fi

# Path B: Corrupted state - tables exist but no Flyway history
if [ "$TABLE_COUNT" -gt 5 ]; then
  echo "WARNING: Corrupted state ($TABLE_COUNT tables, 0 Flyway history). Resetting..."
  psql -h "$POSTGRES_HOST" -U "$POSTGRES_USER" -d postgres -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname='$DATABASE_NAME' AND pid <> pg_backend_pid();"
  psql -h "$POSTGRES_HOST" -U "$POSTGRES_USER" -d postgres -c "DROP DATABASE $DATABASE_NAME;"
  psql -h "$POSTGRES_HOST" -U "$POSTGRES_USER" -d postgres -c "CREATE DATABASE $DATABASE_NAME OWNER $POSTGRES_USER;"
  psql -h "$POSTGRES_HOST" -U "$POSTGRES_USER" -d "$DATABASE_NAME" -c "CREATE EXTENSION IF NOT EXISTS postgis;"
  echo "Database reset complete."
  TABLE_COUNT=0
fi

# Path A: Fast init - load schema dump if available AND provably compatible.
if [ "$TABLE_COUNT" -le 5 ] && [ -f "$SCHEMA_DUMP" ]; then
  WAR_BUILD=""
  if [ -f "$BUILD_FILE" ]; then
    WAR_BUILD=$(tr -d ' \t\r\n' < "$BUILD_FILE" 2>/dev/null || echo "")
  fi

  if [ -z "$WAR_BUILD" ]; then
    echo "SKIP fast init: the build of the DHIS2 image running this instance is unknown."
    echo "Loading an unverified dump risks migrations the WAR cannot resolve, which"
    echo "aborts every later start. Flyway will build the schema from scratch instead."
  elif [ ! -f "$DUMP_META" ]; then
    echo "SKIP fast init: $SCHEMA_DUMP has no provenance file ($DUMP_META)."
    echo "Re-capture it with dhis2-operator/scripts/capture-schema-dump.sh to enable"
    echo "fast-init. Flyway will build the schema from scratch instead (~20min)."
  else
    DUMP_BUILD=$(meta_value ` + fastInitBuildKey + `)
    if [ -z "$DUMP_BUILD" ]; then
      echo "SKIP fast init: $DUMP_META does not record a source_build."
      echo "Flyway will build the schema from scratch instead (~20min)."
    elif version_le "$DUMP_BUILD" "$WAR_BUILD"; then
      echo "Fast init: dump captured from DHIS2 $DUMP_BUILD, image build $WAR_BUILD - compatible."
      gunzip -c "$SCHEMA_DUMP" | psql -h "$POSTGRES_HOST" -U "$POSTGRES_USER" -d "$DATABASE_NAME" -q
      echo "Schema loaded successfully (~30s vs ~20min Flyway)."
      if [ "$DUMP_BUILD" != "$WAR_BUILD" ]; then
        echo "NOTE: image $WAR_BUILD is newer than the dump $DUMP_BUILD; Flyway will apply the additional migrations at startup."
      fi
    else
      echo "REFUSED fast init: the dump was captured from DHIS2 $DUMP_BUILD, which is"
      echo "NEWER than the image build $WAR_BUILD this instance runs. Loading it would"
      echo "leave applied migrations the WAR cannot resolve and the webapp would fail"
      echo "on every start. Flyway will build the schema from scratch instead (~20min)."
      echo "To restore fast-init, capture a dump from a running $WAR_BUILD instance."
    fi
  fi
else
  echo "No schema dump for $DHIS2_VERSION (tried $DHIS2_VERSION.sql.gz and $MAJOR_KEY.sql.gz). Flyway will build schema from scratch (~20min)."
fi
`

// dhis2AppImage returns the image the application container will run. The tag is
// often a floating major version, which is precisely why the build has to be
// resolved at boot instead of assumed.
func dhis2AppImage(instance *dhis2v1alpha1.DHIS2Instance) string {
	return "dhis2/core:" + instance.Spec.DHIS2Version
}

// fastInitEnabled reports whether this instance's namespace has a seeded
// dhis2-schema-dumps PVC, i.e. whether fast-init is available at all.
func fastInitEnabled(pvc *corev1.PersistentVolumeClaim) bool {
	return pvc != nil && pvc.Labels["dhis2.yalim.cloud/seeded"] == "true"
}

// enableFastInit rewires the deployment for dump-based initialization:
//
//   - mounts the shared dump PVC read-only into init-database;
//   - adds a `resolve-dhis2-build` init container that runs the application image
//     and writes its exact build into an emptyDir that init-database reads.
//
// The init-database command is already the provenance-guarded script; it degrades
// to "no dump available" behaviour when the dump is missing, refused, or of
// unknown build. This helper is only called when the dump PVC is seeded.
func enableFastInit(deployment *appsv1.Deployment, instance *dhis2v1alpha1.DHIS2Instance, profile BootstrapProfile) {
	spec := &deployment.Spec.Template.Spec

	initIndex := -1
	for i := range spec.InitContainers {
		if spec.InitContainers[i].Name == initDatabaseContainerName {
			initIndex = i
			break
		}
	}
	if initIndex < 0 {
		return
	}

	spec.Volumes = append(spec.Volumes,
		corev1.Volume{
			Name: schemaDumpsVolume,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: "dhis2-schema-dumps",
					ReadOnly:  true,
				},
			},
		},
		corev1.Volume{
			Name: dhis2BuildVolume,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
	)

	spec.InitContainers[initIndex].VolumeMounts = append(
		spec.InitContainers[initIndex].VolumeMounts,
		corev1.VolumeMount{Name: schemaDumpsVolume, MountPath: schemaDumpsPath, ReadOnly: true},
		corev1.VolumeMount{Name: dhis2BuildVolume, MountPath: "/dhis2-build", ReadOnly: true},
	)

	resolver := corev1.Container{
		Name:    resolveBuildContainerName,
		Image:   dhis2AppImage(instance),
		Command: []string{"sh", "-c", resolveBuildScript},
		VolumeMounts: []corev1.VolumeMount{
			{Name: dhis2BuildVolume, MountPath: "/dhis2-build"},
		},
		Resources: auxInitContainerResources(profile),
	}

	// Insert ahead of init-database so the build is known before the dump is judged.
	spec.InitContainers = append(spec.InitContainers, corev1.Container{})
	copy(spec.InitContainers[initIndex+1:], spec.InitContainers[initIndex:])
	spec.InitContainers[initIndex] = resolver
}

// needsFastInitUpdate reports whether a desired deployment adds the fast-init
// wiring that the running one lacks. The reconciliation guard normally refuses to
// touch a deployment whose pods are still initializing - which is exactly the
// state an instance is in when it needs the guard, so these additions are
// whitelisted.
func needsFastInitUpdate(current, desired *appsv1.Deployment) bool {
	hasVolume := func(d *appsv1.Deployment, name string) bool {
		for _, v := range d.Spec.Template.Spec.Volumes {
			if v.Name == name {
				return true
			}
		}
		return false
	}
	hasInitContainer := func(d *appsv1.Deployment, name string) bool {
		for _, c := range d.Spec.Template.Spec.InitContainers {
			if c.Name == name {
				return true
			}
		}
		return false
	}

	addedVolume := hasVolume(desired, schemaDumpsVolume) && !hasVolume(current, schemaDumpsVolume)
	addedBuildVolume := hasVolume(desired, dhis2BuildVolume) && !hasVolume(current, dhis2BuildVolume)
	addedResolver := hasInitContainer(desired, resolveBuildContainerName) &&
		!hasInitContainer(current, resolveBuildContainerName)

	return addedVolume || addedBuildVolume || addedResolver
}

// provenanceGateMarker is embedded in the guarded init-database script and marks a
// running deployment as already carrying the gate. preserveInitScripts reads it back
// out of the live container command, so the decision follows the script itself
// instead of a version table that has to be kept in step by hand.
const provenanceGateMarker = "# fast-init provenance gate v1"

// provenanceGateSentinel is the refusal message the gate has printed since it first
// shipped. Scripts deployed before provenanceGateMarker was added still contain this
// string, so detection must accept either marker or sentinel — otherwise the operator
// would classify every already-gated deployment as "pre-gate legacy" and rewrite all
// of them on the next reconcile, restarting the entire fleet.
const provenanceGateSentinel = "REFUSED fast init"

// refreshInitScriptsAnnotation forces the operator's current init scripts onto an
// existing instance. Adoption restarts that instance's pods, so it stays explicit and
// per-instance rather than automatic: annotate the CR with
// dhis2.yalim.cloud/refresh-init-scripts: "true" when a fix must reach a running
// instance instead of only the next one provisioned.
const refreshInitScriptsAnnotation = "dhis2.yalim.cloud/refresh-init-scripts"

func initScriptsRefreshRequested(instance *dhis2v1alpha1.DHIS2Instance) bool {
	return strings.EqualFold(strings.TrimSpace(instance.Annotations[refreshInitScriptsAnnotation]), "true")
}

// preserveInitScripts keeps the init-container commands an existing deployment was
// created with. These scripts are one-shot: they only do work against a database with
// no migration history, so rewriting them on an already provisioned instance changes
// nothing except forcing every DHIS2 pod in the cluster to restart. Freezing them
// means an operator upgrade affects only instances provisioned after it, and a script
// fix is adopted on a running instance deliberately through
// refreshInitScriptsAnnotation.
//
// A deployment whose init-database script predates the provenance gate is exempt:
// picking up the gate is a correctness upgrade, and it is applied once.
func preserveInitScripts(current, desired *appsv1.Deployment) {
	for i := range desired.Spec.Template.Spec.InitContainers {
		want := &desired.Spec.Template.Spec.InitContainers[i]
		have := findInitContainer(current, want.Name)
		if have == nil {
			continue
		}
		if want.Name == initDatabaseContainerName && !commandHasProvenanceGate(have.Command) {
			continue
		}
		want.Command = have.Command
	}
}

func commandHasProvenanceGate(command []string) bool {
	joined := strings.Join(command, "\n")
	return strings.Contains(joined, provenanceGateMarker) || strings.Contains(joined, provenanceGateSentinel)
}

func findInitContainer(deployment *appsv1.Deployment, name string) *corev1.Container {
	for i := range deployment.Spec.Template.Spec.InitContainers {
		if deployment.Spec.Template.Spec.InitContainers[i].Name == name {
			return &deployment.Spec.Template.Spec.InitContainers[i]
		}
	}
	return nil
}
