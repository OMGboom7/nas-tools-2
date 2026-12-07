import json
import subprocess

from config import run_go_helper
from app.utils.commons import singleton
from app.utils.types import SystemConfigKey


@singleton
class SystemConfig:
    @staticmethod
    def _request(action, fields):
        payload = json.dumps(fields, ensure_ascii=False, allow_nan=False).encode()
        return json.loads(run_go_helper("system-setting", action, payload=payload))

    @staticmethod
    def read_plugin_config(plugin_id):
        return json.loads(run_go_helper("plugin-config", "read", plugin_id))

    @staticmethod
    def save_plugin_config(plugin_id, value, revision=None):
        data = {"value": value}
        if revision is not None:
            data["revision"] = revision
        run_go_helper("plugin-config", "save", plugin_id,
                      payload=json.dumps(data, allow_nan=False).encode())

    def save_web_setting(self, fields):
        try:
            return self._request("save", fields)
        except (ValueError, OSError, subprocess.SubprocessError):
            return {"code": 1, "msg": "系统配置保存失败"}

    def web_customization(self, action, fields=None):
        return self._request("web-" + action, fields or {})

    def set(self, key, value):
        if isinstance(key, SystemConfigKey):
            key = key.value
        if key.startswith("plugin.") and isinstance(value, dict):
            return self.save_plugin_config(key[7:], value)
        result = self._request("store", {"key": key, "value": value})
        if result["code"] != 0:
            raise ValueError(result["msg"])

    def get(self, key=None):
        if not key:
            values = self._request("list", {})
            values[SystemConfigKey.UserInstalledPlugins.value] = self.get(SystemConfigKey.UserInstalledPlugins)
            return values
        if isinstance(key, SystemConfigKey):
            key = key.value
        if key == SystemConfigKey.UserInstalledPlugins.value:
            return json.loads(run_go_helper("plugin-installation", "list"))
        if key.startswith("plugin."):
            return self.read_plugin_config(key[7:])["value"]
        value = self._request("read", {"key": key})
        if key == SystemConfigKey.SyncLibrary.value and value is None:
            return []
        return value
