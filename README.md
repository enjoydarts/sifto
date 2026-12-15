# Sifto

[English](README.en.md)

Sifto は、RSS フィードや個別の URL から記事を集め、読む・整理する・振り返る作業を支援するセルフホスト型の情報収集アプリです。記事本文を抽出し、選択した AI プロバイダーを使って事実の抽出、要約、ダイジェスト作成を行えます。

## できること

- RSS と個別 URL の登録、OPML の入出力、記事の全文検索
- 記事の要約と事実・忠実性のチェック、ダイジェスト、トピック別の整理
- 記事に基づく質問、あとで読む、メモ、ハイライト、Obsidian へのエクスポート
- 要約の読み上げ、音声ブリーフィング、ポッドキャスト配信
- 処理ごとのモデル選択と、記録された LLM 利用量・コストの確認

## はじめに

[導入ガイド](docs/ja/getting-started.md) に沿って Docker Compose で起動してください。ローカル開発向けの構成、データベースの初期化、最初の記事を確認するところまで説明しています。

AI 機能を使う場合は、設定画面で使用するプロバイダーの API キーとモデルを設定します。対応モデルは [共有モデルカタログ](shared/llm_catalog.json) を参照してください。音声配信や通知などの連携は、利用する機能に応じて設定します。

## ドキュメント

| 内容 | 日本語 | English |
| --- | --- | --- |
| 導入と設定 | [導入ガイド](docs/ja/getting-started.md) | [Getting started](docs/en/getting-started.md) |
| 構成と処理の流れ | [アーキテクチャ](docs/ja/architecture.md) | [Architecture](docs/en/architecture.md) |
| 開発とコントリビュート | [貢献ガイド](CONTRIBUTING.ja.md) | [Contributing](CONTRIBUTING.md) |
| 脆弱性の報告 | [セキュリティ](SECURITY.ja.md) | [Security](SECURITY.md) |

## ライセンス

Sifto は [MIT ライセンス](LICENSE) で提供されています。
