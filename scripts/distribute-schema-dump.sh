#!/bin/bash
# distribute-schema-dump.sh - Push schema dump files from the operator's CENTRAL PVC
# out to already-seeded per-namespace dhis2-schema-dumps PVCs.
#
# Why this exists: the operator only seeds a namespace PVC when the PVC is new or
# carries no dhis2.yalim.cloud/seeded label. Re-seeding the old way (delete the PVC,
# or clear the label) is destructive in a way that is easy to miss: with the label
# cleared, the reconciler stops wiring fast-init into the Deployment, so the running
# pod is replaced once to remove the volume and again when seeding finishes - two
# restarts of a live DHIS2 per namespace. The per-namespace PVCs are ReadWriteMany
# (ReadWriteMany), so the files can simply be rewritten in place while the
# instances keep running. No label change, no rollout.
#
# The central PVC is ReadWriteOnce and held by the operator pod, so this script reads
# the files from a local path instead (the output of capture-schema-dump.sh).
#
# Usage:
#   ./distribute-schema-dump.sh [--all] [--namespaces ns1,ns2] <file> [file...]
#
# Examples:
#   # after capture-schema-dump.sh webinar webinar1 2.42
#   ./distribute-schema-dump.sh --namespaces webinar /tmp/dhis2-schema-2.42.sql.gz /tmp/dhis2-schema-2.42.sql.gz.meta
#   ./distribute-schema-dump.sh --all /tmp/dhis2-schema-2.42.sql.gz /tmp/dhis2-schema-2.42.sql.gz.meta
#
# Every namespace gets one short-lived busybox pod that mounts its dump PVC, receives
# the files, and is deleted again. The pod is removed even when a step fails, because
# a leftover pod holding the claim blocks the next namespace's pod (and would sit on
# the volume until its sleep expires).

set -uo pipefail


# Resolve kubectl: honour an explicit KUBECTL override (e.g. a wrapper
# script), otherwise use kubectl on PATH.
KUBECTL="${KUBECTL:-kubectl}"
if ! command -v "$KUBECTL" >/dev/null 2>&1 && [ ! -x "$KUBECTL" ]; then
    echo "ERROR: kubectl not found (set KUBECTL to a wrapper or install kubectl)." >&2
    exit 1
fi

ALL=0
NAMESPACES=""
FILES=()

while [ $# -gt 0 ]; do
    case "$1" in
        --all) ALL=1; shift ;;
        --namespaces) NAMESPACES="$2"; shift 2 ;;
        -h|--help) sed -n '1,40p' "$0"; exit 0 ;;
        *) FILES+=("$1"); shift ;;
    esac
done

if [ ${#FILES[@]} -eq 0 ]; then
    echo "ERROR: no files given. Pass the .sql.gz and its .sql.gz.meta together."
    exit 1
fi
for f in "${FILES[@]}"; do
    if [ ! -s "$f" ]; then echo "ERROR: $f does not exist or is empty"; exit 1; fi
done
if [ "$ALL" -ne 1 ] && [ -z "$NAMESPACES" ]; then
    echo "ERROR: choose --all or --namespaces ns1,ns2"
    exit 1
fi
# Accept both "a,b" and "a b" as the namespace list.
NAMESPACES="${NAMESPACES//,/ }"

UPLOAD_POD="schema-dump-distribute"
cleanup() {
    for ns in $TOUCHED; do
        $KUBECTL -n "$ns" delete pod "$UPLOAD_POD" --wait=false >/dev/null 2>&1 || true
    done
}
TOUCHED=""
trap cleanup EXIT

if [ "$ALL" -eq 1 ]; then
    NAMESPACES=$($KUBECTL get pvc -A -o json 2>/dev/null | python3 -c "
import json,sys
d = json.load(sys.stdin)
for i in d['items']:
    m = i['metadata']
    if m['name'] != 'dhis2-schema-dumps' or m['namespace'] == 'dhis2-operator-system':
        continue
    if i['spec'].get('accessModes') != ['ReadWriteMany']:
        print('SKIP_NONRWX ' + m['namespace'])
        continue
    print(m['namespace'])
" | tr '\n' ' ')
fi

echo "=== Distributing ${#FILES[@]} file(s) to: $NAMESPACES ==="
OK=0; FAILED=""
for ns in $NAMESPACES; do
    case "$ns" in
        SKIP_NONRWX*) echo "  SKIP $ns (dump PVC is not ReadWriteMany - rewriting it would need downtime)"; FAILED="$FAILED ${ns#SKIP_NONRWX }"; continue ;;
    esac

    printf '  %-28s ' "$ns"
    $KUBECTL -n "$ns" delete pod "$UPLOAD_POD" --ignore-not-found --wait=true >/dev/null 2>&1
    if ! $KUBECTL -n "$ns" run "$UPLOAD_POD" \
        --image=busybox:1.36 \
        --restart=Never \
        --overrides="{
            \"spec\": {
                \"containers\": [{
                    \"name\": \"$UPLOAD_POD\",
                    \"image\": \"busybox:1.36\",
                    \"command\": [\"sleep\", \"120\"],
                    \"volumeMounts\": [{\"name\": \"schema-dumps\", \"mountPath\": \"/schema-dumps\"}]
                }],
                \"volumes\": [{\"name\": \"schema-dumps\", \"persistentVolumeClaim\": {\"claimName\": \"dhis2-schema-dumps\"}}]
            }
        }" \
        --wait=false >/dev/null 2>&1; then
        echo "FAILED (pod create)"; FAILED="$FAILED $ns"; continue
    fi
    if ! $KUBECTL -n "$ns" wait --for=condition=Ready pod/"$UPLOAD_POD" --timeout=120s >/dev/null 2>&1; then
        echo "FAILED (pod not ready)"; FAILED="$FAILED $ns"; continue
    fi

    copied=""
    failed_ns=0
    for f in "${FILES[@]}"; do
        # capture-schema-dump.sh writes /tmp/dhis2-schema-<version>.sql.gz; the name
        # init-database looks for is <version>.sql.gz (+ .meta).
        target="$(basename "$f" | sed 's/^dhis2-schema-//')"
        if ! $KUBECTL -n "$ns" cp "$f" "$UPLOAD_POD:/schema-dumps/$target" >/dev/null 2>&1; then
            echo "FAILED (cp $f)"; FAILED="$FAILED $ns"; failed_ns=1; break
        fi
        copied="$copied $target"
    done
    [ "$failed_ns" -eq 1 ] && continue

    # Confirm the files are visible under exactly the names the init container will
    # open. kubectl cp has been observed keeping the source file name when the
    # destination basename equals it, and a wrongly named sidecar is invisible to
    # the provenance gate.
    if ! $KUBECTL -n "$ns" exec "$UPLOAD_POD" -- sh -c "for n in$copied; do [ -f \"/schema-dumps/\$n\" ] || { echo \"missing \$n\"; exit 1; }; done" >/dev/null 2>&1; then
        echo "FAILED (not visible as:$copied)"; FAILED="$FAILED $ns"; continue
    fi
    echo "ok:$copied"; OK=$((OK + 1))
    $KUBECTL -n "$ns" delete pod "$UPLOAD_POD" --wait=false >/dev/null 2>&1
    TOUCHED="$TOUCHED $ns"
done

echo ""
echo "=== $OK namespace(s) updated, ${FAILED:-none} failed ==="
echo "Verify a namespace with:  $KUBECTL -n <ns> run check --image=busybox:1.36 --restart=Never --overrides='{\"spec\":{\"containers\":[{\"name\":\"check\",\"image\":\"busybox:1.36\",\"command\":[\"ls\",\"-la\",\"/schema-dumps\"],\"volumeMounts\":[{\"name\":\"d\",\"mountPath\":\"/schema-dumps\",\"readOnly\":true}]}],\"volumes\":[{\"name\":\"d\",\"persistentVolumeClaim\":{\"claimName\":\"dhis2-schema-dumps\"}}]}}' && $KUBECTL -n <ns> logs check && $KUBECTL -n <ns> delete pod check"
[ -n "$FAILED" ] && exit 1
exit 0
