# Security Policy

## Supported Versions

| Version | Supported |
|---------|-----------|
| `main`  | Yes       |
| Older tags | No — please upgrade |

## Reporting a Vulnerability

**Please do not open a public issue for security vulnerabilities.**

Use GitHub's private vulnerability reporting:
<https://github.com/yalim-cloud/dhis2-operator/security/advisories/new>

This delivers your report directly to the maintainers without public
disclosure. We aim to acknowledge reports within 5 business days and will
keep you informed as we work on a fix and coordinate a disclosure date.

## Scope Notes

- The operator manages DHIS2, PostgreSQL, and Redis workloads. Findings in
  those upstream products should be reported to their respective projects;
  findings in how this operator *configures* them (credentials handling, RBAC,
  generated manifests, probe/exec paths) are in scope here.
- Sample manifests under `config/samples/` intentionally contain the
  well-known DHIS2 default credentials for demo purposes. They are not
  secrets and must never be used in production.