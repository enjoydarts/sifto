# Evaluation Lab の読み取り監査

集計定義、失敗原因、基準移行、読み取り専用プレビューのv3.1運用は [v3.1 監査・再集計の運用](V3.1-OPERATIONS.md) を参照。

## 接続とツール公開の確認

監査ツール追加前の `1b9f96f4200bf19981c56bb6204ebea8c24c2cfa` (#234) では、利用状況・運用ツール14個と Evaluation Lab ツール19個の計33個を確認した。#235 の本番稼働版 `ac28e6e3` では、2026-12-17 JST に認可済み接続で監査ツール3個を含む計36個の公開と、監査ツールの読み取りを確認した。この記録は当時の公開数である。JevアップグレードShadowツールを含むリリースでは、ほかの変更がなければ期待値は37個となる。

正規の保護リソースは `https://api.sifto.net/mcp`。OAuth issuer は `https://clerk.sifto.net`、必要スコープは `llm_usage:read`。#235 の確認時には本番 API・Worker・Web のヘルスと Inngest 同期、migration `182` / `dirty=false` を確認した。P2の確認時は稼働 SHA と migration `183` / `dirty=false` を照合する。

本番で確認する場合は、利用環境への読み取り承認を得た Prompt administrator が、認可済みの Clerk OAuth クライアントを使用する。

1. 実際の接続先、稼働 API の SHA / イメージ、migration version、Web と Go Inngest のリリース整合性を記録する。接続先と保護リソースの一致を確認する。
2. MCP クライアントから `POST /mcp` で `initialize` を送る。通常の OAuth トークンを `Authorization: Bearer …` で送り、HTTP の `Accept` には `application/json, text/event-stream` を指定する。以降のリクエストには negotiate された `MCP-Protocol-Version` と、サーバーが返した場合は `Mcp-Session-Id` を引き継ぐ。トークンは記録や共有資料に含めない。
3. `notifications/initialized` の後に `tools/list` を呼ぶ。応答に `nextCursor` があれば、次の `tools/list` の `params.cursor` として渡す。全ページの名前、合計、確認時刻を記録し、稼働 SHA の期待値と照合する。監査ツールの `next_cursor` はこのプロトコルのカーソルとは別。
4. サーバーの一覧が期待値と一致し、ChatGPT の公開ツールだけが少ない場合は、接続先、ツールの再検出、許可設定を比較する。再認証や接続再作成は、必要性が確認できた場合に管理者が行う。
5. 認証済みの Prompt administrator で3つの監査ツールを既定範囲で各1回呼ぶ。許可済みの非管理者アカウントでは、評価ラボツール呼び出しの拒否を確認する。自分のテナントの範囲内だけで検証し、実行権限や対応する確認用アカウントがない項目は未確認と記録する。
6. Jev Shadowツールを含むリリースでは `get_eval_jev_upgrade_shadow` も一覧にあることを確認し、認証済みPrompt administratorから引数なしで読み取る。キャンペーンの開始・停止や外部評価API実行はこの確認に含めない。

MCPクライアントにツールが表示されない場合は、上記の手順で接続先の `tools/list` に公開されていることを確認してから、クライアントのツール再検出または接続の再読み込みを行う。クライアント側の表示だけでサーバー未公開とは判断しない。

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

`job_name` の許可値は次の表の5つ。P2の `status` は `unknown`、`running`、`expired`、`succeeded`、`noop`、`partial`、`failed`。文字列フィルターの空文字はフィルター省略と同じ扱い。

## 応答と判定

共通メタデータは `schema_version`、`as_of`、`timezone`、`period`。直接取得できない値は `null` または `unknown` を読み、件数の `0` と区別する。現在の DB 行が更新される情報では、`as_of` は観測の上限や時齢計算に使う。保存済み履歴の対象外は、当時の状態を復元できない場合がある。

履歴ツールは、日時とタイブレーカーで安定した順序を付ける。次のページがあると `truncated=true` と `next_cursor` が返る。暗号化済みのカーソルはテナント、ツール、日付入力とフィルターに結びつき、最初のページの `as_of` を保持する。後続ページでも同じ日付入力とフィルターを送る。鍵はサーバープロセス単位。期限は最初のページから30分で、再起動や他プロセスへの切り替えでも無効になる場合がある。`invalid_cursor` では先頭から取得し直す。

ツールのエラーは `not_authorized`、`invalid_range`、`invalid_filter`、`invalid_limit`、`invalid_cursor`、`source_unavailable` を返す。入力の型違いや余分なキーは MCP の入力検証でも拒否される。健全性の個別ソースが読めない場合は該当チェックを `unknown` とし、取得できた証拠を返す。

### Jev 1.16 Shadow

`get_eval_jev_upgrade_shadow` は、認証ユーザーのテナントで最新のJev 1.14 / 1.16 Shadowキャンペーンを読み取る管理者専用・読み取り専用ツール。入力は空のJSONオブジェクト `{}` で、引数はない。キャンペーンの開始・停止や評価実行は行わない。キャンペーンがない場合も状態を返し、キャンペーン固有の値は未設定として扱う。

結果には `as_of`（UTCで表した取得時刻。日付集計の `timezone` は `Asia/Tokyo`）、状態、基準／候補モデル、開始・終了時刻、基準Run ID・候補Run IDを含む。日別の最大7日分について、facts・faithfulnessそれぞれの予約件数と、合計予約数、有効ペア数、欠測数、エラー数を返す。欠測は予約済みの未完了・取り消しペア数であり、予約されていない時間枠は含まない。有効ペアは両モデルの素材が一致し、比較可能な結果が揃ったペア。

4つの判定セルはキャンペーン全体の集計で、`both_pass`、`reference_only`、`candidate_only`、`both_review` を返す。判定反転率は片側だけPASSとなったペア数を全有効ペア数で割る。全有効ペア数が0なら率は `null`。criterion統計は観測された有効ペアがある項目だけを返し、該当項目がなければ `criteria` は空配列となる。各項目には件数と基準・候補それぞれのスコア平均／P10、confidence平均／P10が含まれる。

Shadowの期待ラベルに対する誤通過やケース単位の差分はこの集計だけでは判定できない。固定Goldenの期待ラベルとの比較は `compare_eval_runs` のケース監査（または `get_eval_regression_metrics` のGoldenケース監査）を参照する。期待ラベルとの一致は独立した人手正解率を意味しない。

### Golden Runの比較条件とケーススコア

`compare_eval_runs` の `comparison_kind` と `changed_fields` は、保存済みハッシュで確認した実効評価条件（リクエストと判定ルール）に基づく。`configured_comparison_kind` と `configured_changed_fields` は記録上の設定値の差も考慮した分類で、`configuration_differences` には確認できる設定値の差とその用途、または設定値が不明であることを記録する。Jev/D1のSystemOne APIでは `max_output_tokens` は費用見積もり用の設定であり、評価リクエストには送信されない。そのため、モデルと見積もり上限が異なる場合は実行条件の比較と設定値の比較で分類が異なる。

`compare_eval_runs` は `old_run_id` と `new_run_id` の指定だけで、ケース単位の保存済み評価値を最大50件返す。集計のみ必要なら `include_case_scores=false` を指定する。`case_limit`（既定・最大50）と `case_offset`（既定0）で取得ページを指定できる。比較可能な共通ケースについて、各側の判定、保存された総合スコア、最低confidence、および評価項目ごとの正規化スコア、providerの生スコア、confidenceを返す。総合スコアとconfidenceは0〜1、項目別生スコアは0〜4で、保存されていない値は `null` とする。未加工のproviderレスポンスは保存されておらず、MCPでは取得できない。記事本文、プロンプト、providerリクエストID、評価レスポンス由来の任意の文字列は返さない。

### 健全性

設定、Golden の日次予定と実績・網羅率、前日集計の鮮度、検知器の基準、キューと予算、配送、保存済みリプレイ、データ整合性を調べる。各チェックに `status`、`reason_codes`、取得できた `evidence`、詳しく調べるための `detail_tool` がある。系列の明細は既定で返し、100件で `series_truncated` を立てる。`include_series=false` でも対象・比較可能・未確認の系列数を確認できる。

`queue_and_budget.evidence` の `budget_day` は `as_of` のJST日付。指定した検索期間の集計とは別に、当日の予約済みAPI呼び出し（`daily_provider_attempts`）、処理中の予約（`daily_in_flight_calls`）、上限までの残り（`daily_calls_remaining`）、上限到達（`daily_call_limit_reached`）、当日の予算消費額と残額を返す。上限到達は正常に予算制限が適用されている状態でも起こり得る。新規評価を検討する際は現在の残り回数と費用を確認する。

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

日次運用は昨日の1日分で予定Runと集計成果物を確認し、昨日までの7日間で系列の比較可能性と基準の不足を確認する。直近の実行が完了していても、比較基準を集めている間や過去の設定証跡が不足している間は、期間全体の判定に `degraded` または `unknown` が残る。

- Goldenの基準不足は `get_eval_golden_series` で確認する。同一fingerprintで、固定50ケースの完了済み日次Runが有効45件以上かつcoverage 90%以上の日を、異なるJST日で7日以上集める。
- 本番の基準不足は `get_eval_baseline_transitions` と `get_eval_leading_signals` で確認する。設定が確認できる同一系列・同一fingerprintで、既定のサンプル条件を満たす日を7日以上集める。評価器は有効100件以上、ルーティングは既知の決定100件以上かつ決定coverage 90%以上が目安。設定不明の過去データは参考観測として読む。
- 候補作成と管理者による理由付き承認は管理画面の手順で行う。新しい基準の承認で過去のRunの比較結果や当時の予定を確定することはできない。
- `no_saved_backtest_report` は保存済みレポートが見つからない状態を示す。必要に応じて保持データを使う履歴リプレイを検討する。[導入と調査](V3-OPERATIONS.md#履歴リプレイ)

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

P2では直接観測がある行に `evidence_source=job_observations` と `observability=direct_tenant_observation` が付く。状態と処理件数は各論理実行の最新試行を基に日単位で集計する。実行中・期限切れの試行が含まれると処理件数は `null`。試行数・再試行数と `error_code_counts` は、再試行で復旧したものも含めて保持済み試行から集計する。単一の論理実行を示す行の `job_run_id` は不透明な相関ID。健全性の `job_execution` でも、直接観測された範囲の失敗・部分失敗、未完了や期限切れを確認できる。

直接観測がない行の状態は `unknown`。導入前は `historical_execution_unavailable`、導入後に対象テナントの観測がない範囲は `tenant_execution_unobserved`、保持期限外は `observation_retention_expired` として扱う。予定前の枠は `scheduled_slot_not_due`。成果物の種類・件数・初回と最終時刻は `artifact_*` / `first_artifact_at` / `last_artifact_at` に残り、成果物だけの行は `evidence_source=derived_artifacts`。成果物がなければ `artifact_state=no_artifacts`。外側の Inngest 成功だけでは、個別テナントの集計が部分失敗したか判定できない。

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
    "attempt_count":null,
    "retry_count":null,
    "expired_runs":null,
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

統合テストの `EVAL_LAB_TEST_DATABASE_URL` に使い捨てローカル DB の接続先を指定し、migration `183` を含む現行 migration を適用しておく。MCP の `initialize` / `tools/list` と3ツールのテスト、期限切れ・改ざんカーソル、JST 境界、別テナント、古い配送履歴と opt-in、異常時の `unknown`、出力項目を確認する。プロバイダーを使うテストではモックを使用する。

## P2 ジョブ観測の運用

Migration `183` は `eval_lab_job_observations` に、上表の5ジョブの直接証跡を保存する。テナントと論理実行のダイジェスト、再試行番号で試行を区別し、同一試行の重複を防ぐ。D1 shadowは永続化されるステップの単位で観測する。保持期間は90日。通常の日次集計ジョブで期限を過ぎた行を少量ずつ削除する。

無処理の完了 `noop` は対象テナントを確定して処理対象がなかったことを確認した場合に記録する。配送とキュー処理の無処理観測はそれぞれ通知を有効にしたテナント、日次スケジュールを有効にしたテナントが対象で、対象確認が完了した場合に最大で1時間に1件記録する。全体ジョブが対象テナントを確定する前に失敗した場合、その失敗を個別テナントに帰属させない。開始から30分経過して終了記録がない最新試行は監査上 `expired` として読む。

観測の保存には短いタイムアウトを設け、書き込みが失敗しても元のジョブの処理と再試行を続ける。読み取り時にも保持期間を適用するため、削除処理が遅れても保持期限を過ぎた試行は集計から外れる。記録経路に問題が起きた場合は、APIの実行時環境に `EVAL_LAB_JOB_TELEMETRY_DISABLED=true` を設定してAPIを再起動すると新しい観測の収集を停止できる。既存の観測は保持期限内なら同じ読み取りツールで参照でき、収集停止期間に記録がない枠の直接証跡は未確認となる。

導入後は通常のスケジュールによる実行を待ち、観測されたテナントの範囲で同じMCPツールから状態と試行数を照合する。直近の実行だけを確認する場合は当日を含む範囲を指定し、`period.provisional` を確認する。

独立した20ケースの日次 Canary、代表・挑戦セットの昇格・退役、旧新評価器を7日間並走させる移行管理と自動中止条件は、評価ラボ仕様の別範囲。
