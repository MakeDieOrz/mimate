"""MiMate read-only local-polling Home Assistant integration.

Only polls MiMate's local /api/v1/* endpoints with Bearer authentication.
Never calls Xiaomi cloud APIs directly and never wakes the vehicle.
"""

from __future__ import annotations

from datetime import timedelta
import logging
from typing import Any

import aiohttp

from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant
from homeassistant.exceptions import ConfigEntryAuthFailed
from homeassistant.helpers import entity_registry as er
from homeassistant.helpers.aiohttp_client import async_get_clientsession
from homeassistant.helpers.update_coordinator import DataUpdateCoordinator, UpdateFailed

from .const import (
    CONF_API_TOKEN,
    CONF_BASE_URL,
    CONF_SCAN_INTERVAL,
    DEFAULT_SCAN_INTERVAL,
    DOMAIN,
    MIN_SCAN_INTERVAL,
    PLATFORMS,
)

_LOGGER = logging.getLogger(__name__)


async def _fetch_json(
    session: aiohttp.ClientSession, url: str, headers: dict[str, str]
) -> Any:
    async with session.get(url, headers=headers, timeout=aiohttp.ClientTimeout(total=15)) as resp:
        if resp.status == 401:
            raise ConfigEntryAuthFailed("Invalid MiMate API token")
        if resp.status == 404:
            return None
        resp.raise_for_status()
        return await resp.json()


class MiMateCoordinator(DataUpdateCoordinator[dict[int, dict[str, Any]]]):
    """Coordinates read-only polling of cached MiMate vehicle data."""

    def __init__(self, hass: HomeAssistant, entry: ConfigEntry) -> None:
        self.base_url: str = entry.data[CONF_BASE_URL].rstrip("/")
        self.api_token: str = entry.data[CONF_API_TOKEN]
        interval = max(
            MIN_SCAN_INTERVAL,
            int(entry.data.get(CONF_SCAN_INTERVAL, DEFAULT_SCAN_INTERVAL)),
        )
        self._session = async_get_clientsession(hass)
        super().__init__(
            hass,
            _LOGGER,
            name=DOMAIN,
            update_interval=timedelta(seconds=interval),
        )

    async def _async_update_data(self) -> dict[int, dict[str, Any]]:
        headers = {"Authorization": f"Bearer {self.api_token}"}
        try:
            vehicles = await _fetch_json(
                self._session, f"{self.base_url}/api/v1/vehicles", headers
            )
            if not isinstance(vehicles, list):
                return {}
            result: dict[int, dict[str, Any]] = {}
            for v in vehicles:
                vid = int(v["id"])
                status = await _fetch_json(
                    self._session,
                    f"{self.base_url}/api/v1/vehicles/{vid}/status",
                    headers,
                )
                care = await _fetch_json(
                    self._session,
                    f"{self.base_url}/api/v1/care?vehicle_id={vid}",
                    headers,
                )
                daily_ad = await _fetch_json(
                    self._session,
                    f"{self.base_url}/api/v1/daily-ad?vehicle_id={vid}&limit=1",
                    headers,
                )
                result[vid] = {
                    "vehicle": v,
                    "status": status or {},
                    "care": care or {},
                    "daily_ad": daily_ad[0] if isinstance(daily_ad, list) and daily_ad else {},
                }
            return result
        except ConfigEntryAuthFailed:
            raise
        except Exception as err:
            raise UpdateFailed(f"Error communicating with MiMate: {err}") from err


def _async_migrate_legacy_unique_ids(hass: HomeAssistant, entry: ConfigEntry) -> None:
    """Namespace legacy `mimate_api_{vid}_{field}` unique_ids by config entry_id."""
    ent_reg = er.async_get(hass)
    entries = er.async_entries_for_config_entry(ent_reg, entry.entry_id)
    prefix = f"{entry.entry_id}_"
    legacy_prefix = "mimate_api_"
    for reg_entry in entries:
        uid = reg_entry.unique_id
        if uid.startswith(legacy_prefix) and not uid.startswith(prefix):
            new_uid = f"{prefix}{uid[len(legacy_prefix):]}"
            if ent_reg.async_get_entity_id(reg_entry.domain, DOMAIN, new_uid) is None:
                ent_reg.async_update_entity(reg_entry.entity_id, new_unique_id=new_uid)


async def async_setup_entry(hass: HomeAssistant, entry: ConfigEntry) -> bool:
    """Set up MiMate from a config entry."""
    _async_migrate_legacy_unique_ids(hass, entry)
    coordinator = MiMateCoordinator(hass, entry)
    await coordinator.async_config_entry_first_refresh()
    hass.data.setdefault(DOMAIN, {})[entry.entry_id] = coordinator
    await hass.config_entries.async_forward_entry_setups(entry, PLATFORMS)
    return True


async def async_unload_entry(hass: HomeAssistant, entry: ConfigEntry) -> bool:
    """Unload a MiMate config entry."""
    unload_ok = await hass.config_entries.async_unload_platforms(entry, PLATFORMS)
    if unload_ok:
        hass.data[DOMAIN].pop(entry.entry_id, None)
    return unload_ok
