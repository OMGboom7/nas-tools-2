import json
import os
import subprocess

from app.plugins import EventHandler
from app.plugins.modules._base import _IPluginModule
from app.utils.types import EventType
from config import run_go_helper


class CustomHosts(_IPluginModule):
    # 插件名称
    module_name = "自定义Hosts"
    # 插件描述
    module_desc = "修改系统hosts文件，加速网络访问。"
    # 插件图标
    module_icon = "hosts.png"
    # 主题色
    module_color = "#02C4E0"
    # 插件版本
    module_version = "1.0"
    # 插件作者
    module_author = "thsrite"
    # 作者主页
    author_url = "https://github.com/thsrite"
    # 插件配置项ID前缀
    module_config_prefix = "customhosts_"
    # 加载顺序
    module_order = 11
    # 可使用的用户级别
    auth_level = 1

    _active = False

    @staticmethod
    def get_fields():
        return json.loads(run_go_helper("custom-hosts", "fields"))

    def init_config(self, config=None):
        self._active = False
        if not config or not config.get("enable"):
            return
        path = r"c:\windows\system32\drivers\etc\hosts" if os.name == "nt" else "/etc/hosts"
        try:
            result = json.loads(run_go_helper("custom-hosts", "apply", path,
                                              payload=json.dumps(config.get("hosts"), ensure_ascii=False).encode()))
        except (OSError, ValueError, subprocess.SubprocessError):
            self.update_config({**config, "enable": False})
            self.error("无法更新 Hosts 文件，请检查配置和文件权限")
            raise
        self.update_config({**config, "err_hosts": result["invalid"], "enable": result["applied"]})
        self._active = result["applied"]
        if not self._active:
            self.error("Hosts 配置没有有效映射")

    @EventHandler.register(EventType.PluginReload)
    def reload(self, event):
        if event.event_data.get("plugin_id") == self.__class__.__name__:
            self.init_config(self.get_config())

    def get_state(self):
        return self._active

    def stop_service(self):
        self._active = False
