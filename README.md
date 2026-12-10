# Frappe Package Manager (FPM)

[![CI](https://github.com/vyogotech/fpm/actions/workflows/ci.yml/badge.svg)](https://github.com/vyogotech/fpm/actions/workflows/ci.yml)
[![Release](https://github.com/vyogotech/fpm/actions/workflows/release.yml/badge.svg)](https://github.com/vyogotech/fpm/actions/workflows/release.yml)
[![Go Version](https://img.shields.io/github/go-mod/go-version/vyogotech/fpm)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

FPM is a package manager for [Frappe](https://frappeframework.com/) applications. It packages an app as a `.fpm` archive, publishes packages to HTTP or OCI repositories, and installs them into Frappe benches without requiring Git or a Node.js toolchain on the target machine.

FPM is a Go CLI. The repository also contains a small Nginx/WebDAV registry deployment for teams that want to host their own HTTP package repository.

## Why FPM?

Production servers should install a tested artifact, not compile an application while it is being deployed. Running asset builds on a production bench makes a release depend on the server's Node.js version, package-manager state, network access, filesystem, and build-time dependencies. That makes deployments slower and harder to reproduce. It can also leave a deployment in an uncertain state when a build fails halfway through.

FPM moves packaging and asset compilation into a controlled build step. The resulting `.fpm` package is an immutable release artifact with a recorded source commit, dependency metadata, vendored Python wheels, and compiled Frappe assets. The production bench installs those files instead of rebuilding them.

This gives teams:

- **Safer releases:** build and validate once, then deploy the same artifact everywhere.
- **More predictable deployments:** production does not need a frontend toolchain or a package download during installation.
- **Faster app delivery:** deployment systems copy and install a package rather than repeating a full application build.
- **Disconnected-environment support:** dependency bundles and vendored wheels can be transferred to an offline or restricted network and installed without reaching the public internet.
- **Traceability:** package metadata records the version, source commit, dependency pins, and build targets used to create the release.

Immutable application packages are a better fit for modern deployment systems than mutable production builds. FPM brings that model to Frappe applications.

## What FPM does

FPM supports the application lifecycle from source checkout to deployment:

- Package a Frappe app, its metadata, required Frappe apps, Python wheels, and compiled assets.
- Publish and retrieve packages from HTTP/WebDAV repositories or OCI registries such as GHCR.
- Resolve transitive `required_apps` dependencies and install them in dependency order.
- Install an app into a Frappe bench, optionally onto a specific site.
- Create dependency bundles for offline installation.
- Check whether a package already exists before building it.
- Mirror catalogued Frappe apps into one or more repositories.

A production package vendors Python dependencies by default. FPM also builds classic Frappe assets and supported JavaScript frontends during packaging, so the target bench does not need to run a frontend build.

## Bench vs. FPM (for Frappe developers)

If you already know `bench`, this is how FPM maps to your workflow:

| Traditional `bench` workflow | With FPM | Why it matters |
| --- | --- | --- |
| `bench get-app <git-url>` | `fpm install frappe/<app> --bench-path <bench>` | Pulls a prebuilt artifact instead of running `git clone` on the server. |
| `bench build` / `yarn build` | Happens inside `fpm package` | Target bench needs **no Node.js, yarn, or esbuild**. |
| `pip install -r requirements.txt` | Uses vendored `wheels/` (`--no-index`) | Works offline and pins exact dependency versions in `wheels/fpm-lock.txt`. |
| `bench --site <site> install-app` | `fpm install ... --site <site>` | Installs `required_apps` in dependency order with automatic rollback on error. |

## What's inside a `.fpm` package

A `.fpm` file is a standard ZIP archive containing everything needed to run the app on a bench without Git, Node.js, or PyPI:

```text
<app>-<version>.fpm (ZIP archive)
├── app_metadata.json           # App title, license, commit SHA, required_apps, checksum, bundle keys
├── icon.svg / icon.png         # Extracted app icon for registries & UI catalogues
├── <app>/
│   ├── hooks.py                # Frappe Python module
│   └── public/
│       ├── dist/               # Pre-compiled esbuild JS/CSS desk bundles
│       └── frontend/           # Pre-compiled Vite SPA (for apps like CRM, Wiki, LMS)
└── wheels/
    ├── fpm-lock.txt            # Exact pinned Python packages
    └── *.whl                   # Pre-downloaded Linux x86_64 Python wheels
```

## Video walkthroughs

Reproducible terminal recordings ([`docs/demos/`](docs/demos/README.md)) generated with VHS against a live Frappe v16 bench:

### 1. Install FPM & install an app ([`01-install.tape`](docs/demos/01-install.tape))
Installs the `fpm` CLI, configures `https://fpm.vyogo.tech`, searches packages, and installs `frappe/whatsapp` onto `dev.localhost` with offline wheels.

![Install FPM and install an app](docs/demos/01-install.gif)

### 2. Create a `.fpm` package ([`02-package.tape`](docs/demos/02-package.tape))
Packages `frappe/print_designer` (`v1.6.7`), compiles its 5 desk bundles, and vendors Python 3.14 wheels into `print_designer-1.6.7.fpm`.

![Create a .fpm package](docs/demos/02-package.gif)

### 3. Inspect what's inside a `.fpm` package ([`03-inspect.tape`](docs/demos/03-inspect.tape))
Unpacks `crm-16.0.2.fpm` to show `app_metadata.json`, `wheels/fpm-lock.txt`, and compiled SPA frontend assets.

![Inspect what's inside a .fpm package](docs/demos/03-inspect.gif)

## Install the CLI

Download a release binary from [GitHub Releases](https://github.com/vyogotech/fpm/releases), or use the installer on Linux and macOS:

```bash
curl -fsSL https://raw.githubusercontent.com/vyogotech/fpm/main/install.sh | bash
```

Check the installation:

```bash
fpm --version
fpm --help
```

The installer places the binary in `/usr/local/bin` and uses `sudo`. Review `install.sh` before using it in a production environment.

## Quick start with Vyogo's hosted repository

Vyogo provides a hosted FPM repository at [`https://fpm.vyogo.tech`](https://fpm.vyogo.tech). Configure it as the default repository:

```bash
fpm repo add vyogo https://fpm.vyogo.tech --priority 1
fpm repo default vyogo
```

The hosted repository includes official Frappe apps such as ERPNext. Search for ERPNext and install the latest available version into a Frappe bench:

```bash
fpm search frappe/erpnext --remote
fpm install frappe/erpnext --bench-path /path/to/frappe-bench
```

For a reproducible deployment, specify an exact ERPNext version:

```bash
fpm install frappe/erpnext==<version> --bench-path /path/to/frappe-bench
```

Use `--repo vyogo` when you want to select the hosted repository explicitly instead of using the default repository.

## Automated upstream mirror (`https://fpm.vyogo.tech` & GHCR)

To keep hosted packages in sync with upstream Frappe releases without manual packaging, FPM runs a GitHub Actions mirror pipeline ([`.github/workflows/mirror.yml`](.github/workflows/mirror.yml)) driven by [`catalog/apps.csv`](catalog/apps.csv).

**How each mirror run keeps packages current and verified:**

1. **Upstream discovery & idempotency:** Checks upstream GitHub release tags (latest patch per configured major line) or tracked branches, queries the target registries with `fpm exists`, and skips versions that are already published.
2. **Tiered dependency waves:** Builds and publishes Tier 0 standalone apps first (`erpnext`, `crm`, `builder`, `insights`, `wiki`, `lms`, `drive`, `payments`, `gameplan`, `print_designer`, `raven`, `whatsapp`), then runs Tier 1 apps (`hrms`, `webshop`, `education`) once their `required_apps` are available to pin against.
3. **Full asset & wheel build:** Compiles classic `bench build` desk bundles and Vite SPAs against Frappe `version-16`, and vendors `manylinux2014_x86_64` Python 3.14 wheels offline.
4. **Live container install gate (`--verify-install`):** Every built `.fpm` package is test-installed into a throwaway Frappe v16 container (`docker.io/vyogo/erpnext:sne-version-16`) before it is allowed to publish—withholding any broken build before users ever see it.
5. **Dual-backend publishing:** Publishes each verified build to both [`https://fpm.vyogo.tech`](https://fpm.vyogo.tech) and GHCR (`ghcr.io/vyogotech/fpm`).

> **Schedule:** [`.github/workflows/mirror.yml`](.github/workflows/mirror.yml) runs on a **monthly schedule** (`0 2 1 * *` — 1st of each month at `02:00 UTC`) to keep repository storage bounded while tracking upstream releases, and can also be triggered on demand via **Actions → FPM Catalog Mirror & GHCR Prepopulation** (`gh workflow run mirror.yml`).

## Package, publish, and install an app

The following workflow assumes that a Frappe app is checked out locally and that a package repository has already been configured.

### 1. Configure a repository

FPM supports HTTP repositories and OCI registries:

```bash
# HTTP/WebDAV repository
fpm repo add company https://packages.example.com --priority 10

# OCI registry, such as GitHub Container Registry
fpm repo add ghcr ghcr.io/example/fpm --type oci --username YOUR_USERNAME

# Show configured repositories
fpm repo list
fpm repo default company
```

The default repository is used when a command does not receive `--repo`.

### 2. Package the app

Run `fpm package` from the app directory. FPM validates that the source is a Frappe app before creating the archive.

```bash
cd /path/to/my-app
fpm package \
  --version 1.0.0 \
  --org myorg \
  --app-name my_app \
  --python-version 3.11 \
  --platform manylinux2014_x86_64
```

This creates `my_app-1.0.0.fpm` in the current directory and adds it to the local FPM store. Use `--skip-local-install` if you do not want that local copy.

For a development package that does not vendor Python wheels:

```bash
fpm package --version 1.0.0 --org myorg --package-type dev --bundle-deps=false
```

For a package that must install without network access, keep the default production settings and create a dependency bundle:

```bash
fpm package \
  --version 1.0.0 \
  --org myorg \
  --python-version 3.11 \
  --with-deps
```

Use `fpm package --help` for target-platform, asset-build, dependency-pinning, and frontend options.

### 3. Publish the package

Publish from the local store:

```bash
fpm publish myorg/my_app==1.0.0 --repo company
```

Or publish a package file directly:

```bash
fpm publish --from-file ./my_app-1.0.0.fpm --repo company
```

### 4. Search and install it

Search local packages without making network requests:

```bash
fpm search myorg/my_app
```

Search configured remote repositories too:

```bash
fpm search myorg/my_app --remote
```

Install the app into a Frappe bench. FPM resolves and installs transitive `required_apps` by default:

```bash
fpm install myorg/my_app==1.0.0 \
  --bench-path /path/to/frappe-bench
```

To install the app onto a site after adding it to the bench:

```bash
fpm install myorg/my_app==1.0.0 \
  --bench-path /path/to/frappe-bench \
  --site mysite.local
```

Preview the installation plan without changing the bench:

```bash
fpm install myorg/my_app==1.0.0 \
  --bench-path /path/to/frappe-bench \
  --dry-run
```

FPM rolls back bench changes when an installation fails. Use `--no-rollback` only when you explicitly want to keep partial changes.

## Command map

Run `fpm <command> --help` for the complete flag reference.

| Command | Purpose |
| --- | --- |
| `fpm package` | Build a `.fpm` package from a Frappe app checkout. |
| `fpm publish` | Publish a package or dependency bundle to a repository. |
| `fpm install` | Install a local or remote package into a Frappe bench. |
| `fpm search` | Search the local store and, with `--remote`, configured repositories. |
| `fpm get-app` | Download a package from a named repository into the local store. |
| `fpm exists` | Check package metadata without downloading the artifact. |
| `fpm deps` | Inspect dependencies and calculate an installation plan. |
| `fpm bundle` | Export a package and its transitive Frappe app dependencies for offline use. |
| `fpm mirror` | Build and publish apps from `catalog/apps.csv`. |
| `fpm repo add` | Configure an HTTP or OCI repository. |
| `fpm repo list` | List configured repositories. |
| `fpm repo default` | Set or show the default publish repository. |
| `fpm repo remove` | Remove a repository configuration. |

### Offline installation

Create a bundle from a package already in the local store:

```bash
fpm bundle frappe/hrms==16.0.0 --output ./hrms-bundle
```

Fetch missing dependencies from configured repositories while creating the bundle:

```bash
fpm bundle ./hrms-16.0.0.fpm --remote --output ./hrms-bundle
```

Copy the bundle to an offline machine and install it into a bench:

```bash
fpm install ./hrms-bundle --bench-path /path/to/frappe-bench
```

### Bulk mirroring

The catalog in [`catalog/apps.csv`](catalog/apps.csv) defines apps and release lines to mirror:

```bash
fpm mirror \
  --catalog catalog/apps.csv \
  --repo company \
  --python-version 3.11
```

Use `--dry-run` to inspect the plan, `--apps crm,hrms` to select apps, and repeat `--repo` to publish the same build to multiple backends. See [`catalog/README.md`](catalog/README.md) for the catalog format.

## Repository authentication

FPM does not write passwords or tokens to `~/.fpm/config.json`. For scripted or CI use, credentials can come from environment variables:

```bash
export REGISTRY_PASSWORD="$GITHUB_TOKEN"
fpm publish myorg/my_app==1.0.0 --repo ghcr
```

FPM also supports repository-specific variables. For a repository named `ghcr`, use `FPM_REPO_GHCR_PASSWORD`. OCI credentials can also come from the Docker or Podman credential store. If no credential is available, FPM prompts without echoing the secret.

## Host your own HTTP repository

This repository includes an Nginx/WebDAV deployment for an HTTP FPM repository. It is separate from the Go CLI.

Prerequisites:

- Docker or Podman with Compose support.
- `htpasswd` from `apache2-utils`, `httpd-tools`, or the equivalent package.

Start the repository:

```bash
./scripts/setup.sh
podman compose up -d
curl http://localhost:8080/health
```

Use `docker compose` instead of `podman compose` when Docker is your container runtime. Configure the CLI to use the local repository:

```bash
fpm repo add local http://localhost:8080 --priority 1
fpm repo default local
```

See [`fpm-repo-README.md`](fpm-repo-README.md) for authentication, user management, storage, backups, TLS, and production deployment guidance.

## Build from source

FPM requires Go 1.25 or newer, as declared in [`go.mod`](go.mod).

```bash
git clone https://github.com/vyogotech/fpm.git
cd fpm

go mod download
make build
./bin/fpm --help
```

Build the registry service as well:

```bash
make build-registry
```

Run the test suite:

```bash
make test
```

Useful Make targets:

```text
make build             Build the FPM CLI
make build-registry    Build the registry service
make test              Run tests with race detection and coverage
make test-integration  Run container-backed integration tests
make clean             Remove build artifacts
```

See [`CONTRIBUTING.md`](CONTRIBUTING.md) for the contribution workflow.

## Package format

A `.fpm` file is a ZIP archive containing the app and package metadata. A production package commonly includes:

```text
my_app-1.0.0.fpm
├── app_metadata.json
├── my_app/                 Frappe app source
├── requirements.txt        Python requirements, when present
├── pyproject.toml          Project metadata, when present
├── wheels/                 Vendored Python dependencies
│   └── fpm-lock.txt
└── public/ or assets/      Built application assets, when present
```

`app_metadata.json` records the package version, source commit, required Frappe apps, wheel target, and built asset information. See the packaging code and `fpm package --help` for implementation-level details.

## Documentation

- [`QUICK_START.md`](QUICK_START.md) — local HTTP repository walkthrough.
- [`fpm-repo-README.md`](fpm-repo-README.md) — complete HTTP repository deployment guide.
- [`catalog/README.md`](catalog/README.md) — catalog format and mirroring behavior.
- [`CONTRIBUTING.md`](CONTRIBUTING.md) — development and contribution workflow.
- [`CHANGELOG.md`](CHANGELOG.md) — release history.
- [`VISION.md`](VISION.md) — project direction.
- [`VPS_DEPLOYMENT.md`](VPS_DEPLOYMENT.md) — VPS deployment notes.

## License

FPM is released under the [MIT License](LICENSE).
