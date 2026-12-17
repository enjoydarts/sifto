# Evaluation Lab の読み取り監査

## 接続とツール公開の確認

調査基準は `1b9f96f4200bf19981c56bb6204ebea8c24c2cfa` (#234)。この時点のローカル HTTP サーバーでは、利用状況・運用ツール14個と Evaluation Lab ツール19個の計33個を確認した。本変更では監査ツールを3個追加するため、依存関係がそろったサーバーでの期待値は計36個。既存ツールの引数・既定期間・管理APIの契約は従来どおり。

2026-12-17 JST の読み取り確認では、本番 API・Worker・Web のヘルスと Inngest 同期、migration `182` / `dirty=false` を確認した。正規の保護リソースは `https://api.sifto.net/mcp`。OAuth issuer は `https://clerk.sifto.net`、必要スコープは `llm_usage:read`。ChatGPT 接続では同スコープの許可が確認でき、公開ツールは従来の14個だった。確認用のクライアントに対する Clerk の動的登録は HTTP 403 を返した。既存の認可済みクライアントからの本番一覧と、ツール数の差が生じている箇所は未確認。

本番で確認する場合は、利用環境への読み取り承認を得た Prompt administrator が、認可済みの Clerk OAuth クライアントを使用する。

1. 実際の接続先、稼働 API の SHA / イメージ、migration version、Web と Go Inngest のリリース整合性を記録する。接続先と保護リソースの一致を確認する。
2. MCP クライアントから `POST /mcp` で `initialize` を送る。通常の OAuth トークンを `Authorization: Bearer …` で送り、HTTP の `Accept` には `application/json, text/event-stream` を指定する。以降のリクエストには negotiate された `MCP-Protocol-Version` と、サーバーが返した場合は `Mcp-Session-Id` を引き継ぐ。トークンは記録や共有資料に含めない。
3. `notifications/initialized` の後に `tools/list` を呼ぶ。応答に `nextCursor` があれば、次の `tools/list` の `params.cursor` として渡す。全ページの名前、合計、確認時刻を記録し、稼働 SHA の期待値と照合する。監査ツールの `next_cursor` はこのプロトコルのカーソルとは別。
4. サーバーの一覧が期待値と一致し、ChatGPT の公開ツールだけが少ない場合は、接続先、ツールの再検出、許可設定を比較する。再認証や接続再作成は、必要性が確認できた場合に管理者が行う。
5. 認証済みの Prompt administrator で3つの監査ツールを既定範囲で各1回呼ぶ。許可済みの非管理者アカウントでは、評価ラボツール呼び出しの拒否を確認する。自分のテナントの範囲内だけで検証し、実行権限や対応する確認用アカウントがない項目は未確認と記録する。

## 入力スキーマ

以下は実装の入力契約。すべてのキーは省略でき、利用者IDは認証情報から決まる。実効日付範囲は両端を含む `Asia/Tokyo` の日付。両方省略すると昨日までの7完了日。両方を `YYYY-MM-DD` で指定でき、片方だけ、無効日付、逆順、31日超、未来日は拒否する。当日を含む結果は `period.provisional=true`。ページサイズの既定値は50、明示的なサイズは1〜100。日付の組み合わせ、期間、列挙値、カーソルの拘束条件は実行時にも検証する。

### `get_eval_lab_health`

```json
{
  "type": "object",
  "properties": {
    "from": {"type": "string"},
    "to": {"type": "string"},
    "include_series": {"type": ["null", "boolean"]}
  },
  "additionalProperties": false
}
```

### `get_eval_alert_delivery_status`

```json
{
  "type": "object",
  "properties": {
    "from": {"type": "string"},
    "to": {"type": "string"},
    "channel": {"type": "string"},
    "scope": {"type": "string"},
    "status": {"type": "string"},
    "alert_id": {"type": "string"},
    "limit": {"type": ["null", "integer"]},
    "cursor": {"type": "string"}
  },
  "additionalProperties": false
}
```

`channel` は `email` / `push`、`scope` は `golden_drift` / `production_change_point` / `article_task_cost`、`status` は `pending` / `leased` / `accepted` / `suppressed` / `failed`。指定する `alert_id` は正規形式の UUID。同一テナントに該当データがなければ空の結果を返す。

### `get_eval_lab_job_history`

```json
{
  "type": "object",
  "properties": {
    "from": {"type": "string"},
    "to": {"type": "string"},
    "job_name": {"type": "string"},
    "status": {"type": "string"},
    "limit": {"type": ["null", "integer"]},
    "cursor": {"type": "string"}
  },
  "additionalProperties": false
}
```

`job_name` の許可値は次の表の5つ。現行の `status` は `unknown` のみ指定できる。文字列フィルターの空文字はフィルター省略と同じ扱い。

## 応答と判定

共通メタデータは `schema_version`、`as_of`、`timezone`、`period`。直接取得できない値は `null` または `unknown` を読み、件数の `0` と区別する。現在の DB 行が更新される情報では、`as_of` は観測の上限や時齢計算に使う。保存済み履歴の対象外は、当時の状態を復元できない場合がある。

履歴ツールは、日時とタイブレーカーで安定した順序を付ける。次のページがあると `truncated=true` と `next_cursor` が返る。暗号化済みのカーソルはテナント、ツール、日付入力とフィルターに結びつき、最初のページの `as_of` を保持する。後続ページでも同じ日付入力とフィルターを送る。鍵はサーバープロセス単位。期限は最初のページから30分で、再起動や他プロセスへの切り替えでも無効になる場合がある。`invalid_cursor` では先頭から取得し直す。

ツールのエラーは `not_authorized`、`invalid_range`、`invalid_filter`、`invalid_limit`、`invalid_cursor`、`source_unavailable` を返す。入力の型違いや余分なキーは MCP の入力検証でも拒否される。健全性の個別ソースが読めない場合は該当チェックを `unknown` とし、取得できた証拠を返す。

### 健全性

設定、Golden の日次予定と実績・網羅率、前日集計の鮮度、検知器の基準、キューと予算、配送、保存済みリプレイ、データ整合性を調べる。各チェックに `status`、`reason_codes`、取得できた `evidence`、詳しく調べるための `detail_tool` がある。系列の明細は既定で返し、100件で `series_truncated` を立てる。`include_series=false` でも対象・比較可能・未確認の系列数を確認できる。

| 状態 | 読み方 |
| --- | --- |
| `critical` | 優先して調べる異常の証拠がある |
| `warning` | 遅延や失敗の証拠があり、詳細確認が必要 |
| `degraded` | 基準不足などで監視・比較能力が低下している |
| `unknown` | 状態を判定する直接の証拠、履歴またはソースが不足している |
| `healthy` | 該当チェックが評価した条件を満たす |
| `disabled` | 設定で無効 |
| `not_applicable` | 対象が存在しない |
| `not_due` | 確定や処理の予定時刻が到来していない |

総合状態は重大、低下・警告、未確認の順で優先する。意図的な無効化がある場合は理由を確認する。日次確認は昨日までを対象に04:00 JST以降に行う。Golden と本番の主要日次ジョブは03:00 JSTが予定時刻。遅延分は直近3日の再集計で改訂される。記事コホートは記事作成日の終了から24時間後に成熟する。過去の設定証跡が欠ける期間は、現在の設定から当時の予定を確定できない。

### 配送

`entries` と配送状況集計は outbox の `created_at` を JST で絞り込む。適格性の `eligible_count`・`missing_eligible_count`・`overdue_missing_count` は、outbox がない場合も判定できるよう、対象期間中に観測されたアラートの日時を基準にする。現在の状態、severity、チャネルの現在の opt-in 時刻を適用する。状態フィルターは outbox の履歴と件数に適用され、適格性の集計には適用されない。対象アラートとチャネルの組ごとに数える。

`provider_accepted_count` と `accepted_at` は配信サービス受付の証拠。最終到達・表示は未確認。期限超過の未登録・待機と、期限切れ lease、再試行期日の到来、現在の JST 日次枠によるブロックを個別に読む。通常の配送周期は5分、監査の遅延判定は15分。失敗・抑止の `reasons` には `recipient_unavailable`、`push_subscription_missing`、`attempts_exhausted` などの既定コードごとの件数が入る。各チャネルの有効化時刻は `email_enabled_at` / `push_enabled_at`、`null` は現在無効。

| 履歴項目 |
| --- |
| `alert_id`, `scope`, `channel`, `status`, `attempt_count` |
| `first_claimed_at`, `next_attempt_at`, `lease_until`, `accepted_at` |
| `created_at`, `updated_at`, `failure_code` |

### ジョブ履歴

各行はジョブ名と JST 日の組。日次ジョブでは `expected_at` が当該日の03:00 JST。頻回ジョブは `period_seconds` と `next_expected_at` を読み、分・5分単位の全枠を日単位の成果物と突き合わせて成功率に換算することはできない。イベント処理には定期枠がない。期待時刻は実装上の周期を表し、当該ユーザーに実処理の対象があったかどうかは別の証拠が必要。

| `job_name` | 周期 | テナント別の間接証拠 |
| --- | --- | --- |
| `queue-evaluation-lab-daily` | 03:00 JST | 予定JST日ごとの `pinned_daily` Run |
| `process-evaluation-lab-queue` | 毎分 | 評価試行の開始記録 |
| `aggregate-production-leading-signals` | 03:00 JST | 日次信号の集計 cutoff と保存済み改訂 |
| `deliver-evaluation-lab-alerts` | 5分おき | outbox 行の作成・初回 claim・プロバイダー受付時刻 |
| `evaluate-d1-shadow` | イベント起動 | `d1-shadow-v1` として保存された本番D1 shadow評価 |

`evidence_source=derived_artifacts`、`observability=historical_execution_unavailable`、ジョブの `status=unknown` がP1の範囲。成果物の種類・件数・初回と最終時刻は `artifact_*` / `first_artifact_at` / `last_artifact_at` を見る。成果物がなければ `artifact_state=no_artifacts`。開始・終了、実行ID、最後の成功や試行、ジョブとしての処理数・失敗数は直接証跡がないため `null`。外側の Inngest 成功だけでは、個別テナントの集計が部分失敗したか判定できない。

### 応答例

合成データのジョブ履歴1ページ。本番の測定値ではない。

```json
{
  "schema_version": 1,
  "as_of": "2026-12-17T04:30:00+09:00",
  "timezone": "Asia/Tokyo",
  "period": {"from":"2026-12-16","to":"2026-12-16","provisional":false},
  "truncated": false,
  "entries": [{
    "job_name":"queue-evaluation-lab-daily",
    "bucket_date_jst":"2026-12-16",
    "expected_at":"2026-12-16T03:00:00+09:00",
    "next_expected_at":"2026-12-18T03:00:00+09:00",
    "period_seconds":86400,
    "actual_started_at":null,
    "actual_finished_at":null,
    "job_run_id":null,
    "status":"unknown",
    "planned_targets":null,
    "processed_targets":null,
    "succeeded_targets":null,
    "failed_targets":null,
    "error_code_counts":null,
    "last_success":null,
    "last_attempt":null,
    "evidence_source":"derived_artifacts",
    "observability":"historical_execution_unavailable",
    "artifact_kind":"pinned_daily_runs",
    "artifact_state":"observed",
    "artifact_count":2,
    "first_artifact_at":"2026-12-16T03:00:09+09:00",
    "last_artifact_at":"2026-12-16T03:00:12+09:00"
  }]
}
```

## 日次監査の依頼文

> JST 04:00以降に、昨日までの完了日について `get_eval_lab_health` を使って評価ラボを読み取り監査してください。初回は7日、2回目以降は前日を基本に、必要な基準期間を加えてください。各 check の理由と詳細ツールを参照し、ジョブと配送はそれぞれ `get_eval_lab_job_history` と `get_eval_alert_delivery_status` で確認してください。異常の背景が必要な場合は既存の leading signals、criterion、pairs、escalation、composition、regression、costs、backtests を参照してください。
>
> 対象期間・as_of、状態と比較可能系列数、予定と成果物、Golden の版・対象・有効件数・fingerprint・基準、本番の変化点・網羅率・入力構成、成熟済みコホートの既知費用・負荷・予算、配送の適格・受付・待機・失敗、未確認事項、優先して人が確認する点を報告してください。直接証跡と間接証拠を分けてください。成果物ゼロからジョブ未実行を断定せず、受付から通知到達を推定しないでください。ツールが利用できなければ「監査不能」と記録してください。設定変更や再評価・再送は行わないでください。

## 読み取り境界とローカル確認

Clerk OAuth と Prompt administrator 判定を各ツール呼び出しで適用する。サーバーから認証済みユーザーのIDを渡し、SQLの各ソースでテナントを限定する。MCP 用の読み取り専用接続プールと `ReadOnlyHint` を使用する。応答は専用 DTO の許可項目に限定する。記事ID・本文、facts、候補応答、プロンプト、通知内容・宛先、キー、lease token、プロバイダー参照は監査の出力項目から除く。

ローカルの使い捨て DB とモックで確認する。checkout のリポジトリルートで次を実行する。

```sh
make fmt-go
make migrate-up
make migrate-version
docker compose exec -T api /usr/local/go/bin/go test ./...
docker compose exec -T -e EVAL_LAB_TEST_DATABASE_URL api /usr/local/go/bin/go test ./internal/repository -run 'TestEvalLabAudit' -count=1 -v
```

統合テストの `EVAL_LAB_TEST_DATABASE_URL` に使い捨てローカル DB の接続先を指定し、その DB に現行 migration を適用しておく。本追加に専用 migration はない。MCP の `initialize` / `tools/list` と3ツールのテスト、期限切れ・改ざんカーソル、JST 境界、別テナント、古い配送履歴と opt-in、異常時の `unknown`、出力項目を確認する。検証中の実行、送信、再評価、閾値変更は行わず、実プロバイダーの代わりにモックを使用する。

## P2 の検討範囲

追跡対象のコード上では、既存 Inngest クライアントにテナント単位で安全に直接履歴を読む境界がない。現行P1の直接ジョブ状態は `unknown`。P2 は、適切なユーザー単位の読み取り境界が本番にあると確認できた場合に、その保持期間とアクセス制約をレビューするところから始める。

境界がなければ、専用 migration でジョブの観測を追加する案を検討する。対象ユーザーが分かった実行で、テナントID、ジョブ名、予定枠、論理実行の不透明な相関ID、試行、開始・終了、処理・成功・失敗の件数、許可された失敗コードと revision を記録する。インデックスはテナント、ジョブ、予定枠の範囲読みを中心に設計し、同じ試行の再送を冪等化しながら、再試行による初回失敗の消失を防ぐ。Retention の初期案は90日。運用承認の上で適用し、導入前・保持期限切れ・対象テナント不明・期限切れ heartbeat を区別する。無処理の完了は対象確定後に明示的に記録し、外側の全体失敗を各テナントに複製しない。監査での読み取りは既存の Prompt administrator とテナント境界で行う。

観測処理は既存ジョブの評価結果と再試行を変えない。記録経路の障害や計測の負荷で既存ジョブに影響が出た場合は観測の有効化を止め、影響範囲の直接証跡を未確認に戻す。計測開始・停止、保持、ロールバック、読み取り性能の基準を別変更で確定する。

独立した20ケースの日次 Canary、代表・挑戦セットの昇格・退役、旧新評価器を7日間並走させる移行管理と自動中止条件は別検討。現行の固定Golden、更新型Dataset、非同期本番D1 shadowだけから、これらが稼働しているとは判定できない。
