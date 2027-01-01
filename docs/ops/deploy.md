# 部署与发行

## 打包

```sh
make package
```

经 kos-sdk 的打包路径产出 `dist/kos-filemanager-<version>.tar.gz` 与同名 `.digest`。包结构固定为 `manifest.json`、`digest` 与 `assets/`；摘要覆盖清单与全部资产，清单声明的 `icon` 必须随包提供（`SDK-C-4`、`KOSD-C-73`）。

入口 origin 是构建输入（`-origin`，默认 `https://filemanager.kos.local`）。清单声明的 `entry` 是该 origin 上的**文档地址** `https://<origin>/assets/index.html`：宿主把 `entry.Path` 当作包内资产路径，入口必须指向包里携带的文档，打包时校验（`build.Entry`、`checkEntryCarried`）。origin 变化改变清单，因此改变包摘要。

## 装载与卸载

本仓产出的包由 kosd 的安装路径摄取：`manifest.json`、`assets/` 与 `digest`（`KOSD-C-17`），摘要不匹配时拒绝。`apps` 类随组件激活装载，`GET /api/v1/apps` 把扩展、组件、阶段、摘要与清单交给窗口宿主。安装后窗口出现在投影与窗口宿主里，卸载后同时消失，其余产品与内核对象不变。

1. 把 `dist/kos-filemanager-<version>.tar.gz` 放到控制面节点的 `/var/lib/kosd/packages`。
2. 用包摘要创建 `SystemComponent`，并带上 `managed-by: kosd` 接管标记（kosd 的 `pkg/write/writer.go` 里 `ManagedByValue`）：

   ```yaml
   apiVersion: kos.tsic.top/v1beta1
   kind: SystemComponent
   metadata:
     name: kos-filemanager
     labels:
       managed-by: kosd
   spec:
     package:
       reference: kos-filemanager-<version>.tar.gz
       digest: sha256:<包摘要>
   ```

   缺该标签时控制面不接管该对象，包不会被装载，窗口不会进入 `/api/v1/apps`。

3. 等控制面把组件装载为就绪，再从桌面打开窗口。删除该 `SystemComponent` 即卸载。

`tests/integration/product-install/` 在集成层按同一安装器的判定取证：以 SDK 打出的包与 `MemoryArtifacts`（`test://` 制品、harness 组件，见 `tests/integration/fixtures/fixtures.go`）发起安装、读取投影与窗口宿主、卸载后再读，并用摘要不符的请求验证拒绝面；资产面用 `kos-dashboard` 的资产服务与签名地址逐个取回入口文档和三个相对子资源。它不走本页的 `/var/lib/kosd/packages` 文件包目录，也不打开登录后的窗口，因此不证明正式系统入口；正式装载后从桌面看见真实卷目录仍属**未验证**（见 README 的「系统内入口」）。

## 独立数据面

数据面的部署形态是独立服务：它有自己的集群凭据；控制台 BFF 不持有集群凭据（`KOSD-C-12`），因此不能把数据面挂在 BFF 进程里。`dataplane.AppHost` 只是同进程用例的适配；独立部署用安装方交付的 mTLS 身份向控制面私有 HTTPS 校验入口逐请求校验令牌（`KOSD-C-131`）。

独立进程 `cmd/kos-filemanager-dataplane` 按环境装配，三项都必须注入：

| 变量 | 含义 |
|---|---|
| `KOS_FILEMANAGER_VOLUME_ROOT` | 卷挂载的根目录，服务只在该目录下按 `<namespace>/<name>` 提供文件 |
| `KOS_FILEMANAGER_VOLUME_NAMESPACE` | 可选；限定数据面读取 Volume API 的命名空间。正式安装的应用模板把它设为应用命名空间，并用同命名空间的 Role 授予 `volumes` 的 `get`/`list`；留空读取所有命名空间 |
| `KOS_FILEMANAGER_WINDOW_VERIFICATION_DIR` | 交付的校验身份目录：`tls.crt`、`tls.key`、`ca.crt`、`address`（由 `kosadm window-verification approve` 写入的 Secret 挂载） |
| `KOS_FILEMANAGER_KUBECONFIG` | 集群凭据文件；留空表示使用 Pod 内的服务账号 |

另可给 `KOS_FILEMANAGER_ADDR`（默认 `:8080`）、`KOS_FILEMANAGER_ENTRY_ORIGIN`（默认产品声明的 entry origin）与 `KOS_FILEMANAGER_ASSET_STATUS_ADDR`（默认 `:8081`）。前两项缺失、路径不可读、以及既无 kubeconfig 又无服务账号时，进程打印原因并以非零码退出，不会以半套授权输入开始服务。

同源窗口的分流参数由控制面从 `ConfigMap/kosd-window-routing` 注入，数据面不自行配置：
`KOS_APP_ASSET_UPSTREAM`、`KOS_APP_ASSET_UPSTREAM_CA_PEM`、`KOS_APP_ASSET_CONFIG_UID`、
`KOS_APP_ASSET_CONFIG_VERSION` 与 `KOS_APP_ASSET_POD_UID`。缺少任一参数时分流器保持未绑定：
`/app-assets/` 请求返回 503，业务路径照常服务（`KOSD-C-130`）。`asset-status` 监听只回答
`GET /internal/app-assets/status`，独立于 Service 暴露的 `http` 端口，不能作为 Service 或入口后端。

`config/dataplane/deployment.yaml` 给出对应清单：单副本 Deployment、Service、ServiceAccount，以及只允许 `get`/`list` 卷的 ClusterRole——数据面不写卷，也不持有其他权限。部署清单同时声明：

- `/volumes` 下的 hostPath，目录按 `<namespace>/<name>` 对应卷；
- `/var/run/kos/window-verification` 下的只读 Secret 挂载，安装方把专用 mTLS 客户端身份、服务端信任材料与私有 HTTPS 校验地址交付到这里；
- `KOS_FILEMANAGER_VOLUME_ROOT=/volumes`、`KOS_FILEMANAGER_WINDOW_VERIFICATION_DIR=/var/run/kos/window-verification`、`KOS_FILEMANAGER_ENTRY_ORIGIN=https://filemanager.kos.local`。
- Pod 模板以 `kos.tsic.top/app-assets-splitter: dataplane` 标出负责同源分流的容器，容器声明 `http` 与 `asset-status` 两个端口；Service 只选择 `http`。

数据面不缓存校验结果：每个受保护请求都向私有 HTTPS 入口发一次校验，控制面以当前令牌状态回答，因此关窗、退出与卸载在下一次请求即生效；校验不可达、被拒绝身份或回答无法确认时返回 503，不用旧结果兜底（`KOSD-C-131`）。
