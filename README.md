# kos-filemanager

KOS 系统应用项目：扩展包 — 授权卷内的文件浏览与传输。

- 设计：`tsic/kos-design` 仓的 `kos-filemanager/`（范围、契约、验收、决策记录）
- 设计依据：`tsic/kos-design@96d119f`

## 边界

- 数据面只服务授权卷：卷的授权取所有者（`KOSD-C-60`），偏好不扩大授权（`FILE-C-1`）。
- 数据面只接受窗口实例的应用令牌，不使用控制台会话 Cookie，也不接受集群凭据（`KOSD-C-75`、`KOSD-F-9`）。
- 卷的生命周期、所有者与入口归属由 kosd 承载；本产品不管理卷、不创建 PVC，不提供通用文件读写接口（`KOSD-NG-10`）。
- 装载与卸载走扩展包的同一条通道，没有专用安装路径（`KOSD-C-17`）。

## 模块

| 路径 | 内容 | 契约 |
|---|---|---|
| `pkg/product/` | 产品标识、`App` 清单、扩展声明、UI 资产与经 SDK 的打包 | `FILE-C-1`，引用 `KOSD-C-17`、`KOSD-C-18`、`KOSD-C-73`、`SDK-C-3`、`SDK-C-4` |
| `pkg/product/assets/` | 窗口入口文档、视图模块、样式与图标；随包分发 | `FILE-C-5`、`KOSD-C-73`、`KOSD-C-75`、`DASH-C-27` |
| `pkg/dataplane/` | 自有数据面：应用令牌鉴权、授权卷列表与卷状态、偏好读取、浏览与预览、上传会话与下载、变更操作；独立部署的装配与摘要令牌表 | `FILE-C-1`–`FILE-C-5`，引用 `KOSD-C-13`、`KOSD-C-38`、`KOSD-C-60`、`KOSD-C-75` |
| `cmd/kos-filemanager-pack/` | 构建带摘要的安装包 | `KOSD-C-17`、`SDK-C-4` |
| `cmd/kos-filemanager-dataplane/` | 独立数据面进程：按环境注入装配，缺项拒绝启动 | `KOSD-NG-10`，引用 `KOSD-C-12` |
| `config/dataplane/` | 独立数据面的部署清单：Deployment、Service、ServiceAccount 与只读卷的最小权限 | `KOSD-NG-10`、`FILE-C-1` |
| `tests/unit/` | 单测：数据面的路径、浏览、预览、传输、变更与装配规则，窗口的浏览器侧用例 | `verification/criteria.md` 的对应条目 |
| `tests/integration/<行为>/` | 契约证据，目录按承载的行为命名（`window-scope/`、`volume-phases/`、`browsing/`、`preview/`、`transfers/`、`changes/`、`ownership-transfer/`、`console-window/`、`product-install/`、`product-withdrawal/`、`standalone/`）：需要真实 API server、安装路径、资产服务与真实进程的部分 | `verification/criteria.md` 的对应条目 |

### 窗口

`pkg/product/assets/` 是随包分发的窗口资产：入口文档、视图模块、样式与清单声明的图标。窗口被窗口宿主装载后完成以下约定。

- 从帧地址的 `kos-console` 与 `kos-window` 读取控制台来源和窗口实例，向该来源发 `ready`；只接受同一来源、同一父窗口的 `init`，且只接受一次（`KOSD-C-75`）。
- 应用令牌只留在模块闭包内：不写存储、不进文档、不回传消息；数据面请求带 Bearer 令牌且 `credentials: "omit"`，控制台会话 Cookie 不参与（`KOSD-C-75`、KOSD-F-18）。
- 授权卷列表来自本应用的 `/files/window` 应答，窗口不自行推断或补全卷；加载中、空列表、读取失败与令牌失效各有可读状态（`FILE-C-1`）。
- 列表与网格是同一份授权卷的两种呈现；初始视图与初始路径取应答中的偏好（`DASH-C-27`），切换视图只是本地呈现，不写偏好。
- 打开卷即浏览它的当前内容：窗口按存储的初始路径落到目录，之后用目录条目、`返回卷根`、`返回卷列表` 与 `刷新` 导航；每次读取都是一次新请求，别的窗口的改动在下一次浏览可见（`FILE-C-3`）。
- 目录条目显示名称、类型、大小与修改时间；列表超过数据面上限时窗口标注截断与实际总数。
- 文本与图片预览只读：文本显示原文，图片按数据面给的 data URL 显示；不支持的类型显示数据面给出的原因，不出现空白面板或下载。
- 上传写入当前浏览的目录：文件按块发送，传输面板显示服务端已收字节与声明总量，结束后两者相等并重读目录；同名文件先返回 `state=conflict`，窗口给出既有文件的大小与修改时间并等确认，确认后以 `overwrite=true` 重开会话重传；上传期间出现的同名文件同样转为确认。取消走 `DELETE`，窗口再读目录确认目标未变。
- 下载按 `Content-Length` 显示进度，结束后与声明总量一致；缺失或不可读的文件显示数据面给出的原因，不保存空文件。
- 每个条目带重命名、复制、移动与删除四项操作；复制与移动的目标卷只从本窗口拿到的授权卷列表中选择，目标路径由用户给出（`FILE-C-5`）。
- 删除先请数据面给出影响范围：确认列出将删除的条目数、子目录数与直接条目名（过多时标注只列出前几项），取消不发请求，确认后带 `confirm` 提交。删除当前目录后窗口回到上级目录；卷根不可删除，拒绝原因原样呈现（`FILE-C-5`）。
- 变更被拒（目标已存在、目标卷不可写等）时原样呈现数据面的原因并重读目录，列表回到卷的真实内容；复制或移动失败后源仍在，窗口不虚构目标条目（`FILE-C-5`）。
- 数据面的拒绝信封 `{error: {code, message}}` 原样呈现为可读原因；令牌失效提示重开窗口。

### 数据面

`pkg/dataplane` 是产品自己的服务，不是控制面 API 的一部分（`KOSD-NG-10`）：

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

- 变更操作的请求体：`rename` 为 `{path, name}`，`copy` 与 `move` 为 `{path, target: {namespace, name, path}}`（目标卷省略时取源卷），`delete` 为 `{path, confirm}`。拒绝信封与读取相同，`delete` 的未确认应答另带 `confirmation`（`entryCount`、`subdirectoryCount`、`entries`、`truncated`）。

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

### 打包

`make package` 经 kos-sdk 的打包路径产出 `dist/kos-filemanager-<version>.tar.gz` 与同名 `.digest`。包结构固定为 `manifest.json`、`digest` 与 `assets/`；摘要覆盖清单与全部资产，清单声明的 `icon` 必须随包提供（`SDK-C-4`、`KOSD-C-73`）。

入口 origin 是构建输入（`-origin`，默认 `https://filemanager.kos.local`）。清单声明的 `entry` 是该 origin 上的**文档地址** `https://<origin>/assets/index.html`：宿主把 `entry.Path` 当作包内资产路径，入口必须指向包里携带的文档，打包时校验（`build.Entry`、`checkEntryCarried`）。origin 变化改变清单，因此改变包摘要。

最终外部形态：

| 地址 | 形态 |
|---|---|
| 文档 | `https://<origin>/assets/index.html` |
| 子资产 | `https://<origin>/assets/app.css`、`.../app.js`、`.../icon.svg`，随文档相对解析 |
| 数据面 | `https://<origin>/files/window`、`.../files/volumes/{namespace}/{name}`、`.../healthz` |

宿主按 `KOSD-C-73` 与 `KOSD-C-84` 分发这些资产：地址是 `/app-assets/<扩展>/<应用>/<版本>/<摘要>/<资产路径>`，签名只绑扩展、应用、版本、摘要与到期，路径不入签名；入口文档验签后随应答设置 `kos_asset_grant` Cookie（`Path=/app-assets/`、HttpOnly），同摘要的相对子资源凭它加载，不再各自带签名。因此文档里的 `app.css`、`app.js`、`icon.svg` 保持相对引用，不需要也不应该写绝对 origin。

### 装载与卸载

本仓产出的包由 kosd 的安装路径摄取：`manifest.json`、`assets/` 与 `digest`（`KOSD-C-17`），摘要不匹配时拒绝；`apps` 类随组件激活装载，`GET /api/v1/apps` 把扩展、组件、阶段、摘要与清单交给窗口宿主。安装后窗口出现在投影与窗口宿主里，卸载后同时消失，其余产品与内核对象不变。

`tests/integration/product-install/` 用这条真实路径取证：以 SDK 打出的包发起安装、读取投影与窗口宿主、卸载后再读，并用摘要不符的请求验证拒绝面；资产面用 `kos-dashboard` 的资产服务与签名地址逐个取回入口文档和三个相对子资源。

数据面的部署形态是独立服务：它有自己的集群凭据；控制台 BFF 不持有集群凭据（`KOSD-C-12`），因此不能把数据面挂在 BFF 进程里。`dataplane.AppHost` 只是同进程用例的适配；独立部署用 `dataplane.TokenTable` 校验令牌：窗口宿主把每个活动令牌的**摘要**连同应用、账号、窗口实例与到期发布成一份表，数据面每次请求重读该表，因此关窗、退出与卸载在下一次请求即生效（`KOSD-C-75`）。

独立进程 `cmd/kos-filemanager-dataplane` 按环境装配，三项都必须注入：

| 变量 | 含义 |
|---|---|
| `KOS_FILEMANAGER_VOLUME_ROOT` | 卷挂载的根目录，服务只在该目录下按 `<namespace>/<name>` 提供文件 |
| `KOS_FILEMANAGER_TOKEN_TABLE` | 窗口宿主发布的摘要令牌表 |
| `KOS_FILEMANAGER_KUBECONFIG` | 集群凭据文件；留空表示使用 Pod 内的服务账号 |

另可给 `KOS_FILEMANAGER_ADDR`（默认 `:8080`）。前两项缺失、路径不可读、以及既无 kubeconfig 又无服务账号时，进程打印原因并以非零码退出，不会以半套授权输入开始服务。`config/dataplane/deployment.yaml` 给出对应清单：单副本 Deployment、Service、ServiceAccount，以及只允许 `get`/`list` 卷的 ClusterRole——数据面不写卷，也不持有其他权限。

## 构建与测试

```sh
make lint        # gofmt + go vet + node --check
make unit        # 单测：Go 的 pkg/... 与 cmd/...，以及 tests/unit 的窗口用例
make coverage    # 覆盖率门禁：Go 语句 + Node 行，低于 COVERAGE_MIN（默认 80）即失败
make integration # 契约证据：tests/integration 需要 envtest（自动下载并校验 sha512）
make package     # 构建安装包与摘要
```

单测在 `pkg/dataplane/`、`pkg/product/`、`cmd/*/` 与 `tests/unit/`：它们自备事实（
临时目录作卷、固定令牌表与卷投影），不启动 API server，也不访问网络。覆盖率只按这些单测计，
`tests/integration` 不计入分子分母。口径、命名规则与旧用例的迁移表见 `TESTING.md`。

| 目录 | 判据 |
|---|---|
| `tests/integration/window-scope/` | 列表只含自己拥有的卷；偏好中的他人卷仍可读但不进列表；第二个会话只看自己的卷；浏览器侧见 `tests/unit/window/authorized-volumes.test.js` |
| `tests/integration/token-ownership/` | 关窗后令牌被拒；控制台会话 Cookie 被拒；产品产出的入口对象指向包内声明的应用；窗口声明给出默认/最小尺寸、单实例与默认状态；浏览器侧见 `tests/unit/window/token-handshake.test.js` |
| `tests/integration/volume-phases/` | 已绑定、未绑定与丢失三态可区分；不可用时 409 且原因可读；恢复后同一令牌列出卷内样本并读出原字节 |
| `tests/integration/ownership-transfer/` | 转移后原所有者列表不再含该卷且直接请求 403；新所有者列出该卷并读到样本条目与字节 |
| `tests/integration/browsing/` | 浏览取自卷的当前内容；条目字段；进入目录与返回卷根；卷根边界与卷外链接被拒且原因可读；截断标注；浏览器侧见 `tests/unit/window/browse.test.js` |
| `tests/integration/preview/` | 文本与图片预览显示内容并保持只读；不支持的类型给出原因；浏览器侧见 `tests/unit/window/preview.test.js` |
| `tests/integration/transfers/` | 上传落到浏览所在目录、进度可读且与文件总量一致；同名冲突确认前与取消后目标不变；取消与中途失败不留半份文件；缺失/不可读文件的下载被拒绝并给出原因；浏览器侧见 `tests/unit/window/transfer.test.js` |
| `tests/integration/changes/` | 重命名到已存在的名字被拒且不覆盖；复制（含同卷内复制）与移动到本账号的另一个卷生效且源端保留；复制到他人卷被拒；非空目录的删除先列出受影响条目与子目录数量、确认后才删除；卷根不可删除；向只读目录复制、移动与删除不可清空的树都被拒且两端不留半份结果；暂存树已含只读子目录时目录复制失败，目标卷不残留暂存条目；浏览器侧见 `tests/unit/window/operations.test.js` |
| `tests/integration/product-install/` | 系统组件装载与卸载：窗口出现在控制面投影与窗口宿主、卸载后消失、摘要不符被拒；资产服务按签名地址返回入口文档与相对子资源；偏好数据按声明撤除，其余产品与内核对象不变 |
| `tests/integration/product-withdrawal/` | 同装程序经安装通行证撤除后，卷对象身份与 owner 不变；原所有者重开窗口仍列出并读出样本，他人不可见亦不可读（FILE-AC-7 / FILE-TC-10 的本仓部分） |
| `tests/integration/standalone/` | 真实进程：按环境装配后服务授权卷；SIGTERM 干净退出；被占端口以非零码失败（均带超时与清理） |
| `tests/unit/window/narrow-window.test.js` | FILE-TC-9 的窗口侧：窄窗里的路径、视图切换、预览属性、取消上传与返回上级 |
| `tests/unit/harness.js` | 窗口单测共用的浏览器替身（文档、帧窗口、fetch 与流式应答、时钟） |

## 依赖

- kosd：卷与所有者、控制面 API、偏好存储、扩展声明与安装路径。
- kos-dashboard：窗口宿主、应用令牌与窗口会话。
- kos-sdk：清单校验与打包工具。
