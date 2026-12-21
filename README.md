# puzed

The command-line client for Puzed Platform. It is a single binary for macOS and Linux that talks to the platform's public API with an API key.

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/puzed/cli/main/install.sh | sh
```

Or download a binary from [Releases](https://github.com/puzed/cli/releases), or build it with Go:

```sh
go install github.com/puzed/cli/cmd/puzed@latest
```

## Use it with kubectl

```sh
puzed login --url https://<your Puzed Platform>
puzed k8s kubeconfig --cluster home --merge
kubectl get nodes
```

`puzed` gets you connected. From there you use `kubectl`, Helm or anything else that reads a kubeconfig.

## Commands

| Command | Does |
| --- | --- |
| `puzed login`, `logout`, `whoami` | Manage stored API keys. |
| `puzed k8s clusters ls`, `puzed k8s nodes ls` | List clusters and their nodes. |
| `puzed k8s kubeconfig [--cluster C] [--merge]` | Print a kubeconfig, or merge it into yours. |
| `puzed workers ls` | List worker hosts. |
| `puzed network status` | Show the private network. |
| `puzed network devices add <name> [--qr]` | Add a device. Its private key is made on your machine and never sent. |
| `puzed network devices ls`, `config`, `revoke` | Manage devices. |
| `puzed api <method> <path>` | Send any authenticated API request. |
| `puzed version` | Show the client's and the API's versions. |

Run `puzed <command> --help` for its flags. Listing commands take `--output json`.

In CI, set `PUZED_API_URL` and `PUZED_API_KEY` instead of logging in.

Exit codes: 0 success, 1 failure, 2 usage error, 3 authentication or permission error, 4 API unreachable.

## Check a download

Release binaries are built by [GitHub Actions](.github/workflows/release.yml) from the tagged source, and each one has a signed record of the commit and workflow that built it:

```sh
gh attestation verify puzed-linux-amd64 --repo puzed/cli
```

## Develop

You need Go 1.25 or newer, and Node for the generated API client.

```sh
make test    # formatting, vet, tests, and that the generated client is current
make build   # binaries for every platform in dist/
```

`internal/apiclient/zz_generated.go` is generated from `api/openapi.json`. To use a new API operation, add it to the list in `tools/gen-client.mjs` and run `node tools/gen-client.mjs https://<your Puzed Platform>/openapi.json`.

Releases are automatic. Every push to `main` that adds a `feat:` or `fix:` commit, or a breaking change (`feat!:`), publishes the next version to [Releases](https://github.com/puzed/cli/releases), with notes from the commits. Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/); `docs:`, `ci:`, `test:` and `chore:` commits do not release.

## License

[AGPL-3.0](LICENSE)
