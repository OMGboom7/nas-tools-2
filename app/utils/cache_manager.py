# -*- coding: utf-8 -*-
import time

from cacheout import Cache


ConfigLoadCache = Cache(maxsize=1, ttl=10, timer=time.time, default=None)

OpenAISessionCache = Cache(maxsize=100, ttl=3600, timer=time.time, default=None)
