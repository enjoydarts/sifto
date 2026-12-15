# Contributing to Sifto

[日本語](CONTRIBUTING.ja.md) · [README](README.en.md) · [Getting started](docs/en/getting-started.md)

## Before you start

- Search existing issues and pull requests before opening a new one.
- For a substantial change, open an issue first to discuss the approach.
- Keep changes focused and explain user-visible impact, relevant tradeoffs, and any required configuration or migration.
- Do not include credentials, personal data, or private production information in issues, commits, or test fixtures.

## Development

The repository uses Docker Compose and Make for development and checks. See the getting started guide for prerequisites and environment setup. Common commands:

```sh
make up
make check-fast
make check
```

`make check-fast` checks Go formatting and worker Python syntax. `make check` also runs worker tests, web lint, and a web production build. The relevant services must be running for container-based checks. For isolated production-image checks, use `make app-runtime-api`, `make app-runtime-worker`, or `make app-runtime-web` as appropriate.

Run the checks relevant to your change before submitting. If a check cannot run in your environment, say which one and why in the pull request.

## Pull requests

- Describe the problem and the change, and link related issues.
- Include screenshots or recordings for visual changes.
- Update user-facing documentation when behavior or setup changes.
- Add or update tests when behavior changes.
- Keep commits understandable and avoid bundling unrelated changes.
- Confirm that generated files, secrets, local environment files, and unrelated changes are not included.

See the [MIT License](LICENSE) for the project's license terms.
