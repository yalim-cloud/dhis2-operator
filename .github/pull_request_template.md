## What does this PR do?

<!-- Link the issue it addresses, e.g. Fixes #123 -->

## Checklist

- [ ] Commits are signed off (`git commit -s`, DCO — see CONTRIBUTING.md)
- [ ] `make fmt vet lint` passes
- [ ] `make test` passes; new behavior has tests (bug fixes include a regression test)
- [ ] API/RBAC changes regenerated (`make manifests generate`) and committed
- [ ] `make build-installer` re-run if manifests changed (`dist/install.yaml`)
- [ ] README / docs updated for user-facing changes