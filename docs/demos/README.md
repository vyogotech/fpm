# FPM Terminal Demo Recordings

These [VHS](https://github.com/charmbracelet/vhs) `.tape` scripts produce reproducible terminal walkthroughs for Frappe developers:

1. **`01-install.tape`** — Installing the `fpm` CLI, configuring the `vyogo` repository (`https://fpm.vyogo.tech`), searching available apps, and installing `frappe/crm` onto a live Frappe v16 bench (`dev.localhost`) without `git`, `node`, or `yarn`.
2. **`02-package.tape`** — Packaging a real Frappe app (`frappe/print_designer` `v1.6.7`) into an immutable `.fpm` artifact with compiled desk bundles and vendored Python 3.14 wheels.
3. **`03-inspect.tape`** — Unpacking `crm-16.0.2.fpm` to show `app_metadata.json`, `icon.svg`, `wheels/fpm-lock.txt`, and prebuilt frontend assets.

## Prerequisites

- `vhs` (`v2.0.0+`), `ttyd`, `ffmpeg`, `google-chrome` / Chromium
- `podman`, `unzip`, `jq`, `tree`, `git`

## Recording the Demos

On a Linux `x86_64` Podman host (e.g. with `docker.io/vyogo/erpnext:sne-version-16` available):

```bash
# If your distribution's ffmpeg lacks libx264 (e.g. Fedora ffmpeg-free), VHS renders
# .webm + .gif cleanly and you can transcode .webm -> .mp4 on macOS/Ubuntu:
VHS_NO_SANDBOX=true vhs docs/demos/03-inspect.tape
VHS_NO_SANDBOX=true vhs docs/demos/02-package.tape
VHS_NO_SANDBOX=true vhs docs/demos/01-install.tape

# Transcode .webm to GitHub-ready H.264 MP4:
for f in 01-install 02-package 03-inspect; do
  ffmpeg -y -i "${f}.webm" -c:v libx264 -crf 20 -pix_fmt yuv420p -movflags +faststart "${f}.mp4"
done
```

## Embedded GIFs in `README.md`

The three rendered `.gif` files (`01-install.gif`, `02-package.gif`, and `03-inspect.gif`) live in this directory and are embedded directly in the root `README.md`. Re-running `vhs` updates them in place.
