"use client";

import { useEffect, useState } from "react";
import { api, type EvalLabAnalyticsRow } from "@/lib/api";
import type { EvalSignal } from "@/types/api";

const DAY_MS = 86_400_000;
const retryIntervals = [2500, 7500, 15_000];

const viewTitles = [
  "evalLab.productionPairs",
  "evalLab.articleTaskCosts",
  "evalLab.inputComposition",
  "evalLab.storedBacktests",
  "evalLab.baselineTransitions",
  "evalLab.articleTaskCostAlerts",
  "evalLab.productionSignalDetails",
] as const;

type AnalyticsData = {
  productionPairs: EvalLabAnalyticsRow[];
  articleTaskCosts: EvalLabAnalyticsRow[];
  inputComposition: EvalLabAnalyticsRow | null;
  backtests: EvalLabAnalyticsRow[];
  baselineTransitions: EvalLabAnalyticsRow[];
  costAlerts: EvalLabAnalyticsRow[];
  signals: EvalSignal[];
};

const emptyData: AnalyticsData = {
  productionPairs: [], articleTaskCosts: [], inputComposition: null, backtests: [],
  baselineTransitions: [], costAlerts: [], signals: [],
};

function waitToRetry(delay: number, signal: AbortSignal) {
  return new Promise<void>((resolve) => {
    if (signal.aborted) {
      resolve();
      return;
    }
    const finish = () => {
      window.clearTimeout(timer);
      signal.removeEventListener("abort", finish);
      resolve();
    };
    const timer = window.setTimeout(finish, delay);
    signal.addEventListener("abort", finish, { once: true });
  });
}

async function fetchView<T>(load: () => Promise<T>, signal: AbortSignal): Promise<T> {
  for (const delay of retryIntervals) {
    try {
      return await load();
    } catch (error) {
      const transient = error instanceof TypeError || error instanceof Error && /^(404|502|503|504): /.test(error.message);
      if (!transient || signal.aborted) throw error;
      await waitToRetry(delay, signal);
      if (signal.aborted) throw error;
    }
  }
  return load();
}

export function useEvalLabAnalytics(start: string, end: string) {
  const [revision, setRevision] = useState(0);
  const requestKey = `${start}/${end}/${revision}`;
  const [result, setResult] = useState<{ key: string; data: AnalyticsData; failedTitles: string[] } | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    const afterStart = Date.parse(`${start}T00:00:00Z`);
    const afterEnd = Date.parse(`${end}T00:00:00Z`);
    const length = afterEnd - afterStart + DAY_MS;
    const date = (value: number) => new Date(value).toISOString().slice(0, 10);
    const load = <T,>(request: () => Promise<T>) => fetchView(request, controller.signal);

    void Promise.allSettled([
      load(() => api.getEvalProductionPairs(start, end)),
      load(() => api.getEvalArticleTaskCosts(start, end)),
      load(() => api.getEvalInputComposition(date(afterStart - length), date(afterStart - DAY_MS), start, end)),
      load(() => api.getEvalBacktests(start, end)),
      load(() => api.getEvalBaselineTransitions(start, end)),
      load(() => api.getEvalArticleTaskCostAlerts(start, end)),
      load(() => api.getEvalSignals(start, end)),
    ]).then((results) => {
      if (controller.signal.aborted) return;
      const value = <T,>(entry: PromiseSettledResult<T>, fallback: T): T => entry.status === "fulfilled" ? (entry.value ?? fallback) : fallback;
      setResult({
        key: requestKey,
        data: {
          productionPairs: value(results[0], []),
          articleTaskCosts: value(results[1], []),
          inputComposition: value(results[2], null),
          backtests: value(results[3], []),
          baselineTransitions: value(results[4], []),
          costAlerts: value(results[5], []),
          signals: value(results[6], []),
        },
        failedTitles: viewTitles.filter((_, index) => results[index].status === "rejected"),
      });
    });

    return () => controller.abort();
  }, [start, end, requestKey]);

  const current = result?.key === requestKey ? result : null;
  return {
    data: current?.data ?? emptyData,
    failedTitles: current?.failedTitles ?? [],
    loading: current === null,
    refresh: () => setRevision((value) => value + 1),
  };
}
