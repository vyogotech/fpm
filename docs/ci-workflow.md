# CI/CD Workflow for Frappe Apps: Without FPM vs. With FPM

This guide explains how continuous integration and deployment (CI/CD) works for custom Frappe apps **without FPM** versus **with FPM**, and provides ready-to-use GitHub Actions workflows for both setups.

Ready-to-copy workflow YAML files:

- [`docs/examples/ci-without-fpm.yml`](examples/ci-without-fpm.yml) — traditional `bench get-app` workflow (without FPM)
- [`docs/examples/ci-with-fpm-oci.yml`](examples/ci-with-fpm-oci.yml) — FPM build, publish, and deploy workflow using an OCI registry (`ghcr.io`)
- [`docs/examples/ci-with-fpm-http.yml`](examples/ci-with-fpm-http.yml) — FPM build and publish workflow using an HTTP / WebDAV repository

---

## Side-by-Side Comparison

| Dimension | Without FPM (`bench get-app`) | With FPM (`fpm package` / `fpm publish` / `fpm install`) |
| --- | --- | --- |
| **Where builds run** | On every target server or container at deploy time | Once in CI (`fpm package`) |
| **Target server requirements** | `git`, Node.js / `yarn`, `esbuild` / Vite, `pip`, compiler toolchains | `fpm` and an existing Frappe bench (`--bench-path`) |
| **External network needed on deploy** | GitHub (`git clone`), PyPI (`pip`), npm/Yarn registries | Only your FPM repository (or local `.fpm` file offline) |
| **JS/CSS & SPA assets** | Built during deployment (`bench build` / frontend build) | Precompiled in CI (`public/dist` + Vite `public/frontend`) |
| **Python dependencies** | Resolved live from PyPI at install time | Vendored as target-platform wheels inside `.fpm` (`--platform`, `--python-version`) |
| **Dependency checks** | Verified only when `bench install-app` runs | Recorded in package metadata (`required_apps`) and resolved automatically |
| **Idempotency & immutability** | Mutable git branches/tags; rebuilding later can pull newer sub-dependencies | Content-addressed immutable `.fpm` package; `fpm exists` prevents duplicate rebuilds |
| **Failure recovery** | Manual cleanup of `apps/`, `sites/apps.txt`, and site DB | Automatic bench rollback (`--rollback`, enabled by default) and DocType repair |

---

## 1. CI/CD Workflow Without FPM

Without FPM, CI only validates code and creates a Git tag or branch commit. Every target environment (staging, production VMs, or container builds) must clone the source repository, compile frontend bundles, and resolve Python packages over the internet.

```mermaid
flowchart LR
    A["Push / PR / Git Tag"] --> B["GitHub Actions: Lint & Unit Tests"]
    B --> C["Create Git Tag (v1.2.0)"]
    C --> D["Target Server / Deploy Runner"]
    D --> E["bench get-app (git clone)"]
    E --> F["pip install from PyPI"]
    F --> G["yarn + bench build / Vite"]
    G --> H["bench --site ... install-app / migrate"]
```

### Example GitHub Actions Workflow (Without FPM)

Full example file: [`docs/examples/ci-without-fpm.yml`](examples/ci-without-fpm.yml).

In this model, CI runs tests and creates a GitHub Release, while deployment scripts invoke `bench` directly on the target host:

```yaml
name: CI / CD (Without FPM)

on:
  pull_request:
    branches: [main]
  push:
    tags:
      - "v*.*.*"

jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - name: Check out app repository
        uses: actions/checkout@v4

      - name: Set up Python & Node.js
        uses: actions/setup-python@v5
        with:
          python-version: "3.14"

      - name: Run linters / unit checks
        run: |
          python -m pip install --upgrade pip ruff pytest
          ruff check .
          # In a typical setup without prebuilt FPM artifacts, full Frappe tests
          # require provisioning a bench, MariaDB, Redis, and Node in CI.

  release:
    needs: test
    if: startsWith(github.ref, 'refs/tags/v')
    runs-on: ubuntu-latest
    permissions:
      contents: write
    steps:
      - name: Check out app repository
        uses: actions/checkout@v4

      - name: Create GitHub Release (source tarball only)
        uses: softprops/action-gh-release@v2
        with:
          generate_release_notes: true

  deploy-staging:
    needs: release
    if: startsWith(github.ref, 'refs/tags/v')
    runs-on: ubuntu-latest
    steps:
      - name: Deploy via bench get-app over SSH
        env:
          APP_TAG: ${{ github.ref_name }}
        run: |
          # Every target server needs git, Node.js/yarn, pip access, and build RAM:
          # ssh deploy@staging.example.com "
          #   cd /home/frappe/frappe-bench &&
          #   bench get-app --branch $APP_TAG https://github.com/myorg/my_app.git &&
          #   bench build --app my_app &&
          #   bench --site site1.local migrate
          # "
          echo "Deploying $APP_TAG via bench get-app on target host"
```

### Trade-Offs of the Non-FPM Flow

- **Slow, fragile deploys**: Running `yarn install`, `esbuild`, Vite, and `pip` on a live VM consumes CPU/RAM and fails if PyPI, npm, or GitHub is unreachable or rate-limited.
- **Configuration drift**: Two servers deploying `v1.2.0` at different times can get different transitive npm/pip versions unless every lockfile and constraint matches.
- **No deploy-ready artifact**: A GitHub Release source archive cannot be installed offline or verified before hitting production.

---

## 2. CI/CD Workflow With FPM

With FPM, your CI pipeline builds the complete deployable artifact **once** using `fpm package`, checks whether that exact version/commit is already published via `fpm exists`, and publishes the immutable `.fpm` archive with `fpm publish`. Target environments only run `fpm install`.

```mermaid
flowchart LR
    A["PR / Push to main"] --> B["Lint + Dry Package Validation"]
    C["Push Git Tag (v1.2.0)"] --> D["fpm exists (skip if already built)"]
    D --> E["fpm package (assets + Vite + target wheels)"]
    E --> F["fpm publish -> HTTP / OCI Repo"]
    F --> G["CD / Production Bench: fpm install"]
```

### What `fpm package` Does in CI

1. **Compiles frontend assets**: Builds classic `*.bundle.*` desk entry points (`public/dist`, controlled by `--build-assets`, on by default) **and** Vite SPA frontends under `<app>/public/frontend` (`--build-frontend`, on by default). You do not need a full target bench checked out in CI if you pass `--frappe-ref` (or `--bench-path` when a bench is present).
2. **Vendors Python wheels for your target server**: Cross-downloads wheels matching `--platform` (for example `manylinux2014_x86_64`) and `--python-version` (for example `3.14`) so target servers install offline (`--no-index`).
3. **Records app compatibility**: Infers `required_apps` from `hooks.py` using `--repo`, `--bench-path`, or `--requires`, constraining them to the release line (for example `>=16.0.0-0,<17.0.0`, or exact pins with `--requires-exact`).

### Example A: GitHub Actions CI/CD With FPM + OCI Registry (`ghcr.io`)

Full example file: [`docs/examples/ci-with-fpm-oci.yml`](examples/ci-with-fpm-oci.yml) (includes the `deploy-production` job).

This workflow builds and publishes an immutable `.fpm` package to GitHub Container Registry (`ghcr.io`) on every `v*.*.*` tag, and validates packaging on pull requests without publishing.

```yaml
name: Build & Publish FPM Package (OCI)

on:
  pull_request:
    branches: [main]
  push:
    tags:
      - "v*.*.*"

env:
  APP_ORG: myorg
  APP_NAME: my_app
  PYTHON_VERSION: "3.14"
  TARGET_PLATFORM: manylinux2014_x86_64
  FRAPPE_REF: version-16
  OCI_REPO_URL: ghcr.io/${{ github.repository_owner }}/fpm

jobs:
  package-check:
    if: github.event_name == 'pull_request'
    runs-on: ubuntu-latest
    steps:
      - name: Check out app repository
        uses: actions/checkout@v4

      - name: Install FPM CLI
        run: curl -fsSL https://raw.githubusercontent.com/vyogotech/fpm/main/install.sh | bash

      - name: Set up Python & Node.js for CI asset/wheel build
        uses: actions/setup-python@v5
        with:
          python-version: ${{ env.PYTHON_VERSION }}

      - name: Set up Node.js
        uses: actions/setup-node@v4
        with:
          node-version: "22"

      - name: Build test package (dry verification)
        run: |
          mkdir -p dist
          fpm package . \
            --version "0.0.0-pr.${{ github.event.pull_request.number }}" \
            --org "${{ env.APP_ORG }}" \
            --app-name "${{ env.APP_NAME }}" \
            --python-version "${{ env.PYTHON_VERSION }}" \
            --platform "${{ env.TARGET_PLATFORM }}" \
            --frappe-ref "${{ env.FRAPPE_REF }}" \
            --output-path ./dist
          ls -lh ./dist/*.fpm

  publish-fpm:
    if: startsWith(github.ref, 'refs/tags/v')
    runs-on: ubuntu-latest
    permissions:
      contents: read
      packages: write
    steps:
      - name: Check out app repository
        uses: actions/checkout@v4

      - name: Install FPM CLI
        run: curl -fsSL https://raw.githubusercontent.com/vyogotech/fpm/main/install.sh | bash

      - name: Set up Python & Node.js
        uses: actions/setup-python@v5
        with:
          python-version: ${{ env.PYTHON_VERSION }}

      - name: Set up Node.js
        uses: actions/setup-node@v4
        with:
          node-version: "22"

      - name: Configure OCI repository
        run: |
          fpm repo add ghcr "${{ env.OCI_REPO_URL }}" \
            --type oci \
            --username "${{ github.actor }}"

      - name: Derive package version from git tag
        id: meta
        run: |
          VERSION="${GITHUB_REF_NAME#v}"
          echo "version=$VERSION" >> "$GITHUB_OUTPUT"

      - name: Check if package is already published (idempotency guard)
        id: check
        env:
          FPM_REPO_GHCR_PASSWORD: ${{ secrets.GITHUB_TOKEN }}
        run: |
          set +e
          fpm exists "${{ env.APP_ORG }}/${{ env.APP_NAME }}==${{ steps.meta.outputs.version }}" \
            --repo ghcr \
            --platform "${{ env.TARGET_PLATFORM }}" \
            --python-version "${{ env.PYTHON_VERSION }}" \
            --commit "${{ github.sha }}"
          rc=$?
          set -e
          if [ "$rc" -eq 0 ]; then
            echo "exists=true" >> "$GITHUB_OUTPUT"
          elif [ "$rc" -eq 10 ]; then
            echo "exists=false" >> "$GITHUB_OUTPUT"
          else
            echo "fpm exists failed with exit code $rc" >&2
            exit "$rc"
          fi

      - name: Package .fpm artifact
        if: steps.check.outputs.exists == 'false'
        env:
          FPM_REPO_GHCR_PASSWORD: ${{ secrets.GITHUB_TOKEN }}
        run: |
          mkdir -p dist
          fpm package . \
            --version "${{ steps.meta.outputs.version }}" \
            --org "${{ env.APP_ORG }}" \
            --app-name "${{ env.APP_NAME }}" \
            --python-version "${{ env.PYTHON_VERSION }}" \
            --platform "${{ env.TARGET_PLATFORM }}" \
            --frappe-ref "${{ env.FRAPPE_REF }}" \
            --repo ghcr \
            --output-path ./dist

      - name: Publish .fpm package to GHCR
        if: steps.check.outputs.exists == 'false'
        env:
          FPM_REPO_GHCR_PASSWORD: ${{ secrets.GITHUB_TOKEN }}
        run: |
          PKG_FILE=$(ls dist/*.fpm | head -n 1)
          fpm publish --from-file "$PKG_FILE" --repo ghcr
```

> [!TIP]
> Authentication passwords are never stored in `~/.fpm/config.json`. Pass credentials at runtime using `FPM_REPO_<UPPERCASE_REPO_NAME>_PASSWORD` (for example `FPM_REPO_GHCR_PASSWORD`), `REGISTRY_PASSWORD`, or `FPM_REGISTRY_TOKEN`.

---

### Example B: Publishing to an HTTP / WebDAV Repository

Full example file: [`docs/examples/ci-with-fpm-http.yml`](examples/ci-with-fpm-http.yml).

If your organization hosts a WebDAV/Nginx FPM repository (for example `https://fpm.example.com`), swap `--type oci` for `--type http`:

```yaml
      - name: Configure HTTP FPM repository
        run: |
          fpm repo add corp https://fpm.example.com \
            --type http \
            --username "${{ secrets.FPM_HTTP_USER }}"

      - name: Package & publish to HTTP repository
        env:
          FPM_REPO_CORP_PASSWORD: ${{ secrets.FPM_HTTP_PASSWORD }}
        run: |
          VERSION="${GITHUB_REF_NAME#v}"
          mkdir -p dist
          fpm package . \
            --version "$VERSION" \
            --org myorg \
            --python-version "3.14" \
            --platform manylinux2014_x86_64 \
            --frappe-ref version-16 \
            --repo corp \
            --output-path ./dist

          PKG_FILE=$(ls dist/*.fpm | head -n 1)
          fpm publish --from-file "$PKG_FILE" --repo corp
```

If your app depends on other FPM packages (such as `frappe/frappe` or `frappe/erpnext`), passing `--repo corp` lets `fpm package` query the repository for compatible versions when writing `required_apps`, or you can pass explicit constraints like `--requires frappe>=16.0.0-0,<17.0.0`.

---

### Example C: Deploying to a Target Bench (CD Step)

Once CI has published the `.fpm` package, your deployment job or target server does **not** clone git, run `yarn`, or reach PyPI. It installs directly into the bench:

```yaml
  deploy-production:
    needs: publish-fpm
    if: startsWith(github.ref, 'refs/tags/v')
    runs-on: ubuntu-latest
    steps:
      - name: Install package onto remote Frappe bench
        env:
          VERSION: ${{ github.ref_name }}
        run: |
          # On the target server:
          # fpm repo add ghcr ghcr.io/myorg/fpm --type oci --username deploy-bot
          # export FPM_REPO_GHCR_PASSWORD="..."
          #
          # Preview the dependency and install plan first if desired:
          # fpm install "myorg/my_app==${VERSION#v}" \
          #   --bench-path /home/frappe/frappe-bench \
          #   --dry-run
          #
          # Install into the bench and onto the site (use --overwrite when upgrading an existing bench copy):
          # fpm install "myorg/my_app==${VERSION#v}" \
          #   --bench-path /home/frappe/frappe-bench \
          #   --site prod.example.com \
          #   --overwrite
          echo "Deploy target runs: fpm install myorg/my_app==${VERSION#v} --bench-path /home/frappe/frappe-bench --site prod.example.com --overwrite"
```

Note how `fpm install` behaves on an existing bench:

- Without `--overwrite`, if the bench already has `my_app`, `fpm install` keeps the existing bench copy and only installs it onto `--site` (useful for multi-tenant benches).
- With `--overwrite`, it replaces the bench copy with the requested version cleanly and clears the Frappe site cache before verifying synced DocTypes.

---

## Migration Checklist: Moving From `bench get-app` to FPM

1. **Move build tooling out of production**: Keep Node.js, `yarn`, and build compilers in your GitHub Actions runner rather than on production VMs.
2. **Pin target architecture & Python version in CI**: Set `--platform` (for example `manylinux2014_x86_64` or `manylinux2014_aarch64`) and `--python-version` to match your production servers.
3. **Add `fpm exists` before `fpm package`**: Exit code `0` means that exact version/commit/platform is already published; exit code `10` means safe to build and publish.
4. **Use environment variables for auth**: Supply `FPM_REPO_<NAME>_PASSWORD` via GitHub Actions Secrets or `GITHUB_TOKEN`.
5. **Switch CD scripts to `fpm install`**: Replace `bench get-app` + `bench build` on target hosts with `fpm install <org>/<app>==<version> --bench-path ... --site ... --overwrite`.
