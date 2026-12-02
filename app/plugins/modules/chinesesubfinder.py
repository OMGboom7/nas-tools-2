import json
import subprocess

from app.plugins import EventHandler
from app.plugins.modules._base import _IPluginModule
from app.utils.types import EventType
from config import run_go_helper


class ChineseSubFinder(_IPluginModule):
    # 插件名称
    module_name = "ChineseSubFinder"
    # 插件描述
    module_desc = "通知ChineseSubFinder下载字幕。"
    # 插件图标
    module_icon = "chinesesubfinder.png"
    # 主题色
    module_color = "#83BE39"
    # 插件版本
    module_version = "1.0"
    # 插件作者
    module_author = "jxxghp"
    # 作者主页
    author_url = "https://github.com/jxxghp"
    # 插件配置项ID前缀
    module_config_prefix = "chinesesubfinder_"
    # 加载顺序
    module_order = 3
    # 可使用的用户级别
    auth_level = 1

    _settings = None

    def init_config(self, config: dict = None):
        self._settings = config or {}

    def get_state(self):
        return bool(self._settings and self._settings.get("host") and self._settings.get("api_key"))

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
                            'title': '服务器地址',
                            'required': "required",
                            'tooltip': '配置IP地址和端口，如为https则需要增加https://前缀',
                            'type': 'text',
                            'content': [
                                {
                                    'id': 'host',
                                    'placeholder': 'http://127.0.0.1:19035'
                                }
                            ]

                        },
                        {
                            'title': 'Api Key',
                            'required': "required",
                            'tooltip': '在ChineseSubFinder->配置中心->实验室->API Key处生成',
                            'type': 'text',
                            'content': [
                                {
                                    'id': 'api_key',
                                    'placeholder': ''
                                }
                            ]
                        }
                    ]
                ]
            },
            {
                'type': 'details',
                'summary': '路径映射',
                'tooltip': '当NAStool与ChineseSubFinder媒体库路程不一致时，需要映射转换，最多可设置三组,留空时不启用',
                'content': [
                    # 同一行
                    [
                        {
                            'title': '路径1',
                            'type': 'text',
                            'content': [
                                {
                                    'id': 'local_path',
                                    'placeholder': '本地路径'
                                },
                                {
                                    'id': 'remote_path',
                                    'placeholder': '远程路径'
                                }
                            ]
                        },
                        {
                            'title': '路径2',
                            'type': 'text',
                            'content': [
                                {
                                    'id': 'local_path2',
                                    'placeholder': '本地路径'
                                },
                                {
                                    'id': 'remote_path2',
                                    'placeholder': '远程路径'
                                }
                            ]
                        },
                        {
                            'title': '路径3',
                            'type': 'text',
                            'content': [
                                {
                                    'id': 'local_path3',
                                    'placeholder': '本地路径'
                                },
                                {
                                    'id': 'remote_path3',
                                    'placeholder': '远程路径'
                                }
                            ]
                        }
                    ],
                ]
            }
        ]

    def stop_service(self):
        pass

    @EventHandler.register(EventType.SubtitleDownload)
    def download(self, event):
        """
        调用ChineseSubFinder下载字幕
        """
        if not self.get_state() or not event.event_data:
            return
        item = event.event_data
        try:
            payload = json.dumps({
                "id": event.event_id, "settings": self._settings,
                "media_type": (item.get("media_info") or {}).get("type"),
                "file": item.get("file"), "extension": item.get("file_ext"),
                "bluray": item.get("bluray", False)
            }, ensure_ascii=False, allow_nan=False).encode("utf-8")
            state = json.loads(run_go_helper("classic-subtitle", payload=payload, timeout=30))
            if state == "sent":
                self.info("ChineseSubFinder 已接收字幕任务")
            elif state not in ("duplicate", "inactive"):
                self.error("ChineseSubFinder 字幕任务未确认")
        except (ValueError, TypeError, OSError, subprocess.SubprocessError):
            self.error("ChineseSubFinder 字幕任务未确认")
