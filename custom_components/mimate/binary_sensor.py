"""Read-only binary sensors for MiMate."""

from __future__ import annotations

from homeassistant.components.binary_sensor import (
    BinarySensorDeviceClass,
    BinarySensorEntity,
)
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant
from homeassistant.helpers.entity_platform import AddEntitiesCallback
from homeassistant.helpers.update_coordinator import CoordinatorEntity

from . import MiMateCoordinator
from .const import DOMAIN


async def async_setup_entry(
    hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddEntitiesCallback
) -> None:
    """Set up MiMate read-only binary sensors."""
    coordinator: MiMateCoordinator = hass.data[DOMAIN][entry.entry_id]
    entities: list[MiMateBinarySensor] = []
    for vid in coordinator.data:
        entities.append(MiMateBinarySensor(coordinator, entry.entry_id, vid, "locked", "Doors Locked", BinarySensorDeviceClass.LOCK, invert=True))
        entities.append(MiMateBinarySensor(coordinator, entry.entry_id, vid, "ac_on", "AC Status", None))
    async_add_entities(entities)


class MiMateBinarySensor(CoordinatorEntity[MiMateCoordinator], BinarySensorEntity):
    """Represents a read-only MiMate binary state."""

    _attr_has_entity_name = True

    def __init__(
        self,
        coordinator: MiMateCoordinator,
        entry_id: str,
        vehicle_id: int,
        field: str,
        name: str,
        device_class: BinarySensorDeviceClass | None,
        invert: bool = False,
    ) -> None:
        super().__init__(coordinator)
        self._vehicle_id = vehicle_id
        self._field = field
        self._invert = invert
        self._attr_name = name
        self._attr_device_class = device_class
        self._attr_unique_id = f"{entry_id}_{vehicle_id}_{field}"
        v = (coordinator.data.get(vehicle_id) or {}).get("vehicle") or {}
        self._attr_device_info = {
            "identifiers": {(DOMAIN, f"{entry_id}_{vehicle_id}")},
            "name": v.get("display_name") or f"MiMate {vehicle_id}",
            "manufacturer": "Xiaomi",
            "model": v.get("model") or "Xiaomi EV",
        }

    @property
    def is_on(self) -> bool | None:
        val = ((self.coordinator.data.get(self._vehicle_id) or {}).get("status") or {}).get(self._field)
        if val is None:
            return None
        return not bool(val) if self._invert else bool(val)
