# Development

This page tells how to build, test and change Pademelon. For how it works inside, refer to [architecture.md](architecture.md). For the policy on AI help, refer to [ai-use.md](ai-use.md).

## Build and test

```bash
go test ./...
go vet ./...
gofmt -l .
go build ./cmd/pademelon
```

CI runs the same commands. `gofmt -l .` must print nothing.

## Run against a real NAS

To run a local build against the NAS, forward the libvirt socket over SSH, and point Pademelon at the local end:

```bash
ssh -N -L /tmp/libvirt.sock:/run/truenas_libvirt/libvirt-sock root@<nas> &
./pademelon -socket /tmp/libvirt.sock -log-level debug
```

This is much faster than a new container image for each change.

With SSH key access, you can also run a test build on the NAS itself. Bind it to loopback, so that it is not on the network:

```bash
scp pademelon <nas>:/path/to/home/pademelon-test
ssh <nas> 'sudo /path/to/home/pademelon-test -socket /run/truenas_libvirt/libvirt-sock -listen 127.0.0.1:18088 -log-level debug'
curl -s http://127.0.0.1:18088/api/vms
```

[troubleshooting.md](troubleshooting.md) has the `virsh` and `midclt` commands to examine a VM or the middleware by hand.

## Rules that CI checks

`.github/workflows/build.yml` fails the build if a change breaks one of these rules:

1. **libvirt write verbs only in `internal/actions`.** `DomainCreate`, `DomainDestroy`, `DomainUndefine`, `DomainShutdown*`, `DomainReboot`, `DomainSuspend`, `DomainResume`, `DomainSetMemory*`, `DomainAttachDevice*` and `DomainDetachDevice*` are not permitted in other packages. The one exception is `DomainSetMemoryStatsPeriod`, which starts the balloon statistics timer and does not change the guest.
2. **Only seven reviewed verbs in `internal/actions`:** `DomainCreate`, `DomainShutdownFlags`, `DomainDestroy`, `DomainReboot`, `DomainSuspend`, `DomainResume` and `DomainGetInfo`. A new verb is a design decision. Name it in the pull request.
3. **No `guest-exec`, anywhere.** Refer to [guest-agent.md](guest-agent.md#why-there-is-no-guest-exec).
4. **Agent write commands only in `internal/actions`.** For example `guest-fstrim`, `guest-set-time`, `guest-shutdown` and `guest-fsfreeze-freeze`. Tests are exempt.

## Tests that keep things in step

Some values are in two places. A test fails if they disagree:

- The page refresh in `index.html` and `clocks.UIRefresh`.
- The Docker `HEALTHCHECK` timeout and the probe timeout.
- The theme list in `theme.go` and the theme picker and CSS in `index.html`. Each theme must also pass the WCAG AA contrast check.
- The fields of the create wizard and the Go types in `internal/actions`.
- The translation catalogs and `en.json`: keys, placeholders and plural forms.
- The accessibility features of the pages.
- The middleware calls and the schemas saved from TrueNAS 25.10 in `internal/truenas/testdata`.

## Translations

The texts of the pages are in `internal/web/i18n/*.json`. To add a text, a language or a correction, follow [the translation guide](../internal/web/i18n/README.md).

## The website

`site/` has the website at <https://perkyquirky.github.io/Pademelon/>. `site/build.py` makes it, with no packages to install.

The demo is the real `internal/web/index.html`. `site/demo/demo.js` takes the place of the server and answers each API call with sample data. When you add or change an API route that the page uses, change `demo.js` too.

To see the website on your computer:

```bash
python3 site/build.py /tmp/pademelon-site
python3 -m http.server -d /tmp/pademelon-site 8000
```

The output folder must be empty or new. A push to `main` that changes the website or the page publishes the website again (`.github/workflows/pages.yml`).

## Third-party code and generated files

- `internal/web/novnc` is an unchanged copy of noVNC. Update it with `scripts/update-novnc.sh <tag>`, and review the diff. CI does not update it. A test checks the tree against its `PROVENANCE` hash.
- The keyboard layouts of the console come from `scripts/gen-console-layouts.py`. Do not edit the generated block in `console.html` by hand.
- The dashboard icons in `images/icons/` come from `scripts/gen-icons.py`. The script reads the mascot from `index.html`. If you change the mascot, run the script again.
- `design/mockups` holds static HTML mockups of the page. Open them in a browser.

## Ideas not built yet

- Hide chosen VMs from the list.
- A list layout as an option to the boxes.
- Choose which NICs of a VM show.
- Polling rates that you set in the page.
- Graphs of CPU, memory and IO over time.
