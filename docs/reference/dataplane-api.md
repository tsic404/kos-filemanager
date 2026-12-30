# 数据面 API

`pkg/dataplane` 是产品自己的服务，不是控制面 API 的一部分（`KOSD-NG-10`）。每个 `/files/*` 请求都必须带窗口实例的应用令牌；控制台会话 Cookie 不是本服务的身份，集群凭据也不进入本服务（`KOSD-C-75`、`KOSD-F-9`）。

## 鉴权

- 请求头：唯一一个 `Authorization: Bearer <应用令牌>`。scheme 不区分大小写，后接一个或多个 ASCII 空格，令牌只含 RFC 6750 §2.1 允许的字符与末尾 `=`；缺头、空值、其他 scheme、多值或词法不符直接返回 `401` 与 `unauthenticated`，不调用校验入口（`KOSD-C-131`）。
- 每个受保护请求都经双方 mTLS 的私有 HTTPS 入口向控制面校验该令牌；控制面返回 `401` 时数据面答 `401` 与 `token_invalid`；校验不可达、超时、部署身份被拒或回答无法确认时答 `503` 与 `service_unavailable`，不按令牌无效或旧结果兜底（`KOSD-C-131`）。
- 来源不是 entry origin 的请求（以及省略 origin 的非 GET/HEAD 请求）在校验令牌前返回 `403` 与 `origin_forbidden`，且不带 CORS 头；匹配的预检不校验令牌、不执行动作（`KOSD-C-130`）。
- 授权只按卷的 `spec.owner`：其他账号的卷不出现在列表里，对其单片请求返回 `403`（`FILE-C-1`）。

## 路由

| 路由 | 语义 | 凭据 |
|---|---|---|
| `GET /healthz` | 清单声明的 `backend.health` 地址 | 无 |
| `GET /files/window` | 视图偏好与授权卷列表，逐卷带状态、可浏览性与原因 | 应用令牌 |
| `GET /files/volumes/{namespace}/{name}` | 单卷状态；未绑定与丢失返回 409 与原因 | 应用令牌 |
| `GET /files/volumes/{namespace}/{name}/entries?path=<相对路径>` | 目录浏览：条目字段、上限、总数与截断标注；每次请求重读卷 | 应用令牌 + 卷所有者 |
| `GET /files/volumes/{namespace}/{name}/preview?path=<相对路径>` | 只读预览：文本原文或图片 data URL；不支持的类型返回 415 与原因 | 应用令牌 + 卷所有者 |
| `POST /files/volumes/{namespace}/{name}/transfers` | 打开一次上传会话：`{path, name, size, overwrite}`；目标同名时返回 `state=conflict` 与既有文件的 `size`/`modifiedAt` | 应用令牌 + 卷所有者 |
| `PUT /files/volumes/{namespace}/{name}/transfers/{id}/content` | 追加本次上传的内容；未收全返回 202，收全后原子落到目标名并返回 200；超出声明大小或中断则失败并清掉暂存 | 应用令牌 + 卷所有者 |
| `GET /files/volumes/{namespace}/{name}/transfers/{id}` | 传输进度：`received` 与声明总量 `size`，以及 `state` | 应用令牌 + 卷所有者 |
| `DELETE /files/volumes/{namespace}/{name}/transfers/{id}` | 取消传输并删除暂存字节；目标名保持原样 | 应用令牌 + 卷所有者 |
| `GET /files/volumes/{namespace}/{name}/download?path=<相对路径>` | 下载：按文件的字节数与 `Content-Disposition` 流出；缺失或不可读时给原因，不返回空内容 | 应用令牌 + 卷所有者 |
| `POST /files/volumes/{namespace}/{name}/rename` | 重命名：只改同一目录内的名字；目标名已存在返回 409 与原因 | 应用令牌 + 卷所有者 |
| `POST /files/volumes/{namespace}/{name}/copy` | 复制到授权卷：目标名已存在返回 409；先写暂存再落位，失败不留半份结果 | 应用令牌 + 源与目标卷所有者 |
| `POST /files/volumes/{namespace}/{name}/move` | 移动：同卷即改名，跨卷先落位副本再删除源；源为空不掉时先拒绝（409 `path_not_removable`），源删不净时保留完整副本并报出残留（500 `move_incomplete`） | 应用令牌 + 源与目标卷所有者 |
| `POST /files/volumes/{namespace}/{name}/delete` | 删除：未确认返回 409 与受影响条目及子目录数量且不删除；确认后删除；不可清空的目录返回 409 `path_not_removable` 且不删除；卷根返回 400 | 应用令牌 + 卷所有者 |

变更操作的请求体：`rename` 为 `{path, name}`，`copy` 与 `move` 为 `{path, target: {namespace, name, path}}`（目标卷省略时取源卷），`delete` 为 `{path, confirm}`。拒绝信封与读取相同，`delete` 的未确认应答另带 `confirmation`（`entryCount`、`subdirectoryCount`、`entries`、`truncated`）。

## 传输与变更语义

- 上传只在收全后改名到目标：在区间内写卷根的 `.kos-transfers/` 暂存，取消、中断或超出声明大小都会删除暂存，目标名不出现半份文件（`FILE-C-4`）。
- 同名文件不静默覆盖：打开会话即报告 `conflict`，未带 `overwrite=true` 的会话拒绝内容；确认前与取消后目标内容都不变。收全时再核对一次目标，传输期间他人写入的同名文件同样需要确认（`FILE-C-4`）。
- 浏览与预览不暴露 `.kos-transfers/`：它是在途上传的字节，不作为卷内容出现（`FILE-C-4`）。
- 下载以 `Content-Length` 声明文件总量，窗口据此显示进度；缺失返回 404、不可读返回 403，两者都带可读原因且不带下载头（`FILE-C-4`）。
- 授权只按卷的 `spec.owner`：其他账号的卷不出现在列表里，对其单片请求返回 403；全局 Owner 的转移能力是控制面写入，不扩大数据面授权（`FILE-C-1`）。
- 变更操作只作用于授权卷，源与目标按同一规则判定，目标卷不是本账号的 `Bound` 卷时拒绝（`FILE-C-1`、`FILE-C-5`）。复制与跨卷移动先在目标目录写暂存条目、完成后改名落位；失败时先把暂存树恢复为所有者可写再清除，目标不出现半份结果。暂存树已带只读目录时的失败同样如此，清除本身失败时应答带出目标卷实际残留的暂存条目，不再声称未留下半份结果。
- 移动与删除在动手前检查源树可清空（每个目录可写）；清不空时先拒绝，源与目标都保持原样。预检之后仍失败的，应答如实报出状态：移动保留已完整落位的副本并报出源侧残留（`move_incomplete`），删除报出已删除与剩余（`delete_incomplete`），不再声称「未改变」。
- 已知限制：目标名占用与落位之间不是原子的——落位用 `rename(2)`，并发窗口在这两步之间创建同名条目时会被替换；普通文件可用 `link(2)` 消除这段窗口，目录没有无覆盖的原语，因此这里统一按顺序判定处理（`FILE-C-5`）。
- 每次请求重新读取事实，不建索引：卷恢复为 `Bound` 后，同一窗口的下一次浏览即可操作（`FILE-C-2`）。
- 卷状态取投影：`phase` 来自卷状态，观测时间超过 2 分钟标记 `stale` 且健康为 `Unknown`，不回写存储（`KOSD-C-13`、`KOSD-C-38`）。
- 应用令牌由窗口宿主签发与撤销；`dataplane.AppHost` 是对 `kos-dashboard` 应用宿主的适配。数据面不读取 Cookie，也不接受集群凭据。

## 服务边界

数据面独立部署时使用 `dataplane.WindowVerification` 校验令牌：安装方批准该后端并交付专用 mTLS 身份、服务端信任材料与私有 HTTPS 校验地址，数据面每个受保护请求都向控制面的私有入口发一次校验，控制面按当前令牌状态回答账号与窗口标识；结果不缓存，关窗、退出与卸载在下一次请求即生效（`KOSD-C-131`）。数据面不能挂在控制台 BFF 进程里，因为 BFF 不持有集群凭据（`KOSD-C-12`）。
