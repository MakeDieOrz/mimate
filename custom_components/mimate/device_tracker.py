"""Read-only GPS device_tracker for MiMate."""

from __future__ import annotations

from homeassistant.components.device_tracker import SourceType, TrackerEntity
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant
from homeassistant.helpers.entity_platform import AddEntitiesCallback
from homeassistant.helpers.update_coordinator import CoordinatorEntity

from . import MiMateCoordinator
from .const import DOMAIN


async def async_setup_entry(
    hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddEntitiesCallback
) -> None:
    """Set up MiMate read-only device trackers."""
    coordinator: MiMateCoordinator = hass.data[DOMAIN][entry.entry_id]
    async_add_entities([MiMateTracker(coordinator, entry.entry_id, vid) for vid in coordinator.data])


class MiMateTracker(CoordinatorEntity[MiMateCoordinator], TrackerEntity):
    """Tracks the vehicle's latest cached WGS-84 GPS position."""

    _attr_has_entity_name = True
    _attr_name = "Location"

    def __init__(self, coordinator: MiMateCoordinator, entry_id: str, vehicle_id: int) -> None:
        super().__init__(coordinator)
        self._vehicle_id = vehicle_id
        self._attr_unique_id = f"{entry_id}_{vehicle_id}_location"
        v = (coordinator.data.get(vehicle_id) or {}).get("vehicle") or {}
        self._attr_device_info = {
            "identifiers": {(DOMAIN, f"{entry_id}_{vehicle_id}")},
            "name": v.get("display_name") or f"MiMate {vehicle_id}",
            "manufacturer": "Xiaomi",
            "model": v.get("model") or "Xiaomi EV",
        }

    @property
    def source_type(self) -> SourceType:
        return SourceType.GPS

    @property
    def latitude(self) -> float | None:
        return ((self.coordinator.data.get(self._vehicle_id) or {}).get("status") or {}).get("wgs84_lat")

    @property
    def longitude(self) -> float | None:
        return ((self.coordinator.data.get(self._vehicle_id) or {}).get("status") or {}).get("wgs84_lon")
