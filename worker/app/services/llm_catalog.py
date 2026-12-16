import json
import os
from functools import lru_cache
from datetime import datetime, timezone
from pathlib import Path

OPENROUTER_ALIAS_PREFIX = "openrouter::"
POE_ALIAS_PREFIX = "poe::"
SILICONFLOW_ALIAS_PREFIX = "siliconflow::"
TOGETHER_ALIAS_PREFIX = "together::"
FEATHERLESS_ALIAS_PREFIX = "featherless::"
DEEPINFRA_ALIAS_PREFIX = "deepinfra::"
CEREBRAS_ALIAS_PREFIX = "cerebras::"
MINIMAX_ALIAS_PREFIX = "minimax::"
MINIMAX_SLASH_PREFIX = "minimax/"

_WORKER_PROVIDER_OVERRIDES = {
    "cerebras": {
        "id": "cerebras",
        "api_key_header": "x-cerebras-api-key",
    },
}


def resolve_model_id(model: str | None) -> str:
    m = str(model or "").strip()
    if m.startswith(OPENROUTER_ALIAS_PREFIX):
        return m[len(OPENROUTER_ALIAS_PREFIX) :]
    if m.startswith(POE_ALIAS_PREFIX):
        return m[len(POE_ALIAS_PREFIX) :]
    if m.startswith(SILICONFLOW_ALIAS_PREFIX):
        return m[len(SILICONFLOW_ALIAS_PREFIX) :]
    if m.startswith(TOGETHER_ALIAS_PREFIX):
        return m[len(TOGETHER_ALIAS_PREFIX) :]
    if m.startswith(FEATHERLESS_ALIAS_PREFIX):
        return m[len(FEATHERLESS_ALIAS_PREFIX) :]
    if m.startswith(DEEPINFRA_ALIAS_PREFIX):
        return m[len(DEEPINFRA_ALIAS_PREFIX) :]
    if m.startswith(CEREBRAS_ALIAS_PREFIX):
        return m[len(CEREBRAS_ALIAS_PREFIX) :]
    if m.startswith(MINIMAX_ALIAS_PREFIX):
        return m[len(MINIMAX_ALIAS_PREFIX) :]
    if m.startswith(MINIMAX_SLASH_PREFIX):
        return m[len(MINIMAX_SLASH_PREFIX) :]
    return m


def _catalog_path() -> Path:
    env_path = str(os.getenv("LLM_CATALOG_PATH") or "").strip()
    if env_path:
        return Path(env_path)
    here = Path(__file__).resolve()
    candidates = [
        Path("/app/shared/llm_catalog.json"),
        Path("/shared/llm_catalog.json"),
        Path.cwd() / "shared" / "llm_catalog.json",
        here.parents[3] / "shared" / "llm_catalog.json",
    ]
    for path in candidates:
        if path.exists():
            return path
    candidate_list = ", ".join(str(path) for path in candidates)
    raise FileNotFoundError(f"llm_catalog.json not found; tried: {candidate_list}")


@lru_cache(maxsize=1)
def load_llm_catalog() -> dict:
    path = _catalog_path()
    with path.open("r", encoding="utf-8") as f:
        return json.load(f)


def provider_for_model(model: str | None) -> str:
    m = str(model or "").strip()
    if not m:
        return ""
    if m.startswith(OPENROUTER_ALIAS_PREFIX):
        return "openrouter"
    if m.startswith(POE_ALIAS_PREFIX):
        return "poe"
    if m.startswith(SILICONFLOW_ALIAS_PREFIX):
        return "siliconflow"
    if m.startswith(TOGETHER_ALIAS_PREFIX):
        return "together"
    if m.startswith(FEATHERLESS_ALIAS_PREFIX):
        return "featherless"
    if m.startswith(DEEPINFRA_ALIAS_PREFIX):
        return "deepinfra"
    if m.startswith(CEREBRAS_ALIAS_PREFIX):
        return "cerebras"
    if m.startswith(MINIMAX_ALIAS_PREFIX) or m.startswith(MINIMAX_SLASH_PREFIX):
        return "minimax"
    if m == "gpt-oss-120b":
        return "cerebras"
    catalog = load_llm_catalog()
    for group in ("chat_models", "embedding_models"):
        for item in catalog.get(group, []):
            if str(item.get("id") or "").strip() == m:
                return str(item.get("provider") or "").strip()
    lower = m.lower()
    for provider in catalog.get("providers", []):
        alias_prefix = str(provider.get("alias_prefix") or "").strip()
        if alias_prefix and m.startswith(alias_prefix):
            return str(provider.get("id") or "").strip()
        for exact in provider.get("match_exact", []):
            if lower == str(exact or "").strip().lower():
                return str(provider.get("id") or "").strip()
        for prefix in provider.get("match_prefixes", []):
            p = str(prefix or "").strip().lower()
            if p and lower.startswith(p):
                return str(provider.get("id") or "").strip()
    return ""


def provider_config(provider_id: str | None) -> dict | None:
    pid = str(provider_id or "").strip()
    if not pid:
        return None
    if pid in _WORKER_PROVIDER_OVERRIDES:
        return dict(_WORKER_PROVIDER_OVERRIDES[pid])
    catalog = load_llm_catalog()
    for provider in catalog.get("providers", []):
        if str(provider.get("id") or "").strip() == pid:
            return dict(provider)
    return None


def provider_requires_anthropic_args(provider_id: str | None) -> bool:
    cfg = provider_config(provider_id) or {}
    return bool(cfg.get("requires_anthropic_args"))


def resolve_pricing_at(pricing: dict, at: datetime) -> dict:
    resolved = dict(pricing)
    effective = None
    for change in pricing.get("scheduled", []):
        starts = datetime.fromisoformat(change["effective_at"].replace("Z", "+00:00"))
        if starts <= at and (effective is None or starts > effective):
            resolved = {**pricing, **change["pricing"]}
            effective = starts
    return resolved


def model_pricing(model: str | None, *, at: datetime | None = None) -> dict | None:
    m = str(model or "").strip()
    if not m:
        return None
    resolved = resolve_model_id(m)
    catalog = load_llm_catalog()
    for group in ("chat_models", "embedding_models"):
        for item in catalog.get(group, []):
            if str(item.get("id") or "").strip() == m:
                pricing = item.get("pricing")
                return resolve_pricing_at(pricing, at or datetime.now(timezone.utc)) if isinstance(pricing, dict) else None
            if resolved != m and str(item.get("id") or "").strip() == resolved:
                pricing = item.get("pricing")
                return resolve_pricing_at(pricing, at or datetime.now(timezone.utc)) if isinstance(pricing, dict) else None
    return None


def model_capabilities(model: str | None) -> dict | None:
    m = str(model or "").strip()
    if not m:
        return None
    resolved = resolve_model_id(m)
    catalog = load_llm_catalog()
    for group in ("chat_models", "embedding_models"):
        for item in catalog.get(group, []):
            if str(item.get("id") or "").strip() == m:
                capabilities = item.get("capabilities")
                return dict(capabilities) if isinstance(capabilities, dict) else None
            if resolved != m and str(item.get("id") or "").strip() == resolved:
                capabilities = item.get("capabilities")
                return dict(capabilities) if isinstance(capabilities, dict) else None
    return None


def model_supports(model: str | None, capability: str) -> bool:
    capabilities = model_capabilities(model) or {}
    return bool(capabilities.get(capability))


def provider_api_key_header(provider_id: str | None) -> str:
    provider = provider_config(provider_id) or {}
    return str(provider.get("api_key_header") or "").strip()


def get_llm_providers() -> list[str]:
    """LLM provider IDs sourced exclusively from catalog (for dispatch eligibility and key lists)."""
    catalog = load_llm_catalog()
    return [str(p.get("id") or "").strip() for p in catalog.get("providers", []) if p.get("id")]


def provider_service_module(provider_id: str | None) -> str:
    """Return service module name from catalog or default {id}_service. Supports declarative dispatch registration."""
    provider = provider_config(provider_id) or {}
    if mod := provider.get("service_module"):
        return str(mod)
    pid = str(provider_id or "").strip()
    if pid:
        return f"{pid}_service"
    return ""


def provider_settings_field_base(provider_id: str | None) -> str:
    """Base name for Has{Base}APIKey / Get{Base}APIKeyEncrypted from catalog settings_field_base.
    Replaces duplicate override maps so new providers only need catalog data."""
    provider = provider_config(provider_id) or {}
    if base := provider.get("settings_field_base"):
        return str(base)
    return ""
