# Sifto repository guide

See [Contributing](CONTRIBUTING.md) or [貢献ガイド](CONTRIBUTING.ja.md) for setup and contribution requirements.

## Development and verification

- Use the repository's Make targets and Docker Compose for builds, formatting, and tests. Run commands from the repository root.
- Use `make fmt-go` and `docker compose exec -T api go test ./...` for Go changes.
- Use `make web-lint` and `make web-build` for web changes. The frontend uses the Next.js App Router.
- Use `make check-worker` for worker syntax and `make check-fast` or `make check` for combined checks.
- Apply local database migrations with `make migrate-up` and check the version with `make migrate-version`.
- Preserve existing changes and keep edits focused. Use both the [Japanese](web/src/i18n/dictionaries/ja.ts) and [English](web/src/i18n/dictionaries/en.ts) dictionaries for user-facing text.

## Project conventions

- Keep internal operational documents and evaluation drafts in Obsidian.
- Use `Asia/Tokyo` for the reporting date boundaries that already follow JST. Keep date filters consistent across daily, monthly, and model-level usage summaries.
- Check the API, worker, web settings, and usage accounting when changing model providers. Verify schema enforcement, retries, fallback behavior, and empty responses for structured output.
- Keep separate providers distinct in the [model catalog](shared/llm_catalog.json). List representative models and handle compatibility aliases in provider matching rules. Verify model names and prices before publishing changes.
- Keep model and provider displays dynamic, and check responsive layouts when changing tables or dashboards.
- For new push notification types, specify the kind, destination, payload, and trigger. Prefer in-app links and account for duplicates and daily limits.
