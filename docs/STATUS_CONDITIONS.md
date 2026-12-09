# DHIS2Instance Status Conditions

The operator reports standard `metav1.Condition`s so external automation
(a provisioning portal, a metadata package installer, monitoring) can tell when
an instance is safe to configure via its API. Implementation:
`internal/controller/status_conditions.go`.

## Conditions (on `DHIS2Instance.status.conditions`)

| Type | True when | Reasons |
|---|---|---|
| `DatabaseReady` | PostgreSQL StatefulSet has ≥1 ready replica | `PostgreSQLReady`, `PostgreSQLNotReady`, `PostgreSQLNotFound`, `InstanceStopped` |
| `DHIS2Ready` | DHIS2 webapp responds on `/api/system/info` (200/301/302/401/403; probed only after DB is ready) | `APIResponding`, `APINotResponding`, `APINotReady`, `WaitingForDatabase`, `InstanceStopped` |
| `Ready` | Both of the above are True | `InstanceReady`, `ComponentsNotReady`, `InstanceStopped` |

## Behavior

- HTTP probe: 5s timeout, redirects not followed (a 302 to the login page
  proves the webapp is up); 404/5xx and transport errors are not ready.
- While not `Ready` (and not intentionally stopped) the reconciler requeues
  every 30s — DHIS2 first boot (Flyway migrations) can take many minutes and
  HTTP readiness transitions generate no Kubernetes events.
- Stopped instances (`spec.stopped: true`) report all conditions False with
  reason `InstanceStopped` and are not polled.

## Consuming readiness

```bash
kubectl -n <ns> get dhis2instance <name> \
  -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}'
```

Automation that needs a usable instance (for example a metadata package
installer) should wait for `Ready=True` before calling the DHIS2 API.

`DHIS2Ready` is also the relaxation signal for the first-boot **bootstrap
profile**: while it is not True (and the instance is younger than
`POSTGRES_BOOTSTRAP_MAX_AGE`), PostgreSQL runs with a temporarily raised CPU
limit so the ~19k index builds in a schema dump are not throttled by the
instance's normal CPU limit.
