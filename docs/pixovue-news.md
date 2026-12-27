# Pixovue news summary contract

`GET /api/integrations/pixovue/news` requires the existing owner-scoped news token. Without `X-Pixovue-Summary: paged`, it retains the legacy 512-character response. With this header, the list returns up to ten items with the first 2048 Unicode scalar values of each stored summary, `summary_part: 0`, `summary_parts`, and a lowercase SHA-256 `summary_revision` of the full UTF-8 summary. Whitespace is preserved.

To fetch another part, send the same header and `?id=<uuid>&part=<zero-based index>&revision=<summary_revision>` to the same endpoint. The response contains one item in `items`. A missing, expired, inaccessible, changed, or out-of-range item returns 404; invalid parameters return 400. Parts can be fetched even after the item falls outside the latest ten, provided the same owner and 24-hour intake conditions still hold. Reassemble only parts with matching revision. This endpoint serves generated summaries, not original article text.
