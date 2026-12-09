#!/bin/bash

# Test script to verify resource limits are applied correctly

echo "Creating DHIS2Instance with resource limits..."
kubectl apply -f config/samples/dhis2-instance-with-limits.yaml

echo "Waiting for resources to be created..."
sleep 10

echo "Checking DHIS2 deployment resource limits..."
kubectl get deployment dhis2-instance-with-limits -o jsonpath='{.spec.template.spec.containers[0].resources}' | jq .

echo "Checking PostgreSQL deployment resource limits..."
kubectl get deployment dhis2-instance-with-limits-postgresql -o jsonpath='{.spec.template.spec.containers[0].resources}' | jq .

echo "Checking Redis deployment resource limits..."
kubectl get deployment dhis2-instance-with-limits-redis -o jsonpath='{.spec.template.spec.containers[0].resources}' | jq .

echo "Checking DHIS2 PVC storage limits..."
kubectl get pvc dhis2-instance-with-limits-data -o jsonpath='{.spec.resources.requests.storage}'

echo "Checking PostgreSQL PVC storage limits..."
kubectl get pvc dhis2-instance-with-limits-postgresql-data -o jsonpath='{.spec.resources.requests.storage}'

echo "Checking Redis PVC storage limits..."
kubectl get pvc dhis2-instance-with-limits-redis-data -o jsonpath='{.spec.resources.requests.storage}'

echo "Cleaning up..."
kubectl delete -f config/samples/dhis2-instance-with-limits.yaml