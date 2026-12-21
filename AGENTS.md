# AGENTS: puzed CLI

- This repository is public. Keep internal hostnames, addresses, names and details of the closed-source platform out of code, tests, commits and docs.
- `main` lives on Gitea and is mirrored to GitHub (`.gitea/workflows/mirror.yml`). GitHub only builds and releases; never commit there directly, or the mirror stops.
- `puzed` is a thin client of the public REST API. It has no privileged path and runs no other programs. It does not deploy to clusters: `puzed k8s kubeconfig` hands over to `kubectl`.
- `internal/cli.Run` is the whole program; `cmd/puzed` only passes the process in. Tests run commands in-process against the fake API in `internal/cli/fake_test.go`.
- The API key never appears in output, errors or argv. Usage errors do not echo arguments or flag values, since a pasted key can land there.
- Never edit `internal/apiclient/zz_generated.go`; see the README.
- Builds stay static (`CGO_ENABLED=0`) and reproducible. Puzed Platform bundles release binaries by checksum, so never change a published release: publish a new version.
- Commit messages are Conventional Commits: they decide the next version (`fix:` patch, `feat:` minor, `!` major). Never tag or write release notes by hand, and never commit release output back.
- Run `make test` before pushing.
