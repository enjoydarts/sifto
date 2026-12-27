# Pixovue news summary contract

`GET /api/integrations/pixovue/news` uses the existing owner-scoped news token. Without the `X-Pixovue-Summary: full` request header, it retains the legacy 512-character summary response. Requests with that exact header receive the complete stored summary and `summary_complete: true` for each returned item. Summaries longer than 4096 Unicode characters are excluded rather than returned partially; up to ten eligible items are returned in intake order. This endpoint returns generated summaries, not the original article text.
