import os
import time

import anthropic


def _claude_56_model(model: str) -> str | None:
    candidate = str(model or "").strip().removesuffix("-latest")
    if candidate in ("claude-opus-5-6", "claude-sonnet-5-6"):
        return candidate
    return None


def supports_sampling_parameters(model: str) -> bool:
    # SDK v2 uses API version 2026-10-21, which removed sampling parameters
    # for every model, including older models that previously accepted them.
    return False


def message_text(message) -> str:
    if message is None:
        return ""
    content = getattr(message, "content", None) or []
    parts: list[str] = []
    for block in content:
        if isinstance(block, dict):
            block_type = str(block.get("type") or "").strip()
            text = block.get("text")
        else:
            block_type = str(getattr(block, "type", "") or "").strip()
            text = getattr(block, "text", None)
        if block_type and block_type != "text":
            continue
        if isinstance(text, str) and text.strip():
            parts.append(text.strip())
    return "\n".join(parts).strip()


def _validate_answer_text(message, model: str):
    normalized_model = str(model or "").strip()
    if _claude_56_model(normalized_model) is not None:
        stop_reason = getattr(message, "stop_reason", None)
        if stop_reason != "end_turn":
            raise RuntimeError(
                f"anthropic {normalized_model} returned incomplete response "
                f"(stop_reason={stop_reason})"
            )
        if not message_text(message):
            raise RuntimeError(
                f"anthropic {normalized_model} returned no text "
                f"(stop_reason={stop_reason})"
            )
    if str(model or "").strip() == "claude-haiku-5-5" and not message_text(message):
        raise RuntimeError(f"anthropic Haiku 5.5 returned no text (stop_reason={getattr(message, 'stop_reason', None)})")
    if str(model or "").strip() == "claude-fable-5-2" and not message_text(message):
        raise RuntimeError(f"anthropic Fable 5.2 returned no text (stop_reason={getattr(message, 'stop_reason', None)})")
    if str(model or "").strip() in ("claude-opus-5-5", "claude-sonnet-5-5") and not message_text(message):
        raise RuntimeError(f"anthropic {model} returned no text (stop_reason={getattr(message, 'stop_reason', None)})")
    return message


def _request_options(model: str, max_tokens: int) -> dict:
    """Return model-specific Messages API options shared by sync and async calls."""
    normalized_model = str(model or "").strip()
    options = {"model": model, "max_tokens": max_tokens}
    claude_56 = _claude_56_model(normalized_model)
    if claude_56 is not None:
        # 5.6 always runs adaptive thinking. Keep reasoning modest for Sifto's
        # bounded JSON tasks and reserve room for answer text in the shared cap.
        options["model"] = claude_56
        options["max_tokens"] = min(max_tokens * 2, 128000)
        options["extra_body"] = {
            "thinking": {"type": "adaptive"},
            "output_config": {"effort": "low"},
        }
    elif normalized_model == "claude-sonnet-5-5":
        options["extra_body"] = {"thinking": {"type": "between_tools"}}
    elif normalized_model == "claude-haiku-5-5":
        # Keep small JSON/translation budgets for answer text, using the newer tokenizer.
        options["extra_body"] = {"thinking": {"type": "disabled"}}
        options["max_tokens"] = min((max_tokens * 13 + 9) // 10, 128000)
    return options


def env_timeout_seconds(name: str, default: float) -> float:
    raw = os.getenv(name)
    if raw is None or raw == "":
        return default
    try:
        v = float(raw)
        return v if v > 0 else default
    except Exception:
        return default


def client_for_api_key(
    api_key: str | None,
    *,
    base_url: str | None = None,
    default_headers: dict[str, str] | None = None,
):
    if api_key:
        kwargs = {"api_key": api_key}
        if base_url:
            kwargs["base_url"] = base_url
        if default_headers:
            kwargs["default_headers"] = default_headers
        return anthropic.Anthropic(**kwargs)
    return None


def async_client_for_api_key(
    api_key: str | None,
    *,
    base_url: str | None = None,
    default_headers: dict[str, str] | None = None,
):
    if api_key:
        kwargs = {"api_key": api_key}
        if base_url:
            kwargs["base_url"] = base_url
        if default_headers:
            kwargs["default_headers"] = default_headers
        return anthropic.AsyncAnthropic(**kwargs)
    return None


def message_usage(message) -> dict:
    usage = getattr(message, "usage", None)
    if usage is None:
        return {
            "input_tokens": 0,
            "output_tokens": 0,
            "cache_creation_input_tokens": 0,
            "cache_read_input_tokens": 0,
        }
    return {
        "input_tokens": int(getattr(usage, "input_tokens", 0) or 0),
        "output_tokens": int(getattr(usage, "output_tokens", 0) or 0),
        "cache_creation_input_tokens": int(getattr(usage, "cache_creation_input_tokens", 0) or 0),
        "cache_read_input_tokens": int(getattr(usage, "cache_read_input_tokens", 0) or 0),
    }


def messages_create(
    prompt: str,
    model: str,
    max_tokens: int = 1024,
    api_key: str | None = None,
    timeout_sec: float | None = None,
    system_prompt: str | None = None,
    user_prompt: str | None = None,
    enable_prompt_cache: bool = False,
    temperature: float | None = None,
    top_p: float | None = None,
    base_url: str | None = None,
    default_headers: dict[str, str] | None = None,
):
    client = client_for_api_key(api_key, base_url=base_url, default_headers=default_headers)
    if client is None:
        return None
    req_timeout = timeout_sec if timeout_sec and timeout_sec > 0 else env_timeout_seconds("ANTHROPIC_TIMEOUT_SEC", 300.0)
    kwargs = {**_request_options(model, max_tokens), "timeout": req_timeout}
    if temperature is not None and supports_sampling_parameters(model):
        kwargs["temperature"] = temperature
    if top_p is not None and supports_sampling_parameters(model):
        kwargs["top_p"] = top_p
    if system_prompt is not None:
        system_block: dict = {"type": "text", "text": system_prompt}
        if enable_prompt_cache:
            system_block["cache_control"] = {"type": "ephemeral"}
            kwargs["extra_headers"] = {"anthropic-beta": "prompt-caching-2024-07-31"}
        kwargs["system"] = [system_block]
        kwargs["messages"] = [{"role": "user", "content": user_prompt or prompt}]
    else:
        kwargs["messages"] = [{"role": "user", "content": prompt}]
    return _validate_answer_text(client.messages.create(**kwargs), model)


def is_rate_limit_error(err: Exception) -> bool:
    s = str(err).lower()
    return "429" in s or "rate_limit" in s


def call_with_retries(
    prompt: str,
    model: str,
    max_tokens: int,
    retries: int = 2,
    api_key: str | None = None,
    timeout_sec: float | None = None,
    system_prompt: str | None = None,
    user_prompt: str | None = None,
    enable_prompt_cache: bool = False,
    temperature: float | None = None,
    top_p: float | None = None,
    base_url: str | None = None,
    default_headers: dict[str, str] | None = None,
    provider_label: str = "anthropic",
    logger=None,
):
    last_err = None
    for attempt in range(retries + 1):
        try:
            return messages_create(
                prompt,
                model,
                max_tokens=max_tokens,
                api_key=api_key,
                timeout_sec=timeout_sec,
                system_prompt=system_prompt,
                user_prompt=user_prompt,
                enable_prompt_cache=enable_prompt_cache,
                temperature=temperature,
                top_p=top_p,
                base_url=base_url,
                default_headers=default_headers,
            )
        except Exception as e:
            last_err = e
            if attempt >= retries or not is_rate_limit_error(e):
                raise
            sleep_sec = 1.0 * (2**attempt)
            if logger is not None:
                logger.warning(
                    "%s rate-limited model=%s retry_in=%.1fs attempt=%d/%d",
                    provider_label,
                    model,
                    sleep_sec,
                    attempt + 1,
                    retries + 1,
                )
            time.sleep(sleep_sec)
    if last_err is not None:
        raise last_err
    return None


def call_with_model_fallback(
    prompt: str,
    primary_model: str,
    fallback_model: str | None,
    max_tokens: int = 1024,
    api_key: str | None = None,
    timeout_sec: float | None = None,
    system_prompt: str | None = None,
    user_prompt: str | None = None,
    enable_prompt_cache: bool = False,
    temperature: float | None = None,
    top_p: float | None = None,
    base_url: str | None = None,
    default_headers: dict[str, str] | None = None,
    provider_label: str = "anthropic",
    logger=None,
):
    if client_for_api_key(api_key, base_url=base_url, default_headers=default_headers) is None:
        return None, None, []
    failures = []
    try:
        return (
            call_with_retries(
                prompt,
                primary_model,
                max_tokens=max_tokens,
                api_key=api_key,
                timeout_sec=timeout_sec,
                system_prompt=system_prompt,
                user_prompt=user_prompt,
                enable_prompt_cache=enable_prompt_cache,
                temperature=temperature,
                top_p=top_p,
                base_url=base_url,
                default_headers=default_headers,
                provider_label=provider_label,
                logger=logger,
            ),
            primary_model,
            failures,
        )
    except Exception as e:
        failures.append({"model": primary_model, "reason": str(e)})
        if logger is not None:
            logger.warning("%s call failed model=%s err=%s", provider_label, primary_model, e)
        if fallback_model and fallback_model != primary_model:
            try:
                return (
                    call_with_retries(
                        prompt,
                        fallback_model,
                        max_tokens=max_tokens,
                        api_key=api_key,
                        timeout_sec=timeout_sec,
                        system_prompt=system_prompt,
                        user_prompt=user_prompt,
                        enable_prompt_cache=enable_prompt_cache,
                        temperature=temperature,
                        top_p=top_p,
                        base_url=base_url,
                        default_headers=default_headers,
                        provider_label=provider_label,
                        logger=logger,
                    ),
                    fallback_model,
                    failures,
                )
            except Exception as e2:
                failures.append({"model": fallback_model, "reason": str(e2)})
                if logger is not None:
                    logger.warning("%s fallback failed model=%s err=%s", provider_label, fallback_model, e2)
        return None, None, failures


async def messages_create_async(
    prompt: str,
    model: str,
    max_tokens: int = 1024,
    api_key: str | None = None,
    timeout_sec: float | None = None,
    system_prompt: str | None = None,
    user_prompt: str | None = None,
    enable_prompt_cache: bool = False,
    temperature: float | None = None,
    top_p: float | None = None,
    base_url: str | None = None,
    default_headers: dict[str, str] | None = None,
):
    client = async_client_for_api_key(api_key, base_url=base_url, default_headers=default_headers)
    if client is None:
        return None
    req_timeout = timeout_sec if timeout_sec and timeout_sec > 0 else env_timeout_seconds("ANTHROPIC_TIMEOUT_SEC", 300.0)
    kwargs = {**_request_options(model, max_tokens), "timeout": req_timeout}
    if temperature is not None and supports_sampling_parameters(model):
        kwargs["temperature"] = temperature
    if top_p is not None and supports_sampling_parameters(model):
        kwargs["top_p"] = top_p
    if system_prompt is not None:
        system_block: dict = {"type": "text", "text": system_prompt}
        if enable_prompt_cache:
            system_block["cache_control"] = {"type": "ephemeral"}
            kwargs["extra_headers"] = {"anthropic-beta": "prompt-caching-2024-07-31"}
        kwargs["system"] = [system_block]
        kwargs["messages"] = [{"role": "user", "content": user_prompt or prompt}]
    else:
        kwargs["messages"] = [{"role": "user", "content": prompt}]
    return _validate_answer_text(await client.messages.create(**kwargs), model)


async def call_with_retries_async(
    prompt: str,
    model: str,
    max_tokens: int,
    retries: int = 2,
    api_key: str | None = None,
    timeout_sec: float | None = None,
    system_prompt: str | None = None,
    user_prompt: str | None = None,
    enable_prompt_cache: bool = False,
    temperature: float | None = None,
    top_p: float | None = None,
    base_url: str | None = None,
    default_headers: dict[str, str] | None = None,
    provider_label: str = "anthropic",
    logger=None,
):
    import asyncio
    last_err = None
    for attempt in range(retries + 1):
        try:
            return await messages_create_async(
                prompt,
                model,
                max_tokens=max_tokens,
                api_key=api_key,
                timeout_sec=timeout_sec,
                system_prompt=system_prompt,
                user_prompt=user_prompt,
                enable_prompt_cache=enable_prompt_cache,
                temperature=temperature,
                top_p=top_p,
                base_url=base_url,
                default_headers=default_headers,
            )
        except Exception as e:
            last_err = e
            if attempt >= retries or not is_rate_limit_error(e):
                raise
            sleep_sec = 1.0 * (2**attempt)
            if logger is not None:
                logger.warning(
                    "%s rate-limited model=%s retry_in=%.1fs attempt=%d/%d",
                    provider_label,
                    model,
                    sleep_sec,
                    attempt + 1,
                    retries + 1,
                )
            await asyncio.sleep(sleep_sec)
    if last_err is not None:
        raise last_err
    return None


async def call_with_model_fallback_async(
    prompt: str,
    primary_model: str,
    fallback_model: str | None,
    max_tokens: int = 1024,
    api_key: str | None = None,
    timeout_sec: float | None = None,
    system_prompt: str | None = None,
    user_prompt: str | None = None,
    enable_prompt_cache: bool = False,
    temperature: float | None = None,
    top_p: float | None = None,
    base_url: str | None = None,
    default_headers: dict[str, str] | None = None,
    provider_label: str = "anthropic",
    logger=None,
):
    if async_client_for_api_key(api_key, base_url=base_url, default_headers=default_headers) is None:
        return None, None, []
    failures = []
    try:
        return (
            await call_with_retries_async(
                prompt,
                primary_model,
                max_tokens=max_tokens,
                api_key=api_key,
                timeout_sec=timeout_sec,
                system_prompt=system_prompt,
                user_prompt=user_prompt,
                enable_prompt_cache=enable_prompt_cache,
                temperature=temperature,
                top_p=top_p,
                base_url=base_url,
                default_headers=default_headers,
                provider_label=provider_label,
                logger=logger,
            ),
            primary_model,
            failures,
        )
    except Exception as e:
        failures.append({"model": primary_model, "reason": str(e)})
        if logger is not None:
            logger.warning("%s call failed model=%s err=%s", provider_label, primary_model, e)
        if fallback_model and fallback_model != primary_model:
            try:
                return (
                    await call_with_retries_async(
                        prompt,
                        fallback_model,
                        max_tokens=max_tokens,
                        api_key=api_key,
                        timeout_sec=timeout_sec,
                        system_prompt=system_prompt,
                        user_prompt=user_prompt,
                        enable_prompt_cache=enable_prompt_cache,
                        temperature=temperature,
                        top_p=top_p,
                        base_url=base_url,
                        default_headers=default_headers,
                        provider_label=provider_label,
                        logger=logger,
                    ),
                    fallback_model,
                    failures,
                )
            except Exception as e2:
                failures.append({"model": fallback_model, "reason": str(e2)})
                if logger is not None:
                    logger.warning("%s fallback failed model=%s err=%s", provider_label, fallback_model, e2)
        return None, None, failures
