"use client";

import Link from "next/link";
import { Link2, RefreshCw } from "lucide-react";
import { useI18n } from "@/components/i18n-provider";
import { EmptyState, ModelCatalogFilters } from "@/components/model-catalog/model-catalog-page";
import { useModelCatalog } from "@/components/model-catalog/use-model-catalog";
import { PageTransition } from "@/components/page-transition";
import { PageHeader } from "@/components/ui/page-header";
import { api } from "@/lib/api";
import { formatModelDisplayName } from "@/lib/model-display";

export default function OtariModelsPage() {
  const { t } = useI18n();
  const {
    data, error, loading, syncing, query, setQuery, handleSync,
  } = useModelCatalog({
    fetchData: api.getOtariModels,
    syncData: api.syncOtariModels,
    syncSuccessKey: "otariModels.syncCompleted",
  });
  const normalizedQuery = query.trim().toLowerCase();
  const changes = data?.recent_changes ?? [];
  const models = (data?.models ?? []).filter((model) =>
    [model.id, model.name ?? ""].some((value) => value.toLowerCase().includes(normalizedQuery)),
  );
  const columns = [
    { title: t("otariModels.input"), key: "input_per_mtok_usd" },
    { title: t("otariModels.output"), key: "output_per_mtok_usd" },
    { title: t("otariModels.cacheRead"), key: "cache_read_per_mtok_usd" },
    { title: t("otariModels.cacheWrite"), key: "cache_write_per_mtok_usd" },
  ] as const;

  return (
    <PageTransition>
      <div className="min-w-0 space-y-5">
        <PageHeader
          title={t("nav.otariModels")}
          titleIcon={Link2}
          description={t("otariModels.description")}
          actions={
            <button
              type="button"
              onClick={() => void handleSync()}
              disabled={loading || syncing}
              className="inline-flex min-h-11 items-center gap-2 rounded-full border border-[var(--color-editorial-line)] px-4 text-sm disabled:opacity-60"
            >
              <RefreshCw className={syncing ? "size-4 animate-spin" : "size-4"} aria-hidden />
              {syncing ? t("otariModels.refreshing") : t("otariModels.refresh")}
            </button>
          }
        />
        {data ? (
          <section className="surface-editorial space-y-3 rounded-2xl px-5 py-4 text-sm">
            <div className="flex flex-wrap items-start justify-between gap-4">
              <h2 className="font-medium text-[var(--color-editorial-ink)]">{t("otariModels.catalogStatus")}</h2>
              <p className="text-[var(--color-editorial-ink-faint)]">
                {data.fetched_at
                  ? t("otariModels.lastUpdated").replace("{{date}}", new Date(data.fetched_at).toLocaleString())
                  : t("otariModels.notFetched")}
              </p>
            </div>
            {changes.length ? (
              <ul className="flex flex-wrap gap-2 border-t border-[var(--color-editorial-line)] pt-3">
                {changes.map((change) => (
                  <li
                    key={`${change.change_type}:${change.model_id}`}
                    className="max-w-full break-all rounded-full border border-[var(--color-editorial-line)] px-3 py-1 text-xs text-[var(--color-editorial-ink-soft)]"
                  >
                    {t(`otariModels.change.${change.change_type}`)}
                    <span className="ml-2 font-mono">{formatModelDisplayName(change.model_id)}</span>
                  </li>
                ))}
              </ul>
            ) : null}
          </section>
        ) : null}
        {loading ? (
          <p role="status" className="text-sm text-[var(--color-editorial-ink-faint)]">{t("common.loading")}</p>
        ) : error ? (
          <EmptyState>
            <p role="alert">{t("otariModels.loadError")}</p>
            <Link href="/settings" className="mt-2 inline-block underline">{t("nav.settings")}</Link>
          </EmptyState>
        ) : (
          <>
            <ModelCatalogFilters
              query={query}
              onQueryChange={setQuery}
              searchLabel={t("otariModels.search")}
              searchPlaceholder={t("otariModels.search")}
              clearLabel={t("otariModels.clear")}
            />
            {models.length === 0 ? <EmptyState>{t("otariModels.empty")}</EmptyState> : (
              <div className="surface-editorial overflow-x-auto rounded-[24px]">
                <table className="w-full min-w-[640px] text-left text-sm">
                  <thead>
                    <tr className="border-b border-[var(--color-editorial-line)] text-[var(--color-editorial-ink-soft)]">
                      <th scope="col" className="p-4">{t("otariModels.model")}</th>
                      {columns.map(({ key, title }) => <th scope="col" key={key} className="px-3 py-4">{title}</th>)}
                    </tr>
                  </thead>
                  <tbody>
                    {models.map((model) => (
                      <tr key={model.id} className="border-b border-[var(--color-editorial-line)] last:border-0">
                        <th scope="row" className="p-4 font-medium">
                          {model.name || formatModelDisplayName(model.id)}
                          {model.name ? <span className="mt-1 block break-all font-mono text-xs text-[var(--color-editorial-ink-faint)]">{formatModelDisplayName(model.id)}</span> : null}
                        </th>
                        {columns.map(({ key }) => (
                          <td key={key} className="whitespace-nowrap px-3 py-4 tabular-nums">
                            {typeof model[key] === "number" ? `$${model[key].toString()}` : "—"}
                          </td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </>
        )}
      </div>
    </PageTransition>
  );
}
