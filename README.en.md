# Sifto

[日本語](README.md)

Sifto is a self-hosted app for collecting articles from RSS feeds and individual URLs, reading them, and revisiting what you save. It extracts article text and can use your chosen AI provider to identify facts, generate summaries, and prepare digests.

## Features

- RSS and individual URLs, OPML import and export, and full-text article search
- Article summaries, fact and faithfulness checks, digests, and topic-based organization
- Article-based Q&A, read-later lists, notes, highlights, and Obsidian export
- Summary playback, audio briefings, and podcast feeds
- Model selection by task, with recorded LLM usage and cost metrics

## Get started

Follow the [getting started guide](docs/en/getting-started.md) to run Sifto with Docker Compose. It covers local development, database setup, and checking your first article.

To use AI features, add your provider API keys in Settings and select models for the tasks you want to run. See the [shared model catalog](shared/llm_catalog.json) for available models. Configure integrations such as audio publishing and notifications as needed.

## Documentation

| Topic | English | 日本語 |
| --- | --- | --- |
| Installation and configuration | [Getting started](docs/en/getting-started.md) | [導入ガイド](docs/ja/getting-started.md) |
| Components and data flow | [Architecture](docs/en/architecture.md) | [アーキテクチャ](docs/ja/architecture.md) |
| Development and contributions | [Contributing](CONTRIBUTING.md) | [貢献ガイド](CONTRIBUTING.ja.md) |
| Vulnerability reporting | [Security](SECURITY.md) | [セキュリティ](SECURITY.ja.md) |

## License

Sifto is available under the [MIT License](LICENSE).
