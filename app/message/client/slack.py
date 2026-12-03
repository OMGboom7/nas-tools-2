import json
import re
import subprocess

import requests

import log
from app.message.client._base import _IMessageClient
from app.utils import ExceptionUtils
from config import Config, run_go_helper


class Slack(_IMessageClient):
    schema = "slack"

    def __init__(self, config):
        self._client_config = config or {}
        self._service = None
        if self._client_config.get("interactive"):
            self._start_receiver()

    def _start_receiver(self):
        from slack_bolt import App
        from slack_bolt.adapter.socket_mode import SocketModeHandler

        config = Config()
        port = config.get_config("app").get("web_port")
        api_key = config.get_config("security").get("api_key")
        self._ds_url = f"http://127.0.0.1:{port}/slack?apikey={api_key}"
        try:
            slack_app = App(token=self._client_config.get("bot_token"))

            # 注册消息响应
            @slack_app.event("message")
            def slack_message(message):
                local_res = requests.post(self._ds_url, json=message, timeout=10)
                log.debug("【Slack】message: %s processed, response is: %s" % (message, local_res.text))

            @slack_app.action(re.compile(r"actionId-\d+"))
            def slack_action(ack, body):
                ack()
                local_res = requests.post(self._ds_url, json=body, timeout=60)
                log.debug("【Slack】message: %s processed, response is: %s" % (body, local_res.text))

            @slack_app.event("app_mention")
            def slack_mention(body):
                event = body.get("event", {})
                self._send("mention", user=event.get("user"), channel=event.get("channel"),
                           thread=event.get("thread_ts"))
                local_res = requests.post(self._ds_url, json=body, timeout=10)
                log.debug("【Slack】message: %s processed, response is: %s" % (body, local_res.text))

            @slack_app.shortcut(re.compile(r"/*"))
            def slack_shortcut(ack, body):
                ack()
                local_res = requests.post(self._ds_url, json=body, timeout=10)
                log.debug("【Slack】message: %s processed, response is: %s" % (body, local_res.text))

            self._service = SocketModeHandler(slack_app, self._client_config.get("app_token"))
            self._service.connect()
            log.info("Slack消息接收服务启动")
        except Exception as err:
            ExceptionUtils.exception_traceback(err)
            log.error("Slack消息接收服务启动失败")

    @classmethod
    def match(cls, ctype):
        return ctype == cls.schema

    def stop_service(self):
        if self._service:
            try:
                self._service.close()
            except Exception as err:
                print(str(err))
            log.info("Slack消息接收服务已停止")

    def _send(self, kind, **message):
        try:
            message["config"] = {key: self._client_config.get(key) for key in ("bot_token", "channel")}
            payload = json.dumps(message, ensure_ascii=False).encode()
            run_go_helper("send-slack", kind, payload=payload, timeout=None)
            return True, ""
        except (OSError, TypeError, ValueError, subprocess.SubprocessError):
            return False, "Slack 发送失败或未收到确认"

    def send_msg(self, title, text="", image="", url="", user_id=""):
        return self._send("single", title=title, text=text, image=image, url=url, user=user_id)

    def send_list_msg(self, medias, user_id="", **kwargs):
        if not medias:
            return False, "媒体列表为空"
        try:
            items = [{"title": m.get_title_string(), "url": m.get_detail_url(), "type": m.get_type_string(),
                      "stars": m.get_star_string(), "overview": m.get_overview_string(50),
                      "poster": m.get_poster_image()} for m in medias]
        except Exception:
            return False, "媒体列表读取失败"
        return self._send("list", medias=items, user=user_id)
