# Contributing to dhis2-operator

Thanks for your interest in improving the YaLIM dhis2-operator!

## Developer Certificate of Origin (DCO)

All contributions must be signed off, certifying you have the right to submit
the code under the project's Apache-2.0 license (see [DCO](https://developercertificate.org/)):

```bash
git commit -s -m "feat: describe your change"
```

This adds a `Signed-off-by:` line with your name and email. Use your real
identity; anonymous contributions cannot be accepted. By signing off, you
license your contribution under Apache-2.0 (inbound = outbound, per the
license, Section 5). No separate CLA is required.

## Development Workflow

1. Fork the repository and create a topic branch from `main`.
2. Make your change. Keep commits focused and the history readable.
3. Run the checks locally before pushing:

   ```bash
   make fmt vet lint    # formatting, vet, golangci-lint
   make test            # unit + envtest suite (downloads envtest binaries)
   make manifests generate  # if you touched API types or RBAC markers
   ```

   If you changed API types, commit the regenerated CRDs
   (`config/crd/bases/`) and deepcopy code, and rebuild the installer with
   `make build-installer`.

4. Open a pull request against `main`. CI runs lint, unit tests, and e2e
   (Kind) on every PR.

## Code Conventions

- Follow the existing kubebuilder scaffold layout (`api/`, `internal/controller/`,
  `internal/utils/`).
- Every new `.go` file starts with the license header:

  ```go
  // Copyright 2025-2026 The YaLIM Authors.
  // SPDX-License-Identifier: Apache-2.0
  ```

- Add or extend table-driven tests for behavior changes; bug fixes should
  include a regression test that fails without the fix.
- User-facing behavior changes need a matching update in `README.md` or `docs/`.

## Reporting Bugs and Requesting Features

Use the issue templates. For security issues, follow [SECURITY.md](SECURITY.md)
instead — never open a public issue for a vulnerability.