# Evaluation Lab v3 要件対応表

| 仕様 | 着手前 | 対応箇所と検証 |
|---|---|---|
| §4 固定50ケース、レビュー・版管理・公開 | 実装済み。50件の候補があった | Datasetの版管理を再利用。既存の50件の候補を維持。候補の人手レビュー・公開は導入時に実施する。 |
| §5–7 実行隔離・独立ハッシュ・アダプター・上限・Inngest | 大部分実装済み | 既存SystemOneアダプター、管理者承認、予算、キュー、実行ログを再利用。本番factsの観測用ハッシュを追加し、`TestProductionFactsManifestMatchesAdapterPayload` で模擬HTTP実リクエストとの一致を確認。 |
| §8、§9.1–9.4 スコア・分位点・分布・固定基準 | 部分実装 | 項目別の点数・欠測・しきい値未満率、独立した検知と比較条件。既存の88→44相当および50件×2モデルを `TestStoreRegressionAndPairedComparison` で検証。 |
| §9.5 アラート、復旧、確認 | 部分実装 | 永続化、確認・解消理由、連続性、アラートから関連日・Runへの導線。既存のResendメール・OneSignal Pushをチャネル別に有効化でき、配送キュー・再試行・配送状態を表示。 `TestEvalLabAlertDeliveryOutboxWithMockProviders` で実DBとモック配信を検証。 |
| §9.6–9.8 本番PASS・confidence・項目・詳細検証 | 部分実装 | JSTの確定日、集計cutoff、revision、項目・信頼度・要求理由・実要求／起動／完了。20pp単日、10pp連続、両側CUSUMと設定、ルーティングの追跡欠け。ルーティング記録のない日の代理負荷は独立した承認基準で監視し、基準より100要約記事あたり10ログ以上の増加が2日続くと警告。 `TestProductionBaselineDetectsPassRateCriterionAndRouteSteps`、`TestEvalV3RoutingTrackingGapDoesNotRequireBaseline`、`TestEvalV3DetectorSettingsKeepEnabledAndAuditChanges`、`TestEvalV3AsOfRevisionAndHigherPassAtLowerCost`。 |
| §9.9 入力構成・重みを固定した比較 | 未実装 | 取込と評価済みの構成、TVD、少数層と母数を表示。 `TestWeightedCommonLayerRatesRemovesMixEffect` で82%→58%、構成固定後82%を検証。未記録の属性はunknown。 |
| §9.10 更新型セット | 未実装 | 月次の開始操作で直近30完了日の40件を比例層化。盲検レビュー、重複排除、抽出証跡、公開後に候補比較。 `TestRollingDatasetIsDeterministicDraftAndRequiresHumanReview`。 |
| §9.11 不一致・共通の誤り | 未実装 | 同一試行・素材で本番を照合。固定・更新型は期待ラベル、4セル、共通誤り、危険な誤通過を集計。固定・本番で、同一条件の承認基準が揃えば同方向に2日続いた不一致変化を記録。 `TestEvalV3ProductionPairsFourCellsAndUnknownMaterial` で70／10／15／5、25%不一致、片側欠測を検証。 `TestPairedSummarySeparatesMissingAndCommonErrors`、`TestPairShiftAlertRequiresSameDirectionAndAdjacentThreshold`。 |
| §9.12 タスク単価・実行負荷 | 未実装 | JST記事作成日・目的別のNとM、既知分費用、価格・token・実行追跡coverage、成熟度、承認した中央値基準、日次の改訂とアラート。詳細検証ログ行数を100記事あたりで監視し、記事作成から保存済み要約までの所要時間と網羅率を別集計。 `TestListArticleTaskCostsAsOfUsesJSTCohortAndPricingEvidence`、`TestArticleTaskUnitValuesKeepUnknownCostMissing`、`TestArticleTaskCostEligibilityAndMaturityBoundaries`、`TestEvaluateArticleTaskCostAlertsPersistsAndDeduplicates`。 |
| §9.13 基準移行・監視の空白 | 部分実装 | 収集中、承認待ち、有効、能力低下、旧基準への復帰、比較可能な条件での管理者操作。 `TestStoreRegressionAndPairedComparison`。 |
| §9.14 履歴リプレイ | 未実装 | 読み取り専用CLI、時点revision・再構成、JSON／Markdown、集計結果の取り込み。 `TestEvalV3AsOfRevisionAndHigherPassAtLowerCost` と `TestEvalV3ReplayKeepsFalseAlarmAndIncidentDelaySeparate`。 |
| §10、§14 利用ログ分離・管理者権限・個人データ | 大部分実装済み | 通常の利用ログとLab利用ログを分離。保存済み集計・ロール・テナント境界を再利用し、MCPは素材と記事IDを除外。 |
| §11–13 管理画面・API・MCP | 部分実装 | Insightsと各集計API、既存認証を通る読み取り専用MCP、管理者専用の基準・下書き・レポート登録。 `make check-web` とhandler／MCPテスト。 |
| §15–17 テスト・導入・運用報告 | 部分実装 | [v3 導入ガイド](V3-OPERATIONS.md)と本表を追加。運用に必要な権限、上限、履歴の制約を記載。 |

## 既存ログで確認した期間集計

Siftoの読み取り専用品質集計で、保存された自動判断をJST四期間で確認した。

| JST期間 | D1忠実性PASS | Jev 1.14.0忠実性PASS |
|---|---:|---:|
| 2026-11-01〜14 | 6,926 / 7,802（88.77%） | 2,046 / 7,801（26.23%） |
| 2026-11-15〜20 | 3,175 / 3,615（87.83%） | 955 / 3,614（26.43%） |
| 2026-11-21〜12-01 | 2,614 / 5,908（44.25%） | 1,536 / 5,907（26.00%） |
| 2026-12-02〜13 | D1 338 / 782（43.22%）、D1.2 3,309 / 7,527（43.96%） | 2,239 / 8,309（26.95%） |

この期間集計は現在の保存ログを照会した値。当時の締め時点の観測・誤警報・遅延、厳密なペア一致、正解率には時点情報・素材照合・人手ラベルが必要。検知遅延、後着データ、先行時間はモック検証で扱う。通常モデルの評価APIや本番通知は検証に使わない。

## ローカル検証結果

| 実行 | 結果 |
|---|---|
| 使い捨てPostgreSQLで全migrationを適用後、175〜179を対象にdown／up | 成功。最終版179 |
| `docker compose exec -T api go test -count=1 -p 1 -json ./...` | 9パッケージ、テスト・サブテスト計1,065件成功。評価ラボの統合用DB URLを設定して実行 |
| 一時Workerコンテナで `python -m compileall -q /app/app`、`python -m pytest tests/ -q` | 573件、323サブテスト成功。依存コードの非推奨警告1件 |
| `make check-web` | lint、Next.jsビルド、型検査に成功。既存のlint警告5件 |
| `go run ./cmd/eval-lab-replay` | 模擬1,400件のJSON・Markdown生成、先行警告と復旧の集計を確認。模擬障害以降の初回検知17時間、直前の誤警報1件 |
| 代理負荷と記事コホートの追加テスト | マイグレーション180のdown／upで既存のPASS基準と警告を保持。`TestProductionWorkloadWarningUsesApprovedProxyBaselineAndConsecutiveJSTDays` で連続日、欠測、手動解消後の重複防止、復旧を確認。`TestEvalLabProxyWorkloadBaselineAndAlertContract`、`TestArticleTaskDetailedReviewCohortAndCompletionEvidence`、`TestEvaluationLabMCPDriftAlertsIncludeEarlierChangesOnDetectionDay` で保存値、API、MCPを検証。最終版のGoテスト・サブテスト計1,082件とWebのビルド・型検査が成功。 |

## 残る制約

- 当時の確定データ、時刻情報、比較ハッシュが未保存の期間は、既存ログで期間集計を確認できる。日次の検知時刻と誤警報率を実測として報告するには、当時のrevisionか到着時刻付きの記録が必要。
- 既存ログに言語、切り詰めの記録、履歴料金表の版がない場合はunknownまたは記録済みの料金根拠で扱う。費用は既知分で、定額利用の配賦や最終請求金額は含まない。
- 更新型の抽出・人手レビュー・比較の開始は管理者が月次に行う。固定比較の50件はレビュー用候補。環境での承認・公開・初回スケジュールの有効化は導入時に行う。
- 記事全体の所要時間は保存済み要約の時刻に基づく。再要約で時刻が更新された記事については最初の保存時刻を復元できない。
