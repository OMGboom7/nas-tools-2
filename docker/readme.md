# NAS Tools 容器部署

从当前分支构建并运行 Go 后端和 React 前端：

```sh
make production-build
NASTOOL_CONFIG_DIR=/path/to/config PUID=1000 PGID=1000 make production-up
```

将上面的目录和数字换成 NAS 上实际使用的配置目录、UID 和 GID。已有媒体库还应在 `docker/compose.react-go.yml` 中添加原下载和媒体卷挂载，保持容器内路径一致。默认 Web 端口为 3000。使用原有证书时，Go 从配置的证书与私钥路径提供 HTTPS。

| 参数 | 默认值 | 用途 |
| --- | --- | --- |
| `PUID`、`PGID` | `911`、`911` | 运行服务的身份。已有卷应使用能读取配置并写入数据库、媒体目录的身份。 |
| `UMASK` | `022` | 创建文件时使用的权限掩码。 |
| `NASTOOL_CONFIG_DIR` | `../config` | 本地构建的 Compose 服务绑定到 `/config` 的宿主机目录，相对路径从 Compose 文件所在目录解析。 |
| `NASTOOL_HOST_PORT`、`NASTOOL_WEB_PORT` | `3000`、`3000` | 宿主机发布端口、容器内的 Web 端口。容器端口应匹配 `app.web_port`。 |

首次登录使用 `admin` 和配置卷中的 `config.yaml.initial-password`。升级和回退请参照[生产部署说明](../docs/migration/react-go.md#生产部署与回退)。

正式发布后，Alpine 镜像使用版本号和 `latest` 标签，Debian 镜像使用带 `-debian` 的版本号和 `debian` 标签。部署当前迁移分支请使用本地构建的镜像。
