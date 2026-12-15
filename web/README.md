# Sifto Web

[日本語](#日本語)

The frontend uses the Next.js App Router. Follow [Getting started](../docs/en/getting-started.md) to start the development stack.

From the repository root, run lint and verify a production build after changing the UI.

```sh
make web-lint
make web-build
```

Update both the [English](src/i18n/dictionaries/en.ts) and [Japanese](src/i18n/dictionaries/ja.ts) dictionaries when changing user-facing text.

## 日本語

フロントエンドは Next.js App Router を使用しています。[導入ガイド](../docs/ja/getting-started.md)に沿って開発環境を起動してください。

UI を変更したら、リポジトリのルートで lint と本番用ビルドを確認します。

```sh
make web-lint
make web-build
```

画面に表示する文言を変更したら、[日本語](src/i18n/dictionaries/ja.ts)と[英語](src/i18n/dictionaries/en.ts)の辞書を両方更新します。
