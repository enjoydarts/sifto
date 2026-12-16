export function evalLabFieldLabel(column: string, t: (key: string) => string) {
  const translated = t(`evalLab.field.${column}`);
  return translated === `evalLab.field.${column}` ? column.replaceAll("_", " ") : translated;
}

export function evalLabValueLabel(value: string | null | undefined, t: (key: string) => string) {
  if (value == null) return "—";
  const translated = t(`evalLab.value.${value}`);
  return translated === `evalLab.value.${value}` ? value : translated;
}

export function evalLabMetricLabel(metric: string, t: (key: string) => string) {
  const key = `evalLab.metric.${metric}`;
  const translated = t(key);
  return translated === key ? evalLabFieldLabel(metric, t) : translated;
}
