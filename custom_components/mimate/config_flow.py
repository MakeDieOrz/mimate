"""Config flow for MiMate local-polling integration."""

from __future__ import annotations

from typing import Any

import aiohttp
import voluptuous as vol

from homeassistant import config_entries
from homeassistant.helpers.aiohttp_client import async_get_clientsession

from .const import (
    CONF_API_TOKEN,
    CONF_BASE_URL,
    CONF_SCAN_INTERVAL,
    DEFAULT_SCAN_INTERVAL,
    DOMAIN,
    MIN_SCAN_INTERVAL,
)


class MiMateConfigFlow(config_entries.ConfigFlow, domain=DOMAIN):
    """Handle a config flow for MiMate."""

    VERSION = 1

    async def async_step_user(
        self, user_input: dict[str, Any] | None = None
    ) -> config_entries.ConfigFlowResult:
        errors: dict[str, str] = {}
        if user_input is not None:
            base_url = user_input[CONF_BASE_URL].rstrip("/")
            token = user_input[CONF_API_TOKEN].strip()
            interval = max(MIN_SCAN_INTERVAL, int(user_input.get(CONF_SCAN_INTERVAL, DEFAULT_SCAN_INTERVAL)))
            session = async_get_clientsession(self.hass)
            try:
                async with session.get(
                    f"{base_url}/api/v1/vehicles",
                    headers={"Authorization": f"Bearer {token}"},
                    timeout=aiohttp.ClientTimeout(total=10),
                ) as resp:
                    if resp.status == 401:
                        errors["base"] = "invalid_auth"
                    elif resp.status >= 400:
                        errors["base"] = "cannot_connect"
                    else:
                        await self.async_set_unique_id(base_url.lower())
                        self._abort_if_unique_id_configured()
                        return self.async_create_entry(
                            title=f"MiMate ({base_url})",
                            data={
                                CONF_BASE_URL: base_url,
                                CONF_API_TOKEN: token,
                                CONF_SCAN_INTERVAL: interval,
                            },
                        )
            except Exception:
                errors["base"] = "cannot_connect"

        schema = vol.Schema(
            {
                vol.Required(CONF_BASE_URL, default="http://192.168.1.10:4000"): str,
                vol.Required(CONF_API_TOKEN): str,
                vol.Optional(CONF_SCAN_INTERVAL, default=DEFAULT_SCAN_INTERVAL): vol.All(
                    vol.Coerce(int), vol.Range(min=MIN_SCAN_INTERVAL, max=3600)
                ),
            }
        )
        return self.async_show_form(step_id="user", data_schema=schema, errors=errors)
