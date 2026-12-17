# アーキテクチャ

[English](../en/architecture.md) · [開発を始める](getting-started.md) · [リポジトリ README](../../README.md)

Sifto は、情報源を収集して処理するセルフホスト可能な複数サービス構成のアプリケーションです。主な構成要素は Next.js の Web クライアント、Go API、Python 処理 worker、PostgreSQL、Redis、検索サービス、バックグラウンドジョブのオーケストレーターです。各依存サービスはデプロイ環境が提供します。この文書では役割を説明し、特定のホスティング構成は前提にしません。

## コンポーネント

| コンポーネント | 責務 | 実装の参照先 |
| --- | --- | --- |
| Web クライアント | UI、認証を考慮したリクエスト、記事・設定・検索・音声機能の表示 | [`web/src/app`](../../web/src/app)、[`web/src/lib`](../../web/src/lib) |
| API | HTTP API、認可、永続化の調整、設定、外部連携 | [`api/cmd/server`](../../api/cmd/server)、[`api/internal/handler`](../../api/internal/handler) |
| バックグラウンド workflow | Inngest function が情報源の取得、記事処理、Digest、音声ジョブなどの定期・イベント処理を調整 | [`api/internal/inngest`](../../api/internal/inngest) |
| Worker | API / workflow から呼び出される本文抽出やモデル処理 | [`worker/app/routers`](../../worker/app/routers)、[`worker/app/services`](../../worker/app/services) |
| PostgreSQL | ユーザー、情報源、記事、設定、利用量などの永続データ | [`db/migrations`](../../db/migrations) |
| Redis | API workflow が利用するキャッシュと調整機能 | [`api/internal`](../../api/internal) |
| 検索サービス | Meilisearch による全文検索と関連インデックス | [`api/internal/service`](../../api/internal/service) |
| 共有定義 | モデルカタログ、既定プロンプト、各コンポーネントで共有するデータ | [`shared`](../../shared) |

具体的な配置は環境に応じて選べます。ローカル開発ではリポジトリの Compose / Makefile を使い、本番環境では選択した基盤に相当するサービスとシークレットを用意します。ローカル環境の手順は[開発を始める](getting-started.md)を参照してください。

## 記事データの流れ

1. ユーザーが Web クライアントからフィードまたは URL を登録します。API がリクエストを検証し、情報源と記事のレコードを保存します。
2. バックグラウンド workflow が対象の情報源を取得し、記事処理をキューに登録します。workflow は再試行と処理状態の保存を調整します。
3. Worker が本文を抽出し、事実抽出・検証・要約など設定されたモデル処理を実行します。API / workflow 層が結果と利用量メタデータを保存します。
4. 処理済みの記事を API 経由で利用できるようになります。必要に応じて検索インデックスや派生ビューを更新し、Web クライアントが読書・選別・復習の画面に表示します。

主要な処理経路は [`process_item_flow.go`](../../api/internal/inngest/process_item_flow.go)、Worker のタスク入口は [`worker/app/routers`](../../worker/app/routers) にあります。各段階は再試行でき、設定に応じて代替モデルを利用することがあります。

## モデルプロバイダー、認証情報、コスト

共有ファイル [`llm_catalog.json`](../../shared/llm_catalog.json) は、API と Worker が参照するプロバイダー、モデル、機能、カタログ情報を定義します。モデルは用途ごとにユーザー設定で選択できます。プロバイダーの認証情報はユーザー設定として扱い、API は暗号化して保存します。画面にはシークレット値を返さず、設定済みかどうかを示します。実装は [`settings_service.go`](../../api/internal/service/settings_service.go) とカタログ読み込み処理 [`llm_catalog.py`](../../worker/app/services/llm_catalog.py) を参照してください。

モデル呼び出しでは、取得できる範囲でプロバイダー、モデル、用途、トークン数、コストの利用記録を作成します。カタログ情報からの推定コストに加え、一部プロバイダーは報告コストを返します。利用量や価格情報を返さないプロバイダーでは、集計が不完全な場合があります。実装は [`llm_usage_recording.go`](../../api/internal/inngest/llm_usage_recording.go) と [`llm_usage_service.go`](../../api/internal/service/llm_usage_service.go) を参照してください。

## 任意機能: 音声とストレージ

音声機能は任意です。音声ブリーフィングはスクリプト生成、設定可能な音声合成プロバイダー、音声結合を組み合わせます。API が workflow と保存先を調整し、Worker がスクリプトと音声生成タスクを処理し、音声結合処理が完成音声を生成します。Podcast フィードでは公開対象として選択した音声を配信できます。現在の実装では音声オブジェクトに Cloudflare R2 を利用し、複数の音声合成プロバイダーに対応しています。これらの連携には対応する認証情報と設定が必要です。実装は [`audio_briefing_pipeline.go`](../../api/internal/service/audio_briefing_pipeline.go)、[`audio_briefing_script.py`](../../worker/app/routers/audio_briefing_script.py)、[`infra/audio-concat`](../../infra/audio-concat) を参照してください。

## 開発環境とデプロイの範囲

開発時は[開発を始める](getting-started.md)に記載された Compose サービスと Makefile コマンドを使います。デプロイ環境には、利用する機能に必要な API、Web クライアント、Worker、データベース、キャッシュ、検索、バックグラウンド処理サービスとアプリケーションシークレットを用意します。モデルプロバイダー、メール、Push 通知、可観測性、音声ストレージなどの外部連携は必要に応じて有効にできます。リソース規模、ネットワーク、シークレット管理、具体的なデプロイ手順はホスティング環境に依存するため、その環境の運用資料を参照してください。
