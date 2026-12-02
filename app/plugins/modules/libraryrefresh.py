from app.plugins import EventHandler
from app.plugins.modules._base import _IPluginModule


class LibraryRefresh(_IPluginModule):
    # 插件名称
    module_name = "刷新媒体库"
    # 插件描述
    module_desc = "入库完成后刷新媒体库服务器海报墙。"
    # 插件图标
    module_icon = "refresh.png"
    # 主题色
    module_color = "#32BEA6"
    # 插件版本
    module_version = "1.0"
    # 插件作者
    module_author = "jxxghp"
    # 作者主页
    author_url = "https://github.com/jxxghp"
    # 插件配置项ID前缀
    module_config_prefix = "libraryrefresh_"
    # 加载顺序
    module_order = 1
    # 可使用的用户级别
    auth_level = 2

    _settings = None

    def init_config(self, config: dict = None):
        self._settings = config or {}
        EventHandler.configure_organizer("LibraryRefresh", (config or {}) if self.get_state() else None)

    def get_state(self):
        return bool(self._settings and self._settings.get("enable"))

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
                            'title': '开启媒体库刷新',
                            'required': "",
                            'tooltip': 'Emby 按剧集或分类定位，已有电影跳过。Jellyfin 刷新整库。Plex 优先扫描匹配的分区目录。',
                            'type': 'switch',
                            'id': 'enable',
                        }
                    ],
                    [
                        {
                            'title': '延迟刷新时间',
                            'required': "",
                            'tooltip': '延迟刷新时间，单位秒，0或留空则不延迟',
                            'type': 'text',
                            'content': [
                                {
                                    'id': 'delay',
                                    'placeholder': '0',
                                }
                            ]
                        }
                    ]
                ]
            }
        ]

    def stop_service(self):
        EventHandler.configure_organizer("LibraryRefresh", None)
