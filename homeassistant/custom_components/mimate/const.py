"""Constants for the MiMate Home Assistant local-polling integration."""

DOMAIN = "mimate"
CONF_BASE_URL = "base_url"
CONF_API_TOKEN = "api_token"
CONF_SCAN_INTERVAL = "scan_interval"

DEFAULT_SCAN_INTERVAL = 60
MIN_SCAN_INTERVAL = 30
PLATFORMS = ["sensor", "binary_sensor", "device_tracker"]
