# Evaluation Lab v3 導入と調査

集計定義、失敗原因、基準移行、読み取り専用プレビューのv3.1運用は [v3.1 監査・再集計の運用](V3.1-OPERATIONS.md) を参照。MCPツール数は既存のまま維持する。

## 初回導入

1. 通常のデプロイ手順で現行リリースのDB migrationを適用し、API・Go Inngestジョブと管理画面を同じリリースにそろえる。日次監査の直接ジョブ観測には `183` が必要。ローカルではリポジトリルートから `make migrate-up` と `make migrate-version` を実行する。
2. `PROMPT_ADMIN_EMAILS` に登録した管理者で `/eval-lab` を開く。本番ログ監視をOverviewで有効にする。Go Inngestは毎日03:00 JSTに前日までの確定日を集計し、直近3日を遅延到着に合わせて再集計する。
3. 過去の既存ログをLeading signalsから再集計する。同一設定7日分以上で、各日100件以上を初期条件として基準候補を作り、設定、分母、期間を確認して承認する。ルーティングでは決定coverage 90%以上を確認する。起動・完了の解釈には別に追跡coverage 90%以上が必要。旧ログの未記録条件はunknownのまま扱う。
4. [50件の候補](faithfulness-draft.json)を下書きに取り込み、原文、固定facts、要約、期待ラベル、使用権限をレビューする。承認したケースを公開して、評価対象のprovider・モデルを固定し、対象版を承認する。
5. Estimate-onlyで回数・費用を確認してから、必要なAPIキーを設定し、明示的に固定セットの日次実行を有効化する。新規設定の初期状態は無効。既存設定は引き継ぐ。初期上限は1グループ100ケース、1日200 API呼び出し、1グループ1 USD、1日2 USD。
6. Goldenの基準は同一fingerprintで、固定50ケースの全件を対象とする日次Runが完了し、有効結果45件以上かつcoverage 90%以上の日を、異なるJST日で7日以上集めて候補にする。Insightsで期間・比較条件を確認し、理由を付けて承認する。計画変更は同じ固定ケースで候補比較を行い、利用可能な既存の旧Runを再利用する。切り戻しは一致する旧条件で行う。

`/api/admin/eval-lab/leading-settings` の `cusum_allowance` と `cusum_threshold` の初期値は0.05と0.25。警告件数は平常日と変化区間を分けて検証し、変更値と根拠を記録する。日次集計を止めるにはOverviewの本番監視を無効にする。固定セットの定期実行はScheduleで個別に停止する。

## 詳細検証の代理負荷

- ルーティング記録がないJST実行日は、要約済み100記事あたりの詳細検証ログ件数を評価種別ごとに表示する。再試行があると100件を超える場合がある。
- 概要の「本番ベースライン」で期間と評価種別を指定して代理負荷の基準候補を作る。100要約記事以上の日を7日以上用い、対象日とログ件数を確認して承認する。
- 基準より100記事あたり10件以上増えた日が連続2日になると `review_workload_shift` が発生する。日付、分母、基準値、観測値、差分をアラートの証拠に保存する。MCPの `get_eval_escalation_metrics` では `proxy_workload` に基準と比較可否を返す。
- 代理負荷の過去ログでは、詳細検証がなかった日と、そのログがすべて未記録の日を識別する証跡がない。基準の承認時にログの収集状況を確認する。
- マイグレーション `180` をロールバックすると、代理負荷の基準と警告の履歴が削除される。必要な履歴はロールバック前にDBのバックアップに保存する。

## メールとPush通知

`/eval-lab` の **Alerts** でメールとPushを個別にオンにする。初期状態は両方オフ。オンにした後に発生した warning・critical を、そのアラートにつきチャネルごとに一度通知する。受信先は管理者本人のSiftoアカウント。Pushを受け取る端末では、通常のSifto設定でPushを許可する。

- メールは既存のResend設定 `RESEND_API_KEY` と `RESEND_FROM_EMAIL` を使用。Pushは既存のOneSignal設定とSiftoの認証済みPush IDを使用。Go APIの実行時環境に `NEXT_PUBLIC_APP_URL` としてWebの公開HTTPS URLを設定する。本番の値は `https://sifto.net`。従来の `NEXTAUTH_URL` も使用できる。
- `deliver-evaluation-lab-alerts` が5分おきに配信キューを確認する。各チャネルで管理者1人あたりJSTの1日10件まで受け付ける。履歴には処理中、再試行待ち、配信サービス受付、失敗、配信対象外が出る。Pushの購読がない場合は配信対象外となる。
- 一時的な配送障害は同じ配信キーで再試行する。初回を含め最大4回、初回処理から23時間以内。配信サービスの受付はメールの到着や端末への表示を確認した状態とは区別する。チャネルをオフにすると未送信分の配信を停止する。[Resendの冪等性キー](https://resend.com/docs/dashboard/emails/idempotency-keys) [OneSignalの冪等性キー](https://documentation.onesignal.com/reference/idempotent-notification-requests)

配信は評価Runと別のジョブ。両チャネルが再試行上限に達した場合は、Go APIのログで配信処理の失敗理由を確認する。公開URLが未設定の場合は、両チャネルとも配信サービスへのリクエスト前に停止する。設定を修正した後も、試行上限に達した配信は自動では再送されない。ローカルの送信テストにはResendとOneSignalのモックを使う。

## タスク単価と入力構成

- タスク単価は記事作成日のJSTコホート。全記事の分母Nと工程到達記事の分母M、既知費用、トークン、記録呼び出し数、再試行、実行時間を目的別に確認する。締め時刻は記事作成日の終了から24時間後。未値付け・追跡不可・未完了を確認し、定額費用を記事に配賦しない。
- 7日以上の費用基準を管理者が承認する。初期条件は100記事、価格既知率95%、実行追跡・完了率各90%。単日上下50%、または同方向の上下30%が連続2日発生した場合は件数、料金、到達率も調べる。
- 日次ジョブは成熟済みの直近3日を再集計し、観測が変われば版を追加する。`GET /api/admin/eval-lab/article-task-cost-revisions?start_date=YYYY-MM-DD&end_date=YYYY-MM-DD&history=true` で締め時刻と改訂履歴を確認できる。
- 詳細検証の目的別に、記事作成日のコホートに帰属する本番の利用ログ行数を100記事あたりで表示する。ログ行数とAPI呼び出し回数は別々に集計する。既存の単価基準にこの指標がない場合は、比較可能な新しい基準候補を作成して承認する。増減の警告条件は同方向で連続2日30%以上、または単日50%以上。ログの証跡がない日は比較対象から外す。
- 記事全体の所要時間は記事作成から保存済み要約までを測り、日別の観測記事数、網羅率、中央値、95パーセンタイルを表示する。再要約で保存時刻が更新された記事は記録されている最新の時刻が使われる。記事作成日別のタスク指標と所要時間はMCPの `get_eval_article_task_costs` でも取得できる。
- 入力構成は取込側と評価済み側の構成比、TVD、層別PASS率、前期比率での加重PASS率を確認する。両期間10件以上の共通層を使用。いずれかの期間の共通層coverageが90%未満なら参考値として読む。
- 評価器ペアでは、同一試行と素材を確認できた採用結果の4セルを使用する。予定数、未照合、片側欠測も確認する。期待ラベルを付けたGolden Datasetで両者同時の誤りを確認する。

## 更新型Dataset

1. 月次運用日にInsightsで素材レビュー用datasetを選び、直近30完了日から最大40件の下書きを作る。抽出期間、seed、層別母数、選定確率、欠員を記録する。
2. Datasetsで素材と要約を読み、期待する真偽・振り分け、重大度、理由を付けて承認・公開する。抽出時点のモデル判定はケースに入らない。
3. Runsで公開版を選び、承認済みの評価対象の見積もりと上限を確認して候補比較を起動する。有効36件以上かつcoverage 90%以上で記述統計を確認できる。更新するたびに独立した比較として扱う。

## 履歴リプレイ

読み取り用のPostgreSQLロールまたはスナップショットを `EVAL_LAB_REPLAY_DATABASE_URL` に設定する。CLIは読み取り専用トランザクションで実行する。次のコマンドは11月の検証用。`--format markdown` で閲覧用の表を出力できる。

```sh
cd api
go run ./cmd/eval-lab-replay \
  --user "$SIFTO_REPLAY_USER_ID" --timezone Asia/Tokyo --cutoff-hour 3 \
  --rule-version cusum-v1 --baseline-start 2026-11-01 --baseline-end 2026-11-14 \
  --start 2026-11-15 --end 2026-12-01 --as-of 2026-12-02T03:00:00+09:00 \
  --incident-at 2026-11-21T10:00:00+09:00 --format json > /tmp/sifto-eval-replay.json
```

11月15〜20日は直前検証に使う。保持データがあれば別の平常期間でも誤警報率を確認する。12月2日以降のモデルは別系列で読む。保存済みrevisionと既存ログからの再構成はレポートの `source` で確認する。当時の入力や設定が欠ける日には、結果に `historical_configuration_unknown`、`baseline_missing`、欠測が出る。双方が検知できた比較可能系列には、費用アラートとの時間差が出る。管理画面・MCPに載せるには、管理者が集計JSONを `POST /api/admin/eval-lab/backtests` に取り込む。

## MCP

追加ツールは `get_eval_production_pairs`、`get_eval_article_task_costs`、`get_eval_article_task_cost_baselines`、`get_eval_article_task_cost_alerts`、`get_eval_input_composition`、`get_eval_baseline_transitions`、`get_eval_golden_series`、`get_eval_rolling_versions`、`get_eval_backtests`。Prompt administratorとして認証された利用者が、同一テナントに限定された集計だけを読める。

### 日次の読み取り監査

JST 04:00以降に `get_eval_lab_health` で、昨日1日分の予定実行と集計の鮮度を確認する。昨日までの7完了日も取得し、基準不足や過去の設定証跡がない日、比較可能系列数を確認する。ジョブの予定・直接観測・成果物を `get_eval_lab_job_history`、通知の対象・受付・待機・失敗を `get_eval_alert_delivery_status` で確認する。03:00 JSTの日次集計と、記事作成日の終了から24時間後に成熟するコホートは時刻を分けて扱う。

ジョブの開始・完了、無処理成功、テナント別エラーは直接観測が保存された範囲で確認する。成果物は間接証拠として確認する。通知の受付は配信サービスからの応答で、最終到達は未確認。監査ツールが一覧に出ない場合は接続先と認証済みサーバーの `tools/list` を照合し、監査不能と記録する。

Goldenは `get_eval_golden_series`、本番は `get_eval_baseline_transitions` で、同一fingerprintの適格日数と承認状態を確認する。条件を満たす7日分がそろった系列は、候補作成後に管理者が分母・期間・比較条件を確認して承認する。過去のRunに保存されていない比較結果や、当時の設定を現在の情報から確定することはできない。履歴リプレイを行う場合は、保存済み観測と保持ログからの再構成をレポートで確認する。

入力・応答契約、ツール公開の確認手順、日次監査の依頼文は [Evaluation Lab の読み取り監査](MCP-AUDIT.md) を参照。

## 管理APIの追加契約

- `GET /api/admin/eval-lab/production-pairs` と `GET /article-task-costs` は `start_date` / `end_date` で期間指定する。未指定時は過去30日のJST日付を使う。
- `GET /input-composition` は重ならない2期間を `before_since` / `before_until` / `after_since` / `after_until` で指定する。返却値は層別件数・TVD・生PASS率・共通層PASS率で、記事本文は含めない。
- `GET /backtests` は保存済みリプレイ結果のみ読む。リプレイを実行しない。CLIが生成した集計レポートは `POST /backtests` で保存できる。
- `GET /baseline-transitions` は同じ日付形式で系列の基準状態を読む。`POST /leading-baselines` で本番基準の候補を作り、`POST /leading-baselines/{id}/approve` で理由を付けて承認する。`POST /leading-baselines/{id}/restore` は理由を必須とし、現行fingerprintと一致する保持済み基準だけを復元する。
- `GET /golden-series` と `GET /rolling-versions?dataset_id=...` はGolden系列と抽出メタデータを読む。`POST /datasets/{dataset_id}/rolling` は `{ "as_of": "YYYY-MM-DD", "seed": "..." }` で未承認ドラフトを作る。`POST /baselines` でGolden基準の候補を作成し、`POST /golden-series/{id}/transition` で `{ "action": "approve", "reason": "..." }` を指定して承認する。`POST /golden-series/{id}/restore` は `{ "reason": "..." }` を必須とする。
- `GET /article-task-cost-baselines` は候補・採用履歴を読む。`POST /article-task-cost-baselines` は `{ "purpose", "start_date", "end_date", "as_of" }` で7日間の候補を作る。採用・却下は `/article-task-cost-baselines/{id}/approve` または `/reject` に理由を付けて送る。
- `GET /leading-settings` は監視有効状態とCUSUMの `cusum_allowance` / `cusum_threshold` を返す。`PATCH /leading-settings` はこれらを個別に更新でき、kは `0 < k < 1`、hは `0 < h <= 10`。既定値は0.05 / 0.25。
