# Evaluation Lab 運用ガイド

本番監視、基準移行、記事単価、更新型Dataset、バックテストは [v3 導入と調査](V3-OPERATIONS.md) を参照してください。

## 初回セットアップ

1. 通常の開発・デプロイ手順でマイグレーションを適用する。ローカルではリポジトリルートから `make migrate-up` を実行する。
2. 管理者のメールアドレスを `PROMPT_ADMIN_EMAILS` に登録する。Evaluation Lab の管理APIとMCP読み取りツールは、ログインユーザーとこの管理者設定の両方を確認する。
3. `/eval-lab` を開き、Dataset、Target、Run、Alertsを確認する。
4. 初期候補は [faithfulness-draft.json](faithfulness-draft.json) にある。候補をDatasetのdraft versionへ取り込み、各ケースの原文、固定fact、要約、期待ラベルを人が確認する。
5. 確認したケースを承認し、必要なケースが揃った版を公開する。公開後は版の内容を編集できない。修正には新しい版を作成する。
6. Settingsで利用者自身のJevまたはD1 API keyを設定する。Targetにprovider、カタログ内のmodel ID、評価種別を指定し、見積もりと上限を確認して保存する。
7. 定期実行はScheduleで有効にする。初期状態は無効で、初期上限は1グループあたり100ケース・200 API calls/日・費用上限$1/グループ・$2/日である。設定値が画面に表示された内容と一致することを確認してから有効にする。

## 実行の流れ

定期RunはGo Inngest cronにより毎日03:00 JSTにキューへ追加され、Go Inngestのキュー処理ジョブが未完了ケースを処理する。完了済みケースは再評価しない。Jev/D1の通常faithfulnessアダプターが1ケースにつき1回呼ばれ、評価項目別スコア、confidence、判定、応答時間、token、価格情報をRunへ保存する。Evaluation Labの呼び出しは記事の通常ルーティングや詳細検証を起動しない。

手動Runでは、公開済みDataset版と承認済みTargetを選び、ケース数、モデル、実行モード、費用見積もりを確認する。見積もりだけを確認するときはestimate-onlyを選ぶ。再試行や確認Runも1日・1グループの呼び出し数と費用上限を共有する。価格情報がないTargetにはケースごとの明示的な上限が必要で、上限分を各ケースについて予約見積もりに加算する。

Golden Datasetのベースライン候補は、同じ比較fingerprintの完了済み日次Runを7日分以上集めて作成する。全Datasetの実行でcoverage 90%以上かつ有効結果40件以上が必要となり、50件の固定セットでは45件が下限となる。Insightsで候補期間を確認し、採用理由を記録して承認する。

## 本番のLeading Indicator

本番監視はGolden DatasetのScheduleとは独立している。管理画面のLeading settingsで有効化すると、毎日03:00 JSTに前日の保存済み評価ログとルーティング記録を集計する。通常記事へ評価API呼び出しを追加しない。Jev/D1のPASS率、低評価項目の分布、実際の詳細検証要求・起動・完了を確認し、分母とcoverageを併せて読む。

Production baselineは固定値として自動採用しない。`POST /admin/eval-lab/leading-signals/backfill?start_date=YYYY-MM-DD&end_date=YYYY-MM-DD` で実際の保存ログからシグナルを再集計し、少なくとも7日分を準備してから候補を作る。毎日100件以上の有効評価がある日、かつ追跡可能な要求に対するfollow-up coverage 90%以上の日だけを候補に含める。`POST /admin/eval-lab/leading-baselines` はpending候補を作成し、管理者が日付範囲、母数、criteria distributionを確認してから `POST /admin/eval-lab/leading-baselines/{id}/approve` で承認する。

古い評価ログにルーティング決定記録がない日は、実移行率を算出できない。その場合は `proxy_workload` に実行日基準の詳細検証ログ件数/要約記事数と推定費用を返す。この代理負荷指標はリトライも数えるため100件/100記事を超えることがある。実際の要求・起動・完了率と同一視しない。

後続処理が翌日以降に完了する場合に備え、定期集計は直近3日を再集計します。集計内容に変更がある日は以前の値とcutoffを保存し、最新版からCUSUMを再計算します。factsとfaithfulnessは実行時に観測した比較条件を保持します。過去の記録で条件を確定できない場合は、設定不明の参考観測として表示します。

## 異常時の調査

1. Alertsでscope、provider、model、比較fingerprint、母数、開始日と検知日を確認する。
2. Leading signalsでPASS率、criterion別の低評価・分布、比較可能な直近基準を調べる。
3. Escalation metricsで要求数、起動数、完了数、各分母、追跡coverageを確認する。評価器のREVIEW率と実ルーティング率は別々に読む。
4. Golden Runは同じDataset版と比較条件のRunを開き、ケース結果と設定ハッシュを比較する。provider、rubric、しきい値などの条件が異なるRunをモデル単独の差として解釈しない。
5. 価格不明、API失敗、低coverageは品質変化と分けて確認する。しきい値やモデルを自動変更せず、変更する場合は新しいTarget versionとして承認する。
6. 確認後にAlertをacknowledgeまたはresolveし、理由を残す。

## MCP

既存MCPエンドポイントにEvaluation Labの読み取り専用ツールを登録する。Prompt administratorとして認証された利用者だけが利用でき、各Store照会はその利用者IDで絞り込む。MCPはDataset本文、facts、candidate、正解理由、未加工レスポンスを返さない。

日次の本番指標はJST、Golden Runと比較結果にはDataset版・設定ハッシュ・coverageを含む。データ不足や比較条件の違いは結果に残る。料金はベンダー最終請求額ではなく、保存済みtokenと価格カタログに基づく推定値の場合がある。

## 運用上の境界

- 評価対象データは、利用者が権利と個人情報を確認し、承認したDatasetだけを使う。
- providerが返す実モデルIDがカタログに一致しない場合、費用を既定モデルへ誤帰属せず、価格不明として扱う。
- JevとD1はfaithfulness rubricが異なるため、両者の比較fingerprintは異なる。rubricまで一致しない比較をmodel-only移行レビューとして扱わない。
- Runの費用は推定値であり、providerが予約額を超えて請求する可能性を消せない。上限到達後は新規呼び出しを停止する。
- 定期Run、実API評価、通知先変更を本番で有効にする前に、Dataset、Target、API key、回数上限、費用上限、管理者権限を確認する。

## 設定例と停止

次は `PATCH /api/admin/eval-lab/schedule` の初期設定例です。有効化するときは公開済みの版IDと承認済みの対象版IDを指定します。

```json
{
  "enabled": false,
  "dataset_version_id": null,
  "target_version_ids": [],
  "case_limit": 100,
  "call_limit": 200,
  "group_cost_limit": 1.0,
  "daily_cost_limit": 2.0,
  "cron": "0 3 * * *",
  "timezone": "Asia/Tokyo"
}
```

評価ラボの定期設定を無効にすると、日次Runの追加と既存日次Runの未着手呼び出しが停止します。手動RunはRun詳細から中止します。開始済みの呼び出しは結果の記録まで進み、発生済みの費用を取り消す操作はありません。本番ログ集計はOverviewの独立した設定で停止できます。

運用時のアラートは管理画面の履歴とMCPで確認します。対象モデルの一時的な429は `Retry-After` と予算を尊重し、追加試行は最大1回です。タイムアウトなど処理結果が不明な場合は再送せず、エラーと費用不明を記録します。JevとD1のSystemOneリクエストには出力トークン上限を渡せないため、管理画面の `max_output_tokens` は事前費用見積もりに使います。

固定評価の `dataset_hash` は公開版のスナップショットと期待ラベルを含みます。リクエストのハッシュはキーをソートしたJSONのUTF-8表現をSHA-256で計算し、質問やケースの並び順を保持します。 `semantic_input_hash` はモデル指定と通信メタデータを除くため、同じ素材を評価したケースの対応付けに使えます。費用比較は既存のMCP利用集計で `execution_scope` を `production` または `evaluation_lab` に指定できます。

## ローカル検証

テスト専用PostgreSQLに全マイグレーションを適用してから `EVAL_LAB_TEST_DATABASE_URL` を設定し、APIディレクトリで `go test ./...` を実行します。通常のDB・Redisテストには既存のローカル接続設定も必要です。評価ラボの統合テストはモック評価器を使います。173・174のダウンマイグレーションはラボの履歴を削除するため、確認には使い捨てDBを使用します。

## Jev 1.16.0 移行比較

1. 既存の公開済み Golden Dataset に対し、承認済み `jev-1.14.0` と新規の `jev-1.16.0` を一組の候補比較（全ケース、各1回）として実行する。既存の日次スケジュールは独立して継続する。
2. 比較画面で判定一致・反転、観点別分布、期待ラベルに対する誤通過を確認する。`comparison_kind` / `changed_fields` はリクエストと判定ルールを含む実効評価条件を示す。`configured_comparison_kind` / `configured_changed_fields` は保存済み設定も含む監査表示であり、最大出力トークン数の差は `configuration_differences` に明示される。現行のSystemOneリクエストは `max_output_tokens` を送信しないため、その値は費用見積もり用設定であって実行上限ではない。値が欠ける場合は設定差を確認できない状態として扱い、推定で補完しない。両方のモデルIDを応答から確認でき、同一入力・評価設定で45件以上かつ90%以上の有効ペアがある比較から Shadow を開始できる。
3. 比較タブの Jev Shadow で対応する実行を選び、開始する。翌日00:00 JSTから連続7日間、通常のJev 1.14品質判定が成功した入力を各時間・評価種別につき最大1件（最大48件/日、336件/期間）抽出する。同じ記事・種別の再試行は一度だけ抽出する。1.16の追加呼び出しは非同期で、品質ゲートやルーティングを変更しない。
4. 7日間の有効ペア数、各日・種別の予約件数、結果不明、失敗、4分類と評価観点ごとのスコア・確信度平均/P10を確認する。結果不明は予約済みで未完了の件数であり、予約されなかった時間枠は各種別の最大24件/日との差から確認する。実際の本番入力には正解ラベルがないため誤通過率はGolden比較で確認する。停止すると新規呼び出しを止める。開始済みの呼び出しの結果は保存する。プロセス障害等で一度取得した呼び出し権が残った場合は重複送信せず、結果不明として保持する。
5. 観測期間の終了だけで本番モデルを切り替えない。結果を確認して別途切り替えを判断する。

1.16の入力価格は2027-01-01 00:00 UTCまで $0.021/M tokens、その後は $0.042/M tokensに自動移行する。出力は無料。追加評価利用量は `evaluation_lab` スコープで記録される。価格情報が不明な呼び出しは `unknown` として扱う。APIキーは既存Jev設定を使用する。
