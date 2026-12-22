"""Read-only sensor entities for MiMate."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

from homeassistant.components.sensor import SensorDeviceClass, SensorEntity, SensorEntityDescription
from homeassistant.config_entries import ConfigEntry
from homeassistant.const import PERCENTAGE, UnitOfLength, UnitOfPressure, UnitOfTemperature
from homeassistant.core import HomeAssistant
from homeassistant.helpers.entity_platform import AddEntitiesCallback
from homeassistant.helpers.update_coordinator import CoordinatorEntity

from . import MiMateCoordinator
from .const import DOMAIN


def _next_reminder_days(data: dict[str, Any]) -> int | None:
    reminders = (data.get("care") or {}).get("reminders") or []
    vals = [
        int(r["days_remaining"])
        for r in reminders
        if r.get("days_remaining") is not None and int(r["days_remaining"]) >= 0
    ]
    return min(vals) if vals else None


@dataclass(frozen=True, kw_only=True)
class MiMateSensorDescription(SensorEntityDescription):
    """Describes a MiMate sensor derived from cached local API payloads."""

    value_fn: Callable[[dict[str, Any]], Any]


SENSORS: tuple[MiMateSensorDescription, ...] = (
    MiMateSensorDescription(
        key="battery_level",
        name="Battery Level",
        device_class=SensorDeviceClass.BATTERY,
        native_unit_of_measurement=PERCENTAGE,
        value_fn=lambda d: (d.get("status") or {}).get("soc_percent"),
    ),
    MiMateSensorDescription(
        key="range_km",
        name="Range",
        device_class=SensorDeviceClass.DISTANCE,
        native_unit_of_measurement=UnitOfLength.KILOMETERS,
        value_fn=lambda d: (d.get("status") or {}).get("range_km"),
    ),
    MiMateSensorDescription(
        key="odometer_km",
        name="Odometer",
        device_class=SensorDeviceClass.DISTANCE,
        native_unit_of_measurement=UnitOfLength.KILOMETERS,
        value_fn=lambda d: (d.get("status") or {}).get("odometer_km"),
    ),
    MiMateSensorDescription(
        key="inside_temp",
        name="Inside Temperature",
        device_class=SensorDeviceClass.TEMPERATURE,
        native_unit_of_measurement=UnitOfTemperature.CELSIUS,
        value_fn=lambda d: (d.get("status") or {}).get("inside_temp_c"),
    ),
    MiMateSensorDescription(
        key="tire_fl_bar",
        name="Tire Pressure FL",
        device_class=SensorDeviceClass.PRESSURE,
        native_unit_of_measurement=UnitOfPressure.BAR,
        value_fn=lambda d: (d.get("status") or {}).get("tire_fl_bar"),
    ),
    MiMateSensorDescription(
        key="tire_fr_bar",
        name="Tire Pressure FR",
        device_class=SensorDeviceClass.PRESSURE,
        native_unit_of_measurement=UnitOfPressure.BAR,
        value_fn=lambda d: (d.get("status") or {}).get("tire_fr_bar"),
    ),
    MiMateSensorDescription(
        key="tire_rl_bar",
        name="Tire Pressure RL",
        device_class=SensorDeviceClass.PRESSURE,
        native_unit_of_measurement=UnitOfPressure.BAR,
        value_fn=lambda d: (d.get("status") or {}).get("tire_rl_bar"),
    ),
    MiMateSensorDescription(
        key="tire_rr_bar",
        name="Tire Pressure RR",
        device_class=SensorDeviceClass.PRESSURE,
        native_unit_of_measurement=UnitOfPressure.BAR,
        value_fn=lambda d: (d.get("status") or {}).get("tire_rr_bar"),
    ),
    MiMateSensorDescription(
        key="parking_spot",
        name="Parking Spot",
        icon="mdi:parking",
        value_fn=lambda d: (d.get("status") or {}).get("parking_spot"),
    ),
    MiMateSensorDescription(
        key="collector_state",
        name="Collector State",
        icon="mdi:state-machine",
        value_fn=lambda d: (d.get("vehicle") or {}).get("collector_state"),
    ),
    MiMateSensorDescription(
        key="traffic_surplus",
        name="Vehicle Network Remaining",
        icon="mdi:signal-cellular-3",
        value_fn=lambda d: ((d.get("care") or {}).get("latest_metric") or {}).get("traffic_surplus"),
    ),
    MiMateSensorDescription(
        key="sentry_events_today",
        name="Sentry Events Today",
        icon="mdi:shield-alert",
        value_fn=lambda d: ((d.get("care") or {}).get("latest_metric") or {}).get("sentry_day_count"),
    ),
    MiMateSensorDescription(
        key="next_reminder_days",
        name="Next Service Reminder",
        icon="mdi:calendar-clock",
        native_unit_of_measurement="d",
        value_fn=_next_reminder_days,
    ),
    MiMateSensorDescription(
        key="ad_today_km",
        name="Latest Daily AD Mileage",
        device_class=SensorDeviceClass.DISTANCE,
        native_unit_of_measurement=UnitOfLength.KILOMETERS,
        value_fn=lambda d: (d.get("daily_ad") or {}).get("ad_mileage_km"),
    ),
)


async def async_setup_entry(
    hass: HomeAssistant, entry: ConfigEntry, async_add_entities: AddEntitiesCallback
) -> None:
    """Set up MiMate read-only sensors."""
    coordinator: MiMateCoordinator = hass.data[DOMAIN][entry.entry_id]
    entities: list[MiMateSensor] = []
    for vid in coordinator.data:
        for desc in SENSORS:
            entities.append(MiMateSensor(coordinator, entry.entry_id, vid, desc))
    async_add_entities(entities)


class MiMateSensor(CoordinatorEntity[MiMateCoordinator], SensorEntity):
    """Represents a single read-only MiMate sensor."""

    entity_description: MiMateSensorDescription
    _attr_has_entity_name = True

    def __init__(
        self,
        coordinator: MiMateCoordinator,
        entry_id: str,
        vehicle_id: int,
        description: MiMateSensorDescription,
    ) -> None:
        super().__init__(coordinator)
        self._vehicle_id = vehicle_id
        self.entity_description = description
        v = (coordinator.data.get(vehicle_id) or {}).get("vehicle") or {}
        self._attr_unique_id = f"{entry_id}_{vehicle_id}_{description.key}"
        self._attr_device_info = {
            "identifiers": {(DOMAIN, f"{entry_id}_{vehicle_id}")},
            "name": v.get("display_name") or f"MiMate {vehicle_id}",
            "manufacturer": "Xiaomi",
            "model": v.get("model") or "Xiaomi EV",
        }

    @property
    def native_value(self) -> Any:
        return self.entity_description.value_fn(self.coordinator.data.get(self._vehicle_id) or {})
