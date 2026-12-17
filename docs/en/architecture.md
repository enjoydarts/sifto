# Architecture

[日本語](../ja/architecture.md) · [Getting started](getting-started.md) · [Repository README](../../README.en.md)

Sifto is a self-hostable, multi-service application for collecting and processing reading sources. Its main components are a Next.js web client, a Go API, a Python processing worker, PostgreSQL, Redis, a search service, and a background job orchestrator. The deployment environment supplies these dependencies; this document describes their roles without assuming a particular hosting topology.

## Components

| Component | Responsibility | Implementation reference |
| --- | --- | --- |
| Web client | User interface, authentication-aware requests, and presentation of items, settings, search, and audio features | [`web/src/app`](../../web/src/app), [`web/src/lib`](../../web/src/lib) |
| API | HTTP API, authorization, persistence coordination, settings, and integrations | [`api/cmd/server`](../../api/cmd/server), [`api/internal/handler`](../../api/internal/handler) |
| Background workflows | Inngest functions coordinate scheduled and event-driven work such as source fetching, item processing, digests, and audio jobs | [`api/internal/inngest`](../../api/internal/inngest) |
| Worker | Content extraction and model-backed tasks invoked by the API/workflows | [`worker/app/routers`](../../worker/app/routers), [`worker/app/services`](../../worker/app/services) |
| PostgreSQL | Durable application data, including users, sources, items, settings, and usage records | [`db/migrations`](../../db/migrations) |
| Redis | Cache and coordination support used by API workflows | [`api/internal`](../../api/internal) |
| Search service | Meilisearch provides full-text search and related indexes | [`api/internal/service`](../../api/internal/service) |
| Shared definitions | Model catalog, prompt defaults, and other data shared across components | [`shared`](../../shared) |

The exact deployment arrangement is configurable. Local development uses the repository's Compose and Makefile workflows; production deployments should provide equivalent services and secrets using the operator's chosen platform. See the [getting started guide](getting-started.md) for local setup.

## Article data flow

1. A user adds a feed or URL through the web client. The API validates the request and stores source and item records.
2. A background workflow fetches eligible sources and queues item processing. The workflow coordinates retries and persists processing state.
3. The worker extracts readable content and performs configured model tasks such as fact extraction, checks, and summarization. The API/workflow layer stores results and usage metadata.
4. Processed items become available through the API. Search indexing and derived views are updated as applicable; the web client presents the content for reading, triage, and review.

The implementation of the main processing path is in [`process_item_flow.go`](../../api/internal/inngest/process_item_flow.go). Worker task endpoints are organized under [`worker/app/routers`](../../worker/app/routers). Individual stages can be retried and may use configured fallback models.

## Model providers, credentials, and cost

The shared [`llm_catalog.json`](../../shared/llm_catalog.json) describes supported providers, models, capabilities, and catalog metadata consumed by the API and worker. Model selection can be configured by task purpose through user settings. Provider credentials are handled as user settings: the API stores encrypted credentials and exposes their presence/status to the interface rather than returning the secret value. See [`settings_service.go`](../../api/internal/service/settings_service.go) and the catalog loader [`llm_catalog.py`](../../worker/app/services/llm_catalog.py).

Model calls can produce usage records with provider, model, purpose, token counts, and cost data when available. Pricing may be estimated from catalog metadata, while some providers can report cost directly. Usage and cost views are therefore observability data, and may be incomplete when a provider does not return usage or pricing information. See [`llm_usage_recording.go`](../../api/internal/inngest/llm_usage_recording.go) and [`llm_usage_service.go`](../../api/internal/service/llm_usage_service.go).

## Optional audio and storage integrations

Audio features are optional. Audio briefings combine script generation, configurable text-to-speech providers, and audio assembly. The API coordinates the workflow and storage; the worker handles script and speech tasks, while an audio-concatenation implementation produces the final asset. Podcast feeds can expose selected published audio. The current implementation uses Cloudflare R2 for audio objects and supports several speech providers. These integrations require corresponding credentials and configuration. See [`audio_briefing_pipeline.go`](../../api/internal/service/audio_briefing_pipeline.go), [`audio_briefing_script.py`](../../worker/app/routers/audio_briefing_script.py), and [`infra/audio-concat`](../../infra/audio-concat).

## Development and deployment boundary

For development, use the repository's Compose services and Makefile commands described in [Getting started](getting-started.md). A deployment must provide the API, web client, worker, database, cache, search, and background orchestration services required by the selected features, along with application secrets. Optional integrations such as model providers, email, push notifications, observability, and audio storage can be enabled as needed. Exact resource sizing, networking, secret management, and deployment procedures depend on the hosting environment and are intentionally left to its operator documentation.
