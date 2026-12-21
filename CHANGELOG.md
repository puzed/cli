# Changelog

## 0.1.0 - 2026-12-21

First public release.

- `puzed login`, `logout` and `whoami` manage API keys, with several profiles.
- `puzed k8s kubeconfig` prints a kubeconfig for a cluster, or merges it into yours with `--merge`, so `kubectl` works.
- `puzed k8s clusters ls`, `k8s nodes ls` and `workers ls` list what you have, with `--output json` for scripts.
- `puzed network` adds, lists and revokes private network devices. Private keys are made on your machine and never sent.
- `puzed api` sends any authenticated request to the API.
