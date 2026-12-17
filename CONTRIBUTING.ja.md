# Sifto への貢献

[English](CONTRIBUTING.md) · [README](README.md) · [はじめに](docs/ja/getting-started.md)

## 作業を始める前に

- 新しい issue を作る前に、既存の issue と pull request を確認してください。
- 大きな変更は、実装に着手する前に issue で方針を相談してください。
- 変更範囲を絞り、利用者への影響、判断理由、必要な設定やマイグレーションを説明してください。
- issue、コミット、テストデータに認証情報、個人情報、本番環境の非公開情報を含めないでください。

## 開発

このリポジトリでは Docker Compose と Make を使って開発・検証します。前提条件と環境構築は[はじめに](docs/ja/getting-started.md)を参照してください。よく使うコマンドは次のとおりです。

```sh
make up
make check-fast
make check
```

`make check-fast` は Go の整形と worker の Python 構文を確認します。`make check` は worker のテスト、web の lint、本番ビルドも実行します。コンテナを使う検証では、対象サービスが起動している必要があります。分離した本番イメージ検証には、対象に応じて `make app-runtime-api`、`make app-runtime-worker`、`make app-runtime-web` を使えます。

変更に関係する検証を pull request の前に実行してください。環境の都合で実行できない検証がある場合は、その内容と理由を pull request に記載してください。

## Pull request

- 問題と変更内容を説明し、関連する issue があればリンクしてください。
- 見た目の変更にはスクリーンショットまたは録画を添えてください。
- 挙動やセットアップを変更した場合は、利用者向けドキュメントも更新してください。
- 挙動を変更した場合は、必要なテストを追加または更新してください。
- コミットを理解しやすくし、無関係な変更をまとめないでください。
- 生成物、秘密情報、ローカル環境ファイル、無関係な変更が含まれていないことを確認してください。

プロジェクトのライセンス条項は、[MIT ライセンス](LICENSE)を参照してください。
