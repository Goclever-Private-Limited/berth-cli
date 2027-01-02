# berth

Deploy your container images from a terminal or a pipeline. `berth` is the command-line tool for Berth: whatever
you can do with your projects in the web app, you can do here, through the same API and with the same permissions.

## Install

Each line runs only when the one before it worked, so a download that fails its checksum is never installed. The
archives, for amd64 and arm64, are on the
[latest release](https://github.com/Goclever-Private-Limited/berth-cli/releases/latest).

### macOS

```sh
base=https://github.com/Goclever-Private-Limited/berth-cli/releases/latest/download
file=berth_darwin_$(uname -m | sed 's/x86_64/amd64/').tar.gz
curl -fsSLO "$base/$file" && curl -fsSLO "$base/checksums.txt" &&
  shasum -a 256 --check --ignore-missing checksums.txt &&
  tar -xzf "$file" berth &&
  sudo mkdir -p /usr/local/bin && sudo install berth /usr/local/bin/
```

### Linux

```sh
base=https://github.com/Goclever-Private-Limited/berth-cli/releases/latest/download
file=berth_linux_$(uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/').tar.gz
curl -fsSLO "$base/$file" && curl -fsSLO "$base/checksums.txt" &&
  sha256sum --check --strict --ignore-missing checksums.txt &&
  tar -xzf "$file" berth &&
  sudo install berth /usr/local/bin/
```

### Windows

In PowerShell. Open a new window afterwards, so that it finds `berth`.

```powershell
$base = "https://github.com/Goclever-Private-Limited/berth-cli/releases/latest/download"
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
$file = "berth_windows_$arch.zip"
Invoke-WebRequest "$base/$file" -OutFile $file -UseBasicParsing
Invoke-WebRequest "$base/checksums.txt" -OutFile checksums.txt -UseBasicParsing
$want = (Select-String -Path checksums.txt -SimpleMatch "  $file").Line.Split(" ")[0]
$dir = "$env:LOCALAPPDATA\Programs\berth"
if ((Get-FileHash $file).Hash -eq $want) {
  Expand-Archive -Force $file -DestinationPath $dir
  $path = [Environment]::GetEnvironmentVariable("Path", "User")
  if ($path -notlike "*$dir*") { [Environment]::SetEnvironmentVariable("Path", "$path;$dir", "User") }
} else { Write-Error "The download does not match its checksum" }
```

### Verify the release

To check with [cosign](https://docs.sigstore.dev/cosign/) that this repository's release workflow made the checksums:

```sh
base=https://github.com/Goclever-Private-Limited/berth-cli/releases/latest/download
curl -fsSLO "$base/checksums.txt.sigstore.json"
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github.com/Goclever-Private-Limited/berth-cli/\.github/workflows/release\.yml@refs/tags/v'
```

With Go: `go install github.com/Goclever-Private-Limited/berth-cli/cmd/berth@latest`

## Sign in

```sh
berth login https://berth.example.com   # your Berth API address
berth whoami
```

`berth` prints a link and opens it in your browser, which may be on another machine. Approve only a sign-in that you
started yourself. The token is kept in your system's keychain: Keychain on macOS, Credential Manager on Windows, and
the Secret Service (GNOME Keyring, KWallet) on Linux. `berth logout` ends the sign-in; `berth logout --all` also ends
every browser and other terminal. `berth terminals list` shows where you are signed in, and `berth terminals end <id>`
ends one of them.

A server or a pipeline has no keychain. Use a project token there, as below.

## Use

```sh
berth projects create shop
berth apps create web --project shop
berth search web                        # your projects and apps, by name

export BERTH_PROJECT=shop BERTH_APP=web BERTH_ENVIRONMENT=staging

printf %s "$GITHUB_PAT" | berth registry set --kind github --username octocat
berth registry set --kind google --host asia-south1-docker.pkg.dev --file key.json
berth deploy ghcr.io/acme/web:v1.4.0 --port 3000 --wait
berth status
berth logs --follow

berth variables set LOG_LEVEL debug
berth secrets set API_KEY < api-key.txt

berth services on database             # Postgres for every app of the project

berth copies create --wait             # one file for pg_restore, kept for 7 days
berth copies download <copy ID>

berth scaling set --max 3              # copies under load, in production

berth domains add api.stripe.com --reason "Card payments"
berth metrics --range 7d

berth promote --wait                   # run in production what staging runs
berth deploys list --env production
berth rollback <deploy ID> --env production --wait

berth billing                          # this month's spend of all your projects
berth plan                             # the yearly plan and its prices
berth orders create --years 1 --invoice-to "Acme Pvt Ltd"
berth orders pay <order ID>
berth orders invoice <order ID>
berth credit set-limit 1000            # or pay as you go
berth credit add 500
```

`berth --help` lists every command, and `berth <command> --help` explains one.

- A new account's first project, "My project", is made when it first signs in.
- A project runs in one region, which cannot change later. `berth regions list` shows them. With several, choose one:
  `berth projects create shop --region ap`.
- `--wait` makes the command fail when the release fails, so a pipeline stops there.
- A deploy keeps the port, health path and size of the one before, unless you give new ones.
- Secrets come from stdin, a file or a hidden prompt, never from the command line.
- `berth services` switches a project's Postgres (`database`), Redis and RabbitMQ on and off in one environment. The apps restart
  with the connection details as variables. Switched off, Postgres keeps its data until `delete-data`; Redis and RabbitMQ do not.
  `berth services list` says when a database's disk is almost full; `berth services wake database` starts one that was
  paused for it, so that you can delete data.
- `berth copies` makes files of a project's Postgres that you can download, up to 3 a day. A download never replaces a
  file, and only you can read it; on Windows, whoever can read the folder can.
- `berth orders pay` and `berth credit add` open the payment company's page in a browser on this machine, so they do not
  work over SSH; pay in the web app there. Card and bank details never reach `berth` or Berth. With `--output json`
  they open nothing and print the page's address and the fields to post to it. Amounts are in whole rupees; in JSON
  they are in paise.
- An app reaches only the outside domains on its list, and each environment has its own. A pre-approved domain works
  within a minute; any other waits for approval. `berth domains blocked` shows what an app tried to reach and could not.
- `berth metrics` never shows a missing figure as 0. It says `no data` when nothing was recorded, `not available` when
  the service does not measure it yet, and `query failed` when it could not be read. In JSON these are each chart's
  `state`, and `requests_total_state` and `error_share_state` for the two totals; the figure itself is `null`.
  `--chart cpu` shows every point of one chart.
- A project can be suspended. Its apps are then stopped, commands that change or start something fail with the reason,
  and `--wait` fails when the suspension ended its deploy. `berth projects list` and `berth projects show` say since
  when and why; in JSON that is `suspended`, which is absent otherwise.
- `--output json` prints the API's answer for scripts. Errors go to stderr, and the exit code is not 0.

| Variable               | Meaning                                                     |
| ---------------------- | ----------------------------------------------------------- |
| `BERTH_API_URL`     | API address; also `--api`. `berth login` saves it           |
| `BERTH_TOKEN`       | Project token for pipelines; used before a saved sign-in    |
| `BERTH_PROJECT`     | Default for `--project`                                     |
| `BERTH_APP`         | Default for `--app`                                         |
| `BERTH_ENVIRONMENT` | Default for `--env`: `staging` or `production`              |

## In a pipeline

Create a token with `berth tokens create github --project shop` and store it as the secret `BERTH_TOKEN`. Then copy
one of these:

- [GitHub Actions](examples/github-actions.yml)
- [GitLab CI](examples/gitlab-ci.yml)

A project token deploys and manages variables. Some commands, such as `search`, `billing`, `services`, `copies`, `orders`,
`credit`, `domains` and `metrics`, need a person who signed in; the API refuses the token there.

## Versions

The API states the oldest version of `berth` it supports, and an older one stops with a message that says where to get
the new one. `berth version --check` shows both.

## Develop

You need Go, in the version `go.mod` names.

```sh
make test       # no network and no account needed
make lint
make generate   # the API client, after openapi/berth.v1.yaml changed
```

`openapi/berth.v1.yaml` is the part of the API's contract that the CLI uses. It is generated from the full contract,
so change it there and not here. `internal/cli/coverage_test.go` runs every command against a fake API that holds each
request to the contract, and fails when an operation has neither a command nor a written reason for having none.

To release, push a tag such as `v0.1.0`. The release workflow builds, signs and publishes it.

Report a security problem privately, through the repository's Security tab, and not in an issue.

## License

[Apache-2.0](LICENSE)
