import json
import subprocess

from config import run_go_helper
from app.plugins import EventHandler
from app.plugins.modules._base import _IPluginModule
from app.utils.types import EventType
from app.plugins.event_manager import ORGANIZER_EVENTS


class Webhook(_IPluginModule):
    # 插件名称
    module_name = "Webhook"
    # 插件描述
    module_desc = "事件发生时向第三方地址发送请求。"
    # 插件图标
    module_icon = "webhook.png"
    # 主题色
    module_color = "#C73A63"
    # 插件版本
    module_version = "1.0"
    # 插件作者
    module_author = "jxxghp"
    # 作者主页
    author_url = "https://github.com/jxxghp"
    # 插件配置项ID前缀
    module_config_prefix = "webhook_"
    # 加载顺序
    module_order = 4
    # 可使用的用户级别
    user_level = 2

    # 私有属性
    _webhook_url = None
    _method = None

    def init_config(self, config: dict = None):
        config = config or {}
        self._webhook_url = config.get("webhook_url")
        self._method = config.get("method")
        EventHandler.configure_organizer("Webhook", config if self._webhook_url else None)

    def get_state(self):
        return self._webhook_url and self._method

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
                            'title': '请求方式',
                            'required': "required",
                            'tooltip': 'GET方式通过URL传递数据，POST方式通过JSON报文传递数据',
                            'type': 'select',
                            'content': [
                                {
                                    'id': 'method',
                                    'default': 'post',
                                    'options': {
                                        "get": "GET",
                                        "post": "POST"
                                    },
                                }
                            ]

                        },
                        {
                            'title': 'Webhook地址',
                            'required': "required",
                            'type': 'text',
                            'content': [
                                {
                                    'id': 'webhook_url',
                                    'placeholder': 'http://127.0.0.1/webhook'
                                }
                            ]
                        }
                    ]
                ]
            }
        ]

    def stop_service(self):
        EventHandler.configure_organizer("Webhook", None)

    @EventHandler.register([event for event in EventType if event not in ORGANIZER_EVENTS])
    def send(self, event):
        """
        向第三方Webhook发送请求
        """
        if not self._webhook_url:
            return
        try:
            payload = json.dumps({
                "id": event.event_id, "type": event.event_type, "data": event.event_data,
                "webhook_url": self._webhook_url, "method": self._method
            }, ensure_ascii=False, allow_nan=False).encode("utf-8")
            state = json.loads(run_go_helper("classic-webhook", payload=payload, timeout=30))
            if state == "sent":
                self.info("Webhook 已发送")
            elif state != "inactive":
                self.error("Webhook 投递未确认")
        except (OSError, subprocess.SubprocessError, TypeError, ValueError):
            self.error("Webhook 投递未确认")
