# Installer page

The GitHub Pages site is only the Omnia Build installer. `site/index.html` and
`site/install.sh` are copies of the repository root `install.sh`, so both

```bash
curl -fsSL https://kr12345ad.github.io/ | sh
curl -fsSL https://kr12345ad.github.io/omnia-build/installv1.sh | sh
```

serve and execute the same POSIX shell installer. There are no marketing pages
or other assets in `site/`.

## How deployment works

`.github/workflows/pages.yml` runs on changes to `install.sh` or `site/` on
`main` (and can be dispatched manually). Before uploading the Pages artifact the
workflow copies the root `install.sh` over `site/index.html` and
`site/install.sh`, so the hosted page can never drift from the tested script.

The installer detects macOS/Linux and amd64/arm64, downloads the matching
`omnia_<os>_<arch>.tar.gz` release archive (falling back to legacy
`san_<os>_<arch>.tar.gz` assets), verifies `SHA256SUMS` when available, installs only `omnia` into `~/.local/bin` (it does not install a `san` alias), and supports
`install`, `upgrade`, `uninstall`, `--version`, `--dir`, `--repo`, `--binary`,
and `--no-modify-path`.

## Local preview and testing

```bash
sh -n install.sh
sh install.sh --binary ./bin/omnia --dir /tmp/omnia-install --no-modify-path
/tmp/omnia-install/omnia version
```

To preview the static artifact locally:

```bash
python3 -m http.server 8000 --bind 127.0.0.1 --directory site
```

`site/index.html` is the raw shell script on purpose: the page contains
nothing except the installer, and `curl -fsSL <page> | sh` works directly.
