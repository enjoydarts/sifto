# Getting Started

[日本語](../ja/getting-started.md) · [Architecture](architecture.md) · [README](../../README.en.md)

This guide starts a local Sifto development stack with Docker Compose. It assumes a fresh clone and a local Clerk development instance. Sifto does not create user accounts automatically: the email you sign in with must already exist in the local database.

## Prerequisites

- Git
- Docker Engine with the Docker Compose plugin
- `make`
- OpenSSL (for creating local secrets)
- The `migrate` CLI from [golang-migrate](https://github.com/golang-migrate/migrate) with its PostgreSQL driver, available as the `migrate` command on your host. `make migrate-up` invokes this host command; it does not run migrations inside a container.
- A Clerk development application and a user with a verified primary email. The login page has sign-in only; sign-up is disabled.

## 1. Create local configuration

From the repository root, copy the example if `.env` is missing.

```sh
if [ ! -f .env ]; then cp .env.example .env; fi
```

Generate separate random values for the internal API secret, worker secret, and user-secret encryption key:

```sh
openssl rand -hex 32
openssl rand -hex 32
openssl rand -hex 32
```

Each command prints 64 hexadecimal characters representing 32 random bytes. Put each output into a different matching variable in `.env`: `INTERNAL_API_SECRET`, `INTERNAL_WORKER_SECRET`, and `USER_SECRET_ENCRYPTION_KEY`. Replace the example placeholder values. Keep `.env` private and do not commit it.

The API hashes `USER_SECRET_ENCRYPTION_KEY` with SHA-256 and uses the resulting 32-byte key for AES-GCM. Keep this value stable: changing it makes provider keys already saved in this local database impossible to decrypt.

Configure Clerk in `.env` and disable the API's development authentication bypass.

```dotenv
NEXT_PUBLIC_CLERK_PUBLISHABLE_KEY=pk_test_...
CLERK_SECRET_KEY=sk_test_...
CLERK_JWT_ISSUER=<issuer-from-your-clerk-instance>
CLERK_JWKS_URL=<jwks-url-for-your-clerk-instance>
ALLOW_DEV_AUTH_BYPASS=false
```

Use the development keys for the same Clerk instance. The Next.js web service requires these keys, including for its health endpoint. Set the issuer to the Clerk Frontend API URL and the JWKS URL to that URL followed by `/.well-known/jwks.json`. Leave `CLERK_JWT_AUDIENCE` empty unless your tokens have an audience you want Sifto to verify. If the stack is already running, run `make up` again to apply the changed environment. [Clerk session-token verification](https://clerk.com/docs/guides/sessions/manual-jwt-verification)

Keep `INNGEST_DEV=true` for the local Inngest server. When `ALLOW_DEV_AUTH_BYPASS` is also `true`, the API uses `DEV_AUTH_USER_ID` before checking the Clerk token. Setting the bypass to `false` lets the API resolve requests to the Clerk-linked user you create below.

After signing in, add a supported provider API key in Sifto Settings to enable AI tasks such as fact extraction and summarization. Sifto encrypts the saved keys using `USER_SECRET_ENCRYPTION_KEY`.

## 2. Start the database and apply migrations

Start PostgreSQL first, then wait until it accepts connections:

```sh
docker compose up -d --wait postgres
docker compose exec -T postgres pg_isready -U sifto
```

The readiness command should report that PostgreSQL is accepting connections. Apply and verify the schema from the repository root:

```sh
make migrate-up
make migrate-version
```

These Make targets use the host `migrate` executable and the default local DSN `postgres://sifto:sifto@localhost:5432/sifto?sslmode=disable`. If you changed the local database settings, override `LOCAL_MIGRATE_DB`, for example:

```sh
make migrate-up LOCAL_MIGRATE_DB='postgres://sifto:your-password@localhost:5432/sifto?sslmode=disable'
```

## 3. Create a local user and start the application

Before the first sign-in, create a local database user with the verified primary email in your Clerk development account. Use the lowercase form of the address in place of the example.

```sh
docker compose exec -T postgres psql -U sifto -d sifto -c "INSERT INTO users (email) VALUES ('you@example.com') ON CONFLICT (email) DO NOTHING;"
```

Start the application services:

```sh
make up
make ps
```

Open `http://localhost:3000/login` and sign in. In Settings, add a supported LLM provider key and select models for the tasks you want to run. In Sources, add an RSS feed or an individual article URL. Open the resulting item to check its processing status.

## Local endpoints

| Service | URL | Notes |
|---|---|---|
| Web | <http://localhost:3000> | Clerk sign-in required for protected pages |
| API | <http://localhost:8081> | The container listens on port 8080 |
| API health | <http://localhost:8081/health> | Checks database, Redis, Worker, Meilisearch, and Inngest |
| Web health | <http://localhost:3000/health> | Reports web and API health |
| Worker | <http://localhost:8000/health> | Internal processing service |
| Meilisearch | <http://localhost:7700> | Local search service |
| Inngest Dev Server | <http://localhost:8288> | Local job development UI |

## Optional integrations

The core stack does not need credentials for email, push, GitHub export, audio storage, or external LLM providers. Configure these only when you want the related feature:

- Add a provider API key in Sifto Settings for LLM extraction, summaries, Ask, and other model-backed features.
- Configure `RESEND_API_KEY` and `RESEND_FROM_EMAIL` for email delivery.
- Configure `ONESIGNAL_APP_ID`, `ONESIGNAL_REST_API_KEY`, and `NEXT_PUBLIC_ONESIGNAL_APP_ID` for push notifications.
- Configure the `GITHUB_APP_*` values to export to an Obsidian vault backed by GitHub.
- Configure `AUDIO_BRIEFING_R2_*` and a text-to-speech provider for audio briefings. Publishing a podcast also requires the public bucket and feed configuration. See [Audio concatenation](../../infra/gcp/README.md).

See [`.env.example`](../../.env.example) for the full configuration reference. Empty optional values disable or limit their corresponding integration.

## Troubleshooting

- **`make migrate-up` says `migrate: command not found`:** install golang-migrate with its PostgreSQL driver and make sure `migrate` is on your host `PATH`.
- **Migration cannot connect:** make sure PostgreSQL is ready with `docker compose exec -T postgres pg_isready -U sifto`; check that port 5432 is available and that `LOCAL_MIGRATE_DB` matches the local database credentials.
- **The web app redirects to login or shows no sign-in provider.** Check both Clerk keys in `.env`, run `make up`, and verify the Clerk instance has a user with a verified primary email.
- **Sign-in succeeds but user resolution is forbidden:** insert that same verified email into the local `users` table as shown above. New user registration is intentionally disabled.
- **API health is degraded:** inspect `make ps` and `make logs-api`, `make logs-worker`; the health endpoint checks PostgreSQL, Redis, Worker, Meilisearch, and Inngest.
- **A saved provider key cannot be read:** restore the original `USER_SECRET_ENCRYPTION_KEY` used when saving it. The database does not store a recoverable copy of this key.
- **A host port is already in use:** stop the process using it or change the corresponding host-side port mapping in `docker-compose.yml`.

## Development checks

Run the repository's standard checks through Make and Docker Compose:

```sh
make check-fast
make check-worker-full
make check-web
make check
```

`make check` runs formatting checks, Worker syntax checks and tests, Web lint, and a production Web build. Web container commands such as `make web-build` require the `web` service to be running.
