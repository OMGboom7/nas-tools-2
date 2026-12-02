from app.plugins import EventHandler
from app.plugins.modules._base import _IPluginModule


class OpenSubtitles(_IPluginModule):
    # 插件名称
    module_name = "OpenSubtitles"
    # 插件描述
    module_desc = "从opensubtitles.org下载中文字幕。"
    # 插件图标
    module_icon = "opensubtitles.png"
    # 主题色
    module_color = "bg-black"
    # 插件版本
    module_version = "1.0"
    # 插件作者
    module_author = "jxxghp"
    # 作者主页
    author_url = "https://github.com/jxxghp"
    # 插件配置项ID前缀
    module_config_prefix = "opensubtitles_"
    # 加载顺序
    module_order = 2
    # 可使用的用户级别
    auth_level = 1

    _enable = False

    def init_config(self, config: dict = None):
        self._enable = bool((config or {}).get("enable"))
        EventHandler.configure_organizer("OpenSubtitles", (config or {}) if self.get_state() else None)

    def get_state(self):
        return self._enable

    @staticmethod
    def get_fields():
        return [
            # 同一板块
            {
                'type': 'div',
                'content': [
                    # 同一行
                    [
                        {
                            'title': '开启opensubtitles.org字幕下载',
                            'required': "",
                            'tooltip': '需要确保网络能正常连通www.opensubtitles.org',
                            'type': 'switch',
                            'id': 'enable',
                        }
                    ]
                ]
            }
        ]

    def stop_service(self):
        EventHandler.configure_organizer("OpenSubtitles", None)
