# Contributing

Thank you for your help with Pademelon. This page tells how to report a bug, suggest a feature and send a pull request.

## Bugs and ideas

- To report a bug, open an issue. Give the Pademelon version, the TrueNAS version and the steps that show the bug. `pademelon -version` shows the version.
- To suggest a feature, open an issue.
- To report a vulnerability, do not open an issue. Refer to [SECURITY.md](SECURITY.md).
- To report an accessibility problem, refer to [ACCESSIBILITY.md](ACCESSIBILITY.md#report-a-problem).

## Pull requests

For a large change, open an issue first. Then we can agree on the design before you write the code.

Before you send a pull request:

1. Run `go test ./...`.
2. Run `go vet ./...`.
3. Run `gofmt -l .`. It must print nothing.

CI runs the same commands. [documentation/development.md](documentation/development.md) tells how to build Pademelon and run it against a NAS.

## Rules

- CI checks where the code can change a VM or a guest. Read [the rules that CI checks](documentation/development.md#rules-that-ci-checks).
- A new libvirt verb is a design decision. Name it in the pull request.
- Do not add `guest-exec`. [documentation/guest-agent.md](documentation/guest-agent.md#why-there-is-no-guest-exec) tells why.
- Do not edit the files in `internal/web/novnc`. They are a copy of noVNC.
- Do not edit the generated keyboard layouts in `console.html`. Change `scripts/gen-console-layouts.py` and run it.

## Style

- Keep each change small. Match the style of the code near it.
- Comments tell why, not what.
- Write the docs in Simplified Technical English, like the existing pages: short sentences, active voice, and one instruction in each sentence.
- To add or correct a translation, follow [the translation guide](internal/web/i18n/README.md).

## AI use

I review each change by hand. [documentation/ai-use.md](documentation/ai-use.md) tells how I use AI in this project. You can use AI tools too, but you must understand and test the code that you send.

## Licence

Pademelon uses the [GPL-3.0 licence](LICENSE). When you send a contribution, you agree that it uses the same licence.
