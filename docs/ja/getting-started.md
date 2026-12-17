# はじめに

[English](../en/getting-started.md) · [アーキテクチャ](architecture.md) · [README](../../README.md)

このガイドでは、Docker Compose で Sifto の開発環境を起動します。新しく clone したリポジトリと、ローカル用の Clerk 開発インスタンスを前提にしています。Sifto はユーザーを自動登録しません。サインインに使うメールアドレスは、あらかじめローカル DB に登録しておく必要があります。

## 前提条件

- Git
- Docker Engine と Docker Compose plugin
- `make`
- ローカル秘密鍵の生成に使う OpenSSL
- PostgreSQL driver を含む [golang-migrate](https://github.com/golang-migrate/migrate) の `migrate` CLI。`make migrate-up` はホスト上の `migrate` コマンドを実行し、コンテナ内では実行しません。
- Clerk の開発用アプリケーションと、検証済みの primary email を持つユーザー。ログイン画面はサインイン専用で、新規登録は無効です。

## 1. ローカル設定を作る

リポジトリのルートで、`.env` がまだない場合に限りサンプルをコピーします。既存のローカル設定は上書きしません。

```sh
if [ ! -f .env ]; then cp .env.example .env; fi
```

内部 API 用、Worker 用、ユーザー秘密情報の暗号化用に、それぞれ異なる乱数を生成します。

```sh
openssl rand -hex 32
openssl rand -hex 32
openssl rand -hex 32
```

各コマンドは、32 バイトの乱数を表す 64 桁の 16 進文字列を出力します。出力をそれぞれ `.env` の `INTERNAL_API_SECRET`、`INTERNAL_WORKER_SECRET`、`USER_SECRET_ENCRYPTION_KEY` に設定し、サンプルの値を置き換えてください。`.env` はコミットせず、ローカルで安全に保管してください。

API は `USER_SECRET_ENCRYPTION_KEY` を SHA-256 でハッシュし、32 バイトの鍵として AES-GCM に使います。この値を変えると、現在のローカル DB に保存済みの provider API key を復号できなくなります。同じ DB を使う間は値を維持してください。

Web でサインインするには、Clerk の開発用設定を `.env` に追加し、API の開発用認証バイパスを無効にします。

```dotenv
NEXT_PUBLIC_CLERK_PUBLISHABLE_KEY=pk_test_...
CLERK_SECRET_KEY=sk_test_...
CLERK_JWT_ISSUER=<your-clerk-instance-issuer>
CLERK_JWKS_URL=<your-clerk-instance-jwks-url>
ALLOW_DEV_AUTH_BYPASS=false
```

同じ Clerk 開発インスタンスのキーを使います。Next.js の Web サービスでは、ヘルスチェックにもこれらのキーが必要です。issuer には Clerk の Frontend API URL を、JWKS URL にはその末尾に `/.well-known/jwks.json` を付けた値を指定します。トークンの audience を Sifto で検証する場合は、`CLERK_JWT_AUDIENCE` にその値を設定します。起動済みの環境に設定を反映するには、もう一度 `make up` を実行してください。[Clerk のセッショントークン検証](https://clerk.com/docs/guides/sessions/manual-jwt-verification)

ローカルの Inngest サーバーには `INNGEST_DEV=true` を使います。`ALLOW_DEV_AUTH_BYPASS` も `true` にすると、API は Clerk トークンの検証より先に `DEV_AUTH_USER_ID` を使います。バイパスを `false` に設定すると、API は後の手順で登録する Clerk 連携ユーザーとしてリクエストを処理します。

事実の抽出や要約などの AI 機能を使う場合は、サインイン後に Sifto の設定画面で対応プロバイダーの API キーを登録します。Sifto は登録したキーを `USER_SECRET_ENCRYPTION_KEY` で暗号化します。

## 2. DB を起動して migration を適用する

まず PostgreSQL を起動し、接続可能になるまで待ちます。

```sh
docker compose up -d --wait postgres
docker compose exec -T postgres pg_isready -U sifto
```

readiness command が PostgreSQL は接続を受け付けていると表示したら、リポジトリのルートから schema を適用してバージョンを確認します。

```sh
make migrate-up
make migrate-version
```

これらの Make target はホスト上の `migrate` CLI を使います。既定の接続先は `postgres://sifto:sifto@localhost:5432/sifto?sslmode=disable` です。DB 設定を変更した場合は `LOCAL_MIGRATE_DB` を指定します。

```sh
make migrate-up LOCAL_MIGRATE_DB='postgres://sifto:your-password@localhost:5432/sifto?sslmode=disable'
```

## 3. ローカルユーザーを登録して起動する

最初のサインイン前に、Clerk 開発アカウントの検証済みメインメールアドレスをローカル DB に追加します。下記の例を、小文字にそろえたメールアドレスに置き換えてください。

```sh
docker compose exec -T postgres psql -U sifto -d sifto -c "INSERT INTO users (email) VALUES ('you@example.com') ON CONFLICT (email) DO NOTHING;"
```

アプリケーションを起動します。

```sh
make up
make ps
```

`http://localhost:3000/login` を開いてサインインします。設定画面で LLM プロバイダーの API キーを登録し、処理ごとに使うモデルを選びます。ソース画面で RSS フィードまたは個別の記事 URL を追加し、取り込まれた記事を開いて処理状況を確認します。

## ローカル URL

| サービス | URL | 説明 |
|---|---|---|
| Web | <http://localhost:3000> | 保護された画面には Clerk サインインが必要 |
| API | <http://localhost:8081> | コンテナ内の待受ポートは 8080 |
| API health | <http://localhost:8081/health> | DB、Redis、Worker、Meilisearch、Inngest を確認 |
| Web health | <http://localhost:3000/health> | Web と API の状態を表示 |
| Worker | <http://localhost:8000/health> | 内部処理サービス |
| Meilisearch | <http://localhost:7700> | ローカル検索サービス |
| Inngest Dev Server | <http://localhost:8288> | ローカル job 開発 UI |

## 任意の外部連携

基本構成の起動に、メール、Push、GitHub export、音声保管、外部 LLM provider の認証情報は不要です。利用したい機能に応じて設定してください。

- LLM による抽出、要約、Ask などには、Sifto の設定画面で provider API key を登録します。
- メール配信には `RESEND_API_KEY` と `RESEND_FROM_EMAIL` を設定します。
- プッシュ通知には `ONESIGNAL_APP_ID`、`ONESIGNAL_REST_API_KEY`、`NEXT_PUBLIC_ONESIGNAL_APP_ID` を設定します。
- GitHub 上の Obsidian 保管庫にエクスポートする場合は、`GITHUB_APP_*` を設定します。
- 音声ブリーフィングには `AUDIO_BRIEFING_R2_*` と音声合成プロバイダーを設定します。ポッドキャストを配信する場合は、公開バケットとフィードも設定します。[音声結合の設定](../../infra/gcp/README.md#日本語)

すべての設定項目は [`.env.example`](../../.env.example) を参照してください。任意の値が空の場合、該当する連携機能は無効または制限されます。

## トラブルシューティング

- **`make migrate-up` が `migrate: command not found` で失敗する:** golang-migrate と PostgreSQL driver をインストールし、ホストの `PATH` から `migrate` を実行できるようにします。
- **migration が DB に接続できない:** `docker compose exec -T postgres pg_isready -U sifto` で PostgreSQL の状態を確認します。5432 番ポートが使用可能か、`LOCAL_MIGRATE_DB` の認証情報が合っているかも確認してください。
- **ログイン画面に戻る、またはサインインフォームが表示されない。** `.env` の Clerk キーを確認して `make up` を実行します。Clerk 開発インスタンスに、検証済みのメインメールアドレスを持つユーザーがいることも確認してください。
- **サインイン後に user resolution が forbidden になる:** 上記の手順で、検証済み email と同じ値をローカル `users` table に追加します。新規ユーザー登録は意図的に無効です。
- **API health が degraded:** `make ps`、`make logs-api`、`make logs-worker` を確認します。health endpoint は PostgreSQL、Redis、Worker、Meilisearch、Inngest を検査します。
- **保存した provider key を読めない:** 保存時に使った `USER_SECRET_ENCRYPTION_KEY` を復元してください。DB に復元可能な鍵は保存されません。
- **ホストの port が使用中:** その port を使っているプロセスを停止するか、`docker-compose.yml` のホスト側 port mapping を変更します。

## 開発時のチェック

標準チェックは Make と Docker Compose 経由で実行します。

```sh
make check-fast
make check-worker-full
make check-web
make check
```

`make check` は整形チェック、Worker の構文確認とテスト、Web lint、Web の production build を実行します。`make web-build` など Web container に対するコマンドは、`web` service が起動している必要があります。
