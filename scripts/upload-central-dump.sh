#!/bin/bash
# Upload a captured schema dump and its provenance sidecar to the operator's CENTRAL
# dhis2-schema-dumps PVC.
#
# Why this exists: capture-schema-dump.sh step 3 tries to kubectl cp straight onto that
# PVC through a throwaway pod, but the central claim is ReadWriteOnce (single-replica block)
# and is permanently attached to the dhis2-operator controller pod. The upload pod therefore
# never starts ("timed out waiting for the condition", FailedAttachVolume / Multi-Attach) and
# the script aborts before its own cleanup, leaving a stuck pod behind.
#
# The only way onto a RWO volume is to let go of it first, so this scales the manager to zero
# for the length of the copy and always restores the replica count - including on failure,
# via the EXIT trap. Nothing else in the cluster reconciles during that window; instances keep
# running because their own PVCs and pods are untouched.
#
# To put the same files onto the per-namespace PVCs of instances that already exist, use
# distribute-schema-dump.sh instead: those claims are ReadWriteMany and need no downtime.
#
# Usage: ./upload-central-dump.sh <version> [dump-file] [meta-file]
#   ./upload-central-dump.sh 2.43
#   ./upload-central-dump.sh 2.43 /tmp/dhis2-schema-2.43.sql.gz /tmp/dhis2-schema-2.43.sql.gz.meta
set -uo pipefail

VERSION="${1:-}"
if [ -z "$VERSION" ]; then
    echo "Usage: $0 <version> [dump-file] [meta-file]" >&2
    exit 1
fi
DUMP="${2:-/tmp/dhis2-schema-${VERSION}.sql.gz}"
META="${3:-${DUMP}.meta}"

# Resolve kubectl: honour an explicit KUBECTL override (e.g. a wrapper
# script), otherwise use kubectl on PATH.
KUBECTL="${KUBECTL:-kubectl}"
NS=dhis2-operator-system
DEPLOY=dhis2-operator-controller-manager
UPLOAD_POD=schema-dump-upload

if [ ! -s "$DUMP" ] || [ ! -s "$META" ]; then
    echo "ERROR: missing $DUMP or $META" >&2
    echo "Capture them first: ./capture-schema-dump.sh <ns> <instance> $VERSION" >&2
    exit 1
fi

RESTORED=0
cleanup() {
    $KUBECTL -n "$NS" delete pod "$UPLOAD_POD" --wait=false >/dev/null 2>&1
    if [ "$RESTORED" = "0" ]; then
        $KUBECTL -n "$NS" scale deploy/"$DEPLOY" --replicas=1 >/dev/null 2>&1
    fi
    echo "  operator restored to 1 replica, upload pod removed"
}
trap cleanup EXIT

echo "[1/5] Removing any pod left behind by a previous attempt..."
$KUBECTL -n "$NS" delete pod "$UPLOAD_POD" --wait=false >/dev/null 2>&1
sleep 5

echo "[2/5] Scaling $DEPLOY to 0 so the RWO volume is released..."
$KUBECTL -n "$NS" scale deploy/"$DEPLOY" --replicas=0
LEFT=1
for i in $(seq 1 30); do
    LEFT=$($KUBECTL -n "$NS" get pods -l app.kubernetes.io/name=dhis2-operator --no-headers 2>/dev/null | wc -l | tr -d '[:space:]')
    [ "$LEFT" = "0" ] && break
    sleep 5
done
if [ "$LEFT" != "0" ]; then
    echo "ERROR: manager pod did not terminate; volume is still attached" >&2
    exit 1
fi
echo "  volume released after $((i * 5))s"
sleep 10

echo "[3/5] Starting the upload pod (the only holder of the volume now)..."
$KUBECTL -n "$NS" run "$UPLOAD_POD" --image=busybox --restart=Never \
    --overrides="{
        \"spec\": {
            \"containers\": [{
                \"name\": \"$UPLOAD_POD\",
                \"image\": \"busybox\",
                \"command\": [\"sleep\", \"300\"],
                \"volumeMounts\": [{\"name\": \"schema-dumps\", \"mountPath\": \"/schema-dumps\"}]
            }],
            \"volumes\": [{\"name\": \"schema-dumps\", \"persistentVolumeClaim\": {\"claimName\": \"dhis2-schema-dumps\"}}]
        }
    }" --wait=false >/dev/null
if ! $KUBECTL -n "$NS" wait --for=condition=Ready pod/"$UPLOAD_POD" --timeout=120s >/dev/null 2>&1; then
    echo "ERROR: upload pod could not attach to the volume" >&2
    exit 1
fi

echo "[4/5] Copying $VERSION.sql.gz and its provenance sidecar..."
# kubectl cp has been observed keeping the SOURCE file name instead of the requested
# destination (dhis2-schema-2.43.sql.gz lands instead of 2.43.sql.gz), and init-database
# only ever opens <version>.sql.gz - so the names are asserted from inside the pod.
$KUBECTL -n "$NS" cp "$DUMP" "$UPLOAD_POD:/schema-dumps/$VERSION.sql.gz"
$KUBECTL -n "$NS" cp "$META" "$UPLOAD_POD:/schema-dumps/$VERSION.sql.gz.meta"
if ! $KUBECTL -n "$NS" exec "$UPLOAD_POD" -- sh -c \
    "[ -s /schema-dumps/$VERSION.sql.gz ] && [ -s /schema-dumps/$VERSION.sql.gz.meta ]"; then
    echo "ERROR: the files are not on the volume under the expected names" >&2
    $KUBECTL -n "$NS" exec "$UPLOAD_POD" -- ls -la /schema-dumps
    exit 1
fi
echo "  provenance now on the central PVC:"
$KUBECTL -n "$NS" exec "$UPLOAD_POD" -- cat "/schema-dumps/$VERSION.sql.gz.meta"

echo "[5/5] Returning the volume to the operator..."
$KUBECTL -n "$NS" delete pod "$UPLOAD_POD" --wait=false >/dev/null
sleep 5
$KUBECTL -n "$NS" scale deploy/"$DEPLOY" --replicas=1
RESTORED=1
$KUBECTL -n "$NS" wait --for=condition=Ready deploy/"$DEPLOY" --timeout=180s >/dev/null 2>&1
$KUBECTL -n "$NS" get deploy "$DEPLOY" --no-headers
echo "Done. New instances of $VERSION in namespaces seeded after this point will fast-init."
echo "Existing namespaces still hold their own copy: ./distribute-schema-dump.sh --all $DUMP $META"
