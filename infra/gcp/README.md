# Audio concatenation on Cloud Run

[日本語](#日本語)

Sifto can combine audio briefing segments in a Cloud Run job. The job downloads the segments from R2, uploads the finished audio, and calls back to the Sifto API with the result.

1. Build the job image with [the audio concatenation Dockerfile](../audio-concat/Dockerfile), using the repository root as the build context.
2. Configure the job's R2 endpoint, standard bucket, region, and credentials using the [job environment template](audio-concat-job.env.example). Use the same storage location as the API and worker.
3. In the API environment, set `AUDIO_BRIEFING_CONCAT_MODE=cloud_run` and configure the job project, region, name, and Google credentials as described in the [environment template](../../.env.example). The API identity needs permission to run the job with overrides.
4. Make the API callback URL reachable from the job. Sifto supplies the segment list, output path, callback URL, and callback token for each execution.

Docker Compose includes `audio-concat-local` for development with `AUDIO_BRIEFING_CONCAT_MODE=local`. Audio generation in either mode also requires a configured speech provider and R2 storage. See [Architecture](../../docs/en/architecture.md).

## 日本語

Sifto は、音声ブリーフィングを Cloud Run ジョブで結合できます。ジョブは R2 から音声の各パートを取得し、結合結果を R2 にアップロードして Sifto API に通知します。

1. リポジトリのルートをビルドコンテキストとして、[音声結合用 Dockerfile](../audio-concat/Dockerfile)からジョブのイメージをビルドします。
2. [ジョブの環境変数テンプレート](audio-concat-job.env.example)を使い、R2 のエンドポイント、標準バケット、リージョン、認証情報を設定します。API とワーカーと同じ保存先を使います。
3. API の環境変数に `AUDIO_BRIEFING_CONCAT_MODE=cloud_run` を設定し、[環境変数テンプレート](../../.env.example)に沿ってジョブのプロジェクト、リージョン、名前、Google 認証情報を設定します。API の実行主体には、設定を上書きしてジョブを実行できる権限が必要です。
4. ジョブから API のコールバック URL に到達できるようにします。結合する音声、出力先、コールバック URL とトークンは、実行ごとに Sifto が渡します。

Docker Compose での開発では、`AUDIO_BRIEFING_CONCAT_MODE=local` で `audio-concat-local` を使えます。どちらのモードでも、音声生成には音声合成プロバイダーと R2 の設定が必要です。[システム構成](../../docs/ja/architecture.md)も参照してください。
